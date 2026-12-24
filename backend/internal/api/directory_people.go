package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

var peopleDirectorySpec = DirectorySpec{
	Views:       []string{"all", "holders", "waiting", "balance_due", "no_account", "organizations"},
	DefaultView: "all",
	SortFields: map[string]DirectorySortSpec{
		"name":          {Expr: "sort_label", IDExpr: "id", DefaultDir: DirectorySortAsc},
		"vessels":       {Expr: "vessel_count", IDExpr: "id", DefaultDir: DirectorySortDesc},
		"balance":       {Expr: "balance_cents", IDExpr: "id", DefaultDir: DirectorySortDesc},
		"customerSince": {Expr: "created_at", IDExpr: "id", DefaultDir: DirectorySortDesc},
	},
	DefaultSort: "name",
	DefaultDir:  DirectorySortAsc,
	IDColumn:    "id",
	FilterKeys:  []string{"holds", "account", "kind", "residency"},
	FilterValues: map[string][]string{
		"holds":     {"any", "active_permit", "waitlisted", "none"},
		"account":   {"active", "deactivated", "no_account", "staff"},
		"kind":      {"individual", "organization"},
		"residency": {"resident", "non_resident", "taxpayer", "non_taxpayer", "unknown"},
	},
}

// ListPeopleDirectory returns a paged, filtered, and deterministically sorted directory
// of people in the path-resolved municipality (#180). Runs inside WithTenantTx with RLS.
func (s *Server) ListPeopleDirectory(ctx context.Context, req ListPeopleDirectoryRequestObject) (ListPeopleDirectoryResponseObject, error) {
	raw := DirectoryRawParams{
		Page:     req.Params.Page,
		PageSize: req.Params.PageSize,
		Q:        req.Params.Q,
		View:     req.Params.View,
		Sort:     req.Params.Sort,
		Filters:  make(map[string]string, 4),
	}
	if req.Params.Dir != nil {
		d := DirectorySortDirection(*req.Params.Dir)
		raw.Dir = &d
	}
	if req.Params.Holds != nil {
		raw.Filters["holds"] = string(*req.Params.Holds)
	}
	if req.Params.Account != nil {
		raw.Filters["account"] = string(*req.Params.Account)
	}
	if req.Params.Kind != nil {
		raw.Filters["kind"] = string(*req.Params.Kind)
	}
	if req.Params.Residency != nil {
		raw.Filters["residency"] = string(*req.Params.Residency)
	}

	var resp PeopleDirectoryPage
	status, fieldErr, err := WithTenantDirectoryTx(ctx, s, peopleDirectorySpec, raw, func(txCtx context.Context, q *gen.Queries, _ tenancy.Tenant, _ *auth.Identity, query DirectoryQuery) error {
		pattern := query.LikePattern()
		phoneDigits := peoplePhoneSearchDigits(query.Q)
		holdsFilter := query.Filter("holds")
		accountFilter := query.Filter("account")
		kindFilter := query.Filter("kind")
		residencyFilter := query.Filter("residency")

		counts, err := q.CountPeopleDirectoryViews(txCtx, gen.CountPeopleDirectoryViewsParams{
			HoldsFilter:     holdsFilter,
			Pattern:         pattern,
			PhoneDigits:     phoneDigits,
			KindFilter:      kindFilter,
			ResidencyFilter: residencyFilter,
			AccountFilter:   accountFilter,
		})
		if err != nil {
			return err
		}

		viewCounts := map[string]int{
			"all":           int(counts.AllCount),
			"holders":       int(counts.HoldersCount),
			"waiting":       int(counts.WaitingCount),
			"balance_due":   int(counts.BalanceDueCount),
			"no_account":    int(counts.NoAccountCount),
			"organizations": int(counts.OrganizationsCount),
		}
		total := viewCounts[query.View]

		rows, err := q.ListPeopleDirectory(txCtx, gen.ListPeopleDirectoryParams{
			HoldsFilter:     holdsFilter,
			ViewName:        query.View,
			SortKey:         query.Sort,
			SortDir:         string(query.Dir),
			PageOffset:      query.Offset32(),
			PageSize:        query.Limit32(),
			Pattern:         pattern,
			PhoneDigits:     phoneDigits,
			KindFilter:      kindFilter,
			ResidencyFilter: residencyFilter,
			AccountFilter:   accountFilter,
		})
		if err != nil {
			return err
		}

		holdsByUser := make(map[uuid.UUID][]PeopleDirectoryHold, len(rows))
		factorsByUser := make(map[uuid.UUID][]FactorKind, len(rows))
		if len(rows) > 0 {
			userIDs := make([]uuid.UUID, len(rows))
			for i, r := range rows {
				userIDs[i] = r.ID
			}

			permits, err := q.ListPeopleDirectoryActivePermits(txCtx, userIDs)
			if err != nil {
				return err
			}
			for _, pm := range permits {
				label := strings.TrimSpace(pm.PermitNumber)
				if label == "" {
					label = "Pending #"
				}
				holdsByUser[pm.HolderUserID] = append(holdsByUser[pm.HolderUserID], PeopleDirectoryHold{
					Id:             pm.ID,
					Kind:           PeopleDirectoryHoldKindPermit,
					Label:          label,
					PermitTypeName: pm.PermitTypeName,
					LocationLabel:  strPtrIfSet(pm.LocationLabel),
					MooringId:      optUUIDPtr(pm.MooringID),
					Href:           "/console/permits/" + peoplePermitKey(pm.PermitNumber, pm.ID),
				})
			}

			waitlists, err := q.ListPeopleDirectoryWaitlists(txCtx, userIDs)
			if err != nil {
				return err
			}
			for _, wl := range waitlists {
				kind := PeopleDirectoryHoldKindWaitlisted
				if wl.Status == "offered" {
					kind = PeopleDirectoryHoldKindOffered
				}
				holdsByUser[wl.UserID] = append(holdsByUser[wl.UserID], PeopleDirectoryHold{
					Id:             wl.ID,
					Kind:           kind,
					Label:          peopleAppReference(wl.CreatedAt, wl.ApplicationNumber),
					PermitTypeName: wl.PermitTypeName,
					LocationLabel:  strPtrIfSet(wl.LocationLabel),
					MooringId:      optUUIDPtr(wl.MooringID),
					Href:           "/console/permits/" + wl.ID.String(),
				})
			}

			factorRows, err := q.ListPeopleDirectoryFactorKinds(txCtx, userIDs)
			if err != nil {
				return err
			}
			for _, fr := range factorRows {
				out := make([]FactorKind, 0, len(fr.Kinds))
				for _, k := range fr.Kinds {
					out = append(out, FactorKind(k))
				}
				factorsByUser[fr.UserID] = out
			}
		}

		items := make([]PeopleDirectoryItem, 0, len(rows))
		for _, r := range rows {
			holds := holdsByUser[r.ID]
			if holds == nil {
				holds = []PeopleDirectoryHold{}
			}
			factors := factorsByUser[r.ID]
			if factors == nil {
				factors = []FactorKind{}
			}
			items = append(items, PeopleDirectoryItem{
				Id:                r.ID,
				IdentityId:        r.IdentityID,
				Kind:              PeopleDirectoryItemKindIndividual,
				DisplayName:       r.DisplayName,
				Email:             r.Email,
				EmailVerified:     r.EmailVerifiedAt.Valid,
				Phone:             strPtrIfSet(r.Phone),
				Role:              r.Role,
				Status:            r.Status,
				HasAccount:        r.HasAccount,
				VesselCount:       int(r.VesselCount),
				BalanceCents:      int(r.BalanceCents),
				HasBillingHistory: r.HasBillingHistory,
				Holds:             holds,
				CustomerSince:     r.CreatedAt.Time.UTC(),
				MailingAddress:    formatMailingAddress(r.MailingAddressJson),
				Residency:         nil,
				PreferredContact:  nil,
				PhotoUpdatedAt:    tsPtr(r.PhotoUpdatedAt),
				TwoFactorKinds:    factors,
			})
		}

		meta := BuildDirectoryMeta(query, total, len(items), viewCounts)
		resp = PeopleDirectoryPage{
			Items: items,
			Meta: DirectoryPageMeta{
				Page:       meta.Page,
				PageSize:   meta.PageSize,
				Total:      meta.Total,
				From:       meta.From,
				To:         meta.To,
				View:       meta.View,
				Sort:       meta.Sort,
				Dir:        DirectorySortDir(meta.Dir),
				ViewCounts: meta.ViewCounts,
			},
		}
		return nil
	})

	switch {
	case status == http.StatusUnauthorized:
		return ListPeopleDirectory401Response{}, nil
	case status == http.StatusForbidden:
		return ListPeopleDirectory403Response{}, nil
	case fieldErr != nil:
		return ListPeopleDirectory400JSONResponse(fieldErr.ErrorResponse()), nil
	case err != nil:
		return nil, err
	}
	return ListPeopleDirectory200JSONResponse(resp), nil
}

func peoplePermitKey(permitNumber string, id uuid.UUID) string {
	trimmed := strings.TrimSpace(permitNumber)
	if trimmed != "" {
		return trimmed
	}
	return id.String()
}

func peopleAppReference(createdAt pgtype.Timestamptz, num int32) string {
	if createdAt.Valid {
		return fmt.Sprintf("%d-%04d", createdAt.Time.UTC().Year(), num)
	}
	return fmt.Sprintf("%04d", num)
}

func peoplePhoneSearchDigits(q string) string {
	if q == "" {
		return ""
	}
	var digits strings.Builder
	for _, r := range q {
		switch {
		case unicode.IsDigit(r):
			digits.WriteRune(r)
		case r == '+' || r == '-' || r == '(' || r == ')' || r == '.' || unicode.IsSpace(r):
			continue
		default:
			return ""
		}
	}
	out := digits.String()
	if len(out) < 3 {
		return ""
	}
	return out
}

func formatMailingAddress(raw []byte) *string {
	if len(raw) == 0 {
		return nil
	}
	var addr struct {
		Street  string `json:"street"`
		Street2 string `json:"street2"`
		City    string `json:"city"`
		State   string `json:"state"`
		Zip     string `json:"zip"`
	}
	if err := json.Unmarshal(raw, &addr); err != nil {
		return nil
	}
	parts := make([]string, 0, 5)
	for _, p := range []string{addr.Street, addr.Street2, addr.City, addr.State, addr.Zip} {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	joined := strings.Join(parts, ", ")
	return &joined
}
