// Package platform holds super-admin (platform-realm) operations that span tenants:
// the municipality lifecycle and the platform audit trail.
// These tables are NOT tenant-scoped (no RLS), so everything runs on the plain pool /
// db.WithTx — never WithTenantTx. Per-tenant data (e.g. a municipality's admins) stays
// in the auth service, which scopes it with WithTenantTx.
package platform

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/permits"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

var (
	ErrNotFound              = errors.New("not found")
	ErrConflict              = errors.New("slug already in use")
	ErrInvalidSlug           = errors.New("invalid slug")
	ErrInvalidName           = errors.New("invalid name")
	ErrInvalidTier           = errors.New("invalid tier")
	ErrInvalidTransactionFee = errors.New("invalid transaction fee")
)

// Actor is the super-admin performing a mutation (recorded in the audit trail).
type Actor struct {
	ID    uuid.UUID
	Email string
}

type Service struct {
	store   *db.Store
	permits *permits.Service
	vessels *vessels.Service
	profile *profile.Service
}

func NewService(store *db.Store, permitsSvc *permits.Service, vesselsSvc *vessels.Service, profileSvc *profile.Service) *Service {
	return &Service{store: store, permits: permitsSvc, vessels: vesselsSvc, profile: profileSvc}
}

func (s *Service) List(ctx context.Context) ([]gen.Tenant, error) {
	return s.store.Queries().ListTenants(ctx)
}

func (s *Service) Get(ctx context.Context, id uuid.UUID) (gen.Tenant, error) {
	t, err := s.store.Queries().GetTenantByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return gen.Tenant{}, ErrNotFound
	}
	return t, err
}

// GetBySlug resolves a municipality by its slug or prior slug alias — used for slug-based
// console URLs. Reuses the existing slug→id lookup, then loads the full row.
func (s *Service) GetBySlug(ctx context.Context, slug string) (gen.Tenant, error) {
	row, err := s.store.Queries().GetTenantBySlugOrAlias(ctx, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return gen.Tenant{}, ErrNotFound
	}
	if err != nil {
		return gen.Tenant{}, err
	}
	return s.Get(ctx, row.ID)
}

// LocationData is a municipality's harbor map start view (center + zoom).
type LocationData struct {
	CenterLat, CenterLng, Zoom float64
}

// GetLocation returns the municipality's start view, or nil if no center is set yet.
// harbor_settings is RLS-scoped, so this runs inside WithTenantTx for that tenant.
func (s *Service) GetLocation(ctx context.Context, tenantID uuid.UUID) (*LocationData, error) {
	var out *LocationData
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		row, e := q.GetHarborSettings(ctx, tenantID)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		if row.CenterLng != nil && row.CenterLat != nil {
			out = &LocationData{CenterLat: *row.CenterLat, CenterLng: *row.CenterLng, Zoom: row.DefaultZoom}
		}
		return nil
	})
	return out, err
}

// SetLocation sets a municipality's harbor start view (center + zoom), preserving any
// existing reserved-radius / ownership-visibility settings (or seeding defaults).
func (s *Service) SetLocation(ctx context.Context, actor Actor, tenantID uuid.UUID, lat, lng, zoom float64) error {
	if _, err := s.Get(ctx, tenantID); err != nil {
		return err // ErrNotFound for an unknown municipality
	}
	return s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		radius, visibility := 15.0, "occupancy_only"
		// Defaults mirror the harbor_settings column defaults (swing allowance 5 m, depth
		// safety margin 0.5 m, depth unit ft) so a location-only update never zeroes a NOT NULL knob.
		allowance, margin := 5.0, 0.5
		depthUnit := "ft"
		var description, season, vhfChannel string
		if cur, e := q.GetHarborSettings(ctx, tenantID); e == nil {
			radius, visibility = cur.DefaultReservedRadiusM, cur.OwnershipVisibility
			allowance, margin = cur.MooringSwingAllowanceM, cur.DepthSafetyMarginM
			if cur.DepthUnit == "m" {
				depthUnit = "m"
			}
			description, season, vhfChannel = cur.Description, cur.Season, cur.VhfChannel
		} else if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		lngp, latp := lng, lat
		if e := q.UpsertHarborSettings(ctx, gen.UpsertHarborSettingsParams{
			TenantID: tenantID, DefaultReservedRadiusM: radius, OwnershipVisibility: visibility,
			CenterLng: &lngp, CenterLat: &latp, DefaultZoom: zoom,
			MooringSwingAllowanceM: allowance, DepthSafetyMarginM: margin, DepthUnit: depthUnit,
			Description: description, Season: season, VhfChannel: vhfChannel,
		}); e != nil {
			return e
		}
		return audit(ctx, q, actor, "tenant.location", &tenantID, map[string]any{"centerLat": lat, "centerLng": lng, "zoom": zoom})
	})
}

type CreateParams struct {
	Slug, Name, PrimaryColor string
	LogoURL                  *string
	TownGeoid                *string
}

// Create adds a municipality. The slug is the address of the town (/<slug>), so Create
// refuses a slug that is invalid or that the router reserves for its own paths.
func (s *Service) Create(ctx context.Context, actor Actor, p CreateParams) (gen.Tenant, error) {
	name := strings.TrimSpace(p.Name)
	if name == "" {
		return gen.Tenant{}, ErrInvalidName
	}
	sl := strings.ToLower(strings.TrimSpace(p.Slug))
	// A valid slug, not a reserved word, and at most 80 characters (the resolver looks up no
	// longer segment).
	if !tenancy.TownShaped(sl) {
		return gen.Tenant{}, ErrInvalidSlug
	}
	var geoid *string
	if p.TownGeoid != nil {
		if g := strings.TrimSpace(*p.TownGeoid); g != "" {
			if !geoidRe.MatchString(g) {
				return gen.Tenant{}, ErrTownNotFound
			}
			geoid = &g
		}
	}
	var out gen.Tenant
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		var town gen.GetTownRow
		if geoid != nil {
			var err error
			town, err = q.GetTown(ctx, *geoid)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrTownNotFound
			}
			if err != nil {
				return err
			}
			if town.MunicipalitySlug != nil {
				return ErrTownTaken
			}
		}
		aliasTaken, err := q.SlugAliasExists(ctx, sl)
		if err != nil {
			return err
		}
		if aliasTaken {
			return ErrConflict
		}
		t, e := q.CreateTenant(ctx, gen.CreateTenantParams{
			Slug: sl, Name: name, PrimaryColor: p.PrimaryColor, LogoUrl: p.LogoURL,
		})
		if e != nil {
			return e
		}
		out = t
		detail := map[string]any{"slug": sl, "name": t.Name}
		if geoid != nil {
			if err := q.SetTenantTown(ctx, gen.SetTenantTownParams{ID: t.ID, TownGeoid: geoid}); err != nil {
				return err
			}
			if err := q.LockAuthorityLogoSlot(ctx, *geoid); err != nil {
				return err
			}
			if logo, err := q.GetApprovedAuthorityLogoByTown(ctx, *geoid); err == nil {
				pubURL := authorityLogoPublicURL(t.Slug, logo.Sha256)
				if err := q.SetTenantLogoURL(ctx, gen.SetTenantLogoURLParams{ID: t.ID, LogoUrl: &pubURL}); err != nil {
					return err
				}
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if town.Hidden {
				if err := q.SetTownHidden(ctx, gen.SetTownHiddenParams{Geoid: *geoid, Hidden: false}); err != nil {
					return err
				}
			}
			out, e = q.GetTenantByID(ctx, t.ID)
			if e != nil {
				return e
			}
			detail["townGeoid"] = *geoid
			detail["town"] = town.Name + ", " + town.State
		}
		return audit(ctx, q, actor, "tenant.create", &t.ID, detail)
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

// seedTenantDefaults writes the built-in permit type, vessel types, and applicant profile
// fields after a tenant row commits. WithTenantTx uses a separate pooled connection, so the
// foreign keys need the committed tenant row. Each seed is idempotent.
func (s *Service) seedTenantDefaults(ctx context.Context, tenantID uuid.UUID) error {
	if err := s.permits.SeedMooringType(ctx, tenantID); err != nil {
		return err
	}
	if err := s.vessels.SeedDefaults(ctx, tenantID); err != nil {
		return err
	}
	return s.profile.SeedDefaults(ctx, tenantID)
}

type UpdateParams struct {
	Name, PrimaryColor, LogoURL *string
	Tier                        *string
	TransactionFeeCents         *int32
	Features                    *tenancy.Features
}

func (s *Service) Update(ctx context.Context, actor Actor, id uuid.UUID, p UpdateParams) (gen.Tenant, error) {
	var namePtr, colorPtr, tierPtr *string
	if p.Name != nil {
		trimmed := strings.TrimSpace(*p.Name)
		if trimmed == "" {
			return gen.Tenant{}, ErrInvalidName
		}
		namePtr = &trimmed
	}
	if p.PrimaryColor != nil {
		trimmed := strings.TrimSpace(*p.PrimaryColor)
		if !colorRe.MatchString(trimmed) {
			return gen.Tenant{}, ErrInvalidColor
		}
		lower := strings.ToLower(trimmed)
		colorPtr = &lower
	}
	if p.Tier != nil {
		trimmed := strings.ToLower(strings.TrimSpace(*p.Tier))
		if !tenancy.ValidTier(trimmed) {
			return gen.Tenant{}, ErrInvalidTier
		}
		tierPtr = &trimmed
	}
	if p.TransactionFeeCents != nil && *p.TransactionFeeCents < 0 {
		return gen.Tenant{}, ErrInvalidTransactionFee
	}
	var featuresRaw []byte
	if p.Features != nil {
		b, err := json.Marshal(p.Features)
		if err != nil {
			return gen.Tenant{}, err
		}
		featuresRaw = b
	}

	var out gen.Tenant
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		cur, e := q.GetTenantByID(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if e != nil {
			return e
		}
		logoURL := p.LogoURL
		if cur.TownGeoid != nil {
			if err := q.LockAuthorityLogoSlot(ctx, *cur.TownGeoid); err != nil {
				return err
			}
			if logo, err := q.GetApprovedAuthorityLogoByTown(ctx, *cur.TownGeoid); err == nil {
				pubURL := authorityLogoPublicURL(cur.Slug, logo.Sha256)
				logoURL = &pubURL
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		t, e := q.UpdateTenant(ctx, gen.UpdateTenantParams{
			ID:                  id,
			Name:                namePtr,
			PrimaryColor:        colorPtr,
			LogoUrl:             logoURL,
			Tier:                tierPtr,
			TransactionFeeCents: p.TransactionFeeCents,
			Features:            featuresRaw,
		})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if e != nil {
			return e
		}
		out = t
		detail := map[string]any{}
		if namePtr != nil {
			detail["name"] = *namePtr
		}
		if colorPtr != nil {
			detail["primaryColor"] = *colorPtr
		}
		if tierPtr != nil {
			detail["tier"] = *tierPtr
		}
		if p.TransactionFeeCents != nil {
			detail["transactionFeeCents"] = *p.TransactionFeeCents
		}
		if p.Features != nil {
			detail["features"] = *p.Features
		}
		action := "tenant.update"
		if (tierPtr != nil || p.TransactionFeeCents != nil || p.Features != nil) && namePtr == nil && colorPtr == nil && p.LogoURL == nil {
			action = "tenant.tier.update"
		}
		return audit(ctx, q, actor, action, &id, detail)
	})
	if err != nil {
		return gen.Tenant{}, err
	}
	return out, nil
}

func insertPlatformAudit(ctx context.Context, q *gen.Queries, a Actor, action string, tenantID *uuid.UUID, detail map[string]any) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	p := gen.InsertPlatformAuditParams{ActorEmail: a.Email, Action: action, Detail: b}
	if a.ID != uuid.Nil {
		p.ActorAdminID = pgtype.UUID{Bytes: a.ID, Valid: true}
	}
	if tenantID != nil {
		p.TenantID = pgtype.UUID{Bytes: *tenantID, Valid: true}
	}
	return q.InsertPlatformAudit(ctx, p)
}

func audit(ctx context.Context, q *gen.Queries, a Actor, action string, tenantID *uuid.UUID, detail map[string]any) error {
	if err := insertPlatformAudit(ctx, q, a, action, tenantID, detail); err != nil {
		return err
	}
	if tenantID == nil || action == "tenant.create" {
		return nil // a new municipality has no one to show it to yet
	}
	// The change goes in that municipality's feed too, in the same transaction. A platform
	// transaction has no tenant, so set it here (transaction-local) for the feed's RLS.
	if err := q.SetFeedTenant(ctx, tenantID.String()); err != nil {
		return err
	}
	return feed.RecordActing(ctx, q, *tenantID, feed.Event{
		Kind: "setup.municipality", Link: "/admin/harbor", Detail: map[string]any{"action": action, "detail": detail},
	}, func(actor string) string {
		if actor == feed.SystemName {
			actor = feed.Or(a.Email, "A platform admin")
		}
		return actor + " " + municipalitySentence(action, detail)
	})
}

// municipalitySentence is the rest of the sentence of a platform change to a municipality. Pure.
func authorityLogoPublicURL(slug, sha256Hex string) string {
	ver := sha256Hex
	if len(ver) >= 12 {
		ver = ver[:12]
	}
	return "/api/v1/authorities/" + url.PathEscape(slug) + "/logo?v=" + ver
}

func municipalitySentence(action string, d map[string]any) string {
	switch action {
	case "tenant.update":
		return "changed the name or branding of the municipality"
	case "tenant.tier.update":
		return "updated the tier, fee, or features of the Authority"
	case "tenant.location":
		return "moved the start view of the harbor map"
	case "tenant.town":
		return "linked the municipality to its town on the map"
	}
	return strings.ReplaceAll(action, ".", " ")
}
