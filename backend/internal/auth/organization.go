package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/phone"
)

const (
	maxOrganizationAccountLimitCents = 100_000_000
	defaultOrganizationLookupLimit   = 20
	maxOrganizationLookupLimit       = 50
	maxOrganizationQueryRunes        = 100
	maxOrganizationNameRunes         = 200
	maxOrganizationRegistrationRunes = maxOrganizationQueryRunes
	maxOrganizationPhoneRunes        = 40
	maxOrganizationEmailRunes        = 254
	maxOrganizationStreetRunes       = 200
	maxOrganizationCityRunes         = 100
	maxOrganizationAddrStateRunes    = 20
	maxOrganizationZipRunes          = 20
)

// NormalizeOrganizationName trims outer spaces, collapses inner whitespace runs
// to a single ASCII space, converts text to lowercase, and strips trailing punctuation.
func NormalizeOrganizationName(raw string) string {
	fields := strings.FieldsFunc(raw, unicode.IsSpace)
	if len(fields) == 0 {
		return ""
	}
	collapsed := strings.ToLower(strings.Join(fields, " "))
	runes := []rune(collapsed)
	for len(runes) > 0 && (unicode.IsPunct(runes[len(runes)-1]) || unicode.IsSpace(runes[len(runes)-1])) {
		runes = runes[:len(runes)-1]
	}
	return string(runes)
}

// NormalizeOrganizationState trims and uppercases a two-letter postal or jurisdiction code.
// An empty string stays empty when the jurisdiction is unknown.
func NormalizeOrganizationState(raw string) (string, error) {
	if hasInvalidOrgText(raw) {
		return "", fmt.Errorf("state contains invalid characters")
	}
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return "", nil
	}
	if len(s) != 2 || s[0] < 'A' || s[0] > 'Z' || s[1] < 'A' || s[1] > 'Z' {
		return "", fmt.Errorf("state must be a two-letter code")
	}
	return s, nil
}

// IsKnownEntityKind reports whether kind matches an allowed organization entity kind.
func IsKnownEntityKind(kind string) bool {
	switch kind {
	case "corporation", "llc", "nonprofit", "trust", "municipal", "other":
		return true
	default:
		return false
	}
}

// OrganizationSearchPattern normalizes raw for normalized_name LIKE ... ESCAPE '\' queries.
// Returns an empty string when raw normalizes to empty.
func OrganizationSearchPattern(raw string) string {
	norm := NormalizeOrganizationName(raw)
	if norm == "" {
		return ""
	}
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + replacer.Replace(norm) + "%"
}

// OrganizationAddress holds the structured mailing address for a global organization.
type OrganizationAddress struct {
	Street  string `json:"street,omitempty"`
	Street2 string `json:"street2,omitempty"`
	City    string `json:"city,omitempty"`
	State   string `json:"state,omitempty"`
	Zip     string `json:"zip,omitempty"`
}

// OrganizationLookupItem holds the 7 safe fields allowed by ADR #158 d2 (opt_b) for cross-town
// lookup and nameless-state duplicate warnings. It never contains contact fields, other towns,
// or linked people.
type OrganizationLookupItem struct {
	ID                 uuid.UUID
	LegalName          string
	State              string
	EntityKind         string
	RegistrationNumber string
	AlreadyInThisTown  bool
	LocalRecordID      *uuid.UUID
}

// OrganizationError refuses a request to create or search an organization. Status is the HTTP
// status (400, 404, or 409). Field names the input to fix. Message is safe to show.
type OrganizationError struct {
	Status     int
	Field      string
	Message    string
	ExistingID uuid.UUID
	Candidates []OrganizationLookupItem
}

func (e *OrganizationError) Error() string { return e.Message }

func orgBad(field, msg string) error {
	return &OrganizationError{Status: 400, Field: field, Message: msg}
}

func hasInvalidOrgText(raw string) bool {
	return !utf8.ValidString(raw) || strings.ContainsRune(raw, '\x00')
}

// cleanOrgText rejects invalid UTF-8 and NUL bytes, trims outer spaces, and enforces a maximum
// rune length. Refusals return a 400 OrganizationError on field.
func cleanOrgText(field, label, raw string, maxRunes int) (string, error) {
	if hasInvalidOrgText(raw) {
		return "", orgBad(field, fmt.Sprintf("Remove invalid characters from %s.", label))
	}
	trimmed := strings.TrimSpace(raw)
	if maxRunes > 0 && utf8.RuneCountInString(trimmed) > maxRunes {
		return "", orgBad(field, fmt.Sprintf("Keep %s to %d characters or fewer.", label, maxRunes))
	}
	return trimmed, nil
}

// OrganizationInput holds admin input to create or link an organization in the current town.
type OrganizationInput struct {
	OrganizationID      *uuid.UUID
	LegalName           string
	LocalDisplayName    string
	State               string
	RegistrationNumber  string
	EntityKind          string
	MailingAddress      *OrganizationAddress
	Phone               string
	Email               string
	ContactEmail        string
	AccountAllowed      bool
	AccountLimitCents   *int
	SendSetPasswordLink bool
	AllowDuplicateName  bool
}

// OrganizationResult describes the created or linked organization town record. It exposes only
// safe global identity fields and the current town's own organization_town_records values.
type OrganizationResult struct {
	ID                   uuid.UUID
	OrganizationID       uuid.UUID
	LegalName            string
	LocalDisplayName     *string
	EntityKind           string
	State                string
	RegistrationNumber   string
	Status               string
	AccountAllowed       bool
	AccountLimitCents    *int
	ExistingOrganization bool
}

// OrganizationLookupInput holds validated search filters for global organization lookup.
type OrganizationLookupInput struct {
	Query              string
	State              string
	RegistrationNumber string
	Limit              *int
}

// CreateOrganization creates or links a global organization in town tid inside one tenant
// transaction. It never writes to identities, identity_emails, users, or identity_auth_tokens,
// never grants staff access, and rejects sendSetPasswordLink with 400.
func (s *Service) CreateOrganization(ctx context.Context, actor *Identity, tid uuid.UUID, in OrganizationInput) (OrganizationResult, error) {
	if in.SendSetPasswordLink {
		return OrganizationResult{}, orgBad("sendSetPasswordLink", "Organizations cannot sign in or receive a password link.")
	}
	if hasInvalidOrgText(in.Email) || strings.TrimSpace(in.Email) != "" {
		return OrganizationResult{}, orgBad("email", "Use contactEmail for an organization. Organizations cannot sign in.")
	}
	if in.AccountLimitCents != nil {
		if *in.AccountLimitCents < 0 {
			return OrganizationResult{}, orgBad("accountLimitCents", "The limit cannot be negative.")
		}
		if *in.AccountLimitCents > maxOrganizationAccountLimitCents {
			return OrganizationResult{}, orgBad("accountLimitCents", "The limit is too high. Use $1,000,000.00 or less.")
		}
	}

	localDisplayName, err := cleanOrgText("localDisplayName", "the local display name", in.LocalDisplayName, maxOrganizationNameRunes)
	if err != nil {
		return OrganizationResult{}, err
	}

	var (
		legalName       string
		normalizedName  string
		state           string
		regNum          string
		entityKind      string
		e164            string
		contactEmail    string
		mailingAddrJSON []byte
	)

	if in.OrganizationID != nil {
		if *in.OrganizationID == uuid.Nil {
			return OrganizationResult{}, orgBad("organizationId", "Enter a valid organization ID.")
		}
	} else {
		legalName, err = cleanOrgText("legalName", "the legal name", in.LegalName, maxOrganizationNameRunes)
		if err != nil {
			return OrganizationResult{}, err
		}
		normalizedName = NormalizeOrganizationName(legalName)
		if legalName == "" || normalizedName == "" {
			return OrganizationResult{}, orgBad("legalName", "Enter the legal name of the organization.")
		}
		state, err = NormalizeOrganizationState(in.State)
		if err != nil {
			return OrganizationResult{}, orgBad("state", "Enter a two-letter state code, for example MA.")
		}
		regNum, err = cleanOrgText("registrationNumber", "the registration number", in.RegistrationNumber, maxOrganizationRegistrationRunes)
		if err != nil {
			return OrganizationResult{}, err
		}
		if hasInvalidOrgText(in.EntityKind) {
			return OrganizationResult{}, orgBad("entityKind", "Choose corporation, llc, nonprofit, trust, municipal, or other.")
		}
		entityKind = strings.TrimSpace(in.EntityKind)
		if !IsKnownEntityKind(entityKind) {
			return OrganizationResult{}, orgBad("entityKind", "Choose corporation, llc, nonprofit, trust, municipal, or other.")
		}
		var rawPhone string
		rawPhone, err = cleanOrgText("phone", "the phone number", in.Phone, maxOrganizationPhoneRunes)
		if err != nil {
			return OrganizationResult{}, err
		}
		if rawPhone != "" {
			p, pErr := phone.Normalize(rawPhone)
			if pErr != nil {
				return OrganizationResult{}, orgBad("phone", pErr.Error())
			}
			e164 = p
		}
		var rawEmail string
		rawEmail, err = cleanOrgText("contactEmail", "the contact email", in.ContactEmail, maxOrganizationEmailRunes)
		if err != nil {
			return OrganizationResult{}, err
		}
		if rawEmail != "" {
			a, eErr := parseOrgContactEmail(rawEmail)
			if eErr != nil {
				return OrganizationResult{}, eErr
			}
			contactEmail = a
		}
		mailingAddrJSON, err = marshalOrgMailingAddress(in.MailingAddress)
		if err != nil {
			return OrganizationResult{}, err
		}
	}

	var storeLimit *int32
	if in.AccountAllowed && in.AccountLimitCents != nil {
		v := int32(*in.AccountLimitCents) // #nosec G115 -- validated to [0, 100_000_000] above
		storeLimit = &v
	}

	var actorIdentID, actorUserID pgtype.UUID
	if actor != nil {
		if iid := actor.RealIdentityID(); iid != uuid.Nil {
			actorIdentID = pgUUID(iid)
		}
		if uid := actor.RealUserID(); uid != uuid.Nil && actor.TenantID == tid {
			actorUserID = pgUUID(uid)
		}
	}

	var out OrganizationResult
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var (
			org           gen.Organization
			existingOrg   bool
			conflictField string
		)

		if in.OrganizationID != nil {
			conflictField = "organizationId"
			o, e := q.GetOrganizationByID(ctx, *in.OrganizationID)
			if errors.Is(e, pgx.ErrNoRows) || (e == nil && o.Status != "active") {
				return &OrganizationError{Status: 404, Field: "organizationId", Message: "Organization not found."}
			}
			if e != nil {
				return e
			}
			org = o
			existingOrg = true
		} else {
			conflictField = "legalName"
			if state != "" && regNum != "" {
				o, e := q.GetOrganizationByRegistrationNumber(ctx, gen.GetOrganizationByRegistrationNumberParams{
					State:              state,
					RegistrationNumber: regNum,
				})
				if e == nil {
					org = o
					existingOrg = true
					conflictField = "registrationNumber"
				} else if !errors.Is(e, pgx.ErrNoRows) {
					return e
				}
			}
			if !existingOrg && state != "" {
				o, e := q.GetOrganizationByNormalizedNameAndState(ctx, gen.GetOrganizationByNormalizedNameAndStateParams{
					NormalizedName: normalizedName,
					State:          state,
				})
				if e == nil {
					if ce := registrationConflictIfMismatch(ctx, q, o, regNum); ce != nil {
						return ce
					}
					org = o
					existingOrg = true
					conflictField = "legalName"
				} else if !errors.Is(e, pgx.ErrNoRows) {
					return e
				}
			}
			if !existingOrg && state == "" && !in.AllowDuplicateName {
				rows, e := q.ListActiveOrganizationsByNormalizedName(ctx, gen.ListActiveOrganizationsByNormalizedNameParams{
					NormalizedName: normalizedName,
					LimitRows:      defaultOrganizationLookupLimit,
				})
				if e != nil {
					return e
				}
				if len(rows) > 0 {
					candidates := make([]OrganizationLookupItem, 0, len(rows))
					for _, r := range rows {
						item := OrganizationLookupItem{
							ID:                 r.ID,
							LegalName:          r.LegalName,
							State:              r.State,
							EntityKind:         r.EntityKind,
							RegistrationNumber: r.RegistrationNumber,
							AlreadyInThisTown:  r.AlreadyInThisTown,
						}
						if r.AlreadyInThisTown && r.LocalRecordID.Valid {
							id := uuid.UUID(r.LocalRecordID.Bytes)
							item.LocalRecordID = &id
						}
						candidates = append(candidates, item)
					}
					return &OrganizationError{
						Status:     409,
						Field:      "legalName",
						Message:    "An organization with this name already exists. Select a matching organization or confirm creating a new record.",
						Candidates: candidates,
					}
				}
			}
			if !existingOrg {
				if e := q.OrgSavepoint(ctx); e != nil {
					return e
				}
				o, e := q.CreateOrganization(ctx, gen.CreateOrganizationParams{
					LegalName:           legalName,
					NormalizedName:      normalizedName,
					State:               state,
					RegistrationNumber:  regNum,
					EntityKind:          entityKind,
					MailingAddress:      mailingAddrJSON,
					Phone:               ptrOrNil(e164),
					ContactEmail:        ptrOrNil(contactEmail),
					Status:              "active",
					SourceKind:          "staff_entry",
					CreatedByIdentityID: actorIdentID,
				})
				if e == nil {
					if re := q.OrgReleaseSavepoint(ctx); re != nil {
						return re
					}
					org = o
				} else if isOrganizationUniqueRace(e) {
					if re := q.OrgRollbackToSavepoint(ctx); re != nil {
						return re
					}
					if re := q.OrgReleaseSavepoint(ctx); re != nil {
						return re
					}
					matched, mf, me := resolveRacedOrganization(ctx, q, state, regNum, normalizedName, e)
					if me != nil {
						return me
					}
					if mf == "legalName" {
						if ce := registrationConflictIfMismatch(ctx, q, matched, regNum); ce != nil {
							return ce
						}
					}
					org = matched
					existingOrg = true
					conflictField = mf
				} else {
					_ = q.OrgRollbackToSavepoint(ctx)
					return e
				}
			}
		}

		if existingRec, e := q.GetOrganizationTownRecordByOrganizationID(ctx, org.ID); e == nil {
			return existingOrganizationConflict(org, existingRec, conflictField)
		} else if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}

		if e := q.OrgSavepoint(ctx); e != nil {
			return e
		}
		rec, e := q.CreateOrganizationTownRecord(ctx, gen.CreateOrganizationTownRecordParams{
			TenantID:            tid,
			OrganizationID:      org.ID,
			LocalDisplayName:    ptrOrNil(localDisplayName),
			Status:              "active",
			AccountAllowed:      in.AccountAllowed,
			AccountLimitCents:   storeLimit,
			SourceKind:          "staff_entry",
			CreatedByIdentityID: actorIdentID,
			CreatedByUserID:     actorUserID,
		})
		if e == nil {
			if re := q.OrgReleaseSavepoint(ctx); re != nil {
				return re
			}
		} else if pgerr.IsUniqueViolation(e) && pgerr.IsConstraint(e, "organization_town_records_tenant_id_organization_id_key") {
			if re := q.OrgRollbackToSavepoint(ctx); re != nil {
				return re
			}
			if re := q.OrgReleaseSavepoint(ctx); re != nil {
				return re
			}
			existingRec, ge := q.GetOrganizationTownRecordByOrganizationID(ctx, org.ID)
			if ge != nil {
				return e
			}
			return existingOrganizationConflict(org, existingRec, conflictField)
		} else {
			_ = q.OrgRollbackToSavepoint(ctx)
			return e
		}

		action := "organization.created"
		if existingOrg {
			action = "organization.linked"
		}
		label := org.LegalName
		if rec.LocalDisplayName != nil && *rec.LocalDisplayName != "" {
			label = *rec.LocalDisplayName
		}
		detail := map[string]any{
			"organizationRecordId": rec.ID.String(),
			"organizationId":       org.ID.String(),
			"legalName":            org.LegalName,
			"entityKind":           org.EntityKind,
			"existingOrganization": existingOrg,
			"accountAllowed":       rec.AccountAllowed,
		}
		if rec.LocalDisplayName != nil {
			detail["localDisplayName"] = *rec.LocalDisplayName
		}
		if rec.AccountLimitCents != nil {
			detail["accountLimitCents"] = int(*rec.AccountLimitCents)
		}
		if e := auditOrganization(ctx, q, tid, actor, action, rec.ID, label, detail); e != nil {
			return e
		}

		var limitOut *int
		if rec.AccountLimitCents != nil {
			v := int(*rec.AccountLimitCents)
			limitOut = &v
		}
		out = OrganizationResult{
			ID:                   rec.ID,
			OrganizationID:       org.ID,
			LegalName:            org.LegalName,
			LocalDisplayName:     rec.LocalDisplayName,
			EntityKind:           org.EntityKind,
			State:                org.State,
			RegistrationNumber:   org.RegistrationNumber,
			Status:               rec.Status,
			AccountAllowed:       rec.AccountAllowed,
			AccountLimitCents:    limitOut,
			ExistingOrganization: existingOrg,
		}
		return nil
	})
	if err != nil {
		return OrganizationResult{}, err
	}
	return out, nil
}

// LookupGlobalOrganizations searches active global organizations inside WithTenantTx and returns
// only the 7 fields permitted by ADR #158 d2 (opt_b). Returns an empty slice when both Query
// (after normalization) and RegistrationNumber are blank.
func (s *Service) LookupGlobalOrganizations(ctx context.Context, tid uuid.UUID, in OrganizationLookupInput) ([]OrganizationLookupItem, error) {
	query, err := cleanOrgText("q", "the search query", in.Query, maxOrganizationQueryRunes)
	if err != nil {
		return nil, err
	}
	regNum, err := cleanOrgText("registrationNumber", "the registration number", in.RegistrationNumber, maxOrganizationRegistrationRunes)
	if err != nil {
		return nil, err
	}
	state, err := NormalizeOrganizationState(in.State)
	if err != nil {
		return nil, orgBad("state", "Enter a two-letter state code, for example MA.")
	}
	limit := defaultOrganizationLookupLimit
	if in.Limit != nil {
		if *in.Limit < 1 || *in.Limit > maxOrganizationLookupLimit {
			return nil, orgBad("limit", "Limit must be between 1 and 50.")
		}
		limit = *in.Limit
	}
	namePattern := OrganizationSearchPattern(query)
	if namePattern == "" && regNum == "" {
		return []OrganizationLookupItem{}, nil
	}

	items := []OrganizationLookupItem{}
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.SearchGlobalOrganizations(ctx, gen.SearchGlobalOrganizationsParams{
			NamePattern:        namePattern,
			State:              state,
			RegistrationNumber: regNum,
			LimitRows:          int32(limit), // #nosec G115 -- validated to [1, 50] above
		})
		if e != nil {
			return e
		}
		items = make([]OrganizationLookupItem, 0, len(rows))
		for _, r := range rows {
			item := OrganizationLookupItem{
				ID:                 r.ID,
				LegalName:          r.LegalName,
				State:              r.State,
				EntityKind:         r.EntityKind,
				RegistrationNumber: r.RegistrationNumber,
				AlreadyInThisTown:  r.AlreadyInThisTown,
			}
			if r.AlreadyInThisTown && r.LocalRecordID.Valid {
				id := uuid.UUID(r.LocalRecordID.Bytes)
				item.LocalRecordID = &id
			}
			items = append(items, item)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return items, nil
}

func isOrganizationUniqueRace(err error) bool {
	return pgerr.IsUniqueViolation(err) && (pgerr.IsConstraint(err, "idx_organizations_active_name_state") ||
		pgerr.IsConstraint(err, "idx_organizations_active_state_reg"))
}

func resolveRacedOrganization(ctx context.Context, q *gen.Queries, state, regNum, normalizedName string, origErr error) (gen.Organization, string, error) {
	if pgerr.IsConstraint(origErr, "idx_organizations_active_state_reg") && state != "" && regNum != "" {
		if o, err := q.GetOrganizationByRegistrationNumber(ctx, gen.GetOrganizationByRegistrationNumberParams{
			State:              state,
			RegistrationNumber: regNum,
		}); err == nil {
			return o, "registrationNumber", nil
		}
	}
	if state != "" {
		if o, err := q.GetOrganizationByNormalizedNameAndState(ctx, gen.GetOrganizationByNormalizedNameAndStateParams{
			NormalizedName: normalizedName,
			State:          state,
		}); err == nil {
			return o, "legalName", nil
		}
	}
	if state != "" && regNum != "" {
		if o, err := q.GetOrganizationByRegistrationNumber(ctx, gen.GetOrganizationByRegistrationNumberParams{
			State:              state,
			RegistrationNumber: regNum,
		}); err == nil {
			return o, "registrationNumber", nil
		}
	}
	return gen.Organization{}, "", origErr
}

func registrationConflictIfMismatch(ctx context.Context, q *gen.Queries, org gen.Organization, regNum string) error {
	if regNum == "" || org.RegistrationNumber == "" || strings.EqualFold(org.RegistrationNumber, regNum) {
		return nil
	}
	if existingRec, err := q.GetOrganizationTownRecordByOrganizationID(ctx, org.ID); err == nil {
		return existingOrganizationConflict(org, existingRec, "registrationNumber")
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	return &OrganizationError{
		Status:  409,
		Field:   "registrationNumber",
		Message: "An organization with this name in " + org.State + " has a different registration number. Select the matching organization or check the registration number.",
		Candidates: []OrganizationLookupItem{{
			ID:                 org.ID,
			LegalName:          org.LegalName,
			State:              org.State,
			EntityKind:         org.EntityKind,
			RegistrationNumber: org.RegistrationNumber,
			AlreadyInThisTown:  false,
		}},
	}
}

func existingOrganizationConflict(org gen.Organization, rec gen.OrganizationTownRecord, field string) error {
	name := org.LegalName
	if rec.LocalDisplayName != nil && *rec.LocalDisplayName != "" {
		name = *rec.LocalDisplayName
	}
	msg := name + " is already in this town. Open its page to make changes."
	if rec.Status == "deactivated" {
		msg = name + " is deactivated in this town. Open its page to reactivate it."
	}
	return &OrganizationError{
		Status:     409,
		Field:      field,
		Message:    msg,
		ExistingID: rec.ID,
	}
}

func parseOrgContactEmail(raw string) (string, error) {
	if hasInvalidOrgText(raw) {
		return "", orgBad("contactEmail", "Remove invalid characters from the contact email.")
	}
	a, err := mail.ParseAddress(raw)
	if err != nil || a.Address != raw || !strings.Contains(a.Address[strings.LastIndex(a.Address, "@"):], ".") {
		return "", orgBad("contactEmail", "Enter a valid email address, for example name@example.com.")
	}
	return strings.ToLower(raw), nil
}

func marshalOrgMailingAddress(addr *OrganizationAddress) ([]byte, error) {
	if addr == nil {
		return []byte("{}"), nil
	}
	street, err := cleanOrgText("mailingAddress", "the street address", addr.Street, maxOrganizationStreetRunes)
	if err != nil {
		return nil, err
	}
	street2, err := cleanOrgText("mailingAddress", "the second address line", addr.Street2, maxOrganizationStreetRunes)
	if err != nil {
		return nil, err
	}
	city, err := cleanOrgText("mailingAddress", "the city", addr.City, maxOrganizationCityRunes)
	if err != nil {
		return nil, err
	}
	state, err := cleanOrgText("mailingAddress", "the address state", addr.State, maxOrganizationAddrStateRunes)
	if err != nil {
		return nil, err
	}
	zip, err := cleanOrgText("mailingAddress", "the ZIP code", addr.Zip, maxOrganizationZipRunes)
	if err != nil {
		return nil, err
	}
	clean := OrganizationAddress{
		Street:  street,
		Street2: street2,
		City:    city,
		State:   state,
		Zip:     zip,
	}
	if clean.Street == "" && clean.Street2 == "" && clean.City == "" && clean.State == "" && clean.Zip == "" {
		return []byte("{}"), nil
	}
	if clean.Street == "" || clean.City == "" || clean.State == "" || clean.Zip == "" {
		return nil, orgBad("mailingAddress", "Enter a complete mailing address (street, city, state, ZIP).")
	}
	raw, err := json.Marshal(clean)
	if err != nil {
		return nil, err
	}
	return raw, nil
}
