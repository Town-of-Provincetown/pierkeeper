package authorityfacts

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// NewEnglandStates lists the six New England state abbreviations allowed on towns.
var NewEnglandStates = []string{"CT", "MA", "ME", "NH", "RI", "VT"}

// Comparison status values for one town row in CompareAuthorities.
const (
	CompareStatusMatched        = "matched"
	CompareStatusNoMatchingRate = "no_matching_rate"
	CompareStatusMissing        = "missing"
)

// CompareAuthoritiesInput holds query parameters for comparing one field across towns.
type CompareAuthoritiesInput struct {
	FieldKey      *string
	LengthFt      *float64
	VesselType    *string
	Taxpayer      *bool
	Use           *string
	State         *string
	IncludeHidden bool
}

// CompareAuthorityRowResult represents one town's evaluated comparison result.
type CompareAuthorityRowResult struct {
	Geoid              string
	Name               string
	State              string
	Slug               string
	AuthorityName      *string
	Active             bool
	Hidden             bool
	Status             string
	CalculatedCents    *int64
	Seasonal           bool
	RatePeriod         *string
	RateBasis          *string
	MatchCount         int32
	TotalApprovedCount int32
	Value              json.RawMessage
	Qualifiers         *Qualifiers
	SourceURL          *string
	SourceKind         *string
	LastConfirmedAt    *time.Time
}

// CompareAuthoritiesResult is the full payload for the Console comparison view.
type CompareAuthoritiesResult struct {
	Fields        []gen.AuthorityField
	Field         *gen.AuthorityField
	LengthFt      float64
	VesselType    *string
	Taxpayer      bool
	Use           string
	State         *string
	IncludeHidden bool
	Rows          []CompareAuthorityRowResult
}

// MaxReferenceVesselLengthFt caps the reference vessel length query parameter to prevent
// float-to-cents overflow across both rate and non-rate comparison queries.
const MaxReferenceVesselLengthFt = 10000.0

// CompareAuthorities compares one approved comparable field across New England towns.
// All tables are platform-level (no tenant_id, no RLS) and run via store.Queries().
func (s *Service) CompareAuthorities(ctx context.Context, in CompareAuthoritiesInput) (CompareAuthoritiesResult, error) {
	lengthFt := 25.0
	if in.LengthFt != nil {
		if math.IsNaN(*in.LengthFt) || math.IsInf(*in.LengthFt, 0) || *in.LengthFt <= 0 {
			return CompareAuthoritiesResult{}, bad("lengthFt", "Vessel length must be greater than 0.")
		}
		if *in.LengthFt > MaxReferenceVesselLengthFt {
			return CompareAuthoritiesResult{}, bad("lengthFt", "Vessel length must be 10,000 ft or less.")
		}
		lengthFt = *in.LengthFt
	}

	var vesselType string
	var vesselTypePtr *string
	if in.VesselType != nil {
		vt := strings.TrimSpace(*in.VesselType)
		if vt != "" {
			if !slices.Contains(VesselTypes, vt) {
				return CompareAuthoritiesResult{}, bad("vesselType", "Choose a valid vessel type.")
			}
			vesselType = vt
			vesselTypePtr = &vt
		}
	}

	taxpayer := false
	if in.Taxpayer != nil {
		taxpayer = *in.Taxpayer
	}

	use := UseRecreational
	if in.Use != nil {
		u := strings.TrimSpace(*in.Use)
		if !slices.Contains(Uses, u) {
			return CompareAuthoritiesResult{}, bad("use", "Choose recreational or commercial.")
		}
		use = u
	}

	var stateFilter *string
	if in.State != nil {
		st := strings.ToUpper(strings.TrimSpace(*in.State))
		if st != "" {
			if !slices.Contains(NewEnglandStates, st) {
				return CompareAuthoritiesResult{}, bad("state", "Choose CT, MA, ME, NH, RI, or VT.")
			}
			stateFilter = &st
		}
	}

	q := s.store.Queries()
	comparableFields, err := q.ListComparableAuthorityFields(ctx)
	if err != nil {
		return CompareAuthoritiesResult{}, err
	}

	var selectedField *gen.AuthorityField
	if in.FieldKey != nil {
		key := strings.TrimSpace(*in.FieldKey)
		if key == "" {
			return CompareAuthoritiesResult{}, bad("field", "Choose a comparable field.")
		}
		fld, err := q.GetAuthorityField(ctx, key)
		if errors.Is(err, pgx.ErrNoRows) {
			return CompareAuthoritiesResult{}, bad("field", "Unknown comparison field.")
		}
		if err != nil {
			return CompareAuthoritiesResult{}, err
		}
		if fld.State != FieldStateApproved {
			return CompareAuthoritiesResult{}, bad("field", "Choose an approved field.")
		}
		if !fld.Comparable {
			return CompareAuthoritiesResult{}, bad("field", "This field is not comparable.")
		}
		selectedField = &fld
	} else {
		selectedField = pickDefaultCompareField(comparableFields)
	}

	out := CompareAuthoritiesResult{
		Fields:        comparableFields,
		Field:         selectedField,
		LengthFt:      lengthFt,
		VesselType:    vesselTypePtr,
		Taxpayer:      taxpayer,
		Use:           use,
		State:         stateFilter,
		IncludeHidden: in.IncludeHidden,
		Rows:          make([]CompareAuthorityRowResult, 0),
	}
	if selectedField == nil {
		return out, nil
	}

	towns, err := q.ListAuthorityTownsForCompare(ctx, gen.ListAuthorityTownsForCompareParams{
		TownState:     stateFilter,
		IncludeHidden: in.IncludeHidden,
	})
	if err != nil {
		return CompareAuthoritiesResult{}, err
	}

	facts, err := q.ListApprovedAuthorityFactsForCompare(ctx, gen.ListApprovedAuthorityFactsForCompareParams{
		FieldKey:      selectedField.Key,
		TownState:     stateFilter,
		IncludeHidden: in.IncludeHidden,
	})
	if err != nil {
		return CompareAuthoritiesResult{}, err
	}

	factsByTown := make(map[string][]gen.AuthorityFact)
	for _, f := range facts {
		factsByTown[f.TownGeoid] = append(factsByTown[f.TownGeoid], f)
	}

	residency := ResidencyNonTaxpayer
	if taxpayer {
		residency = ResidencyTaxpayer
	}
	seasonal := isSeasonalComparisonField(selectedField.Key)
	ref := ReferenceVessel{
		LengthFt:   lengthFt,
		Residency:  residency,
		VesselType: vesselType,
		Use:        use,
		Seasonal:   seasonal,
	}

	out.Rows = make([]CompareAuthorityRowResult, 0, len(towns))
	for _, t := range towns {
		slug := t.SuggestedSlug
		if t.AuthoritySlug != nil && *t.AuthoritySlug != "" {
			slug = *t.AuthoritySlug
		}
		row := CompareAuthorityRowResult{
			Geoid:         t.Geoid,
			Name:          t.Name,
			State:         t.State,
			Slug:          slug,
			AuthorityName: t.AuthorityName,
			Active:        t.AuthorityID.Valid,
			Hidden:        t.Hidden,
			Status:        CompareStatusMissing,
			Seasonal:      selectedField.ValueType == TypeRate && seasonal,
		}

		townFacts := factsByTown[t.Geoid]
		row.TotalApprovedCount = int32(len(townFacts)) // #nosec G115 -- town facts per field bounded
		if len(townFacts) == 0 {
			out.Rows = append(out.Rows, row)
			continue
		}

		if selectedField.ValueType == TypeRate {
			byID := make(map[uuid.UUID]gen.AuthorityFact, len(townFacts))
			candidates := make([]RateCandidate, 0, len(townFacts))
			for _, f := range townFacts {
				byID[f.ID] = f
				candidates = append(candidates, RateCandidate{
					FactID:       f.ID,
					TownGeoid:    t.Geoid,
					TownName:     t.Name,
					TownState:    t.State,
					FieldKey:     f.FieldKey,
					ValueRaw:     f.Value,
					Qualifiers:   f.Qualifiers,
					SourceURL:    f.SourceUrl,
					DisplayOrder: f.DisplayOrder,
				})
			}
			cmp, err := MatchRateCandidates(candidates, ref)
			if err != nil {
				return CompareAuthoritiesResult{}, err
			}
			if len(cmp.Options) == 0 {
				row.Status = CompareStatusNoMatchingRate
				out.Rows = append(out.Rows, row)
				continue
			}
			best := cmp.Options[0]
			factRow := byID[best.FactID]
			price := best.PriceCents
			period := best.Rate.Period
			basis := best.Rate.Basis
			srcURL := best.SourceURL
			srcKind := factRow.SourceKind
			qual := best.Qualifiers

			row.Status = CompareStatusMatched
			row.CalculatedCents = &price
			row.RatePeriod = &period
			row.RateBasis = &basis
			row.MatchCount = int32(len(cmp.Options)) // #nosec G115 -- town facts per field bounded
			row.Value = best.ValueRaw
			row.Qualifiers = &qual
			row.SourceURL = &srcURL
			row.SourceKind = &srcKind
			row.LastConfirmedAt = pgTimestampOrNil(factRow.LastConfirmedAt)
			out.Rows = append(out.Rows, row)
			continue
		}

		first := townFacts[0]
		var qual Qualifiers
		if len(first.Qualifiers) > 0 {
			_ = json.Unmarshal(first.Qualifiers, &qual)
		}
		srcURL := first.SourceUrl
		srcKind := first.SourceKind

		row.Status = CompareStatusMatched
		row.MatchCount = 1
		row.Value = json.RawMessage(first.Value)
		row.Qualifiers = &qual
		row.SourceURL = &srcURL
		row.SourceKind = &srcKind
		row.LastConfirmedAt = pgTimestampOrNil(first.LastConfirmedAt)
		out.Rows = append(out.Rows, row)
	}

	return out, nil
}

func pickDefaultCompareField(fields []gen.AuthorityField) *gen.AuthorityField {
	for i := range fields {
		if fields[i].Key == "moorings.seasonal_fee" {
			f := fields[i]
			return &f
		}
	}
	for i := range fields {
		if fields[i].ValueType == TypeRate {
			f := fields[i]
			return &f
		}
	}
	if len(fields) > 0 {
		f := fields[0]
		return &f
	}
	return nil
}

func isSeasonalComparisonField(fieldKey string) bool {
	return fieldKey == "moorings.seasonal_fee" ||
		fieldKey == "slips.seasonal_fee" ||
		strings.HasSuffix(fieldKey, ".seasonal_fee")
}
