package platform

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// The console links a municipality to its town on the map of New England. The towns are
// platform data (internal/towns), like tenants: plain pool, no WithTenantTx.

var (
	ErrTownNotFound   = errors.New("no town has that id")
	ErrTownTaken      = errors.New("another municipality is linked to that town")
	ErrTownRequired   = errors.New("a town is required")
	ErrInvalidColor   = errors.New("invalid color")
	ErrInvalidWebsite = errors.New("the website is not an http or https address")
	ErrShortQuery     = errors.New("the search needs at least 2 characters")
	ErrInvalidGeoid          = errors.New("invalid town geoid")
	ErrTownLinked            = errors.New("a municipality is linked to that town")
	ErrInvalidResearchStatus = errors.New("invalid research status")
)

var (
	geoidRe = regexp.MustCompile(`^[0-9]{10}$`)
	colorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// SearchTowns finds at most 20 towns whose "name state" contains the query, for example
// "provincetown" or "Provincetown, MA". Commas and repeated spaces do not count.
func (s *Service) SearchTowns(ctx context.Context, query string) ([]gen.SearchTownsRow, error) {
	q := strings.Join(strings.Fields(strings.ReplaceAll(query, ",", " ")), " ")
	if utf8.RuneCountInString(q) < 2 {
		return nil, ErrShortQuery
	}
	if r := []rune(q); len(r) > 100 {
		q = string(r[:100])
	}
	return s.store.Queries().SearchTowns(ctx, likeEscaper.Replace(q))
}

// Town returns one town and the slug of the municipality that links it, if one does.
func (s *Service) Town(ctx context.Context, geoid string) (gen.GetTownRow, error) {
	t, err := s.store.Queries().GetTown(ctx, geoid)
	if errors.Is(err, pgx.ErrNoRows) {
		return gen.GetTownRow{}, ErrTownNotFound
	}
	return t, err
}

// ListAuthorityTowns returns all New England towns with their Authority activation and research state.
func (s *Service) ListAuthorityTowns(ctx context.Context, researchStatus *string) ([]gen.ListAuthorityTownsRow, error) {
	var cleanStatus *string
	if researchStatus != nil {
		trimmed := strings.TrimSpace(*researchStatus)
		if trimmed != "" {
			switch trimmed {
			case "needs_review", "source_changed", "queued", "up_to_date", "not_researched":
				cleanStatus = &trimmed
			default:
				return nil, ErrInvalidResearchStatus
			}
		}
	}
	return s.store.Queries().ListAuthorityTowns(ctx, cleanStatus)
}

// ActivateTownParams identifies the town to activate and optional brand, tier, fee, and features.
type ActivateTownParams struct {
	TownGeoid           string
	PrimaryColor        *string
	Tier                *string
	TransactionFeeCents *int32
	Features            *tenancy.Features
}

// TownStartView computes a map center and zoom level from a town bounding box.
func TownStartView(minLng, minLat, maxLng, maxLat float64) (centerLat, centerLng, zoom float64) {
	centerLng = (minLng + maxLng) / 2
	centerLat = (minLat + maxLat) / 2
	lngSpan := math.Max(maxLng-minLng, 0.005)
	latSpan := math.Max(maxLat-minLat, 0.005)
	z := math.Min(math.Log2(360/lngSpan), math.Log2(180/latSpan)) + 0.5
	z = math.Min(15, math.Max(9, z))
	zoom = math.Round(z*10) / 10
	return centerLat, centerLng, zoom
}

// ActivateTown creates an active Authority from an unlinked town in one transaction.
// It sets the Authority slug from suggested_slug, sets the harbor start view from the town
// boundary, unhides hidden towns, and writes both the platform audit log and the activity feed.
func (s *Service) ActivateTown(ctx context.Context, actor Actor, p ActivateTownParams) (gen.Tenant, error) {
	geoid := strings.TrimSpace(p.TownGeoid)
	if geoid == "" {
		return gen.Tenant{}, ErrTownRequired
	}
	if !geoidRe.MatchString(geoid) {
		return gen.Tenant{}, ErrTownNotFound
	}
	color := "#0ea5e9"
	if p.PrimaryColor != nil {
		if trimmed := strings.TrimSpace(*p.PrimaryColor); trimmed != "" {
			if !colorRe.MatchString(trimmed) {
				return gen.Tenant{}, ErrInvalidColor
			}
			color = strings.ToLower(trimmed)
		}
	}
	tier := tenancy.TierFree
	if p.Tier != nil {
		trimmed := strings.ToLower(strings.TrimSpace(*p.Tier))
		if !tenancy.ValidTier(trimmed) {
			return gen.Tenant{}, ErrInvalidTier
		}
		tier = trimmed
	}
	feeCents := tenancy.DefaultTransactionFeeCents
	if p.TransactionFeeCents != nil {
		if *p.TransactionFeeCents < 0 {
			return gen.Tenant{}, ErrInvalidTransactionFee
		}
		feeCents = *p.TransactionFeeCents
	}
	feats := tenancy.DefaultActiveFeatures()
	if p.Features != nil {
		feats = *p.Features
	}
	featuresRaw, err := json.Marshal(feats)
	if err != nil {
		return gen.Tenant{}, err
	}

	var out gen.Tenant
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		town, err := q.GetTownWithBounds(ctx, geoid)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTownNotFound
		}
		if err != nil {
			return err
		}
		if town.MunicipalitySlug != nil {
			return ErrTownTaken
		}
		if !tenancy.TownShaped(town.SuggestedSlug) {
			return ErrInvalidSlug
		}
		aliasTaken, err := q.SlugAliasExists(ctx, town.SuggestedSlug)
		if err != nil {
			return err
		}
		if aliasTaken {
			return ErrConflict
		}
		t, err := q.CreateTenant(ctx, gen.CreateTenantParams{
			Slug:                town.SuggestedSlug,
			Name:                town.Name,
			PrimaryColor:        color,
			Tier:                &tier,
			TransactionFeeCents: &feeCents,
			Features:            featuresRaw,
		})
		if err != nil {
			return err
		}
		if err := q.SetTenantTown(ctx, gen.SetTenantTownParams{ID: t.ID, TownGeoid: &geoid}); err != nil {
			return err
		}
		if err := q.LockAuthorityLogoSlot(ctx, geoid); err != nil {
			return err
		}
		if logo, err := q.GetApprovedAuthorityLogoByTown(ctx, geoid); err == nil {
			pubURL := authorityLogoPublicURL(t.Slug, logo.Sha256)
			if err := q.SetTenantLogoURL(ctx, gen.SetTenantLogoURLParams{ID: t.ID, LogoUrl: &pubURL}); err != nil {
				return err
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if town.Hidden {
			if err := q.SetTownHidden(ctx, gen.SetTownHiddenParams{Geoid: geoid, Hidden: false}); err != nil {
				return err
			}
		}
		centerLat, centerLng, zoom := TownStartView(town.MinLng, town.MinLat, town.MaxLng, town.MaxLat)
		if err := q.SetFeedTenant(ctx, t.ID.String()); err != nil {
			return err
		}
		if err := q.UpsertHarborSettings(ctx, gen.UpsertHarborSettingsParams{
			TenantID: t.ID, DefaultReservedRadiusM: 15.0, OwnershipVisibility: "occupancy_only",
			CenterLng: &centerLng, CenterLat: &centerLat, DefaultZoom: zoom,
			MooringSwingAllowanceM: 5.0, DepthSafetyMarginM: 0.5, DepthUnit: "ft",
		}); err != nil {
			return err
		}
		detail := map[string]any{
			"slug":                t.Slug,
			"name":                t.Name,
			"townGeoid":           geoid,
			"town":                town.Name + ", " + town.State,
			"primaryColor":        color,
			"tier":                tier,
			"transactionFeeCents": feeCents,
			"features":            feats,
			"centerLat":           centerLat,
			"centerLng":           centerLng,
			"zoom":                zoom,
		}
		if err := insertPlatformAudit(ctx, q, actor, "tenant.activate", &t.ID, detail); err != nil {
			return err
		}
		if err := feed.RecordActing(ctx, q, t.ID, feed.Event{
			Kind:   "setup.municipality",
			Link:   "/console/harbor",
			Detail: map[string]any{"action": "tenant.activate", "detail": detail},
		}, func(actorName string) string {
			if actorName == feed.SystemName {
				actorName = feed.Or(actor.Email, "A platform admin")
			}
			return actorName + " activated the Authority from " + town.Name + ", " + town.State
		}); err != nil {
			return err
		}
		out, err = q.GetTenantByID(ctx, t.ID)
		return err
	})
	if pgerr.IsUniqueViolation(err) {
		if pgerr.IsConstraint(err, "tenants_town_geoid_key") {
			return gen.Tenant{}, ErrTownTaken
		}
		return gen.Tenant{}, ErrConflict
	}
	if err != nil {
		return gen.Tenant{}, err
	}
	if err := s.seedTenantDefaults(ctx, out.ID); err != nil {
		return gen.Tenant{}, err
	}
	return out, nil
}

// TownParams is a change to an Authority's town.
type TownParams struct {
	// TownGeoid is the Census id of the town. Must be a valid non-empty 10-digit geoid.
	TownGeoid *string
	// Website is the town's own site, stored on the town. Nil keeps it; "" clears it.
	Website *string
}

// SetTown links an Authority to its town on the map and sets the town website.
// One town has at most one Authority. Audited: tenant.town. The detail names the previous town
// when the link replaces one (previousTownGeoid).
func (s *Service) SetTown(ctx context.Context, actor Actor, id uuid.UUID, p TownParams) (gen.Tenant, error) {
	if p.TownGeoid == nil {
		return gen.Tenant{}, ErrTownRequired
	}
	g := strings.TrimSpace(*p.TownGeoid)
	if g == "" {
		return gen.Tenant{}, ErrTownRequired
	}
	if !geoidRe.MatchString(g) {
		return gen.Tenant{}, ErrTownNotFound
	}
	geoid := g

	var website *string
	if p.Website != nil {
		w, err := normalizeWebsite(*p.Website)
		if err != nil {
			return gen.Tenant{}, err
		}
		website = w
	}

	var out gen.Tenant
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		t, err := q.GetTenantByID(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		town, err := q.GetTown(ctx, geoid)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTownNotFound
		}
		if err != nil {
			return err
		}
		if town.MunicipalitySlug != nil && *town.MunicipalitySlug != t.Slug {
			return ErrTownTaken
		}
		detail := map[string]any{
			"townGeoid": geoid,
			"town":      town.Name + ", " + town.State,
		}
		// A link that replaces another records the town it leaves.
		if t.TownGeoid != nil && *t.TownGeoid != geoid {
			detail["previousTownGeoid"] = *t.TownGeoid
		}
		if err := q.SetTenantTown(ctx, gen.SetTenantTownParams{ID: id, TownGeoid: &geoid}); err != nil {
			return err
		}
		if err := q.LockAuthorityLogoSlot(ctx, geoid); err != nil {
			return err
		}
		if logo, err := q.GetApprovedAuthorityLogoByTown(ctx, geoid); err == nil {
			pubURL := authorityLogoPublicURL(t.Slug, logo.Sha256)
			if err := q.SetTenantLogoURL(ctx, gen.SetTenantLogoURLParams{ID: id, LogoUrl: &pubURL}); err != nil {
				return err
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		} else if t.TownGeoid != nil && *t.TownGeoid != geoid {
			if err := q.SetTenantLogoURL(ctx, gen.SetTenantLogoURLParams{ID: id, LogoUrl: nil}); err != nil {
				return err
			}
		}
		if town.Hidden {
			if err := q.SetTownHidden(ctx, gen.SetTownHiddenParams{Geoid: geoid, Hidden: false}); err != nil {
				return err
			}
		}
		if p.Website != nil {
			if err := q.SetTownWebsite(ctx, gen.SetTownWebsiteParams{Geoid: geoid, Website: website}); err != nil {
				return err
			}
			detail["website"] = website
		}
		if out, err = q.GetTenantByID(ctx, id); err != nil {
			return err
		}
		return audit(ctx, q, actor, "tenant.town", &id, detail)
	})
	if pgerr.IsUniqueViolation(err) {
		return gen.Tenant{}, ErrTownTaken // two consoles linked the same town at the same time
	}
	if err != nil {
		return gen.Tenant{}, err
	}
	return out, nil
}

// SetTownHidden hides or shows an unlinked town on the public New England map.
// Audited as town.hide or town.unhide when the state changes.
func (s *Service) SetTownHidden(ctx context.Context, actor Actor, geoid string, hidden bool) (gen.GetTownRow, error) {
	g := strings.TrimSpace(geoid)
	if !geoidRe.MatchString(g) {
		return gen.GetTownRow{}, ErrInvalidGeoid
	}
	var out gen.GetTownRow
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		town, err := q.GetTown(ctx, g)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTownNotFound
		}
		if err != nil {
			return err
		}
		if hidden && town.MunicipalitySlug != nil {
			return ErrTownLinked
		}
		if town.Hidden != hidden {
			if err := q.SetTownHidden(ctx, gen.SetTownHiddenParams{Geoid: g, Hidden: hidden}); err != nil {
				return err
			}
			action := "town.unhide"
			if hidden {
				action = "town.hide"
			}
			if err := audit(ctx, q, actor, action, nil, map[string]any{
				"townGeoid": g,
				"town":      town.Name + ", " + town.State,
				"hidden":    hidden,
			}); err != nil {
				return err
			}
		}
		out, err = q.GetTown(ctx, g)
		return err
	})
	if err != nil {
		return gen.GetTownRow{}, err
	}
	return out, nil
}

// SetTownWebsite sets or clears a town's official website and records a platform audit row.
func (s *Service) SetTownWebsite(ctx context.Context, actor Actor, geoid, rawWebsite string) (gen.GetTownRow, error) {
	g := strings.TrimSpace(geoid)
	if !geoidRe.MatchString(g) {
		return gen.GetTownRow{}, ErrInvalidGeoid
	}
	website, err := normalizeWebsite(rawWebsite)
	if err != nil {
		return gen.GetTownRow{}, err
	}
	var out gen.GetTownRow
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		town, err := q.GetTown(ctx, g)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTownNotFound
		}
		if err != nil {
			return err
		}
		if err := q.SetTownWebsite(ctx, gen.SetTownWebsiteParams{Geoid: g, Website: website}); err != nil {
			return err
		}
		if err := audit(ctx, q, actor, "town.website", nil, map[string]any{
			"townGeoid": g,
			"town":      town.Name + ", " + town.State,
			"website":   website,
		}); err != nil {
			return err
		}
		out, err = q.GetTown(ctx, g)
		return err
	})
	if err != nil {
		return gen.GetTownRow{}, err
	}
	return out, nil
}

// normalizeWebsite trims a website. "" means no website (nil). Any other value must be an
// http or https address with a host, at most 300 characters.
func normalizeWebsite(raw string) (*string, error) {
	w := strings.TrimSpace(raw)
	if w == "" {
		return nil, nil
	}
	u, err := url.Parse(w)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(w) > 300 {
		return nil, ErrInvalidWebsite
	}
	return &w, nil
}
