package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

const (
	maxTablePreferenceColumns    = 64
	maxTablePreferenceSavedViews = 20
	maxTablePreferenceFilterLen  = 80
	maxTablePreferencePayloadLen = 16384
)

type tablePreferenceSpec struct {
	LockedColumn string
	Columns      []string
	Views        []string
	FilterKeys   []string
}

var (
	platformTablePreferenceSpecs = map[string]tablePreferenceSpec{
		"platform-user-accounts": {
			LockedColumn: "name",
			Columns:      []string{"name", "email", "phone", "authorities", "role", "programRole", "status", "createdAt"},
			Views:        []string{"all", "super_users", "blocked", "locked", "no_password", "unverified"},
			FilterKeys:   []string{"filter", "q"},
		},
	}
	// Tenant directory listKeys (people, vessels, moorings, places, permits, waitlists, areas)
	// register here in the same PR as each directory (#190 / GH151-U03).
	tenantTablePreferenceSpecs = map[string]tablePreferenceSpec{
		"people": {
			LockedColumn: "name",
			Columns: []string{
				"name",
				"residency",
				"contact",
				"holds",
				"vessels",
				"balance",
				"account",
				"twoFactor",
				"customerSince",
				"mailingAddress",
				"preferredContact",
				"actions",
			},
			Views:      []string{"all", "holders", "waiting", "balance_due", "no_account", "organizations"},
			FilterKeys: []string{"q", "view", "holds", "account", "kind", "residency"},
		},
		"vessels": {
			LockedColumn: "vessel",
			Columns: []string{
				"vessel",
				"owner",
				"loa",
				"registration",
				"location",
				"insurance",
				"hullId",
				"documentation",
				"serial",
				"draft",
				"makeModel",
			},
			Views:      []string{"all", "on_location", "insurance_needed", "removed"},
			FilterKeys: []string{"q", "view", "type", "insurance", "location", "commercial"},
		},
		"moorings": {
			LockedColumn: "mooring",
			Columns: []string{
				"mooring",
				"holder",
				"vessel",
				"useClass",
				"nextInspection",
				"status",
				"depth",
				"ratedCapacity",
				"anchor",
			},
			Views:      []string{"all", "assigned", "available", "inspection_due", "off_position"},
			FilterKeys: []string{"q", "view", "field", "useClass", "status", "physicalState", "inspection"},
		},
		"places": {
			LockedColumn: "place",
			Columns: []string{
				"place",
				"status",
				"holder",
				"term",
				"vessel",
				"permitTypes",
				"level",
				"width",
				"power",
			},
			Views:      []string{"all", "open", "shared", "retired"},
			FilterKeys: []string{"q", "view", "site", "permitType", "status"},
		},
		"waitlists": {
			LockedColumn: "rank",
			Columns: []string{
				"rank",
				"applicant",
				"queue",
				"status",
				"vessel",
				"location",
				"waitingSince",
				"publicWaitlist",
				"rateClass",
				"thisSeason",
				"offerHistory",
			},
			Views:      []string{"all", "waitlisted", "offered"},
			FilterKeys: []string{"q", "view", "queue", "publicVisibility"},
		},
		"areas": {
			LockedColumn: "area",
			Columns: []string{
				"area",
				"kind",
				"moorings",
				"waiting",
				"rules",
				"depthRange",
				"notices",
				"geometry",
				"actions",
			},
			Views:      []string{"all", "mooring_fields", "restricted", "archived"},
			FilterKeys: []string{"q", "view", "kind", "waitlist", "geometry"},
		},
		"permits": {
			LockedColumn: "record",
			Columns: []string{
				"record",
				"holder",
				"type",
				"stage",
				"payment",
				"term",
				"location",
				"vessel",
				"season",
				"rateClass",
				"actions",
			},
			Views:      []string{"needs_action", "payment_due", "active", "ending_soon", "all"},
			FilterKeys: []string{"q", "view", "type", "stage", "year"},
		},
	}

	savedViewIDPattern = regexp.MustCompile(`^[a-z0-9_-]{1,40}$`)
	htmlTagPattern     = regexp.MustCompile(`<[^>]*>`)
	urlValuePattern    = regexp.MustCompile(`(?i)(https?://|//|javascript:|data:|mailto:|tel:)`)
	uuidValuePattern   = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
)

// testTenantTablePrefs provides per-server, race-free tenant preference specs in package api tests.
var (
	testTenantTablePrefsMu sync.RWMutex
	testTenantTablePrefs   = map[*Server]map[string]tablePreferenceSpec{}
)

func setTenantTablePrefsForTest(s *Server, specs map[string]tablePreferenceSpec) {
	testTenantTablePrefsMu.Lock()
	defer testTenantTablePrefsMu.Unlock()
	if specs == nil {
		delete(testTenantTablePrefs, s)
		return
	}
	testTenantTablePrefs[s] = specs
}

func (s *Server) lookupPreferenceSpec(atTenant bool, listKey string) (tablePreferenceSpec, bool) {
	if !atTenant {
		spec, ok := platformTablePreferenceSpecs[listKey]
		return spec, ok
	}
	testTenantTablePrefsMu.RLock()
	specs := testTenantTablePrefs[s]
	testTenantTablePrefsMu.RUnlock()
	if specs != nil {
		if spec, found := specs[listKey]; found {
			return spec, true
		}
	}
	spec, ok := tenantTablePreferenceSpecs[listKey]
	return spec, ok
}

type storedTablePreference struct {
	Columns    TableColumnPreferences `json:"columns"`
	Density    TableDensity           `json:"density"`
	ActiveView *string                `json:"activeView,omitempty"`
	SavedViews *[]TableSavedView      `json:"savedViews,omitempty"`
}

func (s *Server) ListTablePreferences(ctx context.Context, _ ListTablePreferencesRequestObject) (ListTablePreferencesResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return ListTablePreferences401Response{}, nil
	}
	if !id.IsAdminHere() && !id.IsPlatformAdmin {
		return ListTablePreferences403Response{}, nil
	}

	tenant, atTenant := tenancy.FromContext(ctx)
	var tenantID pgtype.UUID
	if atTenant {
		tenantID = pgtype.UUID{Bytes: tenant.ID, Valid: true}
	}

	var rows []gen.IdentityTablePreference
	if err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		var err error
		rows, err = q.ListIdentityTablePreferences(ctx, gen.ListIdentityTablePreferencesParams{
			IdentityID: id.IdentityID,
			TenantID:   tenantID,
		})
		return err
	}); err != nil {
		return nil, err
	}

	items := make([]TablePreferenceRecord, 0, len(rows))
	for _, row := range rows {
		// Ignore rows written by a newer schema version so rollbacks stay compatible.
		if row.SchemaVersion != 1 {
			continue
		}
		var stored storedTablePreference
		if err := json.Unmarshal(row.Preferences, &stored); err != nil {
			slog.WarnContext(ctx, "table_preferences: skipping unreadable row", "listKey", row.ListKey, "err", err)
			continue
		}
		if stored.Columns.Order == nil {
			stored.Columns.Order = []string{}
		}
		if stored.Columns.Hidden == nil {
			stored.Columns.Hidden = []string{}
		}
		items = append(items, TablePreferenceRecord{
			ListKey:       row.ListKey,
			SchemaVersion: row.SchemaVersion,
			Columns:       stored.Columns,
			Density:       stored.Density,
			ActiveView:    stored.ActiveView,
			SavedViews:    stored.SavedViews,
			UpdatedAt:     row.UpdatedAt.Time.UTC(),
		})
	}
	return ListTablePreferences200JSONResponse{Items: items}, nil
}

func (s *Server) SaveTablePreference(ctx context.Context, req SaveTablePreferenceRequestObject) (SaveTablePreferenceResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return SaveTablePreference401Response{}, nil
	}
	if !id.IsAdminHere() && !id.IsPlatformAdmin {
		return SaveTablePreference403Response{}, nil
	}

	tenant, atTenant := tenancy.FromContext(ctx)
	spec, found := s.lookupPreferenceSpec(atTenant, req.ListKey)
	if !found {
		return SaveTablePreference400JSONResponse{
			Message: "Unknown table preference list.",
			Field:   fieldPtr("listKey"),
		}, nil
	}
	if req.Body == nil {
		return SaveTablePreference400JSONResponse{
			Message: "Request body is required.",
			Field:   fieldPtr("schemaVersion"),
		}, nil
	}

	stored, errField, errMsg := validateTablePreferenceInput(spec, *req.Body)
	if errField != "" {
		return SaveTablePreference400JSONResponse{
			Message: errMsg,
			Field:   fieldPtr(errField),
		}, nil
	}

	payloadBytes, err := json.Marshal(stored)
	if err != nil {
		return nil, err
	}
	if len(payloadBytes) > maxTablePreferencePayloadLen {
		return SaveTablePreference400JSONResponse{
			Message: "Table preferences exceed the maximum allowed size.",
			Field:   fieldPtr("savedViews"),
		}, nil
	}

	var tenantID pgtype.UUID
	var tenantUUID uuid.UUID
	if atTenant {
		tenantUUID = tenant.ID
		tenantID = pgtype.UUID{Bytes: tenant.ID, Valid: true}
	}

	auditDetail, _ := json.Marshal(map[string]any{
		"listKey":    req.ListKey,
		"density":    stored.Density,
		"activeView": stored.ActiveView,
	})

	var saved gen.IdentityTablePreference
	write := func(q *gen.Queries) error {
		var err error
		saved, err = q.UpsertIdentityTablePreference(ctx, gen.UpsertIdentityTablePreferenceParams{
			IdentityID:    id.IdentityID,
			ListKey:       req.ListKey,
			SchemaVersion: 1,
			Preferences:   payloadBytes,
			TenantID:      tenantID,
		})
		if err != nil {
			return err
		}
		return recordTablePreferenceAudit(ctx, q, id, atTenant, tenantUUID, "person.table_preferences_updated", auditDetail, map[string]any{
			"listKey": req.ListKey,
			"density": string(stored.Density),
		}, " updated their table preferences")
	}

	if atTenant {
		err = s.store.WithTenantTx(ctx, tenantUUID, write)
	} else {
		err = s.store.WithTx(ctx, write)
	}
	if err != nil {
		return nil, err
	}

	return SaveTablePreference200JSONResponse{
		ListKey:       saved.ListKey,
		SchemaVersion: saved.SchemaVersion,
		Columns:       stored.Columns,
		Density:       stored.Density,
		ActiveView:    stored.ActiveView,
		SavedViews:    stored.SavedViews,
		UpdatedAt:     saved.UpdatedAt.Time.UTC(),
	}, nil
}

func (s *Server) ResetTablePreference(ctx context.Context, req ResetTablePreferenceRequestObject) (ResetTablePreferenceResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return ResetTablePreference401Response{}, nil
	}
	if !id.IsAdminHere() && !id.IsPlatformAdmin {
		return ResetTablePreference403Response{}, nil
	}

	tenant, atTenant := tenancy.FromContext(ctx)
	if _, found := s.lookupPreferenceSpec(atTenant, req.ListKey); !found {
		return ResetTablePreference400JSONResponse{
			Message: "Unknown table preference list.",
			Field:   fieldPtr("listKey"),
		}, nil
	}

	var tenantID pgtype.UUID
	var tenantUUID uuid.UUID
	if atTenant {
		tenantUUID = tenant.ID
		tenantID = pgtype.UUID{Bytes: tenant.ID, Valid: true}
	}
	auditDetail, _ := json.Marshal(map[string]any{"listKey": req.ListKey})

	reset := func(q *gen.Queries) error {
		deleted, err := q.DeleteIdentityTablePreference(ctx, gen.DeleteIdentityTablePreferenceParams{
			IdentityID: id.IdentityID,
			ListKey:    req.ListKey,
			TenantID:   tenantID,
		})
		if err != nil || deleted == 0 {
			return err
		}
		return recordTablePreferenceAudit(ctx, q, id, atTenant, tenantUUID, "person.table_preferences_reset", auditDetail, map[string]any{
			"listKey": req.ListKey,
		}, " reset their table preferences")
	}

	var err error
	if atTenant {
		err = s.store.WithTenantTx(ctx, tenantUUID, reset)
	} else {
		err = s.store.WithTx(ctx, reset)
	}
	if err != nil {
		return nil, err
	}
	return ResetTablePreference204Response{}, nil
}

func recordTablePreferenceAudit(
	ctx context.Context,
	q *gen.Queries,
	id *auth.Identity,
	atTenant bool,
	tenantID uuid.UUID,
	action string,
	auditDetail []byte,
	feedDetail map[string]any,
	summarySuffix string,
) error {
	actorID := pgtype.UUID{Bytes: id.RealUserID(), Valid: id.RealUserID() != uuid.Nil}
	actorIdentID := pgtype.UUID{Bytes: id.RealIdentityID(), Valid: id.RealIdentityID() != uuid.Nil}
	if !atTenant {
		return q.InsertPlatformAudit(ctx, gen.InsertPlatformAuditParams{
			ActorAdminID: actorIdentID,
			ActorEmail:   id.RealEmail(),
			Action:       action,
			Detail:       auditDetail,
		})
	}
	if err := q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
		TenantID:        tenantID,
		ActorUserID:     actorID,
		ActorIdentityID: actorIdentID,
		ActorEmail:      id.RealEmail(),
		Action:          action,
		TargetUserID:    pgtype.UUID{Bytes: id.MembershipID, Valid: id.HasTownRecord()},
		Detail:          auditDetail,
	}); err != nil {
		return err
	}
	kind, mid, name := feed.Actor(id.Role, id.MembershipID, id.DisplayName, id.Email)
	if id.IsAdminHere() {
		kind = feed.ActorStaff
	}
	if name == "" {
		name = feed.Or(id.Phone, "Staff")
	}
	iid := id.RealIdentityID()
	return feed.Guard(ctx, q, action, func() error {
		return feed.Record(ctx, q, tenantID, feed.Event{
			Kind:            action,
			ActorKind:       kind,
			ActorUserID:     mid,
			ActorIdentityID: &iid,
			ActorName:       name,
			SubjectUserID:   mid,
			SubjectName:     name,
			Summary:         name + summarySuffix,
			Detail:          feedDetail,
		})
	})
}

func validateTablePreferenceInput(spec tablePreferenceSpec, input TablePreferenceInput) (storedTablePreference, string, string) {
	if input.SchemaVersion != 1 {
		return storedTablePreference{}, "schemaVersion", "Unsupported table preference schema version."
	}

	if input.Columns.Order == nil || input.Columns.Hidden == nil {
		return storedTablePreference{}, "columns", "Column order and hidden lists are required."
	}
	if len(input.Columns.Order) == 0 || len(input.Columns.Order) > maxTablePreferenceColumns || len(input.Columns.Hidden) > maxTablePreferenceColumns {
		return storedTablePreference{}, "columns", "Column preferences exceed allowed limits."
	}

	seenOrder := make(map[string]bool, len(input.Columns.Order))
	for _, col := range input.Columns.Order {
		if !slices.Contains(spec.Columns, col) || seenOrder[col] {
			return storedTablePreference{}, "columns", "Choose each known column at most once."
		}
		seenOrder[col] = true
	}
	if input.Columns.Order[0] != spec.LockedColumn {
		return storedTablePreference{}, "columns", "The primary column must stay first."
	}

	seenHidden := make(map[string]bool, len(input.Columns.Hidden))
	for _, col := range input.Columns.Hidden {
		if !slices.Contains(spec.Columns, col) || seenHidden[col] {
			return storedTablePreference{}, "columns", "Choose each known hidden column at most once."
		}
		if col == spec.LockedColumn {
			return storedTablePreference{}, "columns", "The primary column must stay visible."
		}
		seenHidden[col] = true
	}

	if input.Density != Comfortable && input.Density != Compact {
		return storedTablePreference{}, "density", "Choose comfortable or compact row density."
	}

	var activeView *string
	if input.ActiveView != nil {
		v := *input.ActiveView
		if !slices.Contains(spec.Views, v) {
			return storedTablePreference{}, "activeView", "Unknown table view."
		}
		activeView = &v
	}

	var savedViews *[]TableSavedView
	if input.SavedViews != nil {
		if len(*input.SavedViews) > maxTablePreferenceSavedViews {
			return storedTablePreference{}, "savedViews", "Too many saved views."
		}
		seenViewIDs := make(map[string]bool, len(*input.SavedViews))
		cleanViews := make([]TableSavedView, 0, len(*input.SavedViews))
		for _, sv := range *input.SavedViews {
			if !savedViewIDPattern.MatchString(sv.Id) || seenViewIDs[sv.Id] {
				return storedTablePreference{}, "savedViews", "Each saved view needs a unique short identifier."
			}
			seenViewIDs[sv.Id] = true

			trimmedLabel := strings.TrimSpace(sv.Label)
			labelLen := utf8.RuneCountInString(trimmedLabel)
			if labelLen < 1 || labelLen > 40 || containsUnsafeText(sv.Label) {
				return storedTablePreference{}, "savedViews", "Saved view labels must be 1 to 40 plain-text characters."
			}

			if sv.Filters == nil {
				return storedTablePreference{}, "savedViews", "Saved view filters are required."
			}
			cleanFilters := make(map[string]TableSavedView_Filters_AdditionalProperties, len(sv.Filters))
			for key, rawVal := range sv.Filters {
				if !slices.Contains(spec.FilterKeys, key) {
					return storedTablePreference{}, "savedViews", "Unknown saved view filter key."
				}
				valBytes, err := rawVal.MarshalJSON()
				if err != nil {
					return storedTablePreference{}, "savedViews", "Invalid saved view filter value."
				}
				var decoded any
				if err := json.Unmarshal(valBytes, &decoded); err != nil {
					return storedTablePreference{}, "savedViews", "Invalid saved view filter value."
				}
				var encoded TableSavedView_Filters_AdditionalProperties
				switch typed := decoded.(type) {
				case string:
					if utf8.RuneCountInString(typed) > maxTablePreferenceFilterLen ||
						containsUnsafeText(typed) ||
						urlValuePattern.MatchString(typed) ||
						uuidValuePattern.MatchString(typed) {
						return storedTablePreference{}, "savedViews", "Saved view filter values must be plain text up to 80 characters without URLs or IDs."
					}
					if err := encoded.FromTableSavedViewFilters0(typed); err != nil {
						return storedTablePreference{}, "savedViews", "Invalid saved view filter value."
					}
				case bool:
					if err := encoded.FromTableSavedViewFilters1(typed); err != nil {
						return storedTablePreference{}, "savedViews", "Invalid saved view filter value."
					}
				default:
					return storedTablePreference{}, "savedViews", "Saved view filter values must be strings or booleans."
				}
				cleanFilters[key] = encoded
			}

			cleanViews = append(cleanViews, TableSavedView{
				Id:      sv.Id,
				Label:   trimmedLabel,
				Filters: cleanFilters,
			})
		}
		savedViews = &cleanViews
	}

	return storedTablePreference{
		Columns: TableColumnPreferences{
			Order:  slices.Clone(input.Columns.Order),
			Hidden: slices.Clone(input.Columns.Hidden),
		},
		Density:    input.Density,
		ActiveView: activeView,
		SavedViews: savedViews,
	}, "", ""
}

func containsUnsafeText(s string) bool {
	return htmlTagPattern.MatchString(s) || strings.ContainsAny(s, "<>")
}
