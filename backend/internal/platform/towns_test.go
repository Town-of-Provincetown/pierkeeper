package platform_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/platform"
)

// SetTown refuses a website that is not an http or https address, and a geoid that is not 10
// digits, before any database work. The service needs no store.
func TestSetTownRefusesBadInput(t *testing.T) {
	ctx := context.Background()
	svc := platform.NewService(nil, nil, nil, nil)
	geoid := "2500155500"
	for name, w := range map[string]string{
		"ftp":            "ftp://provincetown.org",
		"no scheme":      "www.provincetown-ma.gov",
		"no host":        "https://",
		"too long":       "https://x.org/" + strings.Repeat("a", 300),
		"javascript url": "javascript:alert(1)",
	} {
		if _, err := svc.SetTown(ctx, platform.Actor{}, uuid.New(), platform.TownParams{TownGeoid: &geoid, Website: &w}); !errors.Is(err, platform.ErrInvalidWebsite) {
			t.Fatalf("%s: website %q: err=%v, want ErrInvalidWebsite", name, w, err)
		}
	}
	for _, g := range []string{"25001", "250015550x", "25001555001"} {
		if _, err := svc.SetTown(ctx, platform.Actor{}, uuid.New(), platform.TownParams{TownGeoid: &g}); !errors.Is(err, platform.ErrTownNotFound) {
			t.Fatalf("geoid %q: err=%v, want ErrTownNotFound", g, err)
		}
	}
	empty := "   "
	for name, g := range map[string]*string{"nil": nil, "empty": &empty} {
		if _, err := svc.SetTown(ctx, platform.Actor{}, uuid.New(), platform.TownParams{TownGeoid: g}); !errors.Is(err, platform.ErrTownRequired) {
			t.Fatalf("%s geoid: err=%v, want ErrTownRequired", name, err)
		}
	}
}

// ActivateTown refuses a bad geoid or an invalid hex color before any database work.
func TestActivateTownRefusesBadInput(t *testing.T) {
	ctx := context.Background()
	svc := platform.NewService(nil, nil, nil, nil)
	for _, empty := range []string{"", "   "} {
		if _, err := svc.ActivateTown(ctx, platform.Actor{}, platform.ActivateTownParams{TownGeoid: empty}); !errors.Is(err, platform.ErrTownRequired) {
			t.Fatalf("empty geoid %q: err=%v, want ErrTownRequired", empty, err)
		}
	}
	for _, bad := range []string{"25001", "250017060x", "25001706051"} {
		if _, err := svc.ActivateTown(ctx, platform.Actor{}, platform.ActivateTownParams{TownGeoid: bad}); !errors.Is(err, platform.ErrTownNotFound) {
			t.Fatalf("geoid %q: err=%v, want ErrTownNotFound", bad, err)
		}
	}
	for _, color := range []string{"red", "#fff", "#12345g", "0ea5e9"} {
		c := color
		if _, err := svc.ActivateTown(ctx, platform.Actor{}, platform.ActivateTownParams{TownGeoid: "2500155500", PrimaryColor: &c}); !errors.Is(err, platform.ErrInvalidColor) {
			t.Fatalf("color %q: err=%v, want ErrInvalidColor", color, err)
		}
	}
}

// TownStartView computes center coordinates and a clamped zoom level from bounds.
func TestTownStartView(t *testing.T) {
	lat, lng, zoom := platform.TownStartView(-70.25, 42.02, -70.15, 42.08)
	if lat != 42.05 || lng != -70.2 {
		t.Fatalf("center = (%v, %v), want (42.05, -70.2)", lat, lng)
	}
	if zoom < 9 || zoom > 15 {
		t.Fatalf("zoom = %v, want in [9, 15]", zoom)
	}
	// Very large span clamps to 9, very small span clamps to 15.
	_, _, minZoom := platform.TownStartView(-80, 40, -60, 50)
	if minZoom != 9 {
		t.Fatalf("large span zoom = %v, want 9", minZoom)
	}
	_, _, maxZoom := platform.TownStartView(-70.1, 42.0, -70.1001, 42.0001)
	if maxZoom != 15 {
		t.Fatalf("small span zoom = %v, want 15", maxZoom)
	}
}

// SearchTowns needs 2 characters after it removes commas and spaces.
func TestSearchTownsNeedsTwoCharacters(t *testing.T) {
	svc := platform.NewService(nil, nil, nil, nil)
	for _, q := range []string{"", " ", "p", " ,p, "} {
		if _, err := svc.SearchTowns(context.Background(), q); !errors.Is(err, platform.ErrShortQuery) {
			t.Fatalf("query %q: err=%v, want ErrShortQuery", q, err)
		}
	}
}

// Create refuses a blank name and a bad town geoid before any database work.
func TestCreateRefusesBadNameAndTownGeoid(t *testing.T) {
	svc := platform.NewService(nil, nil, nil, nil)
	if _, err := svc.Create(context.Background(), platform.Actor{}, platform.CreateParams{Slug: "truro", Name: "   "}); !errors.Is(err, platform.ErrInvalidName) {
		t.Fatalf("blank name: err=%v, want ErrInvalidName", err)
	}
	for _, bad := range []string{"25001", "250017060x", "25001706051"} {
		if _, err := svc.Create(context.Background(), platform.Actor{}, platform.CreateParams{Slug: "truro", Name: "Truro", TownGeoid: &bad}); !errors.Is(err, platform.ErrTownNotFound) {
			t.Fatalf("bad geoid %q: err=%v, want ErrTownNotFound", bad, err)
		}
	}
}

// SetTownHidden refuses a geoid that is not 10 digits before any database work.
func TestSetTownHiddenRefusesBadGeoid(t *testing.T) {
	svc := platform.NewService(nil, nil, nil, nil)
	for _, bad := range []string{"", "25001", "250017060x", "25001706051"} {
		if _, err := svc.SetTownHidden(context.Background(), platform.Actor{}, bad, true); !errors.Is(err, platform.ErrInvalidGeoid) {
			t.Fatalf("geoid %q: err=%v, want ErrInvalidGeoid", bad, err)
		}
	}
}
