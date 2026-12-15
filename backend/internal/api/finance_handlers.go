package api

import (
	"context"
	"errors"
	"log"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/finance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// ---- service <-> API mapping ----

func glToAPI(g finance.GLCode) GLCode {
	return GLCode{Id: g.ID, Code: g.Code, Description: g.Description, Active: g.Active, RemovedAt: g.RemovedAt,
		PermitTypeCount: g.PermitTypeCount, UsedByFee: g.UsedByFee, ChargeCount: g.ChargeCount, ProductCount: g.ProductCount}
}

// ListGLCodes returns the municipality's GL-code registry (admin).
func (s *Server) ListGLCodes(ctx context.Context, req ListGLCodesRequestObject) (ListGLCodesResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var (
		rows []finance.GLCode
		err  error
	)
	if req.Params.Archived != nil && *req.Params.Archived {
		rows, err = s.finance.ListArchivedGLCodes(ctx, tid)
	} else {
		rows, err = s.finance.ListGLCodes(ctx, tid)
	}
	if err != nil {
		return nil, err
	}
	out := make([]GLCode, 0, len(rows))
	for _, g := range rows {
		out = append(out, glToAPI(g))
	}
	return ListGLCodes200JSONResponse(out), nil
}

// CreateGLCode find-or-creates a registry entry (the combobox's create path — an
// existing code returns the existing row, so creation is always safe to retry).
func (s *Server) CreateGLCode(ctx context.Context, req CreateGLCodeRequestObject) (CreateGLCodeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	g, err := s.finance.UpsertGLCode(ctx, tid, req.Body.Code, strOrEmpty(req.Body.Description))
	if bad, ok := errors.AsType[*finance.GLCodeInputError](err); ok {
		return CreateGLCode400JSONResponse{Message: bad.Message, Field: fieldPtr(bad.Field)}, nil
	}
	if errors.Is(err, finance.ErrBadRequest) {
		return CreateGLCode400JSONResponse{Message: "Check the GL code and try again."}, nil
	}
	if err != nil {
		return nil, err
	}
	return CreateGLCode200JSONResponse(glToAPI(g)), nil
}

// UpdateGLCode edits a registry entry (rename propagates to permit types via the FK;
// past charges keep their snapshotted code text).
func (s *Server) UpdateGLCode(ctx context.Context, req UpdateGLCodeRequestObject) (UpdateGLCodeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	g, err := s.finance.UpdateGLCode(ctx, tid, req.Id, req.Body.Code, req.Body.Description, req.Body.Active)
	var needed *finance.GLCodeNeededError
	var bad *finance.GLCodeInputError
	switch {
	case errors.As(err, &bad):
		return UpdateGLCode400JSONResponse{Message: bad.Message, Field: fieldPtr(bad.Field)}, nil
	case errors.As(err, &needed):
		return UpdateGLCode409JSONResponse{Message: needed.Message, Field: fieldPtr("active")}, nil
	case errors.Is(err, finance.ErrBadRequest):
		return UpdateGLCode400JSONResponse{Message: "Check the GL code and try again."}, nil
	case errors.Is(err, finance.ErrNotFound):
		return UpdateGLCode404Response{}, nil
	case errors.Is(err, finance.ErrDuplicateCode):
		return UpdateGLCode409JSONResponse{Message: "Another GL code already uses that code.", Field: fieldPtr("code")}, nil
	case err != nil:
		return nil, err
	}
	return UpdateGLCode200JSONResponse(glToAPI(g)), nil
}

// DeleteGLCode deletes a registry entry that nothing uses (admin). An entry in use is
// refused with a message that says what uses it.
func (s *Server) DeleteGLCode(ctx context.Context, req DeleteGLCodeRequestObject) (DeleteGLCodeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var actorID, actorIdentityID *uuid.UUID
	var actorEmail string
	if id, ok := auth.IdentityFrom(ctx); ok {
		actorEmail = id.RealEmail()
		if rid := id.RealIdentityID(); rid != uuid.Nil {
			actorIdentityID = &rid
		}
		if uid := id.RealUserID(); uid != uuid.Nil {
			actorID = &uid
		}
	}
	err := s.finance.DeleteGLCode(ctx, tid, req.Id, actorID, actorIdentityID, actorEmail)
	var inUse *finance.GLCodeInUseError
	switch {
	case errors.As(err, &inUse):
		return DeleteGLCode409JSONResponse{Message: inUse.Message}, nil
	case errors.Is(err, finance.ErrNotFound):
		return DeleteGLCode404JSONResponse{Message: "This GL code does not exist. Reload the page."}, nil
	case err != nil:
		return nil, err
	}
	return DeleteGLCode204Response{}, nil
}

// RestoreGLCode restores an archived GL code (admin), optionally renaming it on conflict.
func (s *Server) RestoreGLCode(ctx context.Context, req RestoreGLCodeRequestObject) (RestoreGLCodeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var actorID, actorIdentityID *uuid.UUID
	var actorEmail string
	if id, ok := auth.IdentityFrom(ctx); ok {
		actorEmail = id.RealEmail()
		if rid := id.RealIdentityID(); rid != uuid.Nil {
			actorIdentityID = &rid
		}
		if uid := id.RealUserID(); uid != uuid.Nil {
			actorID = &uid
		}
	}
	var newCode *string
	if req.Body != nil {
		newCode = req.Body.Code
	}
	g, err := s.finance.RestoreGLCode(ctx, tid, req.Id, newCode, actorID, actorIdentityID, actorEmail)
	if bad, ok := errors.AsType[*finance.GLCodeInputError](err); ok {
		return RestoreGLCode400JSONResponse{Message: bad.Message, Field: fieldPtr(bad.Field)}, nil
	}
	if errors.Is(err, finance.ErrNotFound) {
		return RestoreGLCode404JSONResponse{Message: "This archived GL code does not exist. Reload the page."}, nil
	}
	if err != nil {
		return nil, err
	}
	return RestoreGLCode200JSONResponse(glToAPI(g)), nil
}

// ---- finance settings ----

func settingsToAPI(fs finance.FinanceSettings) FinanceSettings {
	out := FinanceSettings{
		ConvenienceFeeMode:       FinanceSettingsConvenienceFeeMode(fs.Mode),
		ConvenienceFeePercentBp:  fs.PercentBp,
		ConvenienceFeeFixedCents: fs.FixedCents,
		ConvenienceFeeGlCode:     fs.GLCode,
		AchFeePercentBp:          fs.AchPercentBp,
		AchFeeFixedCents:         fs.AchFixedCents,
		AchFeeCapCents:           fs.AchCapCents,
		ContributionCapCents:     fs.ContributionCapCents,
	}
	if fs.GLCodeID != nil {
		id := *fs.GLCodeID
		out.ConvenienceFeeGlCodeId = &id
	}
	return out
}

func (s *Server) GetFinanceSettings(ctx context.Context, _ GetFinanceSettingsRequestObject) (GetFinanceSettingsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	fs, err := s.finance.GetSettings(ctx, tid)
	if err != nil {
		return nil, err
	}
	return GetFinanceSettings200JSONResponse(settingsToAPI(fs)), nil
}

func (s *Server) SaveFinanceSettings(ctx context.Context, req SaveFinanceSettingsRequestObject) (SaveFinanceSettingsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	// A full overwrite: the form sends every field. An absent contributionCapCents is
	// saved as null (the municipality covers the whole fee), like the fee GL code.
	in := finance.FinanceSettings{
		Mode:                 string(req.Body.ConvenienceFeeMode),
		PercentBp:            req.Body.ConvenienceFeePercentBp,
		FixedCents:           req.Body.ConvenienceFeeFixedCents,
		AchPercentBp:         req.Body.AchFeePercentBp,
		AchFixedCents:        req.Body.AchFeeFixedCents,
		AchCapCents:          req.Body.AchFeeCapCents,
		ContributionCapCents: req.Body.ContributionCapCents,
	}
	if req.Body.ConvenienceFeeGlCodeId != nil {
		id := uuid.UUID(*req.Body.ConvenienceFeeGlCodeId)
		in.GLCodeID = &id
	}
	fs, err := s.finance.SaveSettings(ctx, tid, in)
	if se, ok := errors.AsType[*finance.SettingsError](err); ok {
		return SaveFinanceSettings400JSONResponse{Message: se.Message, Field: fieldPtr(se.Field)}, nil
	}
	if errors.Is(err, finance.ErrBadRequest) {
		return SaveFinanceSettings400JSONResponse{Message: "Check the fee settings."}, nil
	}
	if err != nil {
		return nil, err
	}
	return SaveFinanceSettings200JSONResponse(settingsToAPI(fs)), nil
}

// ---- Stripe Connect onboarding ----

func (s *Server) GetFinanceStatus(ctx context.Context, _ GetFinanceStatusRequestObject) (GetFinanceStatusResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	st, err := s.finance.Status(ctx, tid)
	if err != nil {
		return nil, err
	}
	return GetFinanceStatus200JSONResponse(financeStatusToAPI(st)), nil
}

func financeStatusToAPI(st finance.ConnectStatus) FinanceStatus {
	return FinanceStatus{
		Configured: st.Configured, Connected: st.Connected,
		CanAcceptPayments: st.CanAcceptPayments, Readiness: FinanceStatusReadiness(st.Readiness),
		CardPaymentsStatus:    FinanceStatusCardPaymentsStatus(st.CardPaymentsStatus),
		PayoutsStatus:         FinanceStatusPayoutsStatus(st.PayoutsStatus),
		BankPaymentsStatus:    FinanceStatusBankPaymentsStatus(st.BankPaymentsStatus),
		BankMethodEnabled:     st.BankMethodEnabled,
		CanAcceptBankPayments: st.CanAcceptBankPayments,
		RequirementsDue:       st.RequirementsDue, FutureRequirementsDue: st.FutureRequirementsDue,
		Closed:       st.Closed,
		Requirements: financeRequirementsToAPI(st.Requirements),
	}
}

// RequestBankPayments asks Stripe to let the municipality take bank (ACH) payments.
// Convention #11: the action is logged, because it changes the municipality's Stripe
// account.
func (s *Server) RequestBankPayments(ctx context.Context, _ RequestBankPaymentsRequestObject) (RequestBankPaymentsResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return nil, errNoTenant
	}
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return nil, errNoTenant
	}
	st, err := s.finance.RequestBankPayments(ctx, t.ID)
	switch {
	case errors.Is(err, finance.ErrNotConfigured):
		return RequestBankPayments503Response{}, nil
	case errors.Is(err, finance.ErrNotConnected):
		return RequestBankPayments409JSONResponse{
			Message: "Connect the municipality's Stripe account before you turn on bank payments.",
		}, nil
	case err != nil:
		return nil, err
	}
	log.Printf("finance: tenant %s requested bank payments and turned the bank method on in its stripe account (by %s)", t.ID, id.Email)
	return RequestBankPayments200JSONResponse(financeStatusToAPI(st)), nil
}

// DisconnectFinance removes the link to the municipality's Stripe account so the
// administrator can connect again with a different contact email. Convention #11: the
// action is logged, because it changes which Stripe account the municipality owns.
func (s *Server) DisconnectFinance(ctx context.Context, _ DisconnectFinanceRequestObject) (DisconnectFinanceResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return nil, errNoTenant
	}
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return nil, errNoTenant
	}
	err := s.finance.Disconnect(ctx, t.ID)
	switch {
	case errors.Is(err, finance.ErrNotConfigured):
		return DisconnectFinance503Response{}, nil
	case errors.Is(err, finance.ErrAccountInUse):
		return DisconnectFinance409JSONResponse{
			Message: "This municipality has already taken payments through its Stripe account, " +
				"or the account is live. Contact support to change it.",
		}, nil
	case err != nil:
		return nil, err
	}
	log.Printf("finance: tenant %s disconnected its stripe account (by %s)", t.ID, id.Email)
	return DisconnectFinance204Response{}, nil
}

func (s *Server) ConnectFinance(ctx context.Context, req ConnectFinanceRequestObject) (ConnectFinanceResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return nil, errNoTenant
	}
	if _, ok := auth.IdentityFrom(ctx); !ok {
		return nil, errNoTenant
	}
	// The contact email comes from the request, never from the signed-in admin: it
	// becomes the municipality's Stripe sign-in identity, so whoever sets payments up
	// chooses it deliberately (typically a shared finance@ address). It is required
	// only while creating the account — the embedded component's session-refresh call
	// posts an empty body against the account that already exists.
	contactEmail := ""
	if req.Body != nil && req.Body.ContactEmail != nil {
		contactEmail = string(*req.Body.ContactEmail)
	}
	secret, err := s.finance.Connect(ctx, t.ID, t.Name, contactEmail)
	if errors.Is(err, finance.ErrNotConfigured) {
		return ConnectFinance503Response{}, nil
	}
	if errors.Is(err, finance.ErrContactEmailRequired) {
		return ConnectFinance400Response{}, nil
	}
	if errors.Is(err, finance.ErrAccountCreationIntentExpired) {
		return ConnectFinance409Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return ConnectFinance200JSONResponse(ConnectResponse{ClientSecret: secret, PublishableKey: s.stripePublishableKey}), nil
}

// financeRequirementsToAPI exposes what Stripe still needs. It returns nil when there is
// nothing to say, so the page renders no empty section.
func financeRequirementsToAPI(in []finance.Requirement) *[]struct {
	Description string  `json:"description"`
	Error       *string `json:"error,omitempty"`
} {
	if len(in) == 0 {
		return nil
	}
	out := make([]struct {
		Description string  `json:"description"`
		Error       *string `json:"error,omitempty"`
	}, 0, len(in))
	for _, r := range in {
		item := struct {
			Description string  `json:"description"`
			Error       *string `json:"error,omitempty"`
		}{Description: r.Description}
		if r.Error != "" {
			e := r.Error
			item.Error = &e
		}
		out = append(out, item)
	}
	return &out
}
