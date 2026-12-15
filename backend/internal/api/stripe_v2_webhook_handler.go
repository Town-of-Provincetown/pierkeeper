package api

import (
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/finance"
	"github.com/stripe/stripe-go/v87"
)

var stripeV2NotificationParser = stripe.NewClient("")

// handleStripeV2Webhook ingests Accounts v2 thin events from a separate
// "Your account" event destination. Thin notifications contain a related-object
// reference, not an account snapshot, so state-changing events trigger a fresh
// Accounts v2 retrieve through the finance provider.
func (s *Server) handleStripeV2Webhook(w http.ResponseWriter, r *http.Request) {
	if s.stripeV2WebhookSecret == "" {
		http.Error(w, "payments not configured", http.StatusServiceUnavailable)
		return
	}
	payload, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "bad payload", http.StatusBadRequest)
		return
	}
	notification, err := stripeV2NotificationParser.ParseEventNotification(
		payload, r.Header.Get("Stripe-Signature"), s.stripeV2WebhookSecret,
	)
	if err != nil {
		log.Printf("stripe v2 webhook: refused: %v", err)
		http.Error(w, "bad signature", http.StatusUnauthorized)
		return
	}

	accountID, closed, handled := stripeV2AccountEvent(notification)
	if !handled {
		w.WriteHeader(http.StatusOK)
		return
	}
	base := notification.GetEventNotification()
	if base.Object != "v2.core.event" || accountID == "" {
		log.Printf("stripe v2 webhook: malformed signed %s notification", base.Type)
		w.WriteHeader(http.StatusOK)
		return
	}
	if closed {
		err = s.finance.HandleAccountClosed(r.Context(), accountID)
	} else {
		lookup := finance.AccountLookupOptions{EventID: base.ID}
		if base.Context != nil {
			lookup.StripeContext = *base.Context.StringPtr()
		}
		err = s.finance.RefreshAccount(r.Context(), accountID, lookup)
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "stripe v2 webhook: account refresh", "detail", fmt.Sprintf("stripe v2 webhook: %s %s", base.Type, accountID), "err", err)
		http.Error(w, "account refresh failed", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// stripeV2AccountEvent keeps the accepted event surface explicit. Unknown
// signed events are acknowledged, and every recognized event must reference a
// v2.core.account before it can mutate local state.
func stripeV2AccountEvent(notification stripe.EventNotificationContainer) (accountID string, closed, handled bool) {
	var related stripe.V2CoreEventRelatedObject
	switch event := notification.(type) {
	case *stripe.V2CoreAccountCreatedEventNotification:
		related, handled = event.RelatedObject, true
	case *stripe.V2CoreAccountUpdatedEventNotification:
		related, handled = event.RelatedObject, true
	case *stripe.V2CoreAccountIncludingConfigurationMerchantCapabilityStatusUpdatedEventNotification:
		related, handled = event.RelatedObject, true
	case *stripe.V2CoreAccountIncludingConfigurationMerchantUpdatedEventNotification:
		related, handled = event.RelatedObject, true
	case *stripe.V2CoreAccountIncludingRequirementsUpdatedEventNotification:
		related, handled = event.RelatedObject, true
	case *stripe.V2CoreAccountIncludingFutureRequirementsUpdatedEventNotification:
		related, handled = event.RelatedObject, true
	case *stripe.V2CoreAccountClosedEventNotification:
		related, closed, handled = event.RelatedObject, true, true
	default:
		return "", false, false
	}
	if related.Type != "v2.core.account" {
		return "", closed, true
	}
	return related.ID, closed, true
}
