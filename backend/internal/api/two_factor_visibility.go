package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/compliance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

// Issue #635: who has which kind of second factor, the policy of every town in the console,
// and the removal of every factor of a person who lost them.

// factorKindsOut gives the kinds as the API type. It is never nil, so the JSON is [] and not null.
func factorKindsOut(kinds []string) *[]FactorKind {
	out := make([]FactorKind, 0, len(kinds))
	for _, k := range kinds {
		out = append(out, FactorKind(k))
	}
	return &out
}

// townFactorKinds maps each person record of the town to the kinds of second factor of the
// person. RLS keeps the read inside the town.
func (s *Server) townFactorKinds(ctx context.Context, tid uuid.UUID) (map[uuid.UUID][]string, error) {
	out := map[uuid.UUID][]string{}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, err := q.ListTownFactorKinds(ctx)
		if err != nil {
			return err
		}
		for _, r := range rows {
			out[r.UserID] = r.Kinds
		}
		return nil
	})
	return out, err
}

// saveTwoFactorPolicy saves both switches of a town. When the value changes, it writes
// admin_audit_log and a Logbook row in the same transaction. extra runs in that transaction
// after a change (the console adds its platform audit row). pgx.ErrNoRows means no such town.
func (s *Server) saveTwoFactorPolicy(ctx context.Context, tid uuid.UUID, actor *auth.Identity, want TwoFactorPolicy,
	extra func(q *gen.Queries, detail []byte) error) (gen.SetTenantTwoFactorPolicyRow, error) {
	var saved gen.SetTenantTwoFactorPolicyRow
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		before, err := q.GetTenantTwoFactorPolicy(ctx, tid)
		if err != nil {
			return err
		}
		saved, err = q.SetTenantTwoFactorPolicy(ctx, gen.SetTenantTwoFactorPolicyParams{
			ID: tid, Employees: want.Employees, Customers: want.Customers,
		})
		if err != nil {
			return err
		}
		if before.TwoFactorEmployees == saved.TwoFactorEmployees && before.TwoFactorCustomers == saved.TwoFactorCustomers {
			return nil
		}
		detailMap := map[string]any{
			"employees": saved.TwoFactorEmployees, "customers": saved.TwoFactorCustomers,
			"employees_before": before.TwoFactorEmployees, "customers_before": before.TwoFactorCustomers,
		}
		detail, err := json.Marshal(detailMap)
		if err != nil {
			return err
		}
		if err := q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
			TenantID:        tid,
			ActorUserID:     pgtype.UUID{Bytes: actor.RealUserID(), Valid: actor.RealUserID() != uuid.Nil},
			ActorIdentityID: pgtype.UUID{Bytes: actor.RealIdentityID(), Valid: actor.RealIdentityID() != uuid.Nil},
			ActorEmail:      actor.RealEmail(),
			Action:          feedTwoFactorPolicy,
			Detail:          detail,
		}); err != nil {
			return err
		}
		if extra != nil {
			if err := extra(q, detail); err != nil {
				return err
			}
		}
		return feed.RecordActing(ctx, q, tid, feed.Event{
			Kind:   feedTwoFactorPolicy,
			Link:   "/console/security",
			Detail: detailMap,
		}, func(name string) string {
			return name + " set two-factor sign-in to " + twoFactorPolicyWords(saved.TwoFactorEmployees, saved.TwoFactorCustomers)
		})
	})
	return saved, err
}

func (s *Server) ListTownTwoFactorPolicies(ctx context.Context, _ ListTownTwoFactorPoliciesRequestObject) (ListTownTwoFactorPoliciesResponseObject, error) {
	if _, ok := s.complianceActor(ctx); !ok {
		return ListTownTwoFactorPolicies403Response{}, nil
	}
	rows, err := s.store.Queries().ListTenantTwoFactorPolicies(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]TownTwoFactorPolicy, 0, len(rows))
	for _, r := range rows {
		out = append(out, TownTwoFactorPolicy{TenantId: r.ID, Slug: r.Slug, Name: r.Name,
			Employees: r.TwoFactorEmployees, Customers: r.TwoFactorCustomers})
	}
	return ListTownTwoFactorPolicies200JSONResponse(out), nil
}

// UpdateTownTwoFactorPolicy is the console form of UpdateTwoFactorPolicy. It also writes a
// platform audit row, so the compliance section shows every change a super user makes.
func (s *Server) UpdateTownTwoFactorPolicy(ctx context.Context, req UpdateTownTwoFactorPolicyRequestObject) (UpdateTownTwoFactorPolicyResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	id, _ := auth.IdentityFrom(ctx)
	if !ok || id == nil {
		return UpdateTownTwoFactorPolicy403Response{}, nil
	}
	if req.Body == nil {
		return UpdateTownTwoFactorPolicy400JSONResponse{Message: "Choose who must use two-factor sign-in."}, nil
	}
	saved, err := s.saveTwoFactorPolicy(ctx, req.TenantId, id, *req.Body, func(q *gen.Queries, detail []byte) error {
		var d map[string]any
		if err := json.Unmarshal(detail, &d); err != nil {
			return err
		}
		d["tenantId"] = req.TenantId
		b, err := json.Marshal(d)
		if err != nil {
			return err
		}
		return q.InsertPlatformAudit(ctx, gen.InsertPlatformAuditParams{
			ActorAdminID: pgtype.UUID{Bytes: actor.ID, Valid: true},
			ActorEmail:   actor.Email,
			TenantID:     pgtype.UUID{Bytes: req.TenantId, Valid: true},
			Action:       feedTwoFactorPolicy,
			Detail:       b,
		})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return UpdateTownTwoFactorPolicy404Response{}, nil
	} else if err != nil {
		return nil, err
	}
	row, err := s.store.Queries().GetTenantByID(ctx, req.TenantId)
	if err != nil {
		return nil, err
	}
	return UpdateTownTwoFactorPolicy200JSONResponse{TenantId: row.ID, Slug: row.Slug, Name: row.Name,
		Employees: saved.TwoFactorEmployees, Customers: saved.TwoFactorCustomers}, nil
}

func (s *Server) RemovePlatformPersonTwoFactor(ctx context.Context, req RemovePlatformPersonTwoFactorRequestObject) (RemovePlatformPersonTwoFactorResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok {
		return RemovePlatformPersonTwoFactor403JSONResponse{Message: "Only an active super user can remove two-factor sign-in."}, nil
	}
	reason := ""
	if req.Body != nil {
		reason = req.Body.Reason
	}
	p, err := s.compliance.RemoveAllFactors(ctx, actor, req.Id, reason)
	if errors.Is(err, compliance.ErrNotFound) {
		return RemovePlatformPersonTwoFactor404Response{}, nil
	} else if r, ok := refusal(err); ok {
		switch r.Status {
		case http.StatusBadRequest:
			return RemovePlatformPersonTwoFactor400JSONResponse(errBody(r)), nil
		case http.StatusConflict:
			return RemovePlatformPersonTwoFactor409JSONResponse(errBody(r)), nil
		default:
			return RemovePlatformPersonTwoFactor403JSONResponse(errBody(r)), nil
		}
	} else if err != nil {
		return nil, err
	}
	out, err := s.personWithTowns(ctx, p)
	if err != nil {
		return nil, err
	}
	return RemovePlatformPersonTwoFactor200JSONResponse(out), nil
}
