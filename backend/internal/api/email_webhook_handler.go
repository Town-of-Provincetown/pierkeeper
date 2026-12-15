package api

import (
	"crypto/subtle"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
)

// postmarkWebhook is the subset of Postmark's webhook payload we consume. One endpoint handles
// every event type (Delivery / Open / Click / Bounce / SpamComplaint), dispatched on RecordType.
// https://postmarkapp.com/developer/webhooks
type postmarkWebhook struct {
	RecordType   string `json:"RecordType"`
	MessageID    string `json:"MessageID"`
	RecordedAt   string `json:"RecordedAt"`   // Open/Click/Delivery
	ReceivedAt   string `json:"ReceivedAt"`   // some payloads
	DeliveredAt  string `json:"DeliveredAt"`  // Delivery
	BouncedAt    string `json:"BouncedAt"`    // Bounce
	OriginalLink string `json:"OriginalLink"` // Click
	UserAgent    string `json:"UserAgent"`    // Open/Click
	Client       any    `json:"Client"`       // Open/Click (name/company/family)
	OS           any    `json:"OS"`           // Open/Click
	Geo          any    `json:"Geo"`          // Open/Click (includes IP)
	Type         string `json:"Type"`         // Bounce type
	Description  string `json:"Description"`  // Bounce description
}

// handlePostmarkWebhook ingests Postmark open/click/delivery/bounce events into the email-tracking
// tables (migration 0057). Hand-mounted (not in the OpenAPI spec) and resolved by provider
// MessageID, NOT by tenant host — so it's mounted outside the tenant-scoped groups. Guarded by a
// shared secret (basic-auth password == POSTMARK_WEBHOOK_SECRET). Always 200s on a well-formed,
// authorized request (even for an unknown MessageID) so Postmark doesn't retry-storm.
func (s *Server) handlePostmarkWebhook(w http.ResponseWriter, r *http.Request) {
	// Auth: empty secret ⇒ ingest disabled (never accept unauthenticated writes).
	if s.postmarkWebhookSecret == "" {
		http.Error(w, "tracking disabled", http.StatusServiceUnavailable)
		return
	}
	_, pass, ok := r.BasicAuth()
	if !ok || subtle.ConstantTimeCompare([]byte(pass), []byte(s.postmarkWebhookSecret)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var p postmarkWebhook
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
		http.Error(w, "bad payload", http.StatusBadRequest)
		return
	}
	if p.MessageID == "" {
		w.WriteHeader(http.StatusOK) // nothing to correlate; ack and ignore
		return
	}

	evtType, occurred := mapPostmarkRecord(p)
	if evtType == "" {
		w.WriteHeader(http.StatusOK) // a record type we don't track (e.g. SubscriptionChange)
		return
	}
	// Stash the client/geo/bounce metadata as the evidence jsonb (best-effort marshal).
	info, _ := json.Marshal(map[string]any{
		"userAgent":   p.UserAgent,
		"client":      p.Client,
		"os":          p.OS,
		"geo":         p.Geo,
		"bounceType":  p.Type,
		"description": p.Description,
	})

	if _, err := s.apps.RecordProviderEmailEvent(r.Context(), applications.ProviderEmailEvent{
		ProviderMessageID: p.MessageID,
		Type:              evtType,
		OccurredAt:        occurred,
		ClickedURL:        p.OriginalLink,
		ClientInfo:        info,
	}); err != nil {
		slog.ErrorContext(r.Context(), "postmark webhook: record event", "err", err)
		http.Error(w, "record failed", http.StatusInternalServerError) // let Postmark retry
		return
	}
	w.WriteHeader(http.StatusOK)
}

// mapPostmarkRecord maps a Postmark RecordType to our event kind + the best timestamp on the
// payload. Returns "" for record types we don't track.
func mapPostmarkRecord(p postmarkWebhook) (string, time.Time) {
	switch p.RecordType {
	case "Delivery":
		return applications.EmailEventDelivered, parsePostmarkTime(p.DeliveredAt, p.RecordedAt, p.ReceivedAt)
	case "Open":
		return applications.EmailEventOpened, parsePostmarkTime(p.RecordedAt, p.ReceivedAt)
	case "Click":
		return applications.EmailEventClicked, parsePostmarkTime(p.RecordedAt, p.ReceivedAt)
	case "Bounce":
		return applications.EmailEventBounced, parsePostmarkTime(p.BouncedAt, p.RecordedAt, p.ReceivedAt)
	case "SpamComplaint":
		return applications.EmailEventSpam, parsePostmarkTime(p.BouncedAt, p.RecordedAt, p.ReceivedAt)
	default:
		return "", time.Time{}
	}
}

// parsePostmarkTime returns the first parseable RFC3339 timestamp among the candidates, or the
// zero time (the recorder substitutes now()).
func parsePostmarkTime(candidates ...string) time.Time {
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339, c); err == nil {
			return t
		}
	}
	return time.Time{}
}
