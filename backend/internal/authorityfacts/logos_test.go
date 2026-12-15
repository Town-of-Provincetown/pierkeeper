package authorityfacts_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/authorityfacts"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

func makeLogoTestPNG(w, h int) []byte {
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	im.Set(0, 0, color.RGBA{R: 14, G: 165, B: 233, A: 255})
	var buf bytes.Buffer
	_ = png.Encode(&buf, im)
	return buf.Bytes()
}

func TestLogoHelpersAndSourceClassification(t *testing.T) {
	if got := authorityfacts.LogoVersionTag("abc"); got != "abc" {
		t.Fatalf("LogoVersionTag(short) = %q, want abc", got)
	}
	if got := authorityfacts.LogoVersionTag("0123456789abcdef"); got != "0123456789ab" {
		t.Fatalf("LogoVersionTag(long) = %q, want 0123456789ab", got)
	}

	// Bad sourceUrl
	if _, _, _, err := authorityfacts.ClassifyAndValidateLogoSource("wellfleet-ma.gov", "ftp://bad.example/logo.png", nil); err == nil {
		t.Fatal("expected bad sourceUrl error")
	}
	// Bad linkedFromUrl
	badLinked := "ftp://www.wellfleet-ma.gov/harbor"
	if _, _, _, err := authorityfacts.ClassifyAndValidateLogoSource("wellfleet-ma.gov", "https://portal.civicplus.com/seal.png", &badLinked); err == nil {
		t.Fatal("expected bad linkedFromUrl error")
	}
	// State domain source
	if _, kind, _, err := authorityfacts.ClassifyAndValidateLogoSource("wellfleet-ma.gov", "https://www.mass.gov/seal.png", nil); err != nil || kind != authorityfacts.SourceState {
		t.Fatalf("state source = (%q, %v), want %q", kind, err, authorityfacts.SourceState)
	}
	// Vendor portal with valid linkedFromUrl on official domain
	goodLinked := "https://www.wellfleet-ma.gov/harbor"
	if _, kind, cleanLinked, err := authorityfacts.ClassifyAndValidateLogoSource("wellfleet-ma.gov", "https://portal.civicplus.com/seal.png", &goodLinked); err != nil || kind != authorityfacts.SourceVendorPortal || cleanLinked == nil {
		t.Fatalf("vendor source with official link = (%q, %v, %v)", kind, cleanLinked, err)
	}
	// Vendor portal with untrusted linkedFromUrl
	evilLinked := "https://random.example/harbor"
	if _, _, _, err := authorityfacts.ClassifyAndValidateLogoSource("wellfleet-ma.gov", "https://portal.civicplus.com/seal.png", &evilLinked); err == nil {
		t.Fatal("expected untrusted linkedFromUrl error")
	}
	// Untrusted sourceUrl when officialDomain is known vs unknown
	if _, _, _, err := authorityfacts.ClassifyAndValidateLogoSource("wellfleet-ma.gov", "https://random.example/seal.png", nil); err == nil {
		t.Fatal("expected untrusted sourceUrl error with officialDomain")
	}
	if _, _, _, err := authorityfacts.ClassifyAndValidateLogoSource("", "https://random.example/seal.png", nil); err == nil {
		t.Fatal("expected untrusted sourceUrl error without officialDomain")
	}
}

func TestAuthorityLogoEdgePathsAndLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svcNoBlob, superPool, keyID := setupResearchService(t)
	agentActor := authorityfacts.Actor{Name: "Research bot (API key)", KeyID: keyID}

	var reviewerID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		WITH i AS (
			INSERT INTO identities (status, is_platform_admin)
			VALUES ('active', true)
			RETURNING id
		), e AS (
			INSERT INTO identity_emails (identity_id, email, is_primary)
			SELECT id, 'logo-reviewer@harbor.app', true FROM i
		)
		SELECT id FROM i`).Scan(&reviewerID); err != nil {
		t.Fatalf("seed reviewer: %v", err)
	}
	reviewer := authorityfacts.Actor{ID: reviewerID, Name: "logo-reviewer@harbor.app"}

	pngBytes := makeLogoTestPNG(40, 40)

	// 1. Service with nil blob returns ErrNoLogoStorage across read/write methods.
	if _, err := svcNoBlob.ProposeAuthorityLogo(ctx, agentActor, "wellfleet-ma", pngBytes, "https://www.mass.gov/seal.png", nil); !errors.Is(err, authorityfacts.ErrNoLogoStorage) {
		t.Fatalf("ProposeAuthorityLogo(nil blob) = %v, want ErrNoLogoStorage", err)
	}
	if _, err := svcNoBlob.UploadAuthorityLogo(ctx, reviewer, "wellfleet-ma", pngBytes); !errors.Is(err, authorityfacts.ErrNoLogoStorage) {
		t.Fatalf("UploadAuthorityLogo(nil blob) = %v, want ErrNoLogoStorage", err)
	}
	if _, _, err := svcNoBlob.OpenApprovedLogoForPublicBySlug(ctx, "wellfleet-ma"); !errors.Is(err, authorityfacts.ErrNoLogoStorage) {
		t.Fatalf("OpenApprovedLogoForPublicBySlug(nil blob) = %v, want ErrNoLogoStorage", err)
	}
	if _, _, err := svcNoBlob.OpenApprovedLogoForPublicByGeoid(ctx, "2500174385"); !errors.Is(err, authorityfacts.ErrNoLogoStorage) {
		t.Fatalf("OpenApprovedLogoForPublicByGeoid(nil blob) = %v, want ErrNoLogoStorage", err)
	}
	if _, _, err := svcNoBlob.OpenLogoFileForConsole(ctx, "wellfleet-ma", uuid.New()); !errors.Is(err, authorityfacts.ErrNoLogoStorage) {
		t.Fatalf("OpenLogoFileForConsole(nil blob) = %v, want ErrNoLogoStorage", err)
	}

	// Configure blob storage on svcNoBlob (now svc).
	blob, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	svc := svcNoBlob
	svc.SetBlob(blob)

	// 2. Unlinked customer tenant with a legacy tenants.logo_url cannot upload/propose/open, and hidden town returns ErrTownNotFound.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO tenants (slug, name, primary_color, logo_url)
		VALUES ('unlinked-marina', 'Unlinked Marina', '#0ea5e9', 'https://legacy.example/logo.png')`); err != nil {
		t.Fatalf("seed unlinked tenant: %v", err)
	}
	if st, err := svc.GetAuthorityLogoState(ctx, "unlinked-marina"); err != nil || st.Approved != nil || st.Proposed != nil {
		t.Fatalf("GetAuthorityLogoState(unlinked) = (%+v, %v), want empty", st, err)
	}
	if _, err := svc.UploadAuthorityLogo(ctx, reviewer, "unlinked-marina", pngBytes); err == nil {
		t.Fatal("UploadAuthorityLogo(unlinked) expected conflict error")
	}
	if _, err := svc.DecideAuthorityLogo(ctx, reviewer, "unlinked-marina", authorityfacts.LogoDecisionRemove, nil); err == nil {
		t.Fatal("DecideAuthorityLogo(unlinked) expected conflict error")
	}
	if _, _, err := svc.OpenApprovedLogoForPublicBySlug(ctx, "unlinked-marina"); !errors.Is(err, authorityfacts.ErrLogoNotFound) {
		t.Fatalf("OpenApprovedLogoForPublicBySlug(unlinked) = %v, want ErrLogoNotFound", err)
	}
	if _, _, err := svc.OpenLogoFileForConsole(ctx, "unlinked-marina", uuid.New()); !errors.Is(err, authorityfacts.ErrLogoNotFound) {
		t.Fatalf("OpenLogoFileForConsole(unlinked) = %v, want ErrLogoNotFound", err)
	}

	// Seed a hidden non-customer town and a linked tenant with legacy logo_url only (no authority_logos row).
	const poly = `ST_Multi(ST_GeomFromText('POLYGON((-70.1 41.9,-70.0 41.9,-70.0 42.0,-70.1 42.0,-70.1 41.9))', 4326))`
	if _, err := superPool.Exec(ctx, `
		INSERT INTO towns (geoid, name, state, census_kind, suggested_slug, coastal, hidden, website, geom, display_geom)
		VALUES
			('2500199999', 'Hidden Harbor', 'MA', 'town', 'hidden-ma', true, true, 'https://www.hidden-ma.gov', `+poly+`, `+poly+`),
			('2500188888', 'Legacy Harbor', 'MA', 'town', 'legacy-ma', true, false, 'https://www.legacy-ma.gov', `+poly+`, `+poly+`)`); err != nil {
		t.Fatalf("seed towns: %v", err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO tenants (slug, name, primary_color, town_geoid, logo_url)
		VALUES ('legacy-ma', 'Legacy Harbor', '#0ea5e9', '2500188888', 'https://legacy.example/old.png')`); err != nil {
		t.Fatalf("seed legacy tenant: %v", err)
	}

	// Hidden non-customer town returns ErrTownNotFound on public endpoints.
	if _, _, err := svc.OpenApprovedLogoForPublicBySlug(ctx, "hidden-ma"); !errors.Is(err, authorityfacts.ErrTownNotFound) {
		t.Fatalf("OpenApprovedLogoForPublicBySlug(hidden) = %v, want ErrTownNotFound", err)
	}
	if _, _, err := svc.OpenApprovedLogoForPublicByGeoid(ctx, "2500199999"); !errors.Is(err, authorityfacts.ErrTownNotFound) {
		t.Fatalf("OpenApprovedLogoForPublicByGeoid(hidden) = %v, want ErrTownNotFound", err)
	}
	if _, _, err := svc.OpenApprovedLogoForPublicByGeoid(ctx, "not-a-geoid"); err == nil {
		t.Fatal("OpenApprovedLogoForPublicByGeoid(bad) expected error")
	}
	if _, _, err := svc.OpenApprovedLogoForPublicByGeoid(ctx, "2500174385"); !errors.Is(err, authorityfacts.ErrLogoNotFound) {
		t.Fatalf("OpenApprovedLogoForPublicByGeoid(no logo) = %v, want ErrLogoNotFound", err)
	}

	// Removing legacy logo_url without an authority_logos row clears tenants.logo_url cleanly.
	if _, err := svc.DecideAuthorityLogo(ctx, reviewer, "legacy-ma", authorityfacts.LogoDecisionRemove, nil); err != nil {
		t.Fatalf("DecideAuthorityLogo(remove legacy) = %v", err)
	}
	var legacyLogo *string
	if err := superPool.QueryRow(ctx, `SELECT logo_url FROM tenants WHERE slug = 'legacy-ma'`).Scan(&legacyLogo); err != nil || legacyLogo != nil {
		t.Fatalf("legacy tenants.logo_url after remove = %v (%v), want nil", legacyLogo, err)
	}
	if _, err := svc.DecideAuthorityLogo(ctx, reviewer, "legacy-ma", authorityfacts.LogoDecisionRemove, nil); !errors.Is(err, authorityfacts.ErrLogoNotFound) {
		t.Fatalf("second remove on legacy-ma = %v, want ErrLogoNotFound", err)
	}

	// 3. Propose/Upload/Decide validation & console workspace logo integration.
	if _, err := svc.ProposeAuthorityLogo(ctx, agentActor, "", pngBytes, "https://www.mass.gov/seal.png", nil); !errors.Is(err, authorityfacts.ErrTownNotFound) {
		t.Fatalf("ProposeAuthorityLogo(empty slug) = %v, want ErrTownNotFound", err)
	}
	if _, err := svc.ProposeAuthorityLogo(ctx, agentActor, "unknown-slug", pngBytes, "https://www.mass.gov/seal.png", nil); !errors.Is(err, authorityfacts.ErrTownNotFound) {
		t.Fatalf("ProposeAuthorityLogo(unknown slug) = %v, want ErrTownNotFound", err)
	}
	if _, err := svc.ProposeAuthorityLogo(ctx, agentActor, "wellfleet-ma", []byte("not-an-image"), "https://www.mass.gov/seal.png", nil); err == nil {
		t.Fatal("ProposeAuthorityLogo(invalid bytes) expected error")
	}
	if _, err := svc.UploadAuthorityLogo(ctx, reviewer, "wellfleet-ma", []byte("not-an-image")); err == nil {
		t.Fatal("UploadAuthorityLogo(invalid bytes) expected error")
	}

	// Invalid decisions and missing pending proposals.
	if _, err := svc.DecideAuthorityLogo(ctx, reviewer, "wellfleet-ma", "bogus", nil); err == nil {
		t.Fatal("expected error on invalid decision")
	}
	if _, err := svc.DecideAuthorityLogo(ctx, reviewer, "wellfleet-ma", authorityfacts.LogoDecisionApprove, nil); err == nil {
		t.Fatal("expected conflict on approve with no pending")
	}
	if _, err := svc.DecideAuthorityLogo(ctx, reviewer, "wellfleet-ma", authorityfacts.LogoDecisionReject, nil); err == nil {
		t.Fatal("expected conflict on reject with no pending")
	}

	// Propose, reject with blank reason (optional; trims to nil), then re-propose and reject with reason, inspect console file for rejected logo -> ErrLogoNotFound.
	propRec, err := svc.ProposeAuthorityLogo(ctx, agentActor, "wellfleet-ma", pngBytes, "https://www.mass.gov/seal.png", nil)
	if err != nil {
		t.Fatalf("ProposeAuthorityLogo(wellfleet-ma): %v", err)
	}
	blankReason := "   "
	if _, err := svc.DecideAuthorityLogo(ctx, reviewer, "wellfleet-ma", authorityfacts.LogoDecisionReject, &blankReason); err != nil {
		t.Fatalf("DecideAuthorityLogo(reject blank reason): %v", err)
	}
	propRec, err = svc.ProposeAuthorityLogo(ctx, agentActor, "wellfleet-ma", pngBytes, "https://www.mass.gov/seal1.png", nil)
	if err != nil {
		t.Fatalf("ProposeAuthorityLogo(wellfleet-ma retry): %v", err)
	}
	badReason := "Low resolution"
	if _, err := svc.DecideAuthorityLogo(ctx, reviewer, "wellfleet-ma", authorityfacts.LogoDecisionReject, &badReason); err != nil {
		t.Fatalf("DecideAuthorityLogo(reject): %v", err)
	}
	if _, _, err := svc.OpenLogoFileForConsole(ctx, "wellfleet-ma", propRec.Row.ID); !errors.Is(err, authorityfacts.ErrLogoNotFound) {
		t.Fatalf("OpenLogoFileForConsole(rejected) = %v, want ErrLogoNotFound", err)
	}

	// Propose again, approve, open via Geoid & Console & GetConsoleWorkspace (populating Header.LogoURL).
	prop2, err := svc.ProposeAuthorityLogo(ctx, agentActor, "wellfleet-ma", pngBytes, "https://www.mass.gov/seal2.png", nil)
	if err != nil {
		t.Fatalf("ProposeAuthorityLogo 2: %v", err)
	}
	if _, err := svc.DecideAuthorityLogo(ctx, reviewer, "wellfleet-ma", authorityfacts.LogoDecisionApprove, nil); err != nil {
		t.Fatalf("DecideAuthorityLogo(approve): %v", err)
	}
	ws, err := svc.GetConsoleWorkspace(ctx, "wellfleet-ma")
	if err != nil {
		t.Fatalf("GetConsoleWorkspace: %v", err)
	}
	if ws.Authority.LogoURL == nil || ws.Logo.Approved == nil {
		t.Fatalf("expected workspace LogoURL and Approved logo, got %+v / %+v", ws.Authority.LogoURL, ws.Logo)
	}
	rowGeoid, rcGeoid, err := svc.OpenApprovedLogoForPublicByGeoid(ctx, "2500174385")
	if err != nil {
		t.Fatalf("OpenApprovedLogoForPublicByGeoid: %v", err)
	}
	_, _ = io.ReadAll(rcGeoid)
	_ = rcGeoid.Close()
	if rowGeoid.ID != prop2.Row.ID {
		t.Fatalf("geoid logo ID = %v, want %v", rowGeoid.ID, prop2.Row.ID)
	}
	if _, _, err := svc.OpenLogoFileForConsole(ctx, "wellfleet-ma", uuid.New()); !errors.Is(err, authorityfacts.ErrLogoNotFound) {
		t.Fatalf("OpenLogoFileForConsole(missing) = %v, want ErrLogoNotFound", err)
	}

	// Propose & approve a replacement on wellfleet-ma to exercise priorApp superseding on approve.
	if _, err := svc.ProposeAuthorityLogo(ctx, agentActor, "wellfleet-ma", pngBytes, "https://www.mass.gov/seal3.png", nil); err != nil {
		t.Fatalf("ProposeAuthorityLogo 3: %v", err)
	}
	if _, err := svc.DecideAuthorityLogo(ctx, reviewer, "wellfleet-ma", authorityfacts.LogoDecisionApprove, nil); err != nil {
		t.Fatalf("DecideAuthorityLogo(approve replacement): %v", err)
	}

	// Propose on a town, then link a customer tenant row, then approve -> syncs tenants.logo_url inside DecideAuthorityLogo.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO towns (geoid, name, state, census_kind, suggested_slug, coastal, hidden, website, geom, display_geom)
		VALUES ('2500116775', 'Dennis', 'MA', 'town', 'dennis-ma', true, false, 'https://www.dennis-ma.gov', `+poly+`, `+poly+`)`); err != nil {
		t.Fatalf("seed dennis: %v", err)
	}
	if _, err := svc.ProposeAuthorityLogo(ctx, agentActor, "dennis-ma", pngBytes, "https://www.mass.gov/dennis.png", nil); err != nil {
		t.Fatalf("ProposeAuthorityLogo dennis: %v", err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO tenants (slug, name, primary_color, town_geoid)
		VALUES ('dennis-ma', 'Dennis', '#0ea5e9', '2500116775')`); err != nil {
		t.Fatalf("seed dennis tenant: %v", err)
	}
	approvedDennis, err := svc.DecideAuthorityLogo(ctx, reviewer, "dennis-ma", authorityfacts.LogoDecisionApprove, nil)
	if err != nil || approvedDennis.Approved == nil {
		t.Fatalf("DecideAuthorityLogo(approve dennis): %+v (%v)", approvedDennis, err)
	}
	var dennisURL *string
	if err := superPool.QueryRow(ctx, `SELECT logo_url FROM tenants WHERE slug = 'dennis-ma'`).Scan(&dennisURL); err != nil || dennisURL == nil || *dennisURL != approvedDennis.Approved.PublicURL {
		t.Fatalf("dennis tenants.logo_url = %v (%v), want %s", dennisURL, err, approvedDennis.Approved.PublicURL)
	}
}
