package api

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

// SetPublicWaitlistsEnabled sets an optional server-wide kill switch (defaults to true;
// each municipality still gates /waitlists through public_waitlist_settings).
func (s *Server) SetPublicWaitlistsEnabled(enabled bool) { s.publicWaitlistsEnabled = enabled }

func (s *Server) GetPublicWaitlistSettings(ctx context.Context, _ GetPublicWaitlistSettingsRequestObject) (GetPublicWaitlistSettingsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var enabled bool
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var err error
		enabled, err = q.PublicWaitlistEnabled(ctx, tid)
		return err
	})
	if err != nil {
		return nil, err
	}
	return GetPublicWaitlistSettings200JSONResponse{Enabled: enabled}, nil
}

func (s *Server) UpdatePublicWaitlistSettings(ctx context.Context, req UpdatePublicWaitlistSettingsRequestObject) (UpdatePublicWaitlistSettingsResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	actor, authenticated := auth.IdentityFrom(ctx)
	if !ok || !authenticated {
		return nil, errNoTenant
	}
	if !t.AllowsWaitlists() {
		return UpdatePublicWaitlistSettings403JSONResponse{Message: "Waitlists are not enabled for this Authority.", Field: fieldPtr("waitlists")}, nil
	}
	if req.Body == nil {
		return UpdatePublicWaitlistSettings400JSONResponse{Message: "Choose whether to publish waitlists."}, nil
	}
	enabled := req.Body.Enabled
	err := s.store.WithTenantTx(ctx, t.ID, func(q *gen.Queries) error {
		if err := q.SetPublicWaitlistEnabled(ctx, gen.SetPublicWaitlistEnabledParams{
			TenantID: t.ID,
			Enabled:  enabled,
		}); err != nil {
			return err
		}
		detail, _ := json.Marshal(map[string]any{"enabled": enabled})
		if err := q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
			TenantID:        t.ID,
			ActorUserID:     pgtype.UUID{Bytes: actor.RealUserID(), Valid: actor.RealUserID() != uuid.Nil},
			ActorIdentityID: pgtype.UUID{Bytes: actor.RealIdentityID(), Valid: actor.RealIdentityID() != uuid.Nil},
			ActorEmail:      actor.RealEmail(),
			Action:          "waitlist.settings.updated",
			Detail:          detail,
		}); err != nil {
			return err
		}
		return feed.RecordActing(ctx, q, t.ID, feed.Event{
			Kind:   "waitlist.settings.updated",
			Link:   "/console/permits?tab=waitlists",
			Detail: map[string]any{"enabled": enabled},
		}, func(name string) string {
			if enabled {
				return name + " enabled public waitlists"
			}
			return name + " disabled public waitlists"
		})
	})
	if err != nil {
		return nil, err
	}
	return UpdatePublicWaitlistSettings200JSONResponse{Enabled: enabled}, nil
}

func (s *Server) GetPublicWaitlist(ctx context.Context, req GetPublicWaitlistRequestObject) (GetPublicWaitlistResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok || !s.publicWaitlistsEnabled || !t.AllowsWaitlists() {
		return GetPublicWaitlist404Response{}, nil
	}
	out := make([]PublicWaitlistEntry, 0)
	enabled := false
	err := s.store.WithTenantTx(ctx, t.ID, func(q *gen.Queries) error {
		var err error
		enabled, err = q.PublicWaitlistEnabled(ctx, t.ID)
		if err != nil || !enabled {
			return err
		}
		rows, err := q.ListPublicWaitlist(ctx, gen.ListPublicWaitlistParams{TenantID: t.ID, PermitTypeID: req.Params.PermitTypeId})
		if err != nil {
			return err
		}
		for _, row := range rows {
			if entry, ok := projectPublicWaitlist(row); ok {
				out = append(out, entry)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !enabled {
		return GetPublicWaitlist404Response{}, nil
	}
	return GetPublicWaitlist200JSONResponse(out), nil
}

// Explicit projection: never serialize an email, phone, address, or internal identifier.
func projectPublicWaitlist(row gen.ListPublicWaitlistRow) (PublicWaitlistEntry, bool) {
	var details PublicWaitlistDetails
	// Missing suppression flag fails closed, including malformed legacy/operator data.
	var flags struct {
		Suppressed *bool `json:"suppressed"`
	}
	if json.Unmarshal(row.PublicWaitlistDetails, &flags) != nil || flags.Suppressed == nil || *flags.Suppressed {
		return PublicWaitlistEntry{}, false
	}
	if json.Unmarshal(row.PublicWaitlistDetails, &details) != nil || !validPublicDetails(details) {
		return PublicWaitlistEntry{}, false
	}

	entry := PublicWaitlistEntry{
		Position:       int(row.Position),
		FirstName:      details.FirstName,
		LastName:       details.LastName,
		Town:           details.Town,
		VesselDraftFt:  row.VesselDraftFt,
		VesselWeightLb: details.VesselWeightLb,
	}
	if name := joinPublicName(details.FirstName, details.LastName); name != "" {
		entry.ApplicantName = &name
	} else if nm := strings.TrimSpace(row.ApplicantName); nm != "" {
		entry.ApplicantName = &nm
	}
	if vn := strings.TrimSpace(row.VesselName); vn != "" {
		entry.VesselName = &vn
	}
	if row.VesselLoaFt > 0 {
		loa := row.VesselLoaFt
		entry.VesselLengthFt = &loa
	}
	if row.RejectedMooringOffers != nil {
		n := int(*row.RejectedMooringOffers)
		entry.Deferrals = &n
	}
	if row.WaitlistedAt.Valid {
		at := row.WaitlistedAt.Time.UTC().Format(time.RFC3339)
		entry.WaitingSince = &at
		entry.WaitlistedAt = &at
	}

	redacted := make(map[string]bool, len(details.RedactedFields))
	for _, field := range details.RedactedFields {
		redacted[string(field)] = true
		switch string(field) {
		case "applicantName":
			entry.ApplicantName = nil
			entry.FirstName = nil
			entry.LastName = nil
		case "firstName":
			entry.FirstName = nil
		case "lastName":
			entry.LastName = nil
		case "town":
			entry.Town = nil
		case "vesselName":
			entry.VesselName = nil
		case "vesselLengthFt":
			entry.VesselLengthFt = nil
		case "vesselDraftFt":
			entry.VesselDraftFt = nil
		case "vesselWeightLb":
			entry.VesselWeightLb = nil
		case "waitingSince", "waitlistedAt":
			entry.WaitingSince = nil
			entry.WaitlistedAt = nil
		case "deferrals":
			entry.Deferrals = nil
		}
	}
	if !redacted["applicantName"] && (redacted["firstName"] || redacted["lastName"]) {
		if details.FirstName != nil || details.LastName != nil {
			if joined := joinPublicName(entry.FirstName, entry.LastName); joined != "" {
				entry.ApplicantName = &joined
			} else {
				entry.ApplicantName = nil
			}
		} else if redacted["firstName"] && redacted["lastName"] {
			entry.ApplicantName = nil
		}
	}
	return entry, true
}

func joinPublicName(first, last *string) string {
	var parts []string
	if first != nil && strings.TrimSpace(*first) != "" {
		parts = append(parts, strings.TrimSpace(*first))
	}
	if last != nil && strings.TrimSpace(*last) != "" {
		parts = append(parts, strings.TrimSpace(*last))
	}
	return strings.Join(parts, " ")
}

func validPublicDetails(d PublicWaitlistDetails) bool {
	if d.Suppressed == nil || d.RedactedFields == nil {
		return false
	}
	for _, v := range []*string{d.FirstName, d.LastName, d.Town} {
		if v != nil && (len([]rune(*v)) > 200 || strings.TrimSpace(*v) == "") {
			return false
		}
	}
	if d.VesselWeightLb != nil && (*d.VesselWeightLb < 0 || math.IsNaN(*d.VesselWeightLb) || math.IsInf(*d.VesselWeightLb, 0)) {
		return false
	}
	if d.Deferrals != nil && (*d.Deferrals < 0 || int64(*d.Deferrals) > math.MaxInt32) {
		return false
	}
	for _, field := range d.RedactedFields {
		switch string(field) {
		case "applicantName", "vesselName", "vesselLengthFt", "waitingSince",
			"firstName", "lastName", "town", "vesselDraftFt", "vesselWeightLb", "waitlistedAt", "deferrals":
		default:
			return false
		}
	}
	return true
}

func (s *Server) SetPublicWaitlistDetails(ctx context.Context, req SetPublicWaitlistDetailsRequestObject) (SetPublicWaitlistDetailsResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	actor, authenticated := auth.IdentityFrom(ctx)
	if !ok || !authenticated {
		return nil, errNoTenant
	}
	if !t.AllowsWaitlists() {
		return SetPublicWaitlistDetails403JSONResponse{Message: "Waitlists are not enabled for this Authority.", Field: fieldPtr("waitlists")}, nil
	}
	if req.Body == nil || !validPublicDetails(*req.Body) {
		return SetPublicWaitlistDetails400JSONResponse{Message: "Enter valid publication details."}, nil
	}
	data, err := json.Marshal(req.Body)
	if err != nil {
		return nil, err
	}
	var count *int32
	if req.Body.Deferrals != nil {
		n := int32(*req.Body.Deferrals)
		count = &n
	}
	missing := errors.New("application missing")
	err = s.store.WithTenantTx(ctx, t.ID, func(q *gen.Queries) error {
		n, err := q.SetPublicWaitlistDetails(ctx, gen.SetPublicWaitlistDetailsParams{TenantID: t.ID, ID: req.Id, Details: data, Deferrals: count})
		if err != nil {
			return err
		}
		if n == 0 {
			return missing
		}
		// Audit the action without copying public or private personal fields into logs.
		detail, _ := json.Marshal(map[string]any{"applicationId": req.Id, "suppressed": req.Body.Suppressed, "redactedFields": req.Body.RedactedFields})
		if err := q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
			TenantID:        t.ID,
			ActorUserID:     pgtype.UUID{Bytes: actor.RealUserID(), Valid: actor.RealUserID() != uuid.Nil},
			ActorIdentityID: pgtype.UUID{Bytes: actor.RealIdentityID(), Valid: actor.RealIdentityID() != uuid.Nil},
			ActorEmail:      actor.RealEmail(),
			Action:          "waitlist.publication.updated",
			Detail:          detail,
		}); err != nil {
			return err
		}
		return feed.RecordActing(ctx, q, t.ID, feed.Event{Kind: "waitlist.publication.updated", ApplicationID: &req.Id, Link: "/admin/permits/" + req.Id.String()}, func(name string) string { return name + " updated waitlist publication details" })
	})
	if errors.Is(err, missing) {
		return SetPublicWaitlistDetails404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return SetPublicWaitlistDetails204Response{}, nil
}

func (s *Server) ListPublicWaitlists(ctx context.Context, req ListPublicWaitlistsRequestObject) (ListPublicWaitlistsResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok || !s.publicWaitlistsEnabled || !t.AllowsWaitlists() {
		return ListPublicWaitlists404Response{}, nil
	}
	enabled := false
	out := make([]PublicWaitlistType, 0)
	err := s.store.WithTenantTx(ctx, t.ID, func(q *gen.Queries) error {
		var err error
		enabled, err = q.PublicWaitlistEnabled(ctx, t.ID)
		if err != nil || !enabled {
			return err
		}
		rows, err := q.ListPublicWaitlistTypes(ctx, t.ID)
		if err != nil {
			return err
		}
		for _, row := range rows {
			out = append(out, PublicWaitlistType{Id: row.ID, Name: row.Name})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !enabled {
		return ListPublicWaitlists404Response{}, nil
	}
	return ListPublicWaitlists200JSONResponse(out), nil
}
