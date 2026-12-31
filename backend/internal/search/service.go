package search

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/recordname"
)

const (
	perTenantLimit int32 = 12
	maxGroupItems        = 8
)

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
var phoneInTextRe = regexp.MustCompile(`(?:\+?\(?\d[\d\s().-]{6,}\d)`)

// Service executes role-scoped universal search across people, vessels, moorings, slips, and permits.
type Service struct {
	store *db.Store
}

// NewService constructs a universal search service.
func NewService(store *db.Store) *Service {
	return &Service{store: store}
}

// AuthorityScope defines one Authority the caller can search and the caller's role there.
type AuthorityScope struct {
	TenantID   uuid.UUID
	TenantSlug string
	TenantName string
	IsAdmin    bool
}

// QuickAction describes the single role-scoped primary action for a search result row.
type QuickAction struct {
	ID    string
	Label string
	To    string
}

// AuthorizedContact describes an authorized or emergency-adjacent contact for a person.
type AuthorizedContact struct {
	Name  string
	Role  string
	Phone *string
	Email *string
}

// PersonItem is a matched person record.
type PersonItem struct {
	ID                    uuid.UUID
	UserID                *uuid.UUID
	Name                  string
	Label                 string // tells this person from the others with the same name
	Email                 *string
	Phone                 *string
	Role                  *string
	Status                *string
	EmergencyContactName  *string
	EmergencyContactPhone *string
	AuthorizedContacts    []AuthorizedContact
	TenantSlug            *string
	TenantName            *string
	To                    string
	QuickAction           QuickAction
}

// VesselItem is a matched vessel record.
type VesselItem struct {
	ID         uuid.UUID
	Name       string
	Label      string // tells this vessel from the others with the same name
	Number     string // the registration number or the hull ID
	TypeName   string
	LengthFt   float64
	OwnerName  *string
	OwnerPhone *string
	TenantSlug *string
	TenantName *string
	To         string
	QuickAction QuickAction
}

// MooringItem is a matched mooring record.
type MooringItem struct {
	ID           uuid.UUID
	Label        string
	Status       string
	HolderName   *string
	VesselName   *string
	PermitNumber *string
	TenantSlug   *string
	TenantName   *string
	To           string
	QuickAction  QuickAction
}

// SlipItem is a matched inventory slip/unit record.
type SlipItem struct {
	ID           uuid.UUID
	Label        string
	Code         *string
	Status       string
	HolderName   *string
	PermitNumber *string
	TenantSlug   *string
	TenantName   *string
	To           string
	QuickAction  QuickAction
}

// PermitItem is a matched granted permit record.
type PermitItem struct {
	ID             uuid.UUID
	PermitKey      string
	PermitNumber   *string
	PermitTypeName string
	Status         string
	HolderName     *string
	VesselName     *string
	LocationLabel  *string
	TenantSlug     *string
	TenantName     *string
	To             string
	QuickAction    QuickAction
}

// Result holds grouped universal search results.
type Result struct {
	People   []PersonItem
	Vessels  []VesselItem
	Moorings []MooringItem
	Slips    []SlipItem
	Permits  []PermitItem
}

func emptyResult() Result {
	return Result{
		People:   []PersonItem{},
		Vessels:  []VesselItem{},
		Moorings: []MooringItem{},
		Slips:    []SlipItem{},
		Permits:  []PermitItem{},
	}
}

// Search searches records matching query, scoped strictly to callerIdentityID and scopes.
func (s *Service) Search(ctx context.Context, callerIdentityID uuid.UUID, scopes []AuthorityScope, query string) (Result, error) {
	out := emptyResult()
	q := strings.TrimSpace(query)
	if q == "" {
		return out, nil
	}
	if r := []rune(q); len(r) > 100 {
		q = string(r[:100])
	}
	pattern := likeEscaper.Replace(q)
	digits := digitsOnly(q)
	if len([]rune(digits)) < 3 {
		digits = ""
	}
	lowerQ := strings.ToLower(q)

	seenVessels := map[uuid.UUID]bool{}
	hasCustomerScope := len(scopes) == 0

	for _, scope := range scopes {
		slug := scope.TenantSlug
		tName := scope.TenantName
		tenantSlugPtr := strPtrIfSet(slug)
		tenantNamePtr := strPtrIfSet(tName)

		if scope.IsAdmin {
			err := s.store.WithTenantTx(ctx, scope.TenantID, func(queries *gen.Queries) error {
				emergencyKeys, err := queries.ListEmergencyProfileFieldKeys(ctx)
				if err != nil {
					return err
				}
				peopleRows, err := queries.SearchPeopleAdmin(ctx, gen.SearchPeopleAdminParams{
					Pattern: pattern,
					Digits:  digits,
					MaxRows: perTenantLimit,
				})
				if err != nil {
					return err
				}
				userIDs := make([]uuid.UUID, 0, len(peopleRows))
				for _, r := range peopleRows {
					userIDs = append(userIDs, r.UserID)
				}
				personNames, err := recordname.People(ctx, queries, userIDs)
				if err != nil {
					return err
				}
				for _, r := range peopleRows {
					out.People = append(out.People, buildPersonItem(
						r.IdentityID, &r.UserID, r.Name, r.Email, r.Phone,
						strPtrIfSet(r.Role), strPtrIfSet(r.Status),
						r.ProfileValues, r.AgentContactsJson, emergencyKeys,
						tenantSlugPtr, tenantNamePtr, true,
					))
					if l := personNames[r.UserID].Label; l != "" {
						out.People[len(out.People)-1].Label = l
					}
				}

				vesselRows, err := queries.SearchVesselsAdmin(ctx, gen.SearchVesselsAdminParams{
					Pattern: pattern,
					Digits:  digits,
					MaxRows: perTenantLimit,
				})
				if err != nil {
					return err
				}
				vesselIDs := make([]uuid.UUID, 0, len(vesselRows))
				for _, r := range vesselRows {
					vesselIDs = append(vesselIDs, r.ID)
				}
				vesselNames, err := recordname.Vessels(ctx, queries, vesselIDs)
				if err != nil {
					return err
				}
				for _, r := range vesselRows {
					seenVessels[r.ID] = true
					ownerMemberID := fromPgUUID(r.OwnerMemberID)
					qa := QuickAction{
						ID:    "view_vessel",
						Label: "View vessel",
						To:    "/console/vessels/" + r.ID.String(),
					}
					if ownerMemberID != nil {
						qa = QuickAction{
							ID:    "issue_permit",
							Label: "Issue a permit",
							To:    "/console/issue?customer=" + ownerMemberID.String() + "&vessel=" + r.ID.String(),
						}
					}
					out.Vessels = append(out.Vessels, VesselItem{
						ID:          r.ID,
						Name:        r.Name,
						Label:       vesselNames[r.ID].Label,
						Number:      vesselNames[r.ID].Number,
						TypeName:    r.TypeName,
						LengthFt:    r.LengthFt,
						OwnerName:   strPtrIfSet(r.OwnerName),
						OwnerPhone:  strPtrIfSet(r.OwnerPhone),
						TenantSlug:  tenantSlugPtr,
						TenantName:  tenantNamePtr,
						To:          "/console/vessels/" + r.ID.String(),
						QuickAction: qa,
					})
				}

				mooringRows, err := queries.SearchMooringsAdmin(ctx, gen.SearchMooringsAdminParams{
					Pattern: pattern,
					Digits:  digits,
					MaxRows: perTenantLimit,
				})
				if err != nil {
					return err
				}
				for _, r := range mooringRows {
					ownerUserID := fromPgUUID(r.OwnerUserID)
					qa := QuickAction{
						ID:    "open_map",
						Label: "Open map",
						To:    "/?mooring=" + r.ID.String(),
					}
					if r.Status == "available" {
						qa = QuickAction{
							ID:    "issue_permit",
							Label: "Issue a permit",
							To:    "/console/issue?mooring=" + r.ID.String(),
						}
					} else if ownerUserID != nil {
						qa = QuickAction{
							ID:    "open_holder",
							Label: "Open holder",
							To:    "/console/users/" + ownerUserID.String(),
						}
					}
					out.Moorings = append(out.Moorings, MooringItem{
						ID:           r.ID,
						Label:        r.Label,
						Status:       r.Status,
						HolderName:   strPtrIfSet(r.HolderName),
						VesselName:   strPtrIfSet(r.VesselName),
						PermitNumber: strPtrIfSet(r.PermitNumber),
						TenantSlug:   tenantSlugPtr,
						TenantName:   tenantNamePtr,
						To:           "/console/moorings/" + r.ID.String(),
						QuickAction:  qa,
					})
				}

				slipRows, err := queries.SearchSlipsAdmin(ctx, gen.SearchSlipsAdminParams{
					Pattern: pattern,
					Digits:  digits,
					MaxRows: perTenantLimit,
				})
				if err != nil {
					return err
				}
				for _, r := range slipRows {
					var capVal int32
					if r.Capacity != nil {
						capVal = *r.Capacity
					}
					status := slipStatus(r.IsRetired, r.Capacity != nil, capVal, r.Held)
					rootKey := r.RootSlug
					if rootKey == "" {
						rootKey = r.RootID.String()
					}
					dest := "/console/inventory/" + rootKey + "?node=" + r.ID.String()
					qa := QuickAction{
						ID:    "open_location",
						Label: "Open location",
						To:    dest,
					}
					if r.PermitID.Valid {
						permitKey := r.PermitNumber
						if permitKey == "" {
							permitKey = uuid.UUID(r.PermitID.Bytes).String()
						}
						qa = QuickAction{
							ID:    "view_permit",
							Label: "View permit",
							To:    "/console/permits/" + permitKey,
						}
					} else if status == "open" {
						qa = QuickAction{
							ID:    "issue_permit",
							Label: "Issue a permit",
							To:    "/console/issue",
						}
					}
					out.Slips = append(out.Slips, SlipItem{
						ID:           r.ID,
						Label:        r.PathLabel,
						Code:         strPtrIfSet(r.Code),
						Status:       status,
						HolderName:   strPtrIfSet(r.HolderName),
						PermitNumber: strPtrIfSet(r.PermitNumber),
						TenantSlug:   tenantSlugPtr,
						TenantName:   tenantNamePtr,
						To:           dest,
						QuickAction:  qa,
					})
				}

				permitRows, err := queries.SearchPermitsAdmin(ctx, gen.SearchPermitsAdminParams{
					Pattern: pattern,
					Digits:  digits,
					MaxRows: perTenantLimit,
				})
				if err != nil {
					return err
				}
				for _, r := range permitRows {
					permitKey := r.PermitNumber
					if permitKey == "" {
						permitKey = r.ID.String()
					}
					dest := "/console/permits/" + permitKey
					qa := QuickAction{
						ID:    "view_permit",
						Label: "View permit",
						To:    dest,
					}
					if r.PermitNumber == "" && r.Status == "active" {
						qa = QuickAction{
							ID:    "assign_number",
							Label: "Assign number",
							To:    dest,
						}
					} else if r.HolderUserID != uuid.Nil {
						qa = QuickAction{
							ID:    "open_holder",
							Label: "Open holder",
							To:    "/console/users/" + r.HolderUserID.String(),
						}
					}
					out.Permits = append(out.Permits, PermitItem{
						ID:             r.ID,
						PermitKey:      permitKey,
						PermitNumber:   strPtrIfSet(r.PermitNumber),
						PermitTypeName: r.PermitTypeName,
						Status:         r.Status,
						HolderName:     strPtrIfSet(r.HolderName),
						VesselName:     strPtrIfSet(r.VesselName),
						LocationLabel:  strPtrIfSet(r.LocationLabel),
						TenantSlug:     tenantSlugPtr,
						TenantName:     tenantNamePtr,
						To:             dest,
						QuickAction:    qa,
					})
				}

				return nil
			})
			if err != nil {
				return emptyResult(), err
			}
		} else {
			hasCustomerScope = true
			err := s.store.WithTenantTx(ctx, scope.TenantID, func(queries *gen.Queries) error {
				membership, err := queries.GetMembership(ctx, gen.GetMembershipParams{
					IdentityID: callerIdentityID,
					TenantID:   scope.TenantID,
				})
				if errors.Is(err, pgx.ErrNoRows) {
					return nil
				}
				if err != nil {
					return err
				}
				if membership.Status != "active" {
					return nil
				}

				emergencyKeys, err := queries.ListEmergencyProfileFieldKeys(ctx)
				if err != nil {
					return err
				}

				ownPeople, err := queries.SearchOwnPerson(ctx, gen.SearchOwnPersonParams{
					IdentityID: callerIdentityID,
					Pattern:    pattern,
					Digits:     digits,
				})
				if err != nil {
					return err
				}
				for _, r := range ownPeople {
					out.People = append(out.People, buildPersonItem(
						r.IdentityID, &r.UserID, r.Name, r.Email, r.Phone,
						strPtrIfSet(r.Role), strPtrIfSet(r.Status),
						r.ProfileValues, r.AgentContactsJson, emergencyKeys,
						tenantSlugPtr, tenantNamePtr, false,
					))
				}

				ownMoorings, err := queries.SearchOwnMoorings(ctx, gen.SearchOwnMooringsParams{
					UserID:  pgUUID(membership.ID),
					Pattern: pattern,
					MaxRows: perTenantLimit,
				})
				if err != nil {
					return err
				}
				for _, r := range ownMoorings {
					dest := "/?mooring=" + r.ID.String()
					out.Moorings = append(out.Moorings, MooringItem{
						ID:           r.ID,
						Label:        r.Label,
						Status:       r.Status,
						HolderName:   strPtrIfSet(r.HolderName),
						VesselName:   strPtrIfSet(r.VesselName),
						PermitNumber: strPtrIfSet(r.PermitNumber),
						TenantSlug:   tenantSlugPtr,
						TenantName:   tenantNamePtr,
						To:           dest,
						QuickAction: QuickAction{
							ID:    "open_map",
							Label: "Show on map",
							To:    dest,
						},
					})
				}

				ownSlips, err := queries.SearchOwnSlips(ctx, gen.SearchOwnSlipsParams{
					UserID:  membership.ID,
					Pattern: pattern,
					MaxRows: perTenantLimit,
				})
				if err != nil {
					return err
				}
				for _, r := range ownSlips {
					permitKey := r.PermitNumber
					if permitKey == "" {
						permitKey = r.PermitID.String()
					}
					dest := "/permits/" + permitKey
					out.Slips = append(out.Slips, SlipItem{
						ID:           r.ID,
						Label:        r.PathLabel,
						Code:         strPtrIfSet(r.Code),
						Status:       "occupied",
						HolderName:   strPtrIfSet(r.HolderName),
						PermitNumber: strPtrIfSet(r.PermitNumber),
						TenantSlug:   tenantSlugPtr,
						TenantName:   tenantNamePtr,
						To:           dest,
						QuickAction: QuickAction{
							ID:    "view_permit",
							Label: "View permit",
							To:    dest,
						},
					})
				}

				ownPermits, err := queries.SearchOwnPermits(ctx, gen.SearchOwnPermitsParams{
					UserID:  membership.ID,
					Pattern: pattern,
					MaxRows: perTenantLimit,
				})
				if err != nil {
					return err
				}
				for _, r := range ownPermits {
					permitKey := r.PermitNumber
					if permitKey == "" {
						permitKey = r.ID.String()
					}
					dest := "/permits/" + permitKey
					out.Permits = append(out.Permits, PermitItem{
						ID:             r.ID,
						PermitKey:      permitKey,
						PermitNumber:   strPtrIfSet(r.PermitNumber),
						PermitTypeName: r.PermitTypeName,
						Status:         r.Status,
						HolderName:     strPtrIfSet(r.HolderName),
						VesselName:     strPtrIfSet(r.VesselName),
						LocationLabel:  strPtrIfSet(r.LocationLabel),
						TenantSlug:     tenantSlugPtr,
						TenantName:     tenantNamePtr,
						To:             dest,
						QuickAction: QuickAction{
							ID:    "view_permit",
							Label: "Open permit",
							To:    dest,
						},
					})
				}

				return nil
			})
			if err != nil {
				return emptyResult(), err
			}
		}
	}

	// Customers (including a signed-in person without a town record yet, or at the root)
	// can always search their own global vessels and own identity profile.
	if hasCustomerScope {
		var defaultSlug *string
		var defaultTenantName *string
		if len(scopes) == 1 {
			defaultSlug = strPtrIfSet(scopes[0].TenantSlug)
			defaultTenantName = strPtrIfSet(scopes[0].TenantName)
		}
		ownVessels, err := s.store.Queries().SearchOwnVessels(ctx, gen.SearchOwnVesselsParams{
			IdentityID: pgUUID(callerIdentityID),
			Pattern:    pattern,
			MaxRows:    perTenantLimit,
		})
		if err != nil {
			return emptyResult(), err
		}
		for _, r := range ownVessels {
			if seenVessels[r.ID] {
				continue
			}
			seenVessels[r.ID] = true
			out.Vessels = append(out.Vessels, VesselItem{
				ID:         r.ID,
				Name:       r.Name,
				Label:      r.Name,
				TypeName:   r.TypeName,
				LengthFt:   r.LengthFt,
				OwnerName:  strPtrIfSet(r.OwnerName),
				OwnerPhone: strPtrIfSet(r.OwnerPhone),
				TenantSlug: defaultSlug,
				TenantName: defaultTenantName,
				To:         "/account/vessels/" + r.ID.String(),
				QuickAction: QuickAction{
					ID:    "apply_with_vessel",
					Label: "Apply for a permit",
					To:    "/apply",
				},
			})
		}

		if len(out.People) == 0 {
			ownIdent, err := s.store.Queries().SearchOwnIdentity(ctx, gen.SearchOwnIdentityParams{
				IdentityID: callerIdentityID,
				Pattern:    pattern,
				Digits:     digits,
			})
			if err == nil {
				out.People = append(out.People, buildPersonItem(
					ownIdent.IdentityID, nil, ownIdent.Name, ownIdent.Email, ownIdent.Phone,
					nil, nil, ownIdent.ProfileValues, ownIdent.AgentContactsJson, nil,
					defaultSlug, defaultTenantName, false,
				))
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return emptyResult(), err
			}
		}
	}

	sortPeople(out.People, lowerQ, digits)
	if len(out.People) > maxGroupItems {
		out.People = out.People[:maxGroupItems]
	}

	sortVessels(out.Vessels, lowerQ)
	if len(out.Vessels) > maxGroupItems {
		out.Vessels = out.Vessels[:maxGroupItems]
	}

	sortMoorings(out.Moorings, lowerQ)
	if len(out.Moorings) > maxGroupItems {
		out.Moorings = out.Moorings[:maxGroupItems]
	}

	sortSlips(out.Slips, lowerQ)
	if len(out.Slips) > maxGroupItems {
		out.Slips = out.Slips[:maxGroupItems]
	}

	sortPermits(out.Permits, lowerQ)
	if len(out.Permits) > maxGroupItems {
		out.Permits = out.Permits[:maxGroupItems]
	}

	return out, nil
}

func buildPersonItem(
	identityID uuid.UUID,
	userID *uuid.UUID,
	name, email, phone string,
	role, status *string,
	profileValues []byte,
	agentContactsJSON string,
	emergencyFieldKeys []string,
	tenantSlug, tenantName *string,
	isAdmin bool,
) PersonItem {
	ecName, ecPhone, authContacts := extractContacts(profileValues, agentContactsJSON, emergencyFieldKeys)
	var to string
	var qa QuickAction
	if isAdmin && userID != nil {
		to = "/console/users/" + userID.String()
		if status != nil && *status == "active" {
			qa = QuickAction{
				ID:    "issue_permit",
				Label: "Issue a permit",
				To:    "/console/issue?customer=" + userID.String(),
			}
		} else {
			qa = QuickAction{
				ID:    "open_person",
				Label: "Open person",
				To:    to,
			}
		}
	} else {
		to = "/account"
		qa = QuickAction{
			ID:    "edit_profile",
			Label: "Edit profile",
			To:    "/account/profile",
		}
	}

	displayName := strings.TrimSpace(name)
	if displayName == "" {
		displayName = strings.TrimSpace(email)
	}
	if displayName == "" {
		displayName = strings.TrimSpace(phone)
	}
	if displayName == "" {
		displayName = "Person"
	}

	return PersonItem{
		ID:                    identityID,
		UserID:                userID,
		Name:                  displayName,
		Label:                 displayName,
		Email:                 strPtrIfSet(email),
		Phone:                 strPtrIfSet(phone),
		Role:                  role,
		Status:                status,
		EmergencyContactName:  ecName,
		EmergencyContactPhone: ecPhone,
		AuthorizedContacts:    authContacts,
		TenantSlug:            tenantSlug,
		TenantName:            tenantName,
		To:                    to,
		QuickAction:           qa,
	}
}

func extractContacts(profileValues []byte, agentContactsJSON string, emergencyFieldKeys []string) (ecName *string, ecPhone *string, authContacts []AuthorizedContact) {
	authContacts = []AuthorizedContact{}
	pv := map[string]any{}
	if len(profileValues) > 0 {
		_ = json.Unmarshal(profileValues, &pv)
	}

	emergencySet := map[string]bool{}
	for _, k := range emergencyFieldKeys {
		emergencySet[strings.ToLower(k)] = true
	}

	var rawECName string
	var rawECPhone string
	// Deterministic key iteration so test output and UI rendering are stable.
	keys := make([]string, 0, len(pv))
	for k := range pv {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		val := pv[k]
		lk := strings.ToLower(k)
		if emergencySet[lk] || strings.Contains(lk, "emergency") {
			n, p := parseEmergencyValue(lk, val)
			if rawECName == "" && n != "" {
				rawECName = n
			}
			if rawECPhone == "" && p != "" {
				rawECPhone = p
			}
		}
		if strings.Contains(lk, "authorized") {
			authContacts = append(authContacts, parseAuthorizedContacts(val)...)
		}
	}

	if agentContactsJSON != "" {
		var agents []struct {
			Name  string `json:"name"`
			Phone string `json:"phone"`
			Email string `json:"email"`
			Role  string `json:"role"`
		}
		if err := json.Unmarshal([]byte(agentContactsJSON), &agents); err == nil {
			for _, a := range agents {
				n := strings.TrimSpace(a.Name)
				p := strings.TrimSpace(a.Phone)
				e := strings.TrimSpace(a.Email)
				r := strings.TrimSpace(a.Role)
				if n == "" && p == "" && e == "" {
					continue
				}
				if n == "" {
					n = r
				}
				if r == "" {
					r = "Authorized contact"
				}
				authContacts = append(authContacts, AuthorizedContact{
					Name:  n,
					Role:  r,
					Phone: strPtrIfSet(p),
					Email: strPtrIfSet(e),
				})
			}
		}
	}

	authContacts = dedupeAuthorizedContacts(authContacts)
	return strPtrIfSet(rawECName), strPtrIfSet(rawECPhone), authContacts
}

func parseEmergencyValue(lowerKey string, val any) (name, phone string) {
	switch v := val.(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return "", ""
		}
		if strings.Contains(lowerKey, "phone") || strings.Contains(lowerKey, "tel") {
			return "", trimmed
		}
		if strings.Contains(lowerKey, "name") {
			return trimmed, ""
		}
		if match := phoneInTextRe.FindString(trimmed); match != "" {
			p := strings.TrimSpace(match)
			rest := strings.TrimSpace(strings.Replace(trimmed, match, "", 1))
			rest = strings.Trim(rest, " \t-·,:;()[]")
			return rest, p
		}
		return trimmed, ""
	case map[string]any:
		n := firstString(v, "name", "fullName", "full_name", "contactName", "contact_name")
		p := firstString(v, "phone", "phoneNumber", "phone_number", "tel")
		return n, p
	default:
		return "", ""
	}
}

func parseAuthorizedContacts(val any) []AuthorizedContact {
	var out []AuthorizedContact
	appendMap := func(m map[string]any) {
		n := firstString(m, "name", "fullName", "full_name")
		p := firstString(m, "phone", "phoneNumber", "phone_number", "tel")
		e := firstString(m, "email")
		r := firstString(m, "role", "relationship")
		if n == "" && p == "" && e == "" {
			return
		}
		if n == "" {
			n = e
		}
		if n == "" {
			n = p
		}
		if r == "" {
			r = "Authorized contact"
		}
		out = append(out, AuthorizedContact{
			Name:  n,
			Role:  r,
			Phone: strPtrIfSet(p),
			Email: strPtrIfSet(e),
		})
	}
	switch v := val.(type) {
	case string:
		if s := strings.TrimSpace(v); s != "" {
			if match := phoneInTextRe.FindString(s); match != "" {
				p := strings.TrimSpace(match)
				n := strings.Trim(strings.TrimSpace(strings.Replace(s, match, "", 1)), " \t-·,:;()[]")
				if n == "" {
					n = p
				}
				out = append(out, AuthorizedContact{Name: n, Role: "Authorized contact", Phone: &p})
			} else {
				out = append(out, AuthorizedContact{Name: s, Role: "Authorized contact"})
			}
		}
	case map[string]any:
		appendMap(v)
	case []any:
		for _, item := range v {
			switch typed := item.(type) {
			case map[string]any:
				appendMap(typed)
			case string:
				if s := strings.TrimSpace(typed); s != "" {
					out = append(out, AuthorizedContact{Name: s, Role: "Authorized contact"})
				}
			}
		}
	}
	return out
}

func dedupeAuthorizedContacts(in []AuthorizedContact) []AuthorizedContact {
	if len(in) <= 1 {
		return in
	}
	seen := map[string]bool{}
	out := make([]AuthorizedContact, 0, len(in))
	for _, c := range in {
		key := strings.ToLower(c.Name) + "|" + strings.ToLower(c.Role) + "|" + derefStr(c.Phone) + "|" + strings.ToLower(derefStr(c.Email))
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, c)
	}
	return out
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if raw, ok := m[k]; ok {
			if s, ok := raw.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func slipStatus(isRetired, hasCap bool, capVal, held int32) string {
	if isRetired {
		return "retired"
	}
	if hasCap && held >= capVal {
		return "occupied"
	}
	return "open"
}

func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func rankText(lowerQ, digits string, candidates ...string) int {
	best := 3
	for _, raw := range candidates {
		t := strings.ToLower(strings.TrimSpace(raw))
		if t == "" {
			continue
		}
		if t == lowerQ {
			return 0
		}
		if strings.HasPrefix(t, lowerQ) && best > 1 {
			best = 1
		} else if strings.Contains(t, lowerQ) && best > 2 {
			best = 2
		}
		if digits != "" {
			td := digitsOnly(t)
			if td == digits {
				return 0
			}
			if strings.HasPrefix(td, digits) && best > 1 {
				best = 1
			} else if strings.Contains(td, digits) && best > 2 {
				best = 2
			}
		}
	}
	return best
}

func sortPeople(items []PersonItem, lowerQ, digits string) {
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		ra := rankText(lowerQ, digits, a.Name, derefStr(a.Email), derefStr(a.Phone))
		rb := rankText(lowerQ, digits, b.Name, derefStr(b.Email), derefStr(b.Phone))
		if ra != rb {
			return ra < rb
		}
		if la, lb := strings.ToLower(a.Name), strings.ToLower(b.Name); la != lb {
			return la < lb
		}
		return a.ID.String() < b.ID.String()
	})
}

func sortVessels(items []VesselItem, lowerQ string) {
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		ra := rankText(lowerQ, "", a.Name, a.Label, a.TypeName, derefStr(a.OwnerName))
		rb := rankText(lowerQ, "", b.Name, b.Label, b.TypeName, derefStr(b.OwnerName))
		if ra != rb {
			return ra < rb
		}
		if la, lb := strings.ToLower(a.Name), strings.ToLower(b.Name); la != lb {
			return la < lb
		}
		return a.ID.String() < b.ID.String()
	})
}

func sortMoorings(items []MooringItem, lowerQ string) {
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		ra := rankText(lowerQ, "", a.Label, derefStr(a.PermitNumber), derefStr(a.HolderName), derefStr(a.VesselName))
		rb := rankText(lowerQ, "", b.Label, derefStr(b.PermitNumber), derefStr(b.HolderName), derefStr(b.VesselName))
		if ra != rb {
			return ra < rb
		}
		if la, lb := strings.ToLower(a.Label), strings.ToLower(b.Label); la != lb {
			return la < lb
		}
		return a.ID.String() < b.ID.String()
	})
}

func sortSlips(items []SlipItem, lowerQ string) {
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		ra := rankText(lowerQ, "", derefStr(a.Code), a.Label, derefStr(a.HolderName), derefStr(a.PermitNumber))
		rb := rankText(lowerQ, "", derefStr(b.Code), b.Label, derefStr(b.HolderName), derefStr(b.PermitNumber))
		if ra != rb {
			return ra < rb
		}
		if la, lb := strings.ToLower(a.Label), strings.ToLower(b.Label); la != lb {
			return la < lb
		}
		return a.ID.String() < b.ID.String()
	})
}

func sortPermits(items []PermitItem, lowerQ string) {
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		ra := rankText(lowerQ, "", derefStr(a.PermitNumber), a.PermitTypeName, derefStr(a.HolderName), derefStr(a.VesselName), derefStr(a.LocationLabel))
		rb := rankText(lowerQ, "", derefStr(b.PermitNumber), b.PermitTypeName, derefStr(b.HolderName), derefStr(b.VesselName), derefStr(b.LocationLabel))
		if ra != rb {
			return ra < rb
		}
		if la, lb := strings.ToLower(a.PermitKey), strings.ToLower(b.PermitKey); la != lb {
			return la < lb
		}
		return a.ID.String() < b.ID.String()
	})
}

func strPtrIfSet(s string) *string {
	t := strings.TrimSpace(s)
	if t == "" {
		return nil
	}
	return &t
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func pgUUID(id uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: id, Valid: true}
}

func fromPgUUID(u pgtype.UUID) *uuid.UUID {
	if !u.Valid {
		return nil
	}
	id := uuid.UUID(u.Bytes)
	return &id
}
