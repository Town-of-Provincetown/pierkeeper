package authorityfacts

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
	"sort"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

const (
	DefaultSeasonalMonths = 5
	DefaultSeasonalWeeks  = 22
)

// SeasonalOptions configures conversion multipliers for monthly and weekly rates.
type SeasonalOptions struct {
	MonthsPerSeason int64
	WeeksPerSeason  int64
}

// RatePriceCents calculates the exact price in integer cents for one period of rate
// applied to a vessel of lengthFt.
func RatePriceCents(rate RateValue, lengthFt float64) (int64, error) {
	if math.IsNaN(lengthFt) || math.IsInf(lengthFt, 0) || lengthFt <= 0 {
		return 0, bad("lengthFt", "Vessel length must be > 0.")
	}
	if rate.AmountCents < 0 {
		return 0, bad("value", "Rate amount_cents must be >= 0.")
	}
	if !slices.Contains(RatePeriods, rate.Period) {
		return 0, bad("value", "Choose a valid rate period.")
	}
	if !slices.Contains(RateBases, rate.Basis) {
		return 0, bad("value", "Rate basis must be per_vessel or per_foot.")
	}
	if (rate.BaseLengthFt == nil) != (rate.OverageCentsPerFt == nil) {
		return 0, bad("value", "Provide both base_length_ft and overage_cents_per_ft together.")
	}
	if rate.BaseLengthFt != nil && (math.IsNaN(*rate.BaseLengthFt) || math.IsInf(*rate.BaseLengthFt, 0) || *rate.BaseLengthFt <= 0) {
		return 0, bad("value", "base_length_ft must be > 0.")
	}
	if rate.OverageCentsPerFt != nil && *rate.OverageCentsPerFt < 0 {
		return 0, bad("value", "overage_cents_per_ft must be >= 0.")
	}
	if rate.MinimumCents != nil && *rate.MinimumCents < 0 {
		return 0, bad("value", "minimum_cents must be >= 0.")
	}

	var total int64
	switch rate.Basis {
	case BasisPerVessel:
		total = rate.AmountCents
		if rate.BaseLengthFt != nil && lengthFt > *rate.BaseLengthFt {
			overage, err := roundFloatMulCents(lengthFt-*rate.BaseLengthFt, *rate.OverageCentsPerFt)
			if err != nil {
				return 0, err
			}
			var ok bool
			total, ok = addInt64Checked(total, overage)
			if !ok {
				return 0, bad("value", "Calculated rate exceeds maximum supported integer cents.")
			}
		}
	case BasisPerFoot:
		if rate.BaseLengthFt != nil && lengthFt > *rate.BaseLengthFt {
			basePart, err := roundFloatMulCents(*rate.BaseLengthFt, rate.AmountCents)
			if err != nil {
				return 0, err
			}
			overagePart, err := roundFloatMulCents(lengthFt-*rate.BaseLengthFt, *rate.OverageCentsPerFt)
			if err != nil {
				return 0, err
			}
			var ok bool
			total, ok = addInt64Checked(basePart, overagePart)
			if !ok {
				return 0, bad("value", "Calculated rate exceeds maximum supported integer cents.")
			}
		} else {
			var err error
			total, err = roundFloatMulCents(lengthFt, rate.AmountCents)
			if err != nil {
				return 0, err
			}
		}
	}

	if rate.MinimumCents != nil && total < *rate.MinimumCents {
		total = *rate.MinimumCents
	}
	return total, nil
}

// SeasonalPriceCents converts a seasonal, yearly, monthly (5x default), or weekly (22x default)
// rate to an integer seasonal price in cents. Night, hour, and once rates return ErrNotSeasonalRate.
func SeasonalPriceCents(rate RateValue, lengthFt float64, opts ...SeasonalOptions) (int64, error) {
	months := int64(DefaultSeasonalMonths)
	weeks := int64(DefaultSeasonalWeeks)
	if len(opts) > 0 {
		if opts[0].MonthsPerSeason > 0 {
			months = opts[0].MonthsPerSeason
		}
		if opts[0].WeeksPerSeason > 0 {
			weeks = opts[0].WeeksPerSeason
		}
	}

	var mult int64
	switch rate.Period {
	case PeriodSeason, PeriodYear:
		mult = 1
	case PeriodMonth:
		mult = months
	case PeriodWeek:
		mult = weeks
	case PeriodNight, PeriodHour, PeriodOnce:
		return 0, ErrNotSeasonalRate
	default:
		return 0, bad("value", "Choose a valid rate period.")
	}

	unitPrice, err := RatePriceCents(rate, lengthFt)
	if err != nil {
		return 0, err
	}
	seasonal, ok := mulInt64Checked(unitPrice, mult)
	if !ok {
		return 0, bad("value", "Calculated seasonal rate exceeds maximum supported integer cents.")
	}
	return seasonal, nil
}

func roundFloatMulCents(length float64, centsPerFt int64) (int64, error) {
	if centsPerFt == 0 {
		return 0, nil
	}
	prod := length * float64(centsPerFt)
	rounded := math.Round(prod)
	// float64(math.MaxInt64) rounds up to 2^63, which overflows int64 if converted directly.
	if math.IsNaN(rounded) || math.IsInf(rounded, 0) || rounded < 0 || rounded >= float64(math.MaxInt64) {
		return 0, bad("value", "Calculated rate exceeds maximum supported integer cents.")
	}
	return int64(rounded), nil
}

func addInt64Checked(a, b int64) (int64, bool) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, false
	}
	return a + b, true
}

func mulInt64Checked(a, b int64) (int64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	if a > 0 {
		if b > 0 {
			if a > math.MaxInt64/b {
				return 0, false
			}
		} else if b < math.MinInt64/a {
			return 0, false
		}
	} else {
		if b > 0 {
			if a < math.MinInt64/b {
				return 0, false
			}
		} else if b < math.MaxInt64/a {
			return 0, false
		}
	}
	return a * b, true
}

// ResidencyMatches reports whether a fact's residency qualifier applies to the vessel's residency.
// taxpayer <-> resident and non_taxpayer <-> non_resident match each other.
func ResidencyMatches(factResidency, vesselResidency string) bool {
	if factResidency == "" || vesselResidency == "" {
		return true
	}
	return canonicalResidencyGroup(factResidency) == canonicalResidencyGroup(vesselResidency)
}

func canonicalResidencyGroup(r string) string {
	switch r {
	case ResidencyResident, ResidencyTaxpayer:
		return "resident_group"
	case ResidencyNonResident, ResidencyNonTaxpayer:
		return "non_resident_group"
	default:
		return r
	}
}

// MatchesReferenceVessel reports whether q applies to ref.
func MatchesReferenceVessel(q Qualifiers, ref ReferenceVessel) bool {
	if !ResidencyMatches(q.Residency, ref.Residency) {
		return false
	}
	if q.VesselType != "" && ref.VesselType != "" && q.VesselType != ref.VesselType {
		return false
	}
	if q.Use != "" && ref.Use != "" && q.Use != ref.Use {
		return false
	}
	if q.MinLengthFt != nil && ref.LengthFt < *q.MinLengthFt {
		return false
	}
	if q.MaxLengthFt != nil && ref.LengthFt > *q.MaxLengthFt {
		return false
	}
	return true
}

// RateCandidate is an approved rate fact input for pure comparison matching.
type RateCandidate struct {
	FactID       uuid.UUID
	TownGeoid    string
	TownName     string
	TownState    string
	FieldKey     string
	ValueRaw     json.RawMessage
	Qualifiers   json.RawMessage
	SourceURL    string
	DisplayOrder int32
}

// MatchRateCandidates evaluates approved rate facts against ref, returning all matching
// priced options sorted by price ascending and the lowest calculated price in cents.
func MatchRateCandidates(candidates []RateCandidate, ref ReferenceVessel, opts ...SeasonalOptions) (ComparisonResult, error) {
	if math.IsNaN(ref.LengthFt) || math.IsInf(ref.LengthFt, 0) || ref.LengthFt <= 0 {
		return ComparisonResult{}, bad("lengthFt", "Vessel length must be > 0.")
	}
	if ref.Residency != "" && !slices.Contains(Residencies, ref.Residency) {
		return ComparisonResult{}, bad("residency", "Invalid residency filter.")
	}
	if ref.VesselType != "" && !slices.Contains(VesselTypes, ref.VesselType) {
		return ComparisonResult{}, bad("vesselType", "Invalid vessel type filter.")
	}
	if ref.Use != "" && !slices.Contains(Uses, ref.Use) {
		return ComparisonResult{}, bad("use", "Invalid use filter.")
	}

	options := make([]PricedOption, 0)
	for _, c := range candidates {
		var q Qualifiers
		if len(c.Qualifiers) > 0 {
			if err := json.Unmarshal(c.Qualifiers, &q); err != nil {
				return ComparisonResult{}, err
			}
		}
		if !MatchesReferenceVessel(q, ref) {
			continue
		}
		var rate RateValue
		if err := json.Unmarshal(c.ValueRaw, &rate); err != nil {
			return ComparisonResult{}, err
		}
		var price int64
		var err error
		if ref.Seasonal {
			price, err = SeasonalPriceCents(rate, ref.LengthFt, opts...)
			if errors.Is(err, ErrNotSeasonalRate) {
				continue
			}
		} else {
			price, err = RatePriceCents(rate, ref.LengthFt)
		}
		if err != nil {
			return ComparisonResult{}, err
		}
		options = append(options, PricedOption{
			FactID:       c.FactID,
			TownGeoid:    c.TownGeoid,
			TownName:     c.TownName,
			TownState:    c.TownState,
			FieldKey:     c.FieldKey,
			Rate:         rate,
			Qualifiers:   q,
			PriceCents:   price,
			SourceURL:    c.SourceURL,
			ValueRaw:     c.ValueRaw,
			DisplayOrder: c.DisplayOrder,
		})
	}

	sort.Slice(options, func(i, j int) bool {
		if options[i].PriceCents != options[j].PriceCents {
			return options[i].PriceCents < options[j].PriceCents
		}
		if options[i].TownGeoid != options[j].TownGeoid {
			return options[i].TownGeoid < options[j].TownGeoid
		}
		if options[i].DisplayOrder != options[j].DisplayOrder {
			return options[i].DisplayOrder < options[j].DisplayOrder
		}
		return options[i].FactID.String() < options[j].FactID.String()
	})

	var lowest *int64
	if len(options) > 0 {
		v := options[0].PriceCents
		lowest = &v
	}
	return ComparisonResult{
		Options:          options,
		LowestPriceCents: lowest,
	}, nil
}

func candidatesFromApprovedRows(rows []gen.ListApprovedAuthorityFactsByFieldRow) []RateCandidate {
	out := make([]RateCandidate, 0, len(rows))
	for _, r := range rows {
		out = append(out, RateCandidate{
			FactID:       r.ID,
			TownGeoid:    r.TownGeoid,
			TownName:     r.TownName,
			TownState:    r.TownState,
			FieldKey:     r.FieldKey,
			ValueRaw:     r.Value,
			Qualifiers:   r.Qualifiers,
			SourceURL:    r.SourceUrl,
			DisplayOrder: r.DisplayOrder,
		})
	}
	return out
}
