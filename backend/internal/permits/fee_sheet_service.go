package permits

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/slug"
)

// FeeSheetActor identifies the admin performing a fee-sheet commit for the audit log.
type FeeSheetActor struct {
	UserID     *uuid.UUID
	IdentityID *uuid.UUID
	Email      string
}

// FeeSheetPreviewRow is one normalized row from a fee sheet with tenant matching and suggestions.
type FeeSheetPreviewRow struct {
	RowIndex                     int
	SourceLine                   *int
	Name                         string
	Slug                         string
	Description                  string
	StandardConditions           string
	PriceCents                   int
	PricingMode                  string
	MinimumChargeCents           int
	RequiresVessel               bool
	BillingPeriod                string
	ExpirationMode             string
	ExpirationIntervalMonths     int
	Renewable                    bool
	RenewalGraceDays             int
	Active                       bool
	GLCodeHint                   string
	SuggestedGLCodeID            *uuid.UUID
	SuggestedGLCode              *string
	SpatialModeHint              string
	SuggestedSpatialMode         string
	SuggestedInventoryRootID     *uuid.UUID
	SuggestedInventoryRootName   *string
	Action                       string // create | update
	MatchedPermitTypeID          *uuid.UUID
	MatchedPermitTypeName        *string
	MatchedPermitTypeSlug        *string
	MatchedPermitTypeSpatialMode *string
	RequiredFields               []FieldInput
	Warnings                     []string
	NeedsConfirmation            bool
}

// FeeSheetPreview is the full Step 1 response before the admin confirms.
type FeeSheetPreview struct {
	SourceFormat FeeSheetFormat
	Filename     string
	Warnings     []string
	Rows         []FeeSheetPreviewRow
}

// FeeSheetCommitRow is one admin-confirmed row sent to Step 2 commit.
type FeeSheetCommitRow struct {
	Name                     string
	Slug                     string
	Description              *string
	StandardConditions       *string
	PriceCents               int
	PricingMode              string
	MinimumChargeCents       int
	RequiresVessel           bool
	BillingPeriod            string
	ExpirationMode           string
	ExpirationIntervalMonths int
	Renewable                bool
	RenewalGraceDays         int
	Active                   bool
	GLCodeID                 uuid.UUID
	SpatialMode              string
	InventoryRootID          *uuid.UUID
	RequiredFields           *[]FieldInput
	Action                   string // create | update
	TargetPermitTypeID       *uuid.UUID
	UpdateConfirmed          bool
}

// FeeSheetCommitResult reports what CommitFeeSheet wrote inside its single transaction.
type FeeSheetCommitResult struct {
	Created     int
	Updated     int
	PermitTypes []PermitType
}

// PreviewFeeSheet validates and parses/extracts a fee sheet and matches rows against the tenant's
// existing permit types, GL codes, and inventory locations. Nothing is written.
func (s *Service) PreviewFeeSheet(ctx context.Context, tid uuid.UUID, extractor FeeSheetExtractor, filename string, data []byte) (FeeSheetPreview, error) {
	format, contentType, err := DetectFeeSheetUpload(filename, data)
	if err != nil {
		return FeeSheetPreview{}, err
	}

	var rawRows []RawFeeSheetRow
	var fileWarnings []string

	switch format {
	case FeeSheetFormatCSV:
		rawRows, err = parseFeeSheetCSV(data)
		if err != nil {
			return FeeSheetPreview{}, err
		}
	case FeeSheetFormatXLSX:
		rawRows, err = parseFeeSheetXLSX(data)
		if err != nil {
			return FeeSheetPreview{}, err
		}
	case FeeSheetFormatPDF, FeeSheetFormatImage:
		if extractor == nil {
			return FeeSheetPreview{}, ErrFeeSheetExtractorUnconfigured
		}
		out, err := extractor.Extract(ctx, FeeSheetExtractInput{
			Bytes:       data,
			ContentType: contentType,
			Filename:    filename,
		})
		if err != nil {
			return FeeSheetPreview{}, &FeeSheetError{
				Field:   "file",
				Message: "Could not read permit types from this file. Check that it is clear, or upload a CSV or Excel (.xlsx) file.",
				Err:     fmt.Errorf("%w: %v", ErrFeeSheetUnreadable, err),
			}
		}
		fileWarnings = out.Warnings
		rawRows = out.Rows
		if len(rawRows) == 0 {
			msg := "No permit types were found in this file. Upload a clearer file or use a CSV/Excel (.xlsx) fee sheet."
			if len(fileWarnings) > 0 {
				msg = fileWarnings[0]
			}
			return FeeSheetPreview{}, feeSheetFileErr(msg)
		}
	default:
		return FeeSheetPreview{}, feeSheetFileErr("Unsupported file format.")
	}

	var existing []gen.ListPermitTypesRow
	var existingFields []gen.ListPermitTypeFieldsRow
	var existingInvLinks []gen.ListPermitTypeInventoryLinksRow
	var glCodes []gen.ListGLCodesRow
	var invNodes []gen.ListInventoryNodesRow
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		existing, e = q.ListPermitTypes(ctx)
		if e != nil {
			return e
		}
		existingFields, e = q.ListPermitTypeFields(ctx)
		if e != nil {
			return e
		}
		existingInvLinks, e = q.ListPermitTypeInventoryLinks(ctx)
		if e != nil {
			return e
		}
		glCodes, e = q.ListGLCodes(ctx)
		if e != nil {
			return e
		}
		invNodes, e = q.ListInventoryNodes(ctx, pgtype.UUID{})
		return e
	})
	if err != nil {
		return FeeSheetPreview{}, err
	}

	bySlug := make(map[string]gen.ListPermitTypesRow, len(existing))
	byLowerName := make(map[string]gen.ListPermitTypesRow, len(existing))
	for _, pt := range existing {
		bySlug[strings.ToLower(strings.TrimSpace(pt.Slug))] = pt
		byLowerName[strings.ToLower(strings.TrimSpace(pt.Name))] = pt
	}

	fieldsByType := make(map[uuid.UUID][]FieldInput)
	for _, f := range existingFields {
		fieldsByType[f.PermitTypeID] = append(fieldsByType[f.PermitTypeID], FieldInput{
			Label:       f.Label,
			Type:        f.FieldType,
			Requirement: f.Requirement,
			Options:     decodeOptions(f.Options),
			Config:      decodeConfig(f.Config),
			HMAssigned:  f.HmAssigned,
		})
	}

	type invRoot struct {
		ID   uuid.UUID
		Name string
	}
	var invRoots []invRoot
	nodeRootByID := make(map[uuid.UUID]uuid.UUID, len(invNodes))
	invRootNameByID := make(map[uuid.UUID]string)
	for _, n := range invNodes {
		nodeRootByID[n.ID] = n.RootID
		if !n.ParentID.Valid {
			invRootNameByID[n.ID] = n.Name
			if n.Active {
				invRoots = append(invRoots, invRoot{ID: n.ID, Name: n.Name})
			}
		}
	}
	existingInvRootByType := make(map[uuid.UUID]uuid.UUID)
	for _, link := range existingInvLinks {
		if _, set := existingInvRootByType[link.PermitTypeID]; !set {
			if rid, ok := nodeRootByID[link.NodeID]; ok {
				existingInvRootByType[link.PermitTypeID] = rid
			}
		}
	}

	previewRows := make([]FeeSheetPreviewRow, 0, len(rawRows))
	for idx, raw := range rawRows {
		warns := append([]string{}, raw.Warnings...)

		candSlug := slug.Slugify(raw.Name)
		if raw.Slug != "" {
			sNorm := strings.ToLower(strings.TrimSpace(raw.Slug))
			if slug.Valid(sNorm) {
				candSlug = sNorm
			} else {
				warns = append(warns, fmt.Sprintf("Slug %q was invalid; suggested %q.", raw.Slug, candSlug))
			}
		}

		var matched *gen.ListPermitTypesRow
		if pt, ok := bySlug[candSlug]; ok {
			cp := pt
			matched = &cp
		} else if pt, ok := byLowerName[strings.ToLower(strings.TrimSpace(raw.Name))]; ok {
			cp := pt
			matched = &cp
		}

		action := "create"
		var matchedID *uuid.UUID
		var matchedName, matchedSlug, matchedSpatial *string
		description := raw.Description
		stdConditions := raw.StandardConditions
		reqFields := raw.RequiredFields
		if reqFields == nil {
			reqFields = []FieldInput{}
		}
		if matched != nil {
			action = "update"
			id := matched.ID
			nm := matched.Name
			sl := matched.Slug
			sm := matched.SpatialMode
			matchedID = &id
			matchedName = &nm
			matchedSlug = &sl
			matchedSpatial = &sm
			candSlug = matched.Slug
			if description == "" {
				description = matched.Description
			}
			if stdConditions == "" {
				stdConditions = matched.StandardConditions
			}
			if len(reqFields) == 0 && len(fieldsByType[matched.ID]) > 0 {
				reqFields = append([]FieldInput{}, fieldsByType[matched.ID]...)
			}
			warns = append(warns, fmt.Sprintf("Matches existing permit type %q. Confirm before updating.", matched.Name))
		}

		glID, glCode, glWarns := suggestGLCode(raw.GLCodeHint, raw.Name, matched, glCodes)
		warns = append(warns, glWarns...)

		spatialMode, spatialWarns := suggestSpatialMode(raw.SpatialModeHint, raw.Name, raw.Description, matched)
		warns = append(warns, spatialWarns...)

		var invRootID *uuid.UUID
		var invRootName *string
		if spatialMode == SpatialModeInventory {
			if matched != nil {
				if rid, ok := existingInvRootByType[matched.ID]; ok {
					id := rid
					invRootID = &id
					if nm, ok := invRootNameByID[rid]; ok {
						nameCopy := nm
						invRootName = &nameCopy
					}
				}
			}
			if invRootID == nil {
				if len(invRoots) == 0 {
					warns = append(warns, "No inventory locations exist yet. Create a location first or choose another location mode.")
				} else {
					bestIdx := -1
					bestScore := 0
					for i, r := range invRoots {
						score := tokenMatchScore(raw.Name, r.Name)
						if score > bestScore {
							bestScore = score
							bestIdx = i
						}
					}
					if bestIdx >= 0 && bestScore > 0 {
						id := invRoots[bestIdx].ID
						nm := invRoots[bestIdx].Name
						invRootID = &id
						invRootName = &nm
					} else if len(invRoots) == 1 {
						id := invRoots[0].ID
						nm := invRoots[0].Name
						invRootID = &id
						invRootName = &nm
						warns = append(warns, fmt.Sprintf("Suggested inventory location %q. Confirm before saving.", nm))
					} else {
						warns = append(warns, "Choose an inventory location for this permit type.")
					}
				}
			}
		}

		reqVessel := raw.RequiresVessel || raw.PricingMode == billing.PricingModePerFoot || spatialMode == SpatialModeMooring
		needsConfirm := action == "update" || glID == nil || spatialMode == SpatialModeInventory || len(warns) > 0

		previewRows = append(previewRows, FeeSheetPreviewRow{
			RowIndex:                     idx,
			SourceLine:                   raw.SourceLine,
			Name:                         raw.Name,
			Slug:                         candSlug,
			Description:                  description,
			StandardConditions:           stdConditions,
			PriceCents:                   raw.PriceCents,
			PricingMode:                  pricingModeOr(raw.PricingMode),
			MinimumChargeCents:           raw.MinimumChargeCents,
			RequiresVessel:               reqVessel,
			BillingPeriod:                defaultStr(raw.BillingPeriod, "annual"),
			ExpirationMode:             defaultStr(raw.ExpirationMode, "billing_period"),
			ExpirationIntervalMonths:     raw.ExpirationIntervalMonths,
			Renewable:                    raw.Renewable,
			RenewalGraceDays:             raw.RenewalGraceDays,
			Active:                       raw.Active,
			GLCodeHint:                   raw.GLCodeHint,
			SuggestedGLCodeID:            glID,
			SuggestedGLCode:              glCode,
			SpatialModeHint:              raw.SpatialModeHint,
			SuggestedSpatialMode:         spatialMode,
			SuggestedInventoryRootID:     invRootID,
			SuggestedInventoryRootName:   invRootName,
			Action:                       action,
			MatchedPermitTypeID:          matchedID,
			MatchedPermitTypeName:        matchedName,
			MatchedPermitTypeSlug:        matchedSlug,
			MatchedPermitTypeSpatialMode: matchedSpatial,
			RequiredFields:               reqFields,
			Warnings:                     dedupeStrings(warns),
			NeedsConfirmation:            needsConfirm,
		})
	}

	return FeeSheetPreview{
		SourceFormat: format,
		Filename:     filename,
		Warnings:     dedupeStrings(fileWarnings),
		Rows:         previewRows,
	}, nil
}

// CommitFeeSheet validates and applies every confirmed fee-sheet row inside a single WithTenantTx.
// Any invalid row, missing confirmation, or cross-tenant reference rolls back the entire import.
func (s *Service) CommitFeeSheet(ctx context.Context, tid uuid.UUID, actor FeeSheetActor, rows []FeeSheetCommitRow) (FeeSheetCommitResult, error) {
	if len(rows) == 0 {
		return FeeSheetCommitResult{}, &FeeSheetError{Field: "rows", Message: "Add at least one permit type to import."}
	}
	if len(rows) > feeSheetMaxRows {
		return FeeSheetCommitResult{}, &FeeSheetError{Field: "rows", Message: fmt.Sprintf("Import at most %d permit types at a time.", feeSheetMaxRows)}
	}

	var createdCount, updatedCount int
	affectedIDs := make([]uuid.UUID, 0, len(rows))

	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		existingRows, err := q.ListPermitTypes(ctx)
		if err != nil {
			return err
		}
		existingByID := make(map[uuid.UUID]gen.ListPermitTypesRow, len(existingRows))
		for _, pt := range existingRows {
			existingByID[pt.ID] = pt
		}
		existingFields, err := q.ListPermitTypeFields(ctx)
		if err != nil {
			return err
		}
		existingFieldsByType := make(map[uuid.UUID][]gen.ListPermitTypeFieldsRow)
		for _, f := range existingFields {
			existingFieldsByType[f.PermitTypeID] = append(existingFieldsByType[f.PermitTypeID], f)
		}
		invNodes, err := q.ListInventoryNodes(ctx, pgtype.UUID{})
		if err != nil {
			return err
		}
		nodeRootByID := make(map[uuid.UUID]uuid.UUID, len(invNodes))
		for _, n := range invNodes {
			nodeRootByID[n.ID] = n.RootID
		}
		existingInvLinks, err := q.ListPermitTypeInventoryLinks(ctx)
		if err != nil {
			return err
		}
		existingLinksByType := make(map[uuid.UUID][]uuid.UUID)
		for _, l := range existingInvLinks {
			existingLinksByType[l.PermitTypeID] = append(existingLinksByType[l.PermitTypeID], l.NodeID)
		}

		seenSlugs := make(map[string]int, len(rows))
		seenTargets := make(map[uuid.UUID]int, len(rows))

		for i, row := range rows {
			prefix := fmt.Sprintf("rows[%d]", i)
			name := strings.TrimSpace(row.Name)
			if name == "" {
				return &FeeSheetError{Field: prefix + ".name", Message: fmt.Sprintf("Row %d: Name is required.", i+1)}
			}
			var stdCondPtr *string
			stdCond := ""
			if row.StandardConditions != nil {
				sc := strings.TrimSpace(*row.StandardConditions)
				if utf8.RuneCountInString(sc) > MaxConditionsRunes {
					return &FeeSheetError{Field: prefix + ".standardConditions", Message: fmt.Sprintf("Row %d: Standard conditions must be 5000 characters or fewer.", i+1)}
				}
				stdCond = sc
				stdCondPtr = &sc
			}
			var descPtr *string
			desc := ""
			if row.Description != nil {
				d := strings.TrimSpace(*row.Description)
				desc = d
				descPtr = &d
			}
			if row.PriceCents < 0 || row.PriceCents > math.MaxInt32 {
				return &FeeSheetError{Field: prefix + ".priceCents", Message: fmt.Sprintf("Row %d: Price must be between 0 and $21,474,836.47.", i+1)}
			}
			if row.MinimumChargeCents < 0 || row.MinimumChargeCents > math.MaxInt32 {
				return &FeeSheetError{Field: prefix + ".minimumChargeCents", Message: fmt.Sprintf("Row %d: Minimum charge must be between 0 and $21,474,836.47.", i+1)}
			}
			pricingMode := pricingModeOr(row.PricingMode)
			if pricingMode != billing.PricingModeFlat && pricingMode != billing.PricingModePerFoot {
				return &FeeSheetError{Field: prefix + ".pricingMode", Message: fmt.Sprintf("Row %d: Choose a valid pricing mode.", i+1)}
			}
			if !validBillingPeriod(row.BillingPeriod) {
				return &FeeSheetError{Field: prefix + ".billingPeriod", Message: fmt.Sprintf("Row %d: Choose a valid billing frequency.", i+1)}
			}
			if !validExpirationMode(row.ExpirationMode) {
				return &FeeSheetError{Field: prefix + ".expirationMode", Message: fmt.Sprintf("Row %d: Choose a valid expiration mode.", i+1)}
			}
			if row.ExpirationIntervalMonths < 0 || row.ExpirationIntervalMonths > math.MaxInt32 || (row.ExpirationMode == "interval" && row.ExpirationIntervalMonths < 1) {
				return &FeeSheetError{Field: prefix + ".expirationIntervalMonths", Message: fmt.Sprintf("Row %d: Interval expiration must be between 1 and %d months.", i+1, math.MaxInt32)}
			}
			if row.RenewalGraceDays < 0 || row.RenewalGraceDays > math.MaxInt32 {
				return &FeeSheetError{Field: prefix + ".renewalGraceDays", Message: fmt.Sprintf("Row %d: Renewal grace period must be between 0 and %d days.", i+1, math.MaxInt32)}
			}
			if !validSpatialMode(row.SpatialMode) {
				return &FeeSheetError{Field: prefix + ".spatialMode", Message: fmt.Sprintf("Row %d: Choose a valid location mode.", i+1)}
			}
			reqVessel := row.RequiresVessel || row.SpatialMode == SpatialModeMooring
			if pricingMode == billing.PricingModePerFoot && !reqVessel {
				return &FeeSheetError{Field: prefix + ".pricingMode", Message: fmt.Sprintf("Row %d: Per-foot pricing requires a vessel.", i+1)}
			}
			if row.Action != "create" && row.Action != "update" {
				return &FeeSheetError{Field: prefix + ".action", Message: fmt.Sprintf("Row %d: Action must be create or update.", i+1)}
			}

			// Validate fields.
			var fieldInputs []FieldInput
			if row.RequiredFields != nil {
				var existingForTarget []gen.ListPermitTypeFieldsRow
				if row.Action == "update" && row.TargetPermitTypeID != nil {
					existingForTarget = existingFieldsByType[*row.TargetPermitTypeID]
				}
				allowed := sensitiveAllowedLabels(existingForTarget)
				for _, f := range *row.RequiredFields {
					lbl := strings.TrimSpace(f.Label)
					if lbl == "" || !validPermitFieldType(f.Type) {
						return &FeeSheetError{Field: prefix + ".requiredFields", Message: fmt.Sprintf("Row %d: Every field needs a label and a valid type.", i+1)}
					}
					if err := fields.ValidateCustomFieldName(lbl, ""); err != nil {
						norm := strings.ToLower(lbl)
						if allowed[norm] > 0 {
							allowed[norm]--
						} else {
							return &FeeSheetError{Field: prefix + ".requiredFields", Message: fmt.Sprintf("Row %d: %s", i+1, err.Error())}
						}
					}
					if f.Type == "select" && len(f.Options) == 0 {
						return &FeeSheetError{Field: prefix + ".requiredFields", Message: fmt.Sprintf("Row %d: Select field %q needs at least one choice.", i+1, lbl)}
					}
					fieldInputs = append(fieldInputs, FieldInput{
						Label:       lbl,
						Type:        f.Type,
						Requirement: requirementOr(f.Requirement),
						Options:     f.Options,
						Config:      f.Config,
						HMAssigned:  f.HMAssigned,
					})
				}
			}

			// Validate GL code ownership and usability (RLS-scoped inside WithTenantTx).
			if row.GLCodeID == uuid.Nil {
				return &FeeSheetError{Field: prefix + ".glCodeId", Message: fmt.Sprintf("Row %d: Choose a GL code.", i+1)}
			}
			glRow, err := q.GetGLCode(ctx, row.GLCodeID)
			if errors.Is(err, pgx.ErrNoRows) {
				return &FeeSheetError{Field: prefix + ".glCodeId", Message: fmt.Sprintf("Row %d: That GL code is not in this municipality's registry.", i+1)}
			}
			if err != nil {
				return err
			}
			if row.Active && !billing.GLCodeUsable(glRow.Code, glRow.Active) {
				return &FeeSheetError{Field: prefix + ".glCodeId", Message: fmt.Sprintf("Row %d: Choose an active GL code before making %q active.", i+1, name)}
			}

			// Validate inventory root ownership when spatialMode == "inventory".
			var nodeIDs []uuid.UUID
			if row.SpatialMode == SpatialModeInventory {
				if row.InventoryRootID == nil || *row.InventoryRootID == uuid.Nil {
					return &FeeSheetError{Field: prefix + ".inventoryRootId", Message: fmt.Sprintf("Row %d: Choose an inventory location for %q.", i+1, name)}
				}
				rootID, exists := nodeRootByID[*row.InventoryRootID]
				if !exists {
					return &FeeSheetError{Field: prefix + ".inventoryRootId", Message: fmt.Sprintf("Row %d: That inventory location does not exist in this municipality.", i+1)}
				}
				nodeIDs = []uuid.UUID{*row.InventoryRootID}
				if row.Action == "update" && row.TargetPermitTypeID != nil {
					if curLinks := existingLinksByType[*row.TargetPermitTypeID]; len(curLinks) > 0 {
						allUnderRoot := true
						for _, nid := range curLinks {
							if rID, ok := nodeRootByID[nid]; !ok || rID != rootID {
								allUnderRoot = false
								break
							}
						}
						if allUnderRoot {
							nodeIDs = curLinks
						}
					}
				}
			}

			// Resolve slug.
			sl := slug.Slugify(name)
			if strings.TrimSpace(row.Slug) != "" {
				sl = strings.ToLower(strings.TrimSpace(row.Slug))
				if !slug.Valid(sl) {
					return &FeeSheetError{Field: prefix + ".slug", Message: fmt.Sprintf("Row %d: That link/slug is not valid.", i+1)}
				}
			}

			if row.Action == "update" {
				if row.TargetPermitTypeID == nil || *row.TargetPermitTypeID == uuid.Nil {
					return &FeeSheetError{Field: prefix + ".targetPermitTypeId", Message: fmt.Sprintf("Row %d: Choose the permit type to update.", i+1)}
				}
				if !row.UpdateConfirmed {
					return &FeeSheetError{Field: prefix + ".updateConfirmed", Message: fmt.Sprintf("Row %d: Confirm updating %q before saving.", i+1, name)}
				}
				target, ok := existingByID[*row.TargetPermitTypeID]
				if !ok {
					return &FeeSheetError{Field: prefix + ".targetPermitTypeId", Message: fmt.Sprintf("Row %d: That permit type does not exist in this municipality.", i+1)}
				}
				if prevRow, dup := seenTargets[target.ID]; dup {
					return &FeeSheetError{Field: prefix + ".name", Message: fmt.Sprintf("Row %d updates the same permit type as row %d.", i+1, prevRow+1)}
				}
				seenTargets[target.ID] = i
				if target.SpatialMode == SpatialModeMooring && row.SpatialMode != SpatialModeMooring {
					return &FeeSheetError{Field: prefix + ".spatialMode", Message: fmt.Sprintf("Row %d: The built-in mooring permit type must stay in mooring mode.", i+1)}
				}
				if target.SpatialMode != SpatialModeMooring && row.SpatialMode == SpatialModeMooring {
					return &FeeSheetError{Field: prefix + ".spatialMode", Message: fmt.Sprintf("Row %d: Only the built-in mooring permit type uses mooring mode.", i+1)}
				}
				if strings.TrimSpace(row.Slug) == "" {
					sl = target.Slug
				}
				if prevRow, dup := seenSlugs[sl]; dup {
					return &FeeSheetError{Field: prefix + ".slug", Message: fmt.Sprintf("Row %d uses the same link/slug (%s) as row %d.", i+1, sl, prevRow+1)}
				}
				seenSlugs[sl] = i

				capMode := target.CapacityMode
				capVal := target.Capacity
				if row.SpatialMode == SpatialModeInventory {
					capMode = capacityInventory
					capVal = 0
				} else if capMode == capacityInventory {
					capMode = capacityUnlimited
					capVal = 0
				}
				price32 := int32(row.PriceCents)
				min32 := int32(row.MinimumChargeCents)
				expInt32 := int32(0)
				if row.ExpirationMode == "interval" {
					expInt32 = int32(row.ExpirationIntervalMonths)
				}
				grace32 := int32(0)
				if row.Renewable {
					grace32 = int32(row.RenewalGraceDays)
				}
				active := row.Active
				bp := row.BillingPeriod
				sm := row.SpatialMode
				em := row.ExpirationMode
				ren := row.Renewable

				n, err := q.UpdatePermitType(ctx, gen.UpdatePermitTypeParams{
					ID:                       target.ID,
					Name:                     &name,
					Slug:                     &sl,
					Description:              descPtr,
					StandardConditions:       stdCondPtr,
					PriceCents:               &price32,
					GlCodeID:                 pgtype.UUID{Bytes: row.GLCodeID, Valid: true},
					Active:                   &active,
					BillingPeriod:            &bp,
					SpatialMode:              &sm,
					CapacityMode:             &capMode,
					Capacity:                 &capVal,
					ExpirationMode:           &em,
					ExpirationIntervalMonths: &expInt32,
					Renewable:                &ren,
					RenewalGraceDays:         &grace32,
					RequiresVessel:           &reqVessel,
					PricingMode:              &pricingMode,
					MinimumChargeCents:       &min32,
				})
				if err != nil {
					if pgerr.IsUniqueViolation(err) {
						return &FeeSheetError{Field: prefix + ".slug", Message: fmt.Sprintf("Row %d: The link/slug %q is already in use.", i+1, sl)}
					}
					return err
				}
				if n == 0 {
					return ErrPermitTypeNotFound
				}
				if err := requireUsableGLCode(ctx, q, target.ID); err != nil {
					return &FeeSheetError{Field: prefix + ".glCodeId", Message: fmt.Sprintf("Row %d: Choose an active GL code before making %q active.", i+1, name)}
				}
				if row.SpatialMode != "area" {
					if err := q.ClearPermitTypeArea(ctx, target.ID); err != nil {
						return err
					}
				}
				if row.RequiredFields != nil {
					if err := q.DeletePermitTypeFields(ctx, target.ID); err != nil {
						return err
					}
					if err := writeFields(ctx, q, tid, target.ID, fieldInputs); err != nil {
						return err
					}
				}
				if err := writeInventoryLinks(ctx, q, tid, target.ID, row.SpatialMode, nodeIDs); err != nil {
					return err
				}
				if err := recordPermitType(ctx, q, tid, target.ID, name, "changed", map[string]any{"active": active, "source": "fee_sheet"}); err != nil {
					return err
				}
				updatedCount++
				affectedIDs = append(affectedIDs, target.ID)
				continue
			}

			// Create path.
			if row.SpatialMode == SpatialModeMooring {
				return &FeeSheetError{Field: prefix + ".spatialMode", Message: fmt.Sprintf("Row %d: Only the built-in mooring permit type uses mooring mode.", i+1)}
			}
			if prevRow, dup := seenSlugs[sl]; dup {
				return &FeeSheetError{Field: prefix + ".slug", Message: fmt.Sprintf("Row %d uses the same link/slug (%s) as row %d.", i+1, sl, prevRow+1)}
			}
			seenSlugs[sl] = i

			capMode := capacityUnlimited
			if row.SpatialMode == SpatialModeInventory {
				capMode = capacityInventory
			}
			expInt := 0
			if row.ExpirationMode == "interval" {
				expInt = row.ExpirationIntervalMonths
			}
			grace := 0
			if row.Renewable {
				grace = row.RenewalGraceDays
			}

			newID, err := q.CreatePermitType(ctx, gen.CreatePermitTypeParams{
				TenantID:                 tid,
				Name:                     name,
				Slug:                     sl,
				Description:              desc,
				StandardConditions:       stdCond,
				PriceCents:               int32(row.PriceCents),
				GlCodeID:                 row.GLCodeID,
				Active:                   row.Active,
				BillingPeriod:            row.BillingPeriod,
				SpatialMode:              row.SpatialMode,
				WaitlistFeeCents:         0,
				RequiresVessel:           reqVessel,
				PricingMode:              pricingMode,
				MinimumChargeCents:       int32(row.MinimumChargeCents),
				WaitlistMode:             waitlistNone,
				CapacityMode:             capMode,
				Capacity:                 0,
				WaitlistAutoOffer:        false,
				ExpirationMode:           row.ExpirationMode,
				ExpirationIntervalMonths: int32(expInt),
				Renewable:                row.Renewable,
				RenewalGraceDays:         int32(grace),
				AreaGeom:                 nil,
			})
			if err != nil {
				if pgerr.IsUniqueViolation(err) {
					return &FeeSheetError{Field: prefix + ".slug", Message: fmt.Sprintf("Row %d: A permit type with link/slug %q already exists. Confirm it as an update or change the link/slug.", i+1, sl)}
				}
				return err
			}
			if err := requireUsableGLCode(ctx, q, newID); err != nil {
				return &FeeSheetError{Field: prefix + ".glCodeId", Message: fmt.Sprintf("Row %d: Choose an active GL code before making %q active.", i+1, name)}
			}
			if err := writeFields(ctx, q, tid, newID, fieldInputs); err != nil {
				return err
			}
			if err := writeInventoryLinks(ctx, q, tid, newID, row.SpatialMode, nodeIDs); err != nil {
				return err
			}
			if err := recordPermitType(ctx, q, tid, newID, name, "created", map[string]any{"slug": sl, "active": row.Active, "source": "fee_sheet"}); err != nil {
				return err
			}
			createdCount++
			affectedIDs = append(affectedIDs, newID)
		}

		detailBytes, err := json.Marshal(map[string]any{
			"created": createdCount,
			"updated": updatedCount,
			"total":   len(rows),
		})
		if err != nil {
			return err
		}
		return q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
			TenantID:        tid,
			ActorUserID:     nullableUUID(actor.UserID),
			ActorIdentityID: nullableUUID(actor.IdentityID),
			ActorEmail:      actor.Email,
			Action:          "permit_type.fee_sheet_import",
			Detail:          detailBytes,
		})
	})
	if err != nil {
		return FeeSheetCommitResult{}, err
	}

	all, err := s.List(ctx, tid)
	if err != nil {
		return FeeSheetCommitResult{}, err
	}
	byID := make(map[uuid.UUID]PermitType, len(all))
	for _, pt := range all {
		byID[pt.ID] = pt
	}
	saved := make([]PermitType, 0, len(affectedIDs))
	for _, id := range affectedIDs {
		if pt, ok := byID[id]; ok {
			saved = append(saved, pt)
		}
	}
	return FeeSheetCommitResult{
		Created:     createdCount,
		Updated:     updatedCount,
		PermitTypes: saved,
	}, nil
}

func nullableUUID(id *uuid.UUID) pgtype.UUID {
	if id == nil || *id == uuid.Nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *id, Valid: true}
}

func suggestGLCode(hint, permitName string, matched *gen.ListPermitTypesRow, codes []gen.ListGLCodesRow) (*uuid.UUID, *string, []string) {
	var warns []string
	var usable []gen.ListGLCodesRow
	var unusableHintMatch bool
	hintTrim := strings.TrimSpace(hint)

	for _, c := range codes {
		if billing.GLCodeUsable(c.Code, c.Active) {
			usable = append(usable, c)
		} else if hintTrim != "" && strings.EqualFold(strings.TrimSpace(c.Code), hintTrim) {
			unusableHintMatch = true
		}
	}
	if unusableHintMatch {
		warns = append(warns, fmt.Sprintf("GL code %q is inactive or unassigned. Choose an active GL code.", hintTrim))
	}

	pick := func(c gen.ListGLCodesRow) (*uuid.UUID, *string) {
		id := c.ID
		code := c.Code
		return &id, &code
	}

	if hintTrim != "" {
		for _, c := range usable {
			if strings.EqualFold(strings.TrimSpace(c.Code), hintTrim) {
				id, code := pick(c)
				return id, code, warns
			}
		}
		bestScore := 0
		bestIdx := -1
		for i, c := range usable {
			sc := max(tokenMatchScore(hintTrim, c.Code), tokenMatchScore(hintTrim, c.Description))
			if strings.Contains(strings.ToLower(c.Code), strings.ToLower(hintTrim)) {
				sc += 4
			}
			if sc > bestScore {
				bestScore = sc
				bestIdx = i
			}
		}
		if bestIdx >= 0 && bestScore > 0 {
			id, code := pick(usable[bestIdx])
			warns = append(warns, fmt.Sprintf("GL code %q matched %s by similarity. Confirm the GL code.", hintTrim, *code))
			return id, code, warns
		}
		if !unusableHintMatch {
			warns = append(warns, fmt.Sprintf("GL code %q was not found in the registry.", hintTrim))
		}
	}

	if matched != nil {
		for _, c := range usable {
			if c.ID == matched.GlCodeID {
				id, code := pick(c)
				return id, code, warns
			}
		}
	}

	bestScore := 0
	bestIdx := -1
	for i, c := range usable {
		sc := max(tokenMatchScore(permitName, c.Code), tokenMatchScore(permitName, c.Description))
		if sc > bestScore {
			bestScore = sc
			bestIdx = i
		}
	}
	if bestIdx >= 0 && bestScore > 0 {
		id, code := pick(usable[bestIdx])
		return id, code, warns
	}

	warns = append(warns, "No matching GL code found. Choose a GL code before saving.")
	return nil, nil, warns
}

func suggestSpatialMode(hint, name, desc string, matched *gen.ListPermitTypesRow) (string, []string) {
	if matched != nil && matched.SpatialMode == SpatialModeMooring {
		return SpatialModeMooring, []string{"Built-in mooring permit type: location mode stays mooring."}
	}

	h := strings.ToLower(strings.TrimSpace(hint))
	hNorm := strings.NewReplacer("-", "_", " ", "_").Replace(h)
	switch hNorm {
	case "none", "anywhere", "anywhere_in_town", "town", "general":
		return "none", nil
	case "inventory", "locations", "locations_and_spots", "spots", "spot", "rack", "slip", "slips", "dock", "berth":
		return SpatialModeInventory, nil
	case "area", "one_designated_area", "designated_area", "map", "zone":
		return "area", nil
	case "mooring":
		return inferSpatialFromText(name, desc), []string{"Only the built-in mooring permit uses mooring mode. Confirm the location mode."}
	}

	if matched != nil && hNorm == "" {
		return matched.SpatialMode, nil
	}

	inferred := inferSpatialFromText(name, desc)
	if hNorm != "" {
		return inferred, []string{fmt.Sprintf("Location mode %q was unclear; confirm the suggested mode.", hint)}
	}
	if inferred == SpatialModeInventory {
		return inferred, []string{"Suggested Locations and spots from the permit name. Confirm the location mode."}
	}
	if inferred == "area" {
		return inferred, []string{"Suggested One designated area from the permit name. Confirm the location mode."}
	}
	return "none", []string{"No location mode given; defaulted to Anywhere in town."}
}

func inferSpatialFromText(name, desc string) string {
	combined := strings.ToLower(name + " " + desc)
	for _, kw := range []string{"slip", "rack", "kayak", "dinghy", "dock", "locker", "berth", "stall", "space", "storage"} {
		if strings.Contains(combined, kw) {
			return SpatialModeInventory
		}
	}
	for _, kw := range []string{"area", "zone", "beach", "ramp"} {
		if strings.Contains(combined, kw) {
			return "area"
		}
	}
	return "none"
}

func tokenMatchScore(a, b string) int {
	ta := splitTokens(a)
	tb := splitTokens(b)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	score := 0
	for _, x := range ta {
		if len(x) < 3 {
			continue
		}
		for _, y := range tb {
			if len(y) < 3 {
				continue
			}
			if x == y {
				score += 3
			} else if strings.Contains(y, x) || strings.Contains(x, y) {
				score += 1
			}
		}
	}
	return score
}

func splitTokens(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	})
}

func dedupeStrings(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func validBillingPeriod(v string) bool {
	switch v {
	case "one_time", "daily", "weekly", "monthly", "seasonal", "annual":
		return true
	default:
		return false
	}
}

func validExpirationMode(v string) bool {
	switch v {
	case "billing_period", "none", "interval", "calendar_year_end":
		return true
	default:
		return false
	}
}

func validSpatialMode(v string) bool {
	switch v {
	case "none", "area", "inventory", "mooring":
		return true
	default:
		return false
	}
}

func validPermitFieldType(v string) bool {
	switch v {
	case "text", "number", "date", "select", "boolean", "document":
		return true
	default:
		return false
	}
}
