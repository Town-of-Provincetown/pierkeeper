package authorityfacts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// Authority research status values in priority order (#427).
const (
	ResearchStatusNeedsReview   = "needs_review"
	ResearchStatusSourceChanged = "source_changed"
	ResearchStatusQueued        = "queued"
	ResearchStatusUpToDate      = "up_to_date"
	ResearchStatusNotResearched = "not_researched"
)

// ResearchSettingsResult represents the singleton platform auto-approve settings.
type ResearchSettingsResult struct {
	AutoApproveEnabled   bool
	AutoApproveThreshold float64
	UpdatedAt            time.Time
	UpdatedByEmail       *string
}

// ConsoleAuthorityInfo summarizes the Authority header for the Console workspace.
type ConsoleAuthorityInfo struct {
	Name             string
	Slug             string
	Active           bool
	IsCustomer       bool
	TenantID         *uuid.UUID
	PrimaryColor     *string
	LogoURL          *string
	TownGeoid        *string
	TownName         *string
	State            *string
	CensusKind       *string
	Coastal          bool
	Hidden           bool
	Website          *string
	OfficialDomain      *string
	Tier                string
	TransactionFeeCents int32
	Features            tenancy.Features
	ResearchStatus      string
	NeedsReviewCount int32
	LastResearchedAt *time.Time
	ResearchState    *AuthorityResearchState
}

// ConsoleFactWithMeta pairs a town fact row with optional replaced-fact summary.
type ConsoleFactWithMeta struct {
	Row          gen.ListAuthorityFactsByTownRow
	ReplacesFact *gen.ListAuthorityFactsByTownRow
}

// ConsoleWorkspaceResult holds everything rendered by the Console Authority workspace.
type ConsoleWorkspaceResult struct {
	Authority      ConsoleAuthorityInfo
	Tenant         *gen.Tenant
	Logo           AuthorityLogoStateResult
	ApprovedFacts  []ConsoleFactWithMeta
	ProposedFacts  []ConsoleFactWithMeta
	Fields         []gen.AuthorityField
	ProposedFields []gen.AuthorityField
	Settings       ResearchSettingsResult
	AuditLog       []gen.PlatformAuditLog
}

// ManualAddFactInput manually adds and publishes an approved fact.
type ManualAddFactInput struct {
	FieldKey      string
	Value         json.RawMessage
	Qualifiers    json.RawMessage
	SourceURL     string
	SourceKind    *string
	LinkedFromURL *string
	Quote         string
}

// EditApprovedFactInput edits an approved fact in place.
type EditApprovedFactInput struct {
	Value         json.RawMessage
	Qualifiers    json.RawMessage
	SourceURL     *string
	SourceKind    *string
	LinkedFromURL *string
	HasLinkedFrom bool
	Quote         *string
}

// DecideFactInput approves, edits and approves, or rejects/unpublishes a fact.
type DecideFactInput struct {
	Decision        string
	Value           json.RawMessage
	Qualifiers      json.RawMessage
	SourceURL       *string
	SourceKind      *string
	LinkedFromURL   *string
	HasLinkedFrom   bool
	Quote           *string
	RejectionReason *string
}

// BulkApproveResult reports facts approved by a bulk-approve pass.
type BulkApproveResult struct {
	ApprovedCount   int32
	ApprovedFactIDs []uuid.UUID
}

// ComputeResearchStatus returns the Authority's research status and pending review count
// using the #427 priority order: Needs review > Source changed > Queued > Up to date > Not researched.
func ComputeResearchStatus(
	proposedFactsCount, proposedFieldsCount int32,
	sourceChangedAt, researchRequestedAt, lastResearchedAt *time.Time,
) (string, int32) {
	needsReview := proposedFactsCount + proposedFieldsCount
	if needsReview > 0 {
		return ResearchStatusNeedsReview, needsReview
	}
	if sourceChangedAt != nil {
		return ResearchStatusSourceChanged, 0
	}
	if researchRequestedAt != nil {
		return ResearchStatusQueued, 0
	}
	if lastResearchedAt != nil {
		return ResearchStatusUpToDate, 0
	}
	return ResearchStatusNotResearched, 0
}

type resolvedConsoleAuthority struct {
	slug       string
	tenant     *gen.Tenant
	tenantID   *uuid.UUID
	tenantSlug string
	town       *gen.GetAuthorityTownByGeoidRow
	townGeoid  *string
}

func resolveConsoleAuthority(ctx context.Context, q *gen.Queries, slug string) (resolvedConsoleAuthority, error) {
	cleanSlug := strings.TrimSpace(slug)
	if cleanSlug == "" {
		return resolvedConsoleAuthority{}, ErrTownNotFound
	}

	if row, err := q.GetTenantBySlugOrAlias(ctx, cleanSlug); err == nil {
		t, err := q.GetTenantByID(ctx, row.ID)
		if err != nil {
			return resolvedConsoleAuthority{}, err
		}
		tid := t.ID
		res := resolvedConsoleAuthority{
			slug:       t.Slug,
			tenant:     &t,
			tenantID:   &tid,
			tenantSlug: t.Slug,
			townGeoid:  t.TownGeoid,
		}
		if t.TownGeoid != nil {
			town, err := q.GetAuthorityTownByGeoid(ctx, *t.TownGeoid)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return resolvedConsoleAuthority{}, err
			}
			if err == nil {
				res.town = &town
			}
		}
		return res, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return resolvedConsoleAuthority{}, err
	}

	townBySlug, err := q.GetAuthorityTownBySlug(ctx, cleanSlug)
	if errors.Is(err, pgx.ErrNoRows) {
		return resolvedConsoleAuthority{}, ErrTownNotFound
	}
	if err != nil {
		return resolvedConsoleAuthority{}, err
	}
	geoid := townBySlug.Geoid
	town := gen.GetAuthorityTownByGeoidRow(townBySlug)
	res := resolvedConsoleAuthority{
		slug:      town.SuggestedSlug,
		town:      &town,
		townGeoid: &geoid,
	}
	if town.IsCustomer {
		if mt, err := q.GetAuthorityTenantByTownGeoid(ctx, &geoid); err == nil {
			t, err := q.GetTenantByID(ctx, mt.ID)
			if err != nil {
				return resolvedConsoleAuthority{}, err
			}
			tid := t.ID
			res.tenant = &t
			res.tenantID = &tid
			res.tenantSlug = t.Slug
			res.slug = t.Slug
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return resolvedConsoleAuthority{}, err
		}
	}
	return res, nil
}

// GetResearchSettings reads the singleton platform auto-approve settings.
func (s *Service) GetResearchSettings(ctx context.Context) (ResearchSettingsResult, error) {
	row, err := s.store.Queries().GetResearchSettings(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return ResearchSettingsResult{
			AutoApproveEnabled:   false,
			AutoApproveThreshold: 0.9,
			UpdatedAt:            time.Now().UTC(),
		}, nil
	}
	if err != nil {
		return ResearchSettingsResult{}, err
	}
	return ResearchSettingsResult{
		AutoApproveEnabled:   row.AutoApproveEnabled,
		AutoApproveThreshold: row.AutoApproveThreshold,
		UpdatedAt:            row.UpdatedAt.Time.UTC(),
		UpdatedByEmail:       row.UpdatedByEmail,
	}, nil
}

// UpdateResearchSettings updates the singleton platform auto-approve settings and records an audit entry.
func (s *Service) UpdateResearchSettings(ctx context.Context, actor Actor, enabled bool, threshold float64) (ResearchSettingsResult, error) {
	if math.IsNaN(threshold) || math.IsInf(threshold, 0) || threshold < 0 || threshold > 1 {
		return ResearchSettingsResult{}, bad("autoApproveThreshold", "Confidence threshold must be between 0 and 1.")
	}
	rounded := math.Round(threshold*1000) / 1000

	var out ResearchSettingsResult
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		row, err := q.UpsertResearchSettings(ctx, gen.UpsertResearchSettingsParams{
			AutoApproveEnabled:    enabled,
			Column2:               rounded,
			UpdatedByIdentityID: pgUUID(actor.ID),
		})
		if err != nil {
			return err
		}
		if err := audit(ctx, q, actor, "research.settings.update", map[string]any{
			"autoApproveEnabled":   row.AutoApproveEnabled,
			"autoApproveThreshold": row.AutoApproveThreshold,
		}); err != nil {
			return err
		}
		var byEmail *string
		if actor.Name != "" {
			e := actor.Name
			byEmail = &e
		}
		out = ResearchSettingsResult{
			AutoApproveEnabled:   row.AutoApproveEnabled,
			AutoApproveThreshold: row.AutoApproveThreshold,
			UpdatedAt:            row.UpdatedAt.Time.UTC(),
			UpdatedByEmail:       byEmail,
		}
		return nil
	})
	return out, err
}

// GetConsoleWorkspace loads the unified Authority review workspace for any active or non-customer Authority.
func (s *Service) GetConsoleWorkspace(ctx context.Context, slug string) (ConsoleWorkspaceResult, error) {
	q := s.store.Queries()
	resolved, err := resolveConsoleAuthority(ctx, q, slug)
	if err != nil {
		return ConsoleWorkspaceResult{}, err
	}

	fields, err := q.ListAuthorityFields(ctx, gen.ListAuthorityFieldsParams{})
	if err != nil {
		return ConsoleWorkspaceResult{}, err
	}
	proposedFields := make([]gen.AuthorityField, 0)
	for _, fld := range fields {
		if fld.State == FieldStateProposed {
			proposedFields = append(proposedFields, fld)
		}
	}

	settings, err := s.GetResearchSettings(ctx)
	if err != nil {
		return ConsoleWorkspaceResult{}, err
	}

	var approvedRows, proposedRows []gen.ListAuthorityFactsByTownRow
	var proposedFieldsForTown int32
	var researchState *AuthorityResearchState
	var sourceChangedAt, researchRequestedAt, lastResearchedAt *time.Time
	var officialDomain *string

	if resolved.townGeoid != nil {
		geoid := *resolved.townGeoid
		approvedState := FactStateApproved
		approvedRows, err = q.ListAuthorityFactsByTown(ctx, gen.ListAuthorityFactsByTownParams{
			TownGeoid: geoid,
			State:     &approvedState,
		})
		if err != nil {
			return ConsoleWorkspaceResult{}, err
		}
		proposedState := FactStateProposed
		proposedRows, err = q.ListAuthorityFactsByTown(ctx, gen.ListAuthorityFactsByTownParams{
			TownGeoid: geoid,
			State:     &proposedState,
		})
		if err != nil {
			return ConsoleWorkspaceResult{}, err
		}
		proposedFieldsForTown, err = q.CountProposedFieldsForTown(ctx, geoid)
		if err != nil {
			return ConsoleWorkspaceResult{}, err
		}
		if st, err := q.GetAuthorityResearchState(ctx, geoid); err == nil {
			sourceChangedAt = pgTimestampOrNil(st.SourceChangedAt)
			researchRequestedAt = pgTimestampOrNil(st.ResearchRequestedAt)
			researchState = &AuthorityResearchState{
				TownGeoid:           &geoid,
				Slug:                resolved.slug,
				SourceChangedAt:     sourceChangedAt,
				SourceChangeReason:  st.SourceChangeReason,
				ResearchRequestedAt: researchRequestedAt,
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return ConsoleWorkspaceResult{}, err
		} else {
			researchState = &AuthorityResearchState{
				TownGeoid: &geoid,
				Slug:      resolved.slug,
			}
		}
		var website *string
		if resolved.town != nil {
			website = resolved.town.Website
			lastResearchedAt = pgTimestampOrNil(resolved.town.LastResearchedAt)
		}
		if dom := resolveOfficialDomain(approvedRows, website); dom != "" {
			officialDomain = &dom
		}
	}

	approvedBySlot := make(map[string]gen.ListAuthorityFactsByTownRow, len(approvedRows))
	approvedOut := make([]ConsoleFactWithMeta, 0, len(approvedRows))
	for _, r := range approvedRows {
		approvedBySlot[r.FieldKey+"|"+r.QualifierKey] = r
		approvedOut = append(approvedOut, ConsoleFactWithMeta{Row: r})
	}
	proposedOut := make([]ConsoleFactWithMeta, 0, len(proposedRows))
	for _, r := range proposedRows {
		item := ConsoleFactWithMeta{Row: r}
		if prior, ok := approvedBySlot[r.FieldKey+"|"+r.QualifierKey]; ok {
			p := prior
			item.ReplacesFact = &p
		}
		proposedOut = append(proposedOut, item)
	}

	status, needsReview := ComputeResearchStatus(
		int32(len(proposedRows)), // #nosec G115 -- town facts bounded
		proposedFieldsForTown,
		sourceChangedAt,
		researchRequestedAt,
		lastResearchedAt,
	)

	header := ConsoleAuthorityInfo{
		Slug:                resolved.slug,
		Active:              resolved.tenant != nil,
		IsCustomer:          resolved.tenant != nil,
		TenantID:            resolved.tenantID,
		TownGeoid:           resolved.townGeoid,
		OfficialDomain:      officialDomain,
		Tier:                tenancy.TierFree,
		TransactionFeeCents: tenancy.DefaultTransactionFeeCents,
		Features:            tenancy.DefaultListedFeatures(),
		ResearchStatus:      status,
		NeedsReviewCount:    needsReview,
		LastResearchedAt:    lastResearchedAt,
		ResearchState:       researchState,
	}
	if resolved.tenant != nil {
		header.Name = resolved.tenant.Name
		c := resolved.tenant.PrimaryColor
		header.PrimaryColor = &c
		if resolved.tenant.Tier != "" {
			header.Tier = resolved.tenant.Tier
		}
		header.TransactionFeeCents = resolved.tenant.TransactionFeeCents
		header.Features = tenancy.ParseFeatures(resolved.tenant.Features)
	}
	if resolved.town != nil {
		if header.Name == "" {
			header.Name = resolved.town.Name
		}
		tn := resolved.town.Name
		ts := resolved.town.State
		ck := resolved.town.CensusKind
		header.TownName = &tn
		header.State = &ts
		header.CensusKind = &ck
		header.Coastal = resolved.town.Coastal
		header.Hidden = resolved.town.Hidden
		header.Website = resolved.town.Website
	}

	var tenantParam pgtype.UUID
	if resolved.tenantID != nil {
		tenantParam = pgUUID(*resolved.tenantID)
	}
	auditSlug := resolved.slug
	auditRows, err := q.ListAuthorityAuditLog(ctx, gen.ListAuthorityAuditLogParams{
		TenantID:  tenantParam,
		TownGeoid: resolved.townGeoid,
		Slug:      &auditSlug,
	})
	if err != nil {
		return ConsoleWorkspaceResult{}, err
	}

	var logoState AuthorityLogoStateResult
	if resolved.townGeoid != nil {
		logoState, err = loadLogoState(ctx, q, resolved.slug, *resolved.townGeoid)
		if err != nil {
			return ConsoleWorkspaceResult{}, err
		}
		if logoState.Approved != nil {
			u := logoState.Approved.PublicURL
			if resolved.town != nil && resolved.town.Hidden && resolved.tenant == nil {
				u = logoState.Approved.PreviewURL
			}
			header.LogoURL = &u
		}
	}

	return ConsoleWorkspaceResult{
		Authority:      header,
		Tenant:         resolved.tenant,
		Logo:           logoState,
		ApprovedFacts:  approvedOut,
		ProposedFacts:  proposedOut,
		Fields:         fields,
		ProposedFields: proposedFields,
		Settings:       settings,
		AuditLog:       auditRows,
	}, nil
}

// ManualAddFact validates and immediately publishes a manually entered fact as approved.
func (s *Service) ManualAddFact(ctx context.Context, actor Actor, slug string, in ManualAddFactInput) (gen.GetAuthorityFactRow, error) {
	fieldKey := strings.TrimSpace(in.FieldKey)
	if fieldKey == "" {
		return gen.GetAuthorityFactRow{}, bad("fieldKey", "Choose a field.")
	}
	qual, qualJSON, qualKey, err := ParseAndCanonicalizeQualifiers(in.Qualifiers)
	if err != nil {
		return gen.GetAuthorityFactRow{}, err
	}
	if qual.Location != "" {
		if err := ValidateResearchFreeText("qualifiers", qual.Location); err != nil {
			return gen.GetAuthorityFactRow{}, err
		}
	}
	cleanURL, sourceKind, cleanLinked, cleanQuote, err := validateConsoleSource(in.SourceURL, in.SourceKind, in.LinkedFromURL, in.Quote)
	if err != nil {
		return gen.GetAuthorityFactRow{}, err
	}

	var factID uuid.UUID
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		resolved, err := resolveConsoleAuthority(ctx, q, slug)
		if err != nil {
			return err
		}
		if resolved.townGeoid == nil {
			return conflict("slug", "Link this Authority to a town before adding facts.")
		}
		geoid := *resolved.townGeoid

		fld, err := q.LockAuthorityField(ctx, fieldKey)
		if errors.Is(err, pgx.ErrNoRows) {
			return bad("fieldKey", "Choose an existing field.")
		}
		if err != nil {
			return err
		}
		if fld.State != FieldStateApproved {
			return bad("fieldKey", "Approve this field before adding facts to it.")
		}

		cleanVal, err := validateConsoleFactValue(fld, in.Value)
		if err != nil {
			return err
		}

		now := time.Now().UTC()
		fact, err := q.InsertAuthorityFact(ctx, gen.InsertAuthorityFactParams{
			TownGeoid:          geoid,
			FieldKey:           fld.Key,
			Value:              cleanVal,
			Qualifiers:         qualJSON,
			QualifierKey:       qualKey,
			DisplayOrder:       0,
			SourceUrl:          cleanURL,
			SourceKind:         sourceKind,
			LinkedFromUrl:      cleanLinked,
			Quote:              cleanQuote,
			ReadAt:             pgtype.Timestamptz{Time: now, Valid: true},
			LastConfirmedAt:    pgtype.Timestamptz{Time: now, Valid: true},
			State:              FactStateProposed,
			AutoApproved:       false,
			EditedByReviewer:   false,
			ProposerIdentityID: pgUUID(actor.ID),
			ProposerName:       actor.Name,
		})
		if err != nil {
			return err
		}

		if err := q.LockAuthorityFactSlot(ctx, gen.LockAuthorityFactSlotParams{
			TownGeoid:    geoid,
			FieldKey:     fld.Key,
			QualifierKey: qualKey,
		}); err != nil {
			return err
		}
		var supersededID *uuid.UUID
		prior, err := q.LockApprovedAuthorityFactInSlot(ctx, gen.LockApprovedAuthorityFactInSlotParams{
			TownGeoid:    geoid,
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
			DisplayOrder:       0,
			SourceUrl:          cleanURL,
			SourceKind:         sourceKind,
			LinkedFromUrl:      cleanLinked,
			Quote:              cleanQuote,
			AutoApproved:       false,
			EditedByReviewer:   false,
			ReviewerIdentityID: pgUUID(actor.ID),
			ReviewerName:       actor.Name,
		})
		if err != nil {
			return err
		}

		detail := map[string]any{
			"factId":       approved.ID,
			"townGeoid":    geoid,
			"slug":         resolved.slug,
			"fieldKey":     approved.FieldKey,
			"qualifierKey": approved.QualifierKey,
		}
		if supersededID != nil {
			detail["supersededFactId"] = *supersededID
		}
		if err := auditConsoleMutation(ctx, q, actor, resolved, "authority_fact.add", "authority.fact_approved",
			fmt.Sprintf("added %s on the town sheet", fld.Label), detail); err != nil {
			return err
		}
		factID = approved.ID
		return nil
	})
	if err != nil {
		return gen.GetAuthorityFactRow{}, err
	}
	return s.GetFact(ctx, factID)
}

// EditApprovedFact edits an approved fact in place (validating values, URLs, and personal-data rules).
func (s *Service) EditApprovedFact(ctx context.Context, actor Actor, slug string, factID uuid.UUID, in EditApprovedFactInput) (gen.GetAuthorityFactRow, error) {
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		resolved, err := resolveConsoleAuthority(ctx, q, slug)
		if err != nil {
			return err
		}
		if resolved.townGeoid == nil {
			return conflict("slug", "Link this Authority to a town first.")
		}
		geoid := *resolved.townGeoid

		cur, err := q.LockAuthorityFact(ctx, factID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && cur.TownGeoid != geoid) {
			return ErrFactNotFound
		}
		if err != nil {
			return err
		}
		if cur.State != FactStateApproved {
			return conflict("state", "Only approved facts can be edited in place.")
		}
		fld, err := q.LockAuthorityField(ctx, cur.FieldKey)
		if err != nil {
			return err
		}

		rawVal := json.RawMessage(cur.Value)
		if len(bytes.TrimSpace(in.Value)) > 0 {
			rawVal = in.Value
		}
		cleanVal, err := validateConsoleFactValue(fld, rawVal)
		if err != nil {
			return err
		}

		qualJSON := cur.Qualifiers
		qualKey := cur.QualifierKey
		if len(bytes.TrimSpace(in.Qualifiers)) > 0 {
			qual, nextQualJSON, nextQualKey, err := ParseAndCanonicalizeQualifiers(in.Qualifiers)
			if err != nil {
				return err
			}
			if qual.Location != "" {
				if err := ValidateResearchFreeText("qualifiers", qual.Location); err != nil {
					return err
				}
			}
			qualJSON = nextQualJSON
			qualKey = nextQualKey
		}

		sourceURL := cur.SourceUrl
		if in.SourceURL != nil {
			sourceURL = *in.SourceURL
		}
		sourceKind := &cur.SourceKind
		if in.SourceKind != nil {
			sourceKind = in.SourceKind
		}
		linkedFrom := cur.LinkedFromUrl
		if in.HasLinkedFrom {
			linkedFrom = in.LinkedFromURL
		}
		quote := cur.Quote
		if in.Quote != nil {
			quote = *in.Quote
		}
		cleanURL, cleanKind, cleanLinked, cleanQuote, err := validateConsoleSource(sourceURL, sourceKind, linkedFrom, quote)
		if err != nil {
			return err
		}

		if err := q.LockAuthorityFactSlot(ctx, gen.LockAuthorityFactSlotParams{
			TownGeoid:    geoid,
			FieldKey:     cur.FieldKey,
			QualifierKey: qualKey,
		}); err != nil {
			return err
		}
		var supersededID *uuid.UUID
		prior, err := q.LockApprovedAuthorityFactInSlot(ctx, gen.LockApprovedAuthorityFactInSlotParams{
			TownGeoid:    geoid,
			FieldKey:     cur.FieldKey,
			QualifierKey: qualKey,
		})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil && prior.ID != cur.ID {
			if _, err := q.SupersedeAuthorityFact(ctx, gen.SupersedeAuthorityFactParams{
				ID:                 prior.ID,
				SupersededByFactID: pgUUID(cur.ID),
			}); err != nil {
				return err
			}
			pid := prior.ID
			supersededID = &pid
		}

		updated, err := q.UpdateApprovedAuthorityFact(ctx, gen.UpdateApprovedAuthorityFactParams{
			ID:                 cur.ID,
			Value:              cleanVal,
			Qualifiers:         qualJSON,
			QualifierKey:       qualKey,
			SourceUrl:          cleanURL,
			SourceKind:         cleanKind,
			LinkedFromUrl:      cleanLinked,
			Quote:              cleanQuote,
			ReviewerIdentityID: pgUUID(actor.ID),
			ReviewerName:       actor.Name,
		})
		if err != nil {
			return err
		}

		detail := map[string]any{
			"factId":       updated.ID,
			"townGeoid":    geoid,
			"slug":         resolved.slug,
			"fieldKey":     updated.FieldKey,
			"qualifierKey": updated.QualifierKey,
		}
		if supersededID != nil {
			detail["supersededFactId"] = *supersededID
		}
		return auditConsoleMutation(ctx, q, actor, resolved, "authority_fact.edit", "authority.fact_edited",
			fmt.Sprintf("edited %s on the town sheet", fld.Label), detail)
	})
	if err != nil {
		return gen.GetAuthorityFactRow{}, err
	}
	return s.GetFact(ctx, factID)
}

// ReorderApprovedFacts sets display_order across approved facts within one group.
func (s *Service) ReorderApprovedFacts(ctx context.Context, actor Actor, slug, groupKey string, factIDs []uuid.UUID) ([]gen.ListAuthorityFactsByTownRow, error) {
	cleanGroup := strings.TrimSpace(groupKey)
	if !slices.Contains(GroupKeys, cleanGroup) {
		return nil, bad("groupKey", "Choose a valid field group.")
	}
	if len(factIDs) == 0 {
		return nil, bad("factIds", "Provide at least one fact id to reorder.")
	}
	seen := make(map[uuid.UUID]bool, len(factIDs))
	for _, id := range factIDs {
		if seen[id] {
			return nil, bad("factIds", "Duplicate fact id in reorder request.")
		}
		seen[id] = true
	}

	var out []gen.ListAuthorityFactsByTownRow
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		resolved, err := resolveConsoleAuthority(ctx, q, slug)
		if err != nil {
			return err
		}
		if resolved.townGeoid == nil {
			return conflict("slug", "Link this Authority to a town first.")
		}
		geoid := *resolved.townGeoid

		for i, id := range factIDs {
			row, err := q.GetAuthorityFact(ctx, id)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.TownGeoid != geoid) {
				return bad("factIds", "Each fact must belong to this Authority.")
			}
			if err != nil {
				return err
			}
			if row.State != FactStateApproved {
				return bad("factIds", "Only approved facts can be reordered.")
			}
			if row.GroupKey != cleanGroup {
				return bad("factIds", fmt.Sprintf("Facts must belong to group %q.", cleanGroup))
			}
			if _, err := q.UpdateAuthorityFactDisplayOrder(ctx, gen.UpdateAuthorityFactDisplayOrderParams{
				ID:           id,
				DisplayOrder: int32(i), // #nosec G115 -- fact count per group bounded
			}); err != nil {
				return err
			}
		}

		idStrings := make([]string, len(factIDs))
		for i, id := range factIDs {
			idStrings[i] = id.String()
		}
		if err := auditConsoleMutation(ctx, q, actor, resolved, "authority_fact.reorder", "authority.fact_edited",
			fmt.Sprintf("reordered %s facts on the town sheet", cleanGroup), map[string]any{
				"townGeoid": geoid,
				"slug":      resolved.slug,
				"groupKey":  cleanGroup,
				"factIds":   idStrings,
			}); err != nil {
			return err
		}

		approvedState := FactStateApproved
		out, err = q.ListAuthorityFactsByTown(ctx, gen.ListAuthorityFactsByTownParams{
			TownGeoid: geoid,
			State:     &approvedState,
			GroupKey:  &cleanGroup,
		})
		return err
	})
	return out, err
}

// DecideFact approves, edits and approves, or rejects/unpublishes a fact for an Authority.
func (s *Service) DecideFact(ctx context.Context, actor Actor, slug string, factID uuid.UUID, in DecideFactInput) (gen.GetAuthorityFactRow, error) {
	decision := strings.TrimSpace(in.Decision)
	if decision != "approve" && decision != "edit_and_approve" && decision != "reject" {
		return gen.GetAuthorityFactRow{}, bad("decision", "Choose approve, edit_and_approve, or reject.")
	}

	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		resolved, err := resolveConsoleAuthority(ctx, q, slug)
		if err != nil {
			return err
		}
		if resolved.townGeoid == nil {
			return conflict("slug", "Link this Authority to a town first.")
		}
		geoid := *resolved.townGeoid

		cur, err := q.LockAuthorityFact(ctx, factID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && cur.TownGeoid != geoid) {
			return ErrFactNotFound
		}
		if err != nil {
			return err
		}
		fld, err := q.LockAuthorityField(ctx, cur.FieldKey)
		if err != nil {
			return err
		}

		if decision == "reject" {
			if !CanTransitionFactState(cur.State, FactStateRejected) {
				return conflict("decision", "This fact can no longer be rejected.")
			}
			cleanReason := trimPtr(in.RejectionReason)
			rejected, err := q.RejectAuthorityFact(ctx, gen.RejectAuthorityFactParams{
				ID:                 cur.ID,
				RejectionReason:    cleanReason,
				ReviewerIdentityID: pgUUID(actor.ID),
				ReviewerName:       actor.Name,
			})
			if err != nil {
				return err
			}
			auditAction := "authority_fact.reject"
			feedSummary := fmt.Sprintf("rejected %s suggestion", fld.Label)
			if cur.State == FactStateApproved {
				auditAction = "authority_fact.remove"
				feedSummary = fmt.Sprintf("removed %s from the town sheet", fld.Label)
			}
			return auditConsoleMutation(ctx, q, actor, resolved, auditAction, "authority.fact_removed", feedSummary, map[string]any{
				"factId":    rejected.ID,
				"townGeoid": geoid,
				"slug":      resolved.slug,
				"fieldKey":  rejected.FieldKey,
				"from":      cur.State,
				"to":        rejected.State,
				"reason":    cleanReason,
			})
		}

		// approve or edit_and_approve
		if !CanTransitionFactState(cur.State, FactStateApproved) {
			return conflict("decision", "Only proposed facts can be approved.")
		}
		if fld.State != FieldStateApproved {
			return bad("fieldKey", "Approve the field before approving facts on it.")
		}

		edited := decision == "edit_and_approve"
		rawVal := json.RawMessage(cur.Value)
		if len(bytes.TrimSpace(in.Value)) > 0 {
			rawVal = in.Value
		}
		cleanVal, err := validateConsoleFactValue(fld, rawVal)
		if err != nil {
			return err
		}
		if len(bytes.TrimSpace(in.Value)) > 0 && !jsonEqual(cleanVal, cur.Value) {
			edited = true
		}

		qualJSON := cur.Qualifiers
		qualKey := cur.QualifierKey
		if len(bytes.TrimSpace(in.Qualifiers)) > 0 {
			qual, nextQualJSON, nextQualKey, err := ParseAndCanonicalizeQualifiers(in.Qualifiers)
			if err != nil {
				return err
			}
			if qual.Location != "" {
				if err := ValidateResearchFreeText("qualifiers", qual.Location); err != nil {
					return err
				}
			}
			if nextQualKey != cur.QualifierKey || !jsonEqual(nextQualJSON, cur.Qualifiers) {
				edited = true
			}
			qualJSON = nextQualJSON
			qualKey = nextQualKey
		}

		sourceURL := cur.SourceUrl
		if in.SourceURL != nil && *in.SourceURL != cur.SourceUrl {
			sourceURL = *in.SourceURL
			edited = true
		}
		sourceKind := &cur.SourceKind
		if in.SourceKind != nil && *in.SourceKind != cur.SourceKind {
			sourceKind = in.SourceKind
			edited = true
		}
		linkedFrom := cur.LinkedFromUrl
		if in.HasLinkedFrom {
			if trimPtr(in.LinkedFromURL) != trimPtr(cur.LinkedFromUrl) {
				edited = true
			}
			linkedFrom = in.LinkedFromURL
		}
		quote := cur.Quote
		if in.Quote != nil && *in.Quote != cur.Quote {
			quote = *in.Quote
			edited = true
		}
		cleanURL, cleanKind, cleanLinked, cleanQuote, err := validateConsoleSource(sourceURL, sourceKind, linkedFrom, quote)
		if err != nil {
			return err
		}

		if err := q.LockAuthorityFactSlot(ctx, gen.LockAuthorityFactSlotParams{
			TownGeoid:    geoid,
			FieldKey:     cur.FieldKey,
			QualifierKey: qualKey,
		}); err != nil {
			return err
		}
		var supersededID *uuid.UUID
		prior, err := q.LockApprovedAuthorityFactInSlot(ctx, gen.LockApprovedAuthorityFactInSlotParams{
			TownGeoid:    geoid,
			FieldKey:     cur.FieldKey,
			QualifierKey: qualKey,
		})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil && prior.ID != cur.ID {
			if _, err := q.SupersedeAuthorityFact(ctx, gen.SupersedeAuthorityFactParams{
				ID:                 prior.ID,
				SupersededByFactID: pgUUID(cur.ID),
			}); err != nil {
				return err
			}
			pid := prior.ID
			supersededID = &pid
		}

		approved, err := q.ApproveAuthorityFact(ctx, gen.ApproveAuthorityFactParams{
			ID:                 cur.ID,
			Value:              cleanVal,
			Qualifiers:         qualJSON,
			QualifierKey:       qualKey,
			DisplayOrder:       cur.DisplayOrder,
			SourceUrl:          cleanURL,
			SourceKind:         cleanKind,
			LinkedFromUrl:      cleanLinked,
			Quote:              cleanQuote,
			Confidence:         cur.Confidence,
			AutoApproved:       false,
			EditedByReviewer:   edited,
			ReviewerIdentityID: pgUUID(actor.ID),
			ReviewerName:       actor.Name,
		})
		if err != nil {
			return err
		}

		detail := map[string]any{
			"factId":           approved.ID,
			"townGeoid":        geoid,
			"slug":             resolved.slug,
			"fieldKey":         approved.FieldKey,
			"qualifierKey":     approved.QualifierKey,
			"editedByReviewer": approved.EditedByReviewer,
		}
		if supersededID != nil {
			detail["supersededFactId"] = *supersededID
		}
		return auditConsoleMutation(ctx, q, actor, resolved, "authority_fact.approve", "authority.fact_approved",
			fmt.Sprintf("approved %s on the town sheet", fld.Label), detail)
	})
	if err != nil {
		return gen.GetAuthorityFactRow{}, err
	}
	return s.GetFact(ctx, factID)
}

// BulkApproveFacts approves all eligible pending facts for an Authority at or above minConfidence.
func (s *Service) BulkApproveFacts(ctx context.Context, actor Actor, slug string, minConfidence *float64) (BulkApproveResult, error) {
	if minConfidence != nil {
		if math.IsNaN(*minConfidence) || math.IsInf(*minConfidence, 0) || *minConfidence < 0 || *minConfidence > 1 {
			return BulkApproveResult{}, bad("minConfidence", "Confidence threshold must be between 0 and 1.")
		}
	}

	var out BulkApproveResult
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		resolved, err := resolveConsoleAuthority(ctx, q, slug)
		if err != nil {
			return err
		}
		if resolved.townGeoid == nil {
			return conflict("slug", "Link this Authority to a town first.")
		}
		geoid := *resolved.townGeoid

		threshold := 0.9
		if minConfidence != nil {
			threshold = *minConfidence
		} else if cfg, err := q.GetResearchSettings(ctx); err == nil {
			threshold = cfg.AutoApproveThreshold
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		proposedState := FactStateProposed
		proposed, err := q.ListAuthorityFactsByTown(ctx, gen.ListAuthorityFactsByTownParams{
			TownGeoid: geoid,
			State:     &proposedState,
		})
		if err != nil {
			return err
		}

		// Sort deterministically: confidence DESC NULLS LAST, created_at ASC, id ASC.
		slices.SortFunc(proposed, func(a, b gen.ListAuthorityFactsByTownRow) int {
			switch {
			case a.Confidence != nil && b.Confidence == nil:
				return -1
			case a.Confidence == nil && b.Confidence != nil:
				return 1
			case a.Confidence != nil && b.Confidence != nil && *a.Confidence != *b.Confidence:
				if *a.Confidence > *b.Confidence {
					return -1
				}
				return 1
			}
			if !a.CreatedAt.Time.Equal(b.CreatedAt.Time) {
				if a.CreatedAt.Time.Before(b.CreatedAt.Time) {
					return -1
				}
				return 1
			}
			return strings.Compare(a.ID.String(), b.ID.String())
		})

		seenSlots := make(map[string]bool)
		approvedIDs := make([]uuid.UUID, 0)
		for _, item := range proposed {
			if item.Confidence == nil || *item.Confidence < threshold {
				continue
			}
			if item.FieldState != FieldStateApproved {
				continue
			}
			if item.SourceKind != SourceOfficial && item.SourceKind != SourceState {
				continue
			}
			slotKey := item.FieldKey + "|" + item.QualifierKey
			if seenSlots[slotKey] {
				continue
			}
			cur, err := q.LockAuthorityFact(ctx, item.ID)
			if err != nil {
				return err
			}
			if cur.State != FactStateProposed {
				continue
			}
			fld, err := q.LockAuthorityField(ctx, cur.FieldKey)
			if err != nil {
				return err
			}
			if fld.State != FieldStateApproved {
				continue
			}
			if err := q.LockAuthorityFactSlot(ctx, gen.LockAuthorityFactSlotParams{
				TownGeoid:    geoid,
				FieldKey:     cur.FieldKey,
				QualifierKey: cur.QualifierKey,
			}); err != nil {
				return err
			}
			prior, err := q.LockApprovedAuthorityFactInSlot(ctx, gen.LockApprovedAuthorityFactInSlotParams{
				TownGeoid:    geoid,
				FieldKey:     cur.FieldKey,
				QualifierKey: cur.QualifierKey,
			})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if err == nil && prior.ID != cur.ID {
				if _, err := q.SupersedeAuthorityFact(ctx, gen.SupersedeAuthorityFactParams{
					ID:                 prior.ID,
					SupersededByFactID: pgUUID(cur.ID),
				}); err != nil {
					return err
				}
			}
			if _, err := q.ApproveAuthorityFact(ctx, gen.ApproveAuthorityFactParams{
				ID:                 cur.ID,
				Value:              cur.Value,
				Qualifiers:         cur.Qualifiers,
				QualifierKey:       cur.QualifierKey,
				DisplayOrder:       cur.DisplayOrder,
				SourceUrl:          cur.SourceUrl,
				SourceKind:         cur.SourceKind,
				LinkedFromUrl:      cur.LinkedFromUrl,
				Quote:              cur.Quote,
				Confidence:         cur.Confidence,
				AutoApproved:       false,
				EditedByReviewer:   false,
				ReviewerIdentityID: pgUUID(actor.ID),
				ReviewerName:       actor.Name,
			}); err != nil {
				return err
			}
			seenSlots[slotKey] = true
			approvedIDs = append(approvedIDs, cur.ID)
		}

		idStrings := make([]string, len(approvedIDs))
		for i, id := range approvedIDs {
			idStrings[i] = id.String()
		}
		detail := map[string]any{
			"townGeoid":       geoid,
			"slug":            resolved.slug,
			"minConfidence":   threshold,
			"approvedCount":   len(approvedIDs),
			"approvedFactIds": idStrings,
		}
		if len(approvedIDs) > 0 {
			if err := auditConsoleMutation(ctx, q, actor, resolved, "authority_fact.bulk_approve", "authority.fact_approved",
				fmt.Sprintf("bulk-approved %d researched facts", len(approvedIDs)), detail); err != nil {
				return err
			}
		} else {
			if err := insertAuthorityAudit(ctx, q, actor, resolved, "authority_fact.bulk_approve", detail); err != nil {
				return err
			}
		}
		out = BulkApproveResult{
			ApprovedCount:   int32(len(approvedIDs)), // #nosec G115 -- fact count per town bounded
			ApprovedFactIDs: approvedIDs,
		}
		return nil
	})
	return out, err
}

// DecideField approves or rejects a proposed Authority field definition from an Authority's workspace.
func (s *Service) DecideField(ctx context.Context, actor Actor, slug, fieldKey, decision string, rejectionReason *string) (gen.AuthorityField, error) {
	cleanKey := strings.TrimSpace(fieldKey)
	cleanDecision := strings.TrimSpace(decision)
	if cleanDecision != "approve" && cleanDecision != "reject" {
		return gen.AuthorityField{}, bad("decision", "Choose approve or reject.")
	}

	var out gen.AuthorityField
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		resolved, err := resolveConsoleAuthority(ctx, q, slug)
		if err != nil {
			return err
		}
		cur, err := q.LockAuthorityField(ctx, cleanKey)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrFieldNotFound
		}
		if err != nil {
			return err
		}
		targetState := FieldStateApproved
		if cleanDecision == "reject" {
			targetState = FieldStateRejected
		}
		if !CanTransitionFieldState(cur.State, targetState) {
			return conflict("decision", "This field has already been reviewed.")
		}

		var fld gen.AuthorityField
		var auditAction, feedSummary string
		detail := map[string]any{
			"key":  cur.Key,
			"slug": resolved.slug,
			"from": cur.State,
			"to":   targetState,
		}
		if resolved.townGeoid != nil {
			detail["townGeoid"] = *resolved.townGeoid
		}

		if cleanDecision == "approve" {
			fld, err = q.ApproveAuthorityField(ctx, gen.ApproveAuthorityFieldParams{
				Key:                cur.Key,
				ReviewerIdentityID: pgUUID(actor.ID),
				ReviewerName:       actor.Name,
			})
			auditAction = "authority_field.approve"
			feedSummary = fmt.Sprintf("approved proposed field %s", fld.Label)
		} else {
			cleanReason := trimPtr(rejectionReason)
			fld, err = q.RejectAuthorityField(ctx, gen.RejectAuthorityFieldParams{
				Key:                cur.Key,
				RejectionReason:    cleanReason,
				ReviewerIdentityID: pgUUID(actor.ID),
				ReviewerName:       actor.Name,
			})
			auditAction = "authority_field.reject"
			detail["reason"] = cleanReason
			feedSummary = fmt.Sprintf("rejected proposed field %s", fld.Label)
		}
		if err != nil {
			return err
		}
		if err := auditConsoleMutation(ctx, q, actor, resolved, auditAction, "authority.field_reviewed", feedSummary, detail); err != nil {
			return err
		}
		out = fld
		return nil
	})
	return out, err
}

func validateConsoleFactValue(fld gen.AuthorityField, raw json.RawMessage) (json.RawMessage, error) {
	keyForRules := fld.Key
	if (fld.ValueType == TypeEmail || fld.ValueType == TypePhone) && !strings.HasPrefix(keyForRules, "office.") {
		keyForRules = "office." + fld.ValueType
	}
	cleanVal, err := ValidateValue(keyForRules, fld.ValueType, raw)
	if err != nil {
		return nil, err
	}
	if fld.ValueType == TypeText {
		var s string
		if err := json.Unmarshal(cleanVal, &s); err == nil {
			if err := ValidateResearchFreeText("value", s); err != nil {
				return nil, err
			}
		}
	}
	return cleanVal, nil
}

func validateConsoleSource(sourceURL string, sourceKind, linkedFromURL *string, quote string) (string, string, *string, string, error) {
	cleanURL, err := ValidateHTTPURL("sourceUrl", sourceURL)
	if err != nil {
		return "", "", nil, "", err
	}
	var cleanLinked *string
	if linkedFromURL != nil {
		if trimmed := strings.TrimSpace(*linkedFromURL); trimmed != "" {
			u, err := ValidateHTTPURL("linkedFromUrl", trimmed)
			if err != nil {
				return "", "", nil, "", err
			}
			cleanLinked = &u
		}
	}
	kind := ""
	if sourceKind != nil {
		kind = strings.TrimSpace(*sourceKind)
	}
	if kind == "" {
		host, _ := urlHostname(cleanURL)
		switch {
		case matchesAnyDomain(host, stateAndFederalDomains):
			kind = SourceState
		case matchesAnyDomain(host, vendorPortalDomains) && cleanLinked != nil:
			kind = SourceVendorPortal
		default:
			kind = SourceOfficial
		}
	}
	if !slices.Contains(SourceKinds, kind) {
		return "", "", nil, "", bad("sourceKind", "Choose official, state, or vendor_portal.")
	}
	cleanURL, cleanLinked, cleanQuote, err := ValidateSource(cleanURL, kind, cleanLinked, quote, nil)
	if err != nil {
		return "", "", nil, "", err
	}
	if cleanQuote != "" {
		if err := ValidateResearchFreeText("quote", cleanQuote); err != nil {
			return "", "", nil, "", err
		}
	}
	return cleanURL, kind, cleanLinked, cleanQuote, nil
}

func insertAuthorityAudit(ctx context.Context, q *gen.Queries, actor Actor, resolved resolvedConsoleAuthority, action string, detail map[string]any) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	var tenantParam pgtype.UUID
	if resolved.tenantID != nil {
		tenantParam = pgUUID(*resolved.tenantID)
	}
	return q.InsertPlatformAudit(ctx, gen.InsertPlatformAuditParams{
		ActorAdminID: pgUUID(actor.ID),
		ActorEmail:   actor.Name,
		Action:       action,
		TenantID:     tenantParam,
		Detail:       b,
	})
}

func auditConsoleMutation(
	ctx context.Context,
	q *gen.Queries,
	actor Actor,
	resolved resolvedConsoleAuthority,
	auditAction, feedKind, feedActionText string,
	detail map[string]any,
) error {
	if err := insertAuthorityAudit(ctx, q, actor, resolved, auditAction, detail); err != nil {
		return err
	}
	if resolved.tenantID == nil {
		return nil
	}
	if err := q.SetFeedTenant(ctx, resolved.tenantID.String()); err != nil {
		return err
	}
	linkSlug := resolved.slug
	if resolved.tenantSlug != "" {
		linkSlug = resolved.tenantSlug
	}
	return feed.RecordActing(ctx, q, *resolved.tenantID, feed.Event{
		Kind:   feedKind,
		Link:   "/console/authorities/" + linkSlug,
		Detail: detail,
	}, func(actorName string) string {
		if actorName == feed.SystemName {
			actorName = feed.Or(actor.Name, "A platform admin")
		}
		return actorName + " " + feedActionText
	})
}
