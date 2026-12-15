package authorityfacts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

var (
	stateAndFederalDomains = []string{
		"mass.gov",
		"ct.gov",
		"maine.gov",
		"nh.gov",
		"ri.gov",
		"vermont.gov",
		"noaa.gov",
		"uscg.mil",
	}
	vendorPortalDomains = []string{
		"dockwa.com",
		"lynxlog.com",
		"onlinemooring.com",
		"ecode360.com",
		"municode.com",
		"civicplus.com",
		"opengov.com",
		"viewpointcloud.com",
		"unipaygold.unibank.com",
		"cityhallsystems.com",
	}
	embeddedEmailRe = regexp.MustCompile(`[^\s<>"',;()\[\]]+@[^\s<>"',;()\[\]]+\.[^\s<>"',;()\[\]]+`)
	notesMobileRe   = regexp.MustCompile(`(?i)(?:\(\s*(?:cell|mobile|sms|[cm])\s*\)|\[\s*(?:cell|mobile|sms|[cm])\s*\]|\b(?:cell|mobile|sms)\s*[:\-]|\b(?:cell|mobile)\s+(?:phone|number|#|no\.?)\b|(?:^|[\s,;/\-])[cm]\s*:)`)
)

// ResearchQueueItem represents one Authority in GET /api/v1/research/queue.
type ResearchQueueItem struct {
	Geoid               string
	Name                string
	State               string
	Slug                string
	Coastal             bool
	Website             *string
	SourceChanged       bool
	SourceChangeReason  *string
	ResearchRequestedAt *time.Time
	LastResearchedAt    *time.Time
}

// AuthorityResearchState holds the source-change and manual-recheck flags for one Authority.
type AuthorityResearchState struct {
	TownGeoid           *string
	Slug                string
	SourceChangedAt     *time.Time
	SourceChangeReason  *string
	ResearchRequestedAt *time.Time
}

// TrackedSource summarizes one normalized source URL cited by an Authority's approved facts.
type TrackedSource struct {
	URL             string
	Format          string
	ContentType     *string
	LastStatus      *int32
	LastCheckedAt   *time.Time
	LastChangedAt   *time.Time
	ErrorCount      int32
	LastError       *string
	FactCount       int64
	LastConfirmedAt *time.Time
}

// AuthoritySourcesResult holds the research state and tracked sources for one Authority.
type AuthoritySourcesResult struct {
	TownGeoid *string
	State     AuthorityResearchState
	Sources   []TrackedSource
}

// ResearchAuthorityTown holds town metadata returned by GET /api/v1/research/authorities/{slug}/facts.
type ResearchAuthorityTown struct {
	Geoid            string
	Name             string
	State            string
	Slug             string
	CensusKind       string
	Coastal          bool
	Hidden           bool
	IsCustomer       bool
	Website          *string
	OfficialDomain   *string
	LastResearchedAt *time.Time
}

// ResearchAuthorityFacts holds town metadata, current approved facts, and the field registry.
type ResearchAuthorityFacts struct {
	Town   ResearchAuthorityTown
	Facts  []gen.ListAuthorityFactsByTownRow
	Fields []gen.AuthorityField
}

// ResearchProposedFactInput is one proposed fact inside a research submission.
type ResearchProposedFactInput struct {
	FieldKey      string
	Value         json.RawMessage
	Qualifiers    json.RawMessage
	DisplayOrder  int32
	SourceURL     string
	LinkedFromURL *string
	Quote         string
	ReadAt        *time.Time
	Confidence    *float64
}

// ResearchSubmissionInput holds an agent's complete submission for one Authority.
type ResearchSubmissionInput struct {
	ProposedFacts    []ResearchProposedFactInput
	ConfirmedFactIDs []uuid.UUID
	ProposedFields   []ProposeFieldInput
	NotFoundFields   []string
	Notes            string
	RawPayload       json.RawMessage
}

// ResearchSubmissionResult summarizes everything stored by SubmitResearch.
type ResearchSubmissionResult struct {
	SubmissionID     uuid.UUID
	TownGeoid        string
	Slug             string
	SubmittedAt      time.Time
	ProposedFacts    []gen.AuthorityFact
	ConfirmedFactIDs []uuid.UUID
	ProposedFields   []gen.AuthorityField
	NotFoundFields   []string
}

// ListResearchQueue returns the next non-customer, visible Authorities to research.
func (s *Service) ListResearchQueue(ctx context.Context, limit *int32) ([]ResearchQueueItem, error) {
	n := int32(DefaultQueueLimit)
	if limit != nil {
		n = *limit
	}
	if n < 1 || n > MaxQueueLimit {
		return nil, bad("limit", fmt.Sprintf("Limit must be between 1 and %d.", MaxQueueLimit))
	}
	rows, err := s.store.Queries().ListResearchQueue(ctx, n)
	if err != nil {
		return nil, err
	}
	out := make([]ResearchQueueItem, 0, len(rows))
	for _, r := range rows {
		item := ResearchQueueItem{
			Geoid:               r.Geoid,
			Name:                r.Name,
			State:               r.State,
			Slug:                r.SuggestedSlug,
			Coastal:             r.Coastal,
			Website:             r.Website,
			SourceChanged:       r.SourceChanged,
			SourceChangeReason:  r.SourceChangeReason,
			ResearchRequestedAt: pgTimestampOrNil(r.ResearchRequestedAt),
			LastResearchedAt:    pgTimestampOrNil(r.LastResearchedAt),
		}
		out = append(out, item)
	}
	return out, nil
}

// GetResearchAuthorityFacts resolves slug (towns.suggested_slug) and returns town metadata,
// current approved facts, and the field registry.
func (s *Service) GetResearchAuthorityFacts(ctx context.Context, slug string) (ResearchAuthorityFacts, error) {
	cleanSlug := strings.TrimSpace(slug)
	if cleanSlug == "" {
		return ResearchAuthorityFacts{}, ErrTownNotFound
	}
	q := s.store.Queries()
	town, err := q.GetAuthorityTownBySlug(ctx, cleanSlug)
	if errors.Is(err, pgx.ErrNoRows) {
		return ResearchAuthorityFacts{}, ErrTownNotFound
	}
	if err != nil {
		return ResearchAuthorityFacts{}, err
	}

	approvedState := FactStateApproved
	facts, err := q.ListAuthorityFactsByTown(ctx, gen.ListAuthorityFactsByTownParams{
		TownGeoid: town.Geoid,
		State:     &approvedState,
	})
	if err != nil {
		return ResearchAuthorityFacts{}, err
	}
	fields, err := q.ListAuthorityFields(ctx, gen.ListAuthorityFieldsParams{})
	if err != nil {
		return ResearchAuthorityFacts{}, err
	}

	var officialDomain *string
	if dom := resolveOfficialDomain(facts, town.Website); dom != "" {
		officialDomain = &dom
	}
	var lastResearched *time.Time
	if town.LastResearchedAt.Valid {
		t := town.LastResearchedAt.Time.UTC()
		lastResearched = &t
	}
	return ResearchAuthorityFacts{
		Town: ResearchAuthorityTown{
			Geoid:            town.Geoid,
			Name:             town.Name,
			State:            town.State,
			Slug:             town.SuggestedSlug,
			CensusKind:       town.CensusKind,
			Coastal:          town.Coastal,
			Hidden:           town.Hidden,
			IsCustomer:       town.IsCustomer,
			Website:          town.Website,
			OfficialDomain:   officialDomain,
			LastResearchedAt: lastResearched,
		},
		Facts:  facts,
		Fields: fields,
	}, nil
}

// SubmitResearch validates and persists a research agent submission for an Authority
// inside one transaction, writing one authority_research_submissions row and one
// platform_audit_log row (research.submission.create) with no activity_feed row.
func (s *Service) SubmitResearch(ctx context.Context, actor Actor, slug string, in ResearchSubmissionInput) (ResearchSubmissionResult, error) {
	cleanSlug := strings.TrimSpace(slug)
	if cleanSlug == "" {
		return ResearchSubmissionResult{}, ErrTownNotFound
	}

	notes := strings.TrimSpace(in.Notes)
	if utf8.RuneCountInString(notes) > MaxNotesLength {
		return ResearchSubmissionResult{}, bad("notes", fmt.Sprintf("Notes must be at most %d characters.", MaxNotesLength))
	}
	if notes != "" {
		if err := ValidateResearchFreeText("notes", notes); err != nil {
			return ResearchSubmissionResult{}, err
		}
	}

	var out ResearchSubmissionResult
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		town, err := q.GetAuthorityTownBySlug(ctx, cleanSlug)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTownNotFound
		}
		if err != nil {
			return err
		}
		if town.IsCustomer {
			return conflict("slug", "This Authority already uses PierKeeper directly and does not accept research submissions.")
		}

		// 1. Validate and store proposed fields first so proposed facts in the same
		// submission can reference them.
		fieldsByKey := make(map[string]gen.AuthorityField)
		createdFields := make([]gen.AuthorityField, 0, len(in.ProposedFields))
		for i, pf := range in.ProposedFields {
			if err := ValidateFieldInput(&pf); err != nil {
				return prefixFieldError(fmt.Sprintf("proposedFields[%d]", i), err)
			}
			if err := ValidateResearchFreeText(fmt.Sprintf("proposedFields[%d].label", i), pf.Label); err != nil {
				return err
			}
			if pf.Unit != nil {
				if err := ValidateResearchFreeText(fmt.Sprintf("proposedFields[%d].unit", i), *pf.Unit); err != nil {
					return err
				}
			}
			fld, err := q.InsertAuthorityField(ctx, gen.InsertAuthorityFieldParams{
				Key:                pf.Key,
				Label:              pf.Label,
				GroupKey:           pf.GroupKey,
				ValueType:          pf.ValueType,
				Unit:               pf.Unit,
				IsPublic:           pf.IsPublic,
				Comparable:         pf.Comparable,
				SortOrder:          pf.SortOrder,
				ProposerIdentityID: pgUUID(actor.ID),
				ProposerName:       actor.Name,
			})
			if pgerr.IsUniqueViolation(err) {
				return bad(fmt.Sprintf("proposedFields[%d].key", i), fmt.Sprintf("Field key %q already exists.", pf.Key))
			}
			if err != nil {
				return err
			}
			fieldsByKey[fld.Key] = fld
			createdFields = append(createdFields, fld)
		}

		// 2. Resolve the town's official domain from approved office.official_website, else towns.website.
		// In bootstrap mode (when neither exists), allow proposing office.official_website and using its domain.
		approvedState := FactStateApproved
		approvedFacts, err := q.ListAuthorityFactsByTown(ctx, gen.ListAuthorityFactsByTownParams{
			TownGeoid: town.Geoid,
			State:     &approvedState,
		})
		if err != nil {
			return err
		}
		officialDomain := resolveOfficialDomain(approvedFacts, town.Website)
		isBootstrap := officialDomain == ""
		bootDomain, err := validateOfficialWebsiteFacts(in.ProposedFacts, isBootstrap)
		if err != nil {
			return err
		}
		if isBootstrap {
			officialDomain = bootDomain
		}

		lookupField := func(key string) (gen.AuthorityField, error) {
			if fld, ok := fieldsByKey[key]; ok {
				return fld, nil
			}
			fld, err := q.GetAuthorityField(ctx, key)
			if err != nil {
				return gen.AuthorityField{}, err
			}
			fieldsByKey[key] = fld
			return fld, nil
		}

		// Load auto-approve settings (#427).
		autoApproveEnabled := false
		autoApproveThreshold := 0.9
		if cfg, err := q.GetResearchSettings(ctx); err == nil {
			autoApproveEnabled = cfg.AutoApproveEnabled
			autoApproveThreshold = cfg.AutoApproveThreshold
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		// 3. Validate and store proposed facts (auto-approving eligible ones inside the same tx).
		createdFacts := make([]gen.AuthorityFact, 0, len(in.ProposedFacts))
		autoApprovedFactIDs := make([]uuid.UUID, 0)
		for i, pf := range in.ProposedFacts {
			fieldKey := strings.TrimSpace(pf.FieldKey)
			if fieldKey == "" {
				return bad(fmt.Sprintf("proposedFacts[%d].fieldKey", i), fmt.Sprintf("Fact %d: choose a field key.", i+1))
			}
			fld, err := lookupField(fieldKey)
			if errors.Is(err, pgx.ErrNoRows) {
				return bad(fmt.Sprintf("proposedFacts[%d].fieldKey", i), fmt.Sprintf("Fact %d (%s): unknown field key.", i+1, fieldKey))
			}
			if err != nil {
				return err
			}
			if fld.State == FieldStateRejected {
				return bad(fmt.Sprintf("proposedFacts[%d].fieldKey", i), fmt.Sprintf("Fact %d (%s): field has been rejected.", i+1, fieldKey))
			}

			cleanURL, sourceKind, cleanLinked, cleanQuote, err := ClassifyAndValidateSource(i, fld.Key, officialDomain, pf.SourceURL, pf.LinkedFromURL, pf.Quote, pf.Confidence)
			if err != nil {
				return err
			}
			if cleanQuote != "" {
				if err := ValidateResearchFreeText(fmt.Sprintf("proposedFacts[%d].quote", i), cleanQuote); err != nil {
					return err
				}
			}

			cleanVal, err := validateResearchFactValue(i, fld, pf.Value)
			if err != nil {
				return err
			}

			qual, qualJSON, qualKey, err := ParseAndCanonicalizeQualifiers(pf.Qualifiers)
			if err != nil {
				return wrapFactError(i, fld.Key, err)
			}
			if qual.Location != "" {
				if err := ValidateResearchFreeText(fmt.Sprintf("proposedFacts[%d].qualifiers", i), qual.Location); err != nil {
					return err
				}
			}

			readAt := time.Now().UTC()
			if pf.ReadAt != nil {
				readAt = pf.ReadAt.UTC()
			}
			fact, err := q.InsertAuthorityFact(ctx, gen.InsertAuthorityFactParams{
				TownGeoid:          town.Geoid,
				FieldKey:           fld.Key,
				Value:              cleanVal,
				Qualifiers:         qualJSON,
				QualifierKey:       qualKey,
				DisplayOrder:       pf.DisplayOrder,
				SourceUrl:          cleanURL,
				SourceKind:         sourceKind,
				LinkedFromUrl:      cleanLinked,
				Quote:              cleanQuote,
				ReadAt:             pgtype.Timestamptz{Time: readAt, Valid: true},
				Confidence:         pf.Confidence,
				State:              FactStateProposed,
				AutoApproved:       false,
				EditedByReviewer:   false,
				ProposerIdentityID: pgUUID(actor.ID),
				ProposerName:       actor.Name,
			})
			if err != nil {
				return err
			}

			eligibleAutoApprove := autoApproveEnabled &&
				pf.Confidence != nil &&
				*pf.Confidence >= autoApproveThreshold &&
				fld.State == FieldStateApproved &&
				(sourceKind == SourceOfficial || sourceKind == SourceState)

			if eligibleAutoApprove {
				if err := q.LockAuthorityFactSlot(ctx, gen.LockAuthorityFactSlotParams{
					TownGeoid:    town.Geoid,
					FieldKey:     fld.Key,
					QualifierKey: qualKey,
				}); err != nil {
					return err
				}
				var supersededID *uuid.UUID
				prior, err := q.LockApprovedAuthorityFactInSlot(ctx, gen.LockApprovedAuthorityFactInSlotParams{
					TownGeoid:    town.Geoid,
					FieldKey:     fld.Key,
					QualifierKey: qualKey,
				})
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
				if err == nil && prior.ID != fact.ID {
					if _, err := q.SupersedeAuthorityFact(ctx, gen.SupersedeAuthorityFactParams{
						ID:                 prior.ID,
						SupersededByFactID: pgUUID(fact.ID),
					}); err != nil {
						return err
					}
					pid := prior.ID
					supersededID = &pid
				}
				approved, err := q.ApproveAuthorityFact(ctx, gen.ApproveAuthorityFactParams{
					ID:                 fact.ID,
					Value:              cleanVal,
					Qualifiers:         qualJSON,
					QualifierKey:       qualKey,
					DisplayOrder:       pf.DisplayOrder,
					SourceUrl:          cleanURL,
					SourceKind:         sourceKind,
					LinkedFromUrl:      cleanLinked,
					Quote:              cleanQuote,
					Confidence:         pf.Confidence,
					AutoApproved:       true,
					EditedByReviewer:   false,
					ReviewerIdentityID: pgtype.UUID{},
					ReviewerName:       "Auto-approve",
				})
				if err != nil {
					return err
				}
				autoDetail := map[string]any{
					"factId":       approved.ID,
					"townGeoid":    town.Geoid,
					"slug":         town.SuggestedSlug,
					"fieldKey":     approved.FieldKey,
					"qualifierKey": approved.QualifierKey,
					"confidence":   *pf.Confidence,
					"threshold":    autoApproveThreshold,
				}
				if supersededID != nil {
					for j := range createdFacts {
						if createdFacts[j].ID == *supersededID {
							createdFacts[j].State = FactStateSuperseded
							createdFacts[j].SupersededByFactID = pgUUID(approved.ID)
						}
					}
					autoApprovedFactIDs = slices.DeleteFunc(autoApprovedFactIDs, func(id uuid.UUID) bool {
						return id == *supersededID
					})
					autoDetail["supersededFactId"] = *supersededID
				}
				if err := audit(ctx, q, actor, "authority_fact.auto_approve", autoDetail); err != nil {
					return err
				}
				fact = approved
				autoApprovedFactIDs = append(autoApprovedFactIDs, approved.ID)
			}

			createdFacts = append(createdFacts, fact)
		}

		// 4. Confirm existing approved facts belonging to this town without changing their values.
		confirmedIDs := make([]uuid.UUID, 0, len(in.ConfirmedFactIDs))
		seenConfirmed := make(map[uuid.UUID]bool, len(in.ConfirmedFactIDs))
		for i, factID := range in.ConfirmedFactIDs {
			if seenConfirmed[factID] {
				continue
			}
			cur, err := q.LockAuthorityFact(ctx, factID)
			if errors.Is(err, pgx.ErrNoRows) {
				return bad(fmt.Sprintf("confirmedFactIds[%d]", i), fmt.Sprintf("Confirmed fact %s was not found.", factID))
			}
			if err != nil {
				return err
			}
			if cur.TownGeoid != town.Geoid {
				return bad(fmt.Sprintf("confirmedFactIds[%d]", i), fmt.Sprintf("Confirmed fact %s does not belong to %s.", factID, town.SuggestedSlug))
			}
			if cur.State != FactStateApproved {
				return bad(fmt.Sprintf("confirmedFactIds[%d]", i), fmt.Sprintf("Confirmed fact %s must be approved (got %s).", factID, cur.State))
			}
			if _, err := q.ConfirmAuthorityFact(ctx, gen.ConfirmAuthorityFactParams{
				ID: cur.ID,
			}); err != nil {
				return err
			}
			seenConfirmed[factID] = true
			confirmedIDs = append(confirmedIDs, factID)
		}

		// 5. Validate notFoundFields against known/proposed field keys.
		notFoundFields := make([]string, 0, len(in.NotFoundFields))
		seenNotFound := make(map[string]bool, len(in.NotFoundFields))
		for i, rawKey := range in.NotFoundFields {
			key := strings.TrimSpace(rawKey)
			if key == "" {
				return bad(fmt.Sprintf("notFoundFields[%d]", i), "Enter a field key.")
			}
			fld, err := lookupField(key)
			if errors.Is(err, pgx.ErrNoRows) {
				return bad(fmt.Sprintf("notFoundFields[%d]", i), fmt.Sprintf("Unknown field key %q.", key))
			}
			if err != nil {
				return err
			}
			if fld.State == FieldStateRejected {
				return bad(fmt.Sprintf("notFoundFields[%d]", i), fmt.Sprintf("Field %q has been rejected.", key))
			}
			if !seenNotFound[fld.Key] {
				seenNotFound[fld.Key] = true
				notFoundFields = append(notFoundFields, fld.Key)
			}
		}

		// 6. Store submission record and write ONE platform_audit_log row (no activity_feed row).
		notFoundJSON, err := json.Marshal(notFoundFields)
		if err != nil {
			return err
		}
		payloadJSON := canonicalJSONObject(in.RawPayload)
		sub, err := q.InsertAuthorityResearchSubmission(ctx, gen.InsertAuthorityResearchSubmissionParams{
			TownGeoid:      town.Geoid,
			ApiKeyID:       pgUUID(actor.KeyID),
			ActorName:      actor.Name,
			FactsProposed:  int32(len(createdFacts)), // #nosec G115 -- request size bounded
			FactsConfirmed: int32(len(confirmedIDs)), // #nosec G115 -- request size bounded
			FieldsProposed: int32(len(createdFields)), // #nosec G115 -- request size bounded
			NotFoundFields: notFoundJSON,
			Notes:          notes,
			Payload:        payloadJSON,
		})
		if err != nil {
			return err
		}

		if err := q.ClearAuthorityResearchState(ctx, town.Geoid); err != nil {
			return err
		}

		if err := audit(ctx, q, actor, "research.submission.create", map[string]any{
			"submissionId":        sub.ID,
			"townGeoid":           town.Geoid,
			"slug":                town.SuggestedSlug,
			"factsProposed":       sub.FactsProposed,
			"factsAutoApproved":   len(autoApprovedFactIDs),
			"autoApprovedFactIds": autoApprovedFactIDs,
			"factsConfirmed":      sub.FactsConfirmed,
			"fieldsProposed":      sub.FieldsProposed,
			"notFoundFieldsCount": len(notFoundFields),
		}); err != nil {
			return err
		}

		out = ResearchSubmissionResult{
			SubmissionID:     sub.ID,
			TownGeoid:        town.Geoid,
			Slug:             town.SuggestedSlug,
			SubmittedAt:      sub.SubmittedAt.Time.UTC(),
			ProposedFacts:    createdFacts,
			ConfirmedFactIDs: confirmedIDs,
			ProposedFields:   createdFields,
			NotFoundFields:   notFoundFields,
		}
		return nil
	})
	return out, err
}

type resolvedAuthority struct {
	slug       string
	townGeoid  *string
	tenantID   *uuid.UUID
	tenantSlug string
}

func resolveAuthorityBySlug(ctx context.Context, q *gen.Queries, slug string) (resolvedAuthority, error) {
	cleanSlug := strings.TrimSpace(slug)
	if cleanSlug == "" {
		return resolvedAuthority{}, ErrTownNotFound
	}
	if row, err := q.GetTenantBySlugOrAlias(ctx, cleanSlug); err == nil {
		t, err := q.GetTenantByID(ctx, row.ID)
		if err != nil {
			return resolvedAuthority{}, err
		}
		tid := t.ID
		return resolvedAuthority{
			slug:       t.Slug,
			townGeoid:  t.TownGeoid,
			tenantID:   &tid,
			tenantSlug: t.Slug,
		}, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return resolvedAuthority{}, err
	}

	town, err := q.GetAuthorityTownBySlug(ctx, cleanSlug)
	if errors.Is(err, pgx.ErrNoRows) {
		return resolvedAuthority{}, ErrTownNotFound
	}
	if err != nil {
		return resolvedAuthority{}, err
	}
	geoid := town.Geoid
	res := resolvedAuthority{
		slug:      town.SuggestedSlug,
		townGeoid: &geoid,
	}
	if town.IsCustomer {
		if mt, err := q.GetAuthorityTenantByTownGeoid(ctx, &geoid); err == nil {
			tid := mt.ID
			res.tenantID = &tid
			res.tenantSlug = mt.Slug
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return resolvedAuthority{}, err
		}
	}
	return res, nil
}

// RequestResearchAgain sets research_requested_at = now() for an Authority, writes a
// platform_audit_log entry, and records an activity_feed entry when an active tenant exists.
func (s *Service) RequestResearchAgain(ctx context.Context, actor Actor, slug string) (AuthorityResearchState, error) {
	var out AuthorityResearchState
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		resolved, err := resolveAuthorityBySlug(ctx, q, slug)
		if err != nil {
			return err
		}
		if resolved.townGeoid == nil {
			return conflict("slug", "Link this Authority to a town before requesting research.")
		}
		geoid := *resolved.townGeoid
		st, err := q.RequestAuthorityResearchAgain(ctx, geoid)
		if err != nil {
			return err
		}

		detail := map[string]any{
			"townGeoid": geoid,
			"slug":      resolved.slug,
		}
		if resolved.tenantSlug != "" {
			detail["tenantSlug"] = resolved.tenantSlug
		}
		detailJSON, err := json.Marshal(detail)
		if err != nil {
			return err
		}
		var tenantParam pgtype.UUID
		if resolved.tenantID != nil {
			tenantParam = pgUUID(*resolved.tenantID)
		}
		if err := q.InsertPlatformAudit(ctx, gen.InsertPlatformAuditParams{
			ActorAdminID: pgUUID(actor.ID),
			ActorEmail:   actor.Name,
			Action:       "authority.research_again",
			TenantID:     tenantParam,
			Detail:       detailJSON,
		}); err != nil {
			return err
		}

		if resolved.tenantID != nil {
			if err := q.SetFeedTenant(ctx, resolved.tenantID.String()); err != nil {
				return err
			}
			linkSlug := resolved.slug
			if resolved.tenantSlug != "" {
				linkSlug = resolved.tenantSlug
			}
			if err := feed.RecordActing(ctx, q, *resolved.tenantID, feed.Event{
				Kind:   "authority.research_requested",
				Link:   "/console/authorities/" + linkSlug,
				Detail: detail,
			}, func(actorName string) string {
				if actorName == feed.SystemName {
					actorName = feed.Or(actor.Name, "A platform admin")
				}
				return actorName + " queued the Authority for research"
			}); err != nil {
				return err
			}
		}

		out = AuthorityResearchState{
			TownGeoid:           &geoid,
			Slug:                resolved.slug,
			SourceChangedAt:     pgTimestampOrNil(st.SourceChangedAt),
			SourceChangeReason:  st.SourceChangeReason,
			ResearchRequestedAt: pgTimestampOrNil(st.ResearchRequestedAt),
		}
		return nil
	})
	return out, err
}

// ListTrackedSources returns the research state and distinct tracked source URLs cited by
// approved facts for one Authority.
func (s *Service) ListTrackedSources(ctx context.Context, slug string) (AuthoritySourcesResult, error) {
	q := s.store.Queries()
	resolved, err := resolveAuthorityBySlug(ctx, q, slug)
	if err != nil {
		return AuthoritySourcesResult{}, err
	}
	res := AuthoritySourcesResult{
		TownGeoid: resolved.townGeoid,
		State: AuthorityResearchState{
			TownGeoid: resolved.townGeoid,
			Slug:      resolved.slug,
		},
		Sources: []TrackedSource{},
	}
	if resolved.townGeoid == nil {
		return res, nil
	}
	geoid := *resolved.townGeoid
	if st, err := q.GetAuthorityResearchState(ctx, geoid); err == nil {
		res.State.SourceChangedAt = pgTimestampOrNil(st.SourceChangedAt)
		res.State.SourceChangeReason = st.SourceChangeReason
		res.State.ResearchRequestedAt = pgTimestampOrNil(st.ResearchRequestedAt)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return AuthoritySourcesResult{}, err
	}

	factRows, err := q.ListApprovedFactSourcesByTown(ctx, geoid)
	if err != nil {
		return AuthoritySourcesResult{}, err
	}
	if len(factRows) == 0 {
		return res, nil
	}

	type agg struct {
		factCount       int64
		lastConfirmedAt *time.Time
	}
	aggByNorm := make(map[string]*agg)
	for _, r := range factRows {
		norm, err := NormalizeSourceURL(r.SourceUrl)
		if err != nil {
			norm = r.SourceUrl
		}
		a, ok := aggByNorm[norm]
		if !ok {
			a = &agg{}
			aggByNorm[norm] = a
		}
		a.factCount += r.FactCount
		if confirmed := pgTimestampOrNil(r.LastConfirmedAt); confirmed != nil {
			if a.lastConfirmedAt == nil || confirmed.After(*a.lastConfirmedAt) {
				a.lastConfirmedAt = confirmed
			}
		}
	}

	normURLs := make([]string, 0, len(aggByNorm))
	for u := range aggByNorm {
		normURLs = append(normURLs, u)
	}
	sort.Strings(normURLs)

	srcRows, err := q.ListAuthoritySourcesByURLs(ctx, normURLs)
	if err != nil {
		return AuthoritySourcesResult{}, err
	}
	srcByURL := make(map[string]gen.AuthoritySource, len(srcRows))
	for _, srow := range srcRows {
		srcByURL[srow.Url] = srow
	}

	for _, u := range normURLs {
		a := aggByNorm[u]
		item := TrackedSource{
			URL:             u,
			FactCount:       a.factCount,
			LastConfirmedAt: a.lastConfirmedAt,
		}
		if srow, ok := srcByURL[u]; ok {
			item.Format = srow.Format
			if srow.ContentType != "" {
				ct := srow.ContentType
				item.ContentType = &ct
			}
			item.LastStatus = srow.LastStatus
			item.LastCheckedAt = pgTimestampOrNil(srow.LastCheckedAt)
			item.LastChangedAt = pgTimestampOrNil(srow.LastChangedAt)
			item.ErrorCount = srow.ErrorCount
			item.LastError = srow.LastError
		}
		res.Sources = append(res.Sources, item)
	}
	return res, nil
}

// OfficialDomainFromURL extracts a normalized lowercase multi-label host without port or
// leading "www." from an http/https URL. Returns "" when raw is invalid or single-label.
func OfficialDomainFromURL(raw string) string {
	host, err := urlHostname(raw)
	if err != nil || !isValidDomainHost(host) {
		return ""
	}
	if strings.HasPrefix(host, "www.") {
		trimmed := strings.TrimPrefix(host, "www.")
		if !isValidDomainHost(trimmed) {
			return ""
		}
		return trimmed
	}
	return host
}

func resolveOfficialDomain(approvedFacts []gen.ListAuthorityFactsByTownRow, townWebsite *string) string {
	for _, f := range approvedFacts {
		if f.FieldKey == "office.official_website" {
			var u string
			if err := json.Unmarshal(f.Value, &u); err == nil {
				if dom := OfficialDomainFromURL(u); dom != "" {
					return dom
				}
			}
		}
	}
	if townWebsite != nil {
		if dom := OfficialDomainFromURL(*townWebsite); dom != "" {
			return dom
		}
	}
	return ""
}

func isValidDomainHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" || net.ParseIP(h) != nil {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return false
	}
	if !strings.Contains(h, ".") {
		return false
	}
	parts := strings.Split(h, ".")
	for _, p := range parts {
		if p == "" {
			return false
		}
	}
	return len(parts) >= 2
}

func validateOfficialWebsiteURL(raw string) error {
	host, err := urlHostname(raw)
	if err != nil || !isValidDomainHost(host) || OfficialDomainFromURL(raw) == "" {
		return bad("value", "Official website must use a multi-label domain name.")
	}
	if isConsumerWebmailDomain(host) {
		return bad("value", "Official website cannot use a consumer webmail domain.")
	}
	if matchesAnyDomain(host, vendorPortalDomains) {
		return bad("value", "Official website cannot use a vendor portal domain.")
	}
	return nil
}

func validateOfficialWebsiteFacts(facts []ResearchProposedFactInput, isBootstrap bool) (string, error) {
	var dom string
	for i, f := range facts {
		if strings.TrimSpace(f.FieldKey) != "office.official_website" {
			continue
		}
		cleanVal, err := ValidateValue("office.official_website", TypeLink, f.Value)
		if err != nil {
			return "", wrapFactError(i, "office.official_website", err)
		}
		var u string
		if err := json.Unmarshal(cleanVal, &u); err != nil {
			return "", wrapFactError(i, "office.official_website", bad("value", "Value must be a URL string."))
		}
		candidate := OfficialDomainFromURL(u)
		if candidate == "" {
			return "", bad(fmt.Sprintf("proposedFacts[%d].value", i), fmt.Sprintf("Fact %d (office.official_website): official website must use a valid multi-label domain.", i+1))
		}
		if dom != "" && dom != candidate {
			return "", bad(fmt.Sprintf("proposedFacts[%d].value", i), fmt.Sprintf("Fact %d (office.official_website): submission proposes conflicting office.official_website domains.", i+1))
		}
		if isBootstrap {
			sourceField := fmt.Sprintf("proposedFacts[%d].sourceUrl", i)
			cleanSource, err := ValidateHTTPURL(sourceField, f.SourceURL)
			if err != nil {
				return "", wrapFactMessage(i, "office.official_website", err)
			}
			sourceHost, err := urlHostname(cleanSource)
			if err != nil || !isValidDomainHost(sourceHost) {
				return "", bad(sourceField, fmt.Sprintf("Fact %d (office.official_website): enter an http or https URL with a valid domain name.", i+1))
			}
			if !hostMatchesDomain(sourceHost, candidate) && !matchesAnyDomain(sourceHost, stateAndFederalDomains) {
				if matchesAnyDomain(sourceHost, vendorPortalDomains) {
					return "", bad(sourceField, fmt.Sprintf("Fact %d (office.official_website): bootstrap sourceUrl host %q cannot be a vendor portal; cite the proposed official domain (%s) or an allowed state/federal domain directly.", i+1, sourceHost, candidate))
				}
				return "", bad(sourceField, fmt.Sprintf("Fact %d (office.official_website): bootstrap sourceUrl host %q must be on the proposed official domain (%s) or an allowed state/federal domain.", i+1, sourceHost, candidate))
			}
		}
		dom = candidate
	}
	return dom, nil
}

// ClassifyAndValidateSource validates sourceUrl, linkedFromUrl, quote, and confidence,
// enforces official/state/vendor_portal domain rules without HTTP fetches, and returns
// the canonical URLs and derived source_kind.
func ClassifyAndValidateSource(factIndex int, fieldKey, officialDomain, sourceURL string, linkedFromURL *string, quote string, confidence *float64) (string, string, *string, string, error) {
	sourceField := fmt.Sprintf("proposedFacts[%d].sourceUrl", factIndex)
	linkedField := fmt.Sprintf("proposedFacts[%d].linkedFromUrl", factIndex)
	quoteField := fmt.Sprintf("proposedFacts[%d].quote", factIndex)
	confField := fmt.Sprintf("proposedFacts[%d].confidence", factIndex)

	cleanURL, err := ValidateHTTPURL(sourceField, sourceURL)
	if err != nil {
		return "", "", nil, "", wrapFactMessage(factIndex, fieldKey, err)
	}

	var cleanLinked *string
	if linkedFromURL != nil {
		trimmed := strings.TrimSpace(*linkedFromURL)
		if trimmed != "" {
			u, err := ValidateHTTPURL(linkedField, trimmed)
			if err != nil {
				return "", "", nil, "", wrapFactMessage(factIndex, fieldKey, err)
			}
			cleanLinked = &u
		}
	}

	cleanQuote := strings.TrimSpace(quote)
	if utf8.RuneCountInString(cleanQuote) > MaxQuoteLength {
		return "", "", nil, "", bad(quoteField, fmt.Sprintf("Fact %d (%s): quote must be at most %d characters.", factIndex+1, fieldKey, MaxQuoteLength))
	}

	if confidence != nil {
		if math.IsNaN(*confidence) || math.IsInf(*confidence, 0) || *confidence < 0 || *confidence > 1 {
			return "", "", nil, "", bad(confField, fmt.Sprintf("Fact %d (%s): confidence must be between 0 and 1.", factIndex+1, fieldKey))
		}
	}

	sourceHost, err := urlHostname(cleanURL)
	if err != nil || sourceHost == "" {
		return "", "", nil, "", bad(sourceField, fmt.Sprintf("Fact %d (%s): enter an http or https URL with a domain name.", factIndex+1, fieldKey))
	}

	if officialDomain != "" && hostMatchesDomain(sourceHost, officialDomain) {
		return cleanURL, SourceOfficial, cleanLinked, cleanQuote, nil
	}
	if matchesAnyDomain(sourceHost, stateAndFederalDomains) {
		return cleanURL, SourceState, cleanLinked, cleanQuote, nil
	}
	if matchesAnyDomain(sourceHost, vendorPortalDomains) {
		if cleanLinked == nil {
			return "", "", nil, "", bad(linkedField, fmt.Sprintf("Fact %d (%s): vendor portal %q requires linkedFromUrl on the official or state domain.", factIndex+1, fieldKey, sourceHost))
		}
		linkedHost, err := urlHostname(*cleanLinked)
		if err != nil || linkedHost == "" {
			return "", "", nil, "", bad(linkedField, fmt.Sprintf("Fact %d (%s): linkedFromUrl must be a valid http or https URL.", factIndex+1, fieldKey))
		}
		if (officialDomain != "" && hostMatchesDomain(linkedHost, officialDomain)) || matchesAnyDomain(linkedHost, stateAndFederalDomains) {
			return cleanURL, SourceVendorPortal, cleanLinked, cleanQuote, nil
		}
		return "", "", nil, "", bad(linkedField, fmt.Sprintf("Fact %d (%s): linkedFromUrl host %q must be on the official town domain or an allowed state/federal domain.", factIndex+1, fieldKey, linkedHost))
	}

	if officialDomain == "" {
		return "", "", nil, "", bad(sourceField, fmt.Sprintf("Fact %d (%s): source host %q is not an allowed state/federal domain and this town has no official website yet (propose office.official_website in bootstrap mode).", factIndex+1, fieldKey, sourceHost))
	}
	return "", "", nil, "", bad(sourceField, fmt.Sprintf("Fact %d (%s): source host %q is not the official domain (%s), an allowed state/federal domain, or an allowlisted vendor portal.", factIndex+1, fieldKey, sourceHost, officialDomain))
}

// ValidateResearchFreeText applies #424 personal-data checks to free-text fields
// (notes, proposed field labels/units, fact quotes, and text values): no display-name emails,
// no person titles or contact prefixes, no personal/consumer emails, and no explicit cell/mobile labels.
func ValidateResearchFreeText(field, raw string) error {
	if err := ValidateOfficeText(field, raw); err != nil {
		return err
	}
	norm := normalizeUnicodeSpaces(raw)
	if notesMobileRe.MatchString(norm) {
		return bad(field, "Remove mobile, cell, or SMS phone labels and personal contact numbers.")
	}
	for _, match := range embeddedEmailRe.FindAllString(norm, -1) {
		cleaned := strings.TrimRight(match, ".,;:!?)")
		if _, err := ValidateOfficeEmail(cleaned); err != nil {
			var r *Refusal
			if errors.As(err, &r) {
				return bad(field, r.Message)
			}
			return err
		}
	}
	return nil
}

func validateResearchFactValue(factIndex int, fld gen.AuthorityField, raw json.RawMessage) (json.RawMessage, error) {
	// Enforce office-level personal-data protections on all email and phone fields in research
	// submissions, even when a custom field is outside the office.* group.
	keyForRules := fld.Key
	if (fld.ValueType == TypeEmail || fld.ValueType == TypePhone) && !strings.HasPrefix(keyForRules, "office.") {
		keyForRules = "office." + fld.ValueType
	}
	cleanVal, err := ValidateValue(keyForRules, fld.ValueType, raw)
	if err != nil {
		return nil, wrapFactError(factIndex, fld.Key, err)
	}
	if fld.ValueType == TypeText {
		var s string
		if err := json.Unmarshal(cleanVal, &s); err == nil {
			if err := ValidateResearchFreeText(fmt.Sprintf("proposedFacts[%d].value", factIndex), s); err != nil {
				return nil, wrapFactMessage(factIndex, fld.Key, err)
			}
		}
	}
	return cleanVal, nil
}

func urlHostname(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), "."), nil
}

func hostMatchesDomain(host, domain string) bool {
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	d := strings.TrimSuffix(strings.ToLower(domain), ".")
	if h == "" || d == "" {
		return false
	}
	return h == d || strings.HasSuffix(h, "."+d)
}

func matchesAnyDomain(host string, domains []string) bool {
	for _, d := range domains {
		if hostMatchesDomain(host, d) {
			return true
		}
	}
	return false
}

func prefixFieldError(prefix string, err error) error {
	var r *Refusal
	if !errors.As(err, &r) {
		return err
	}
	field := prefix
	if r.Field != "" {
		field = prefix + "." + r.Field
	}
	return &Refusal{Status: r.Status, Field: field, Message: r.Message}
}

func wrapFactError(factIndex int, fieldKey string, err error) error {
	var r *Refusal
	if !errors.As(err, &r) {
		return err
	}
	field := fmt.Sprintf("proposedFacts[%d]", factIndex)
	if r.Field != "" {
		field = fmt.Sprintf("proposedFacts[%d].%s", factIndex, r.Field)
	}
	return &Refusal{
		Status:  r.Status,
		Field:   field,
		Message: fmt.Sprintf("Fact %d (%s): %s", factIndex+1, fieldKey, r.Message),
	}
}

func wrapFactMessage(factIndex int, fieldKey string, err error) error {
	var r *Refusal
	if !errors.As(err, &r) {
		return err
	}
	prefix := fmt.Sprintf("Fact %d (%s):", factIndex+1, fieldKey)
	if strings.HasPrefix(r.Message, prefix) {
		return r
	}
	return &Refusal{
		Status:  r.Status,
		Field:   r.Field,
		Message: prefix + " " + r.Message,
	}
}

func canonicalJSONObject(raw json.RawMessage) []byte {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return []byte("{}")
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil || obj == nil {
		return []byte("{}")
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return []byte("{}")
	}
	return b
}
