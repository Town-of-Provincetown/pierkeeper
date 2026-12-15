package spatial

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

const (
	chartSearchPerTenantLimit int32 = 10
	chartSearchMaxResults           = 8
)

var chartSearchLikeEscaper = strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_")

// ChartSearchHarbor is a public harbor match returned by SearchPublicChart.
type ChartSearchHarbor struct {
	ID         uuid.UUID
	Name       string
	TenantSlug string
	TenantName string
	State      *string
	Lng        float64
	Lat        float64
}

// ChartSearchMooring is a public mooring match returned by SearchPublicChart.
type ChartSearchMooring struct {
	ID         uuid.UUID
	Label      string
	Status     *string
	TenantSlug string
	TenantName string
	State      *string
	Lng        float64
	Lat        float64
}

// ChartSearchResult holds public harbor and mooring matches across active Authorities.
type ChartSearchResult struct {
	Harbors  []ChartSearchHarbor
	Moorings []ChartSearchMooring
}

func rankChartText(text, lowerQuery string) int {
	lowerText := strings.ToLower(text)
	if lowerText == lowerQuery {
		return 0
	}
	if strings.HasPrefix(lowerText, lowerQuery) {
		return 1
	}
	return 2
}

// SearchPublicChart searches named harbors and visible moorings across all active Authorities.
// It excludes expired, removed, and derelict moorings, omits mooring status when
// ownership_visibility is fully_hidden, and never exposes owner or vessel details.
func (s *Service) SearchPublicChart(ctx context.Context, query string) (ChartSearchResult, error) {
	out := ChartSearchResult{
		Harbors:  []ChartSearchHarbor{},
		Moorings: []ChartSearchMooring{},
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return out, nil
	}
	if r := []rune(q); len(r) > 100 {
		q = string(r[:100])
	}
	pattern := chartSearchLikeEscaper.Replace(q)
	lowerQ := strings.ToLower(q)

	tenants, err := s.store.Queries().ListSearchableTenants(ctx)
	if err != nil {
		return ChartSearchResult{}, err
	}

	for _, t := range tenants {
		err := s.store.WithTenantTx(ctx, t.ID, func(queries *gen.Queries) error {
			policy := "occupancy_only"
			if st, se := queries.GetHarborSettings(ctx, t.ID); se == nil {
				policy = st.OwnershipVisibility
			} else if !errors.Is(se, pgx.ErrNoRows) {
				return se
			}

			harbors, he := queries.SearchPublicHarbors(ctx, gen.SearchPublicHarborsParams{
				Pattern: pattern,
				MaxRows: chartSearchPerTenantLimit,
			})
			if he != nil {
				return he
			}
			for _, h := range harbors {
				out.Harbors = append(out.Harbors, ChartSearchHarbor{
					ID:         h.ID,
					Name:       h.Name,
					TenantSlug: t.Slug,
					TenantName: t.Name,
					State:      t.State,
					Lng:        h.Lng,
					Lat:        h.Lat,
				})
			}

			moorings, me := queries.SearchPublicMoorings(ctx, gen.SearchPublicMooringsParams{
				Pattern: pattern,
				MaxRows: chartSearchPerTenantLimit,
			})
			if me != nil {
				return me
			}
			for _, m := range moorings {
				var status *string
				if policy != "fully_hidden" {
					st := m.Status
					status = &st
				}
				out.Moorings = append(out.Moorings, ChartSearchMooring{
					ID:         m.ID,
					Label:      m.Label,
					Status:     status,
					TenantSlug: t.Slug,
					TenantName: t.Name,
					State:      t.State,
					Lng:        m.Lng,
					Lat:        m.Lat,
				})
			}
			return nil
		})
		if err != nil {
			return ChartSearchResult{}, err
		}
	}

	sort.Slice(out.Harbors, func(i, j int) bool {
		a, b := out.Harbors[i], out.Harbors[j]
		ra, rb := rankChartText(a.Name, lowerQ), rankChartText(b.Name, lowerQ)
		if ra != rb {
			return ra < rb
		}
		if la, lb := strings.ToLower(a.Name), strings.ToLower(b.Name); la != lb {
			return la < lb
		}
		if ta, tb := strings.ToLower(a.TenantName), strings.ToLower(b.TenantName); ta != tb {
			return ta < tb
		}
		return a.ID.String() < b.ID.String()
	})
	if len(out.Harbors) > chartSearchMaxResults {
		out.Harbors = out.Harbors[:chartSearchMaxResults]
	}

	sort.Slice(out.Moorings, func(i, j int) bool {
		a, b := out.Moorings[i], out.Moorings[j]
		ra, rb := rankChartText(a.Label, lowerQ), rankChartText(b.Label, lowerQ)
		if ra != rb {
			return ra < rb
		}
		if la, lb := strings.ToLower(a.Label), strings.ToLower(b.Label); la != lb {
			return la < lb
		}
		if ta, tb := strings.ToLower(a.TenantName), strings.ToLower(b.TenantName); ta != tb {
			return ta < tb
		}
		return a.ID.String() < b.ID.String()
	})
	if len(out.Moorings) > chartSearchMaxResults {
		out.Moorings = out.Moorings[:chartSearchMaxResults]
	}

	return out, nil
}
