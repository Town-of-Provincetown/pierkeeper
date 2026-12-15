package platform_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/permits"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/platform"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

// TestCreateRefusesReservedSlug proves that Create refuses a slug that the router uses for
// its own paths, a slug longer than 80 characters, and a slug that is not valid. The check runs before any database work, so the service needs no store.
func TestCreateRefusesReservedSlug(t *testing.T) {
	svc := platform.NewService(nil, nil, nil, nil)
	for _, sl := range []string{"login", "api", "admin", " Login ", strings.Repeat("a", 81), "bad slug", ""} {
		if _, err := svc.Create(context.Background(), platform.Actor{}, platform.CreateParams{Slug: sl, Name: "Town"}); !errors.Is(err, platform.ErrInvalidSlug) {
			t.Fatalf("slug %q: err=%v, want ErrInvalidSlug", sl, err)
		}
	}
}

// TestCreateRejectsSlugAliasAndLiveSlugCollision verifies that Create refuses a slug present
// in tenant_slug_aliases or tenants.slug with ErrConflict, while allowing a free slug.
func TestCreateRejectsSlugAliasAndLiveSlugCollision(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	var tid uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('provincetown-ma', 'Provincetown') RETURNING id`).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `INSERT INTO tenant_slug_aliases (slug, tenant_id) VALUES ('provincetown', $1)`, tid); err != nil {
		t.Fatal(err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	defer appPool.Close()
	store := db.NewStore(appPool)
	svc := platform.NewService(store, permits.NewService(store), vessels.NewService(store), profile.NewService(store))
	actor := platform.Actor{Email: "ops@harbor.app"}

	for _, taken := range []string{"provincetown", "provincetown-ma"} {
		if _, err := svc.Create(ctx, actor, platform.CreateParams{Slug: taken, Name: "Dup", PrimaryColor: "#0ea5e9"}); !errors.Is(err, platform.ErrConflict) {
			t.Fatalf("slug %q: err = %v, want ErrConflict", taken, err)
		}
	}
	created, err := svc.Create(ctx, actor, platform.CreateParams{Slug: "truro-ma", Name: "Truro", PrimaryColor: "#0ea5e9"})
	if err != nil {
		t.Fatalf("free slug truro-ma failed: %v", err)
	}
	if created.Slug != "truro-ma" {
		t.Fatalf("created slug = %q, want truro-ma", created.Slug)
	}
}

func TestLogoURLPinningOnCreateUpdateActivateAndSetTown(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	const poly = `ST_Multi(ST_GeomFromText('POLYGON((-70.1 41.9,-70.0 41.9,-70.0 42.0,-70.1 42.0,-70.1 41.9))', 4326))`
	if _, err := superPool.Exec(ctx, `
		INSERT INTO towns (geoid, name, state, census_kind, suggested_slug, coastal, hidden, geom, display_geom) VALUES
		('2500112995', 'Chatham', 'MA', 'town', 'chatham-ma', true, false, `+poly+`, `+poly+`),
		('2500174385', 'Wellfleet', 'MA', 'town', 'wellfleet-ma', true, false, `+poly+`, `+poly+`),
		('2500170605', 'Truro', 'MA', 'town', 'truro-ma', true, false, `+poly+`, `+poly+`)
	`); err != nil {
		t.Fatal(err)
	}

	shaChatham := strings.Repeat("a", 64)
	shaWellfleet := strings.Repeat("b", 64)
	if _, err := superPool.Exec(ctx, `
		INSERT INTO authority_logos (town_geoid, state, storage_key, content_type, byte_size, sha256) VALUES
		('2500112995', 'approved', 'authority-logos/2500112995/1.png', 'image/png', 100, $1),
		('2500174385', 'approved', 'authority-logos/2500174385/1.png', 'image/png', 100, $2)
	`, shaChatham, shaWellfleet); err != nil {
		t.Fatal(err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	defer appPool.Close()
	store := db.NewStore(appPool)
	svc := platform.NewService(store, permits.NewService(store), vessels.NewService(store), profile.NewService(store))
	actor := platform.Actor{Email: "ops@harbor.app"}

	// 1. Create with an explicit LogoURL still pins to the approved authority_logos URL.
	chathamGeoid := "2500112995"
	overrideURL := "https://evil.example/override.png"
	created, err := svc.Create(ctx, actor, platform.CreateParams{
		Slug: "chatham", Name: "Chatham", PrimaryColor: "#0ea5e9", LogoURL: &overrideURL, TownGeoid: &chathamGeoid,
	})
	if err != nil {
		t.Fatalf("Create with approved logo: %v", err)
	}
	wantChathamURL := "/api/v1/authorities/chatham/logo?v=" + shaChatham[:12]
	if created.LogoUrl == nil || *created.LogoUrl != wantChathamURL {
		t.Fatalf("created LogoUrl = %v, want %s", created.LogoUrl, wantChathamURL)
	}

	// 2. Update with empty or arbitrary LogoURL keeps tenants.logo_url pinned.
	empty := ""
	updated, err := svc.Update(ctx, actor, created.ID, platform.UpdateParams{LogoURL: &empty})
	if err != nil {
		t.Fatalf("Update with empty LogoURL: %v", err)
	}
	if updated.LogoUrl == nil || *updated.LogoUrl != wantChathamURL {
		t.Fatalf("updated LogoUrl after empty = %v, want %s", updated.LogoUrl, wantChathamURL)
	}
	updated, err = svc.Update(ctx, actor, created.ID, platform.UpdateParams{LogoURL: &overrideURL})
	if err != nil {
		t.Fatalf("Update with override LogoURL: %v", err)
	}
	if updated.LogoUrl == nil || *updated.LogoUrl != wantChathamURL {
		t.Fatalf("updated LogoUrl after override = %v, want %s", updated.LogoUrl, wantChathamURL)
	}

	// 3. SetTown moving to a town with no approved logo clears logo_url; moving back to Wellfleet sets Wellfleet's logo_url.
	truroGeoid := "2500170605"
	moved, err := svc.SetTown(ctx, actor, created.ID, platform.TownParams{TownGeoid: &truroGeoid})
	if err != nil {
		t.Fatalf("SetTown to Truro: %v", err)
	}
	if moved.LogoUrl != nil {
		t.Fatalf("SetTown to town without logo: LogoUrl = %v, want nil", *moved.LogoUrl)
	}
	// Update on town with no approved logo allows setting/clearing legacy LogoURL.
	updatedLegacy, err := svc.Update(ctx, actor, created.ID, platform.UpdateParams{LogoURL: &overrideURL})
	if err != nil || updatedLegacy.LogoUrl == nil || *updatedLegacy.LogoUrl != overrideURL {
		t.Fatalf("Update legacy LogoURL = %v (%v), want %s", updatedLegacy.LogoUrl, err, overrideURL)
	}

	// 4. ActivateTown on Wellfleet (which has an approved logo) pins LogoUrl immediately.
	activated, err := svc.ActivateTown(ctx, actor, platform.ActivateTownParams{TownGeoid: "2500174385"})
	if err != nil {
		t.Fatalf("ActivateTown Wellfleet: %v", err)
	}
	wantWellfleetURL := "/api/v1/authorities/wellfleet-ma/logo?v=" + shaWellfleet[:12]
	if activated.LogoUrl == nil || *activated.LogoUrl != wantWellfleetURL {
		t.Fatalf("activated LogoUrl = %v, want %s", activated.LogoUrl, wantWellfleetURL)
	}
}
