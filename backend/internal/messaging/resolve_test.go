package messaging_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/messaging"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

type captureTestMailer struct {
	mu   sync.Mutex
	sent []auth.Email
}

func (m *captureTestMailer) Send(_ context.Context, msg auth.Email) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, msg)
	return fmt.Sprintf("msg-%d", len(m.sent)), nil
}

func (m *captureTestMailer) byRecipient(to string) []auth.Email {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []auth.Email
	for _, msg := range m.sent {
		if msg.To == to {
			out = append(out, msg)
		}
	}
	return out
}

type fakeRelatedResolver struct {
	byKind map[string][]messaging.RelatedPersonLink
}

func (f *fakeRelatedResolver) ResolveActiveRelatedUsers(_ context.Context, _ *gen.Queries, _ uuid.UUID, recordKind string, recordIDs []uuid.UUID) ([]messaging.RelatedPersonLink, error) {
	want := make(map[uuid.UUID]struct{}, len(recordIDs))
	for _, id := range recordIDs {
		want[id] = struct{}{}
	}
	var out []messaging.RelatedPersonLink
	for _, l := range f.byKind[recordKind] {
		if _, ok := want[l.RecordID]; ok {
			out = append(out, l)
		}
	}
	return out, nil
}

func seedPerson(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tid uuid.UUID, email, name, phone string, claimed bool, userStatus, identStatus string) (uuid.UUID, uuid.UUID) {
	t.Helper()
	var pw *string
	if claimed {
		s := "$argon2id$claimed-test-hash"
		pw = &s
	}
	var phoneArg *string
	if phone != "" {
		phoneArg = &phone
	}
	var identID uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO identities (password_hash, display_name, phone, status) VALUES ($1, $2, $3, $4) RETURNING id`,
		pw, name, phoneArg, identStatus,
	).Scan(&identID); err != nil {
		t.Fatalf("insert identity %s: %v", name, err)
	}
	if email != "" {
		if _, err := pool.Exec(ctx,
			`INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) VALUES ($1, lower(trim($2)), true, now())`,
			identID, email,
		); err != nil {
			t.Fatalf("insert identity_email %s: %v", email, err)
		}
	}
	var userID uuid.UUID
	if tid != uuid.Nil {
		var uEmail *string
		if email != "" {
			uEmail = &email
		}
		if err := pool.QueryRow(ctx,
			`INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, $3, 'user', $4) RETURNING id`,
			tid, identID, uEmail, userStatus,
		).Scan(&userID); err != nil {
			t.Fatalf("insert user %s: %v", name, err)
		}
	}
	return userID, identID
}

func recipientIDs(p messaging.Preview) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(p.Sample))
	for _, r := range p.Sample {
		out = append(out, r.UserID)
	}
	slices.SortFunc(out, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	return out
}

func assertSameUUIDSet(t *testing.T, label string, got, want []uuid.UUID) {
	t.Helper()
	g := slices.Clone(got)
	w := slices.Clone(want)
	slices.SortFunc(g, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	slices.SortFunc(w, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	if !slices.Equal(g, w) {
		t.Fatalf("%s: got %v, want %v", label, g, w)
	}
}

func TestSelectedDirectoryResolutionAndDelivery(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)

	store := db.NewStore(appPool)
	mailer := &captureTestMailer{}
	svc := messaging.NewService(store, mailer, func(slug string) string { return "https://pierkeeper.com/" + slug })

	var tidA, tidB uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('town-a', 'Town A') RETURNING id`).Scan(&tidA); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('town-b', 'Town B') RETURNING id`).Scan(&tidB); err != nil {
		t.Fatal(err)
	}

	// Admin sender in Town A.
	adminID, adminIdent := seedPerson(ctx, t, pool, tidA, "harbormaster@town-a.test", "Harbormaster", "", true, "active", "active")
	if _, err := pool.Exec(ctx, `UPDATE users SET role = 'admin', permissions = '{messages.send}' WHERE id = $1`, adminID); err != nil {
		t.Fatal(err)
	}
	actor := &auth.Identity{
		IdentityID:   adminIdent,
		MembershipID: adminID,
		TenantID:     tidA,
		Email:        "harbormaster@town-a.test",
		DisplayName:  "Harbormaster",
		Role:         auth.RoleAdmin,
		Permissions:  []string{auth.PermissionSendMessages},
	}

	// Town A people with distinct account states.
	aliceID, aliceIdent := seedPerson(ctx, t, pool, tidA, "alice@town-a.test", "Alice Claimed", "+15085550101", true, "active", "active")
	bobID, bobIdent := seedPerson(ctx, t, pool, tidA, "bob@town-a.test", "Bob Unclaimed", "+15085550102", false, "active", "active")
	carolID, _ := seedPerson(ctx, t, pool, tidA, "", "Carol PhoneOnly", "+15085550103", false, "active", "active")
	danID, _ := seedPerson(ctx, t, pool, tidA, "dan@town-a.test", "Dan DeactivatedUser", "", true, "deactivated", "active")
	eveID, _ := seedPerson(ctx, t, pool, tidA, "eve@town-a.test", "Eve DeactivatedIdent", "", true, "active", "deactivated")
	frankID, frankIdent := seedPerson(ctx, t, pool, tidA, "frank@town-a.test", "Frank Holder", "", true, "active", "active")
	graceID, _ := seedPerson(ctx, t, pool, tidA, "grace@town-a.test", "Grace Holder", "", true, "active", "active")
	heidiID, _ := seedPerson(ctx, t, pool, tidA, "heidi@town-a.test", "Heidi Area", "", true, "active", "active")
	ivanID, _ := seedPerson(ctx, t, pool, tidA, "ivan@town-a.test", "Ivan Point", "", true, "active", "active")
	staleOwnerID, _ := seedPerson(ctx, t, pool, tidA, "stale@town-a.test", "Stale Owner", "", true, "active", "active")
	managerID, _ := seedPerson(ctx, t, pool, tidA, "manager@town-a.test", "Maya Manager", "", true, "active", "active")

	// Identity with NO town record in Town A (only exists in Town B).
	townBUserID, townBIdent := seedPerson(ctx, t, pool, tidB, "foreign@town-b.test", "Foreign Boat", "", true, "active", "active")

	// GL codes, permit types, vessel types.
	var glA, glB uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4000-A') RETURNING id`, tidA).Scan(&glA); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4000-B') RETURNING id`, tidB).Scan(&glB); err != nil {
		t.Fatal(err)
	}
	var ptGeneralA, ptMooringA, ptAreaA, ptGeneralB uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, spatial_mode) VALUES ($1, 'General', 'general', 0, $2, true, 'none') RETURNING id`, tidA, glA).Scan(&ptGeneralA); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, spatial_mode) VALUES ($1, 'Mooring', 'mooring', 0, $2, true, 'mooring') RETURNING id`, tidA, glA).Scan(&ptMooringA); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, spatial_mode, area_geom)
		 VALUES ($1, 'Anchorage Area', 'anchorage-area', 0, $2, true, 'area',
		   ST_SetSRID(ST_GeomFromText('POLYGON((-70.184 42.046, -70.182 42.046, -70.182 42.048, -70.184 42.048, -70.184 42.046))'), 4326))
		 RETURNING id`, tidA, glA,
	).Scan(&ptAreaA); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, spatial_mode) VALUES ($1, 'General B', 'general-b', 0, $2, true, 'none') RETURNING id`, tidB, glB).Scan(&ptGeneralB); err != nil {
		t.Fatal(err)
	}

	var vtA, vtB uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Sailboat', 'sailboat') RETURNING id`, tidA).Scan(&vtA); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Sailboat B', 'sailboat-b') RETURNING id`, tidB).Scan(&vtB); err != nil {
		t.Fatal(err)
	}

	// ---- 1. PEOPLE directory ----
	t.Run("people directory", func(t *testing.T) {
		randomID := uuid.New()
		p, err := svc.PreviewAudience(ctx, tidA, messaging.Audience{
			RecordKind:  messaging.RecordKindPeople,
			SelectedIDs: []uuid.UUID{aliceID, bobID, carolID, danID, eveID, townBUserID, randomID, aliceID},
		})
		if err != nil {
			t.Fatalf("preview people: %v", err)
		}
		if p.SelectedCount != 7 {
			t.Fatalf("selectedCount = %d, want 7 (deduped)", p.SelectedCount)
		}
		if p.Count != 2 || p.WithEmail != 2 || p.WithInApp != 1 || p.WithPhone != 1 || p.EmailOnlyCount != 1 {
			t.Fatalf("counts mismatch: %+v", p)
		}
		assertSameUUIDSet(t, "people recipients", recipientIDs(p), []uuid.UUID{aliceID, bobID})
		wantEx := messaging.Exclusions{Blocked: 2, MissingContact: 1, Unavailable: 2}
		if p.Exclusions != wantEx || p.Exclusions.Total() != 5 {
			t.Fatalf("exclusions = %+v, want %+v", p.Exclusions, wantEx)
		}
		if p.Summary != "7 selected people" || p.ResolvedFingerprint == "" {
			t.Fatalf("summary/fp: %q %q", p.Summary, p.ResolvedFingerprint)
		}
		// Foreign Town B ID and nonexistent random ID produce identical unavailable parity.
		pForeign, err := svc.PreviewAudience(ctx, tidA, messaging.Audience{RecordKind: messaging.RecordKindPeople, SelectedIDs: []uuid.UUID{townBUserID}})
		if err != nil {
			t.Fatal(err)
		}
		pRandom, err := svc.PreviewAudience(ctx, tidA, messaging.Audience{RecordKind: messaging.RecordKindPeople, SelectedIDs: []uuid.UUID{uuid.New()}})
		if err != nil {
			t.Fatal(err)
		}
		if pForeign.Count != 0 || pRandom.Count != 0 || pForeign.Exclusions != pRandom.Exclusions || pForeign.Exclusions.Unavailable != 1 {
			t.Fatalf("foreign vs random parity mismatch: %+v vs %+v", pForeign.Exclusions, pRandom.Exclusions)
		}
	})

	// ---- 2. PERMITS directory ----
	var appUngrantedA, appGrantedA, permitFromAppA, permitBackfilledA, permitForeignB uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status) VALUES ($1, $2, $3, 1001, 'submitted') RETURNING id`, tidA, aliceID, ptGeneralA).Scan(&appUngrantedA); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status) VALUES ($1, $2, $3, 1002, 'granted') RETURNING id`, tidA, aliceID, ptGeneralA).Scan(&appGrantedA); err != nil {
		t.Fatal(err)
	}
	// Granted permit transferred to Frank (tests COALESCE(latest_permit.holder_user_id, a.user_id)).
	if err := pool.QueryRow(ctx, `INSERT INTO permits (tenant_id, application_id, holder_user_id, permit_type_id, permit_number, status) VALUES ($1, $2, $3, $4, 'P-1002', 'active') RETURNING id`, tidA, appGrantedA, frankID, ptGeneralA).Scan(&permitFromAppA); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO permits (tenant_id, holder_user_id, permit_type_id, permit_number, status) VALUES ($1, $2, $3, 'P-BACKFILL', 'active') RETURNING id`, tidA, bobID, ptGeneralA).Scan(&permitBackfilledA); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO permits (tenant_id, holder_user_id, permit_type_id, permit_number, status) VALUES ($1, $2, $3, 'PB-1', 'active') RETURNING id`, tidB, townBUserID, ptGeneralB).Scan(&permitForeignB); err != nil {
		t.Fatal(err)
	}

	t.Run("permits directory", func(t *testing.T) {
		// Selecting both appGrantedA and permitFromAppA deduplicates to Frank (not Alice).
		p, err := svc.PreviewAudience(ctx, tidA, messaging.Audience{
			RecordKind:  messaging.RecordKindPermits,
			SelectedIDs: []uuid.UUID{appUngrantedA, appGrantedA, permitFromAppA, permitBackfilledA, permitForeignB, uuid.New()},
		})
		if err != nil {
			t.Fatalf("preview permits: %v", err)
		}
		assertSameUUIDSet(t, "permits recipients", recipientIDs(p), []uuid.UUID{aliceID, frankID, bobID})
		if p.Count != 3 || p.EmailOnlyCount != 1 || p.Exclusions != (messaging.Exclusions{Unavailable: 2}) {
			t.Fatalf("permits preview mismatch: %+v", p)
		}
	})

	// ---- 3. WAITLISTS directory ----
	var wlWaitlistedA, wlOfferedA, wlWithdrawnA, wlGrantedA, wlForeignB uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, waitlisted_at) VALUES ($1, $2, $3, 2001, 'waitlisted', now()) RETURNING id`, tidA, aliceID, ptGeneralA).Scan(&wlWaitlistedA); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, waitlisted_at) VALUES ($1, $2, $3, 2002, 'offered', now()) RETURNING id`, tidA, bobID, ptGeneralA).Scan(&wlOfferedA); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status) VALUES ($1, $2, $3, 2003, 'withdrawn') RETURNING id`, tidA, frankID, ptGeneralA).Scan(&wlWithdrawnA); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status) VALUES ($1, $2, $3, 2004, 'granted') RETURNING id`, tidA, graceID, ptGeneralA).Scan(&wlGrantedA); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, waitlisted_at) VALUES ($1, $2, $3, 2005, 'waitlisted', now()) RETURNING id`, tidB, townBUserID, ptGeneralB).Scan(&wlForeignB); err != nil {
		t.Fatal(err)
	}

	t.Run("waitlists directory", func(t *testing.T) {
		p, err := svc.PreviewAudience(ctx, tidA, messaging.Audience{
			RecordKind:  messaging.RecordKindWaitlists,
			SelectedIDs: []uuid.UUID{wlWaitlistedA, wlOfferedA, wlWithdrawnA, wlGrantedA, wlForeignB},
		})
		if err != nil {
			t.Fatalf("preview waitlists: %v", err)
		}
		assertSameUUIDSet(t, "waitlists recipients", recipientIDs(p), []uuid.UUID{aliceID, bobID})
		if p.Exclusions != (messaging.Exclusions{Blocked: 2, Unavailable: 1}) {
			t.Fatalf("waitlists exclusions = %+v", p.Exclusions)
		}
	})

	// ---- 4. INVENTORY directory ----
	invRootA := uuid.New()
	invSharedUnitA := uuid.New()
	invOpenUnitA := uuid.New()
	invRemovedUnitA := uuid.New()
	invRootB := uuid.New()
	invUnitB := uuid.New()
	if _, err := pool.Exec(ctx,
		`INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, shares_location, geom)
		 VALUES ($1, $2, NULL, $1, ARRAY[$1]::uuid[], 'group', 'Anchorage Group', true,
		   ST_SetSRID(ST_GeomFromText('POLYGON((-70.189 42.046, -70.187 42.046, -70.187 42.048, -70.189 42.048, -70.189 42.046))'), 4326))`,
		invRootA, tidA,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, capacity, geom)
		 VALUES ($1, $2, $3, $3, ARRAY[$3, $1]::uuid[], 'unit', 'Shared Slip 1', 3,
		   ST_SetSRID(ST_GeomFromText('POINT(-70.186 42.047)'), 4326))`,
		invSharedUnitA, tidA, invRootA,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, capacity)
		 VALUES ($1, $2, $3, $3, ARRAY[$3, $1]::uuid[], 'unit', 'Open Slip 2', 1)`,
		invOpenUnitA, tidA, invRootA,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, capacity, removed_at)
		 VALUES ($1, $2, $3, $3, ARRAY[$3, $1]::uuid[], 'unit', 'Removed Slip 3', 1, now())`,
		invRemovedUnitA, tidA, invRootA,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name)
		 VALUES ($1, $2, NULL, $1, ARRAY[$1]::uuid[], 'group', 'Town B Group')`,
		invRootB, tidB,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, capacity)
		 VALUES ($1, $2, $3, $3, ARRAY[$3, $1]::uuid[], 'unit', 'Town B Unit', 1)`,
		invUnitB, tidB, invRootB,
	); err != nil {
		t.Fatal(err)
	}
	// Two active permits on invSharedUnitA (Alice + Frank) and one expired permit on invOpenUnitA.
	var invPermitAlice, invPermitFrank uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO permits (tenant_id, holder_user_id, permit_type_id, inventory_unit_id, permit_number, status) VALUES ($1, $2, $3, $4, 'INV-1', 'active') RETURNING id`, tidA, aliceID, ptGeneralA, invSharedUnitA).Scan(&invPermitAlice); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO permits (tenant_id, holder_user_id, permit_type_id, inventory_unit_id, permit_number, status) VALUES ($1, $2, $3, $4, 'INV-2', 'active') RETURNING id`, tidA, frankID, ptGeneralA, invSharedUnitA).Scan(&invPermitFrank); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO permits (tenant_id, holder_user_id, permit_type_id, inventory_unit_id, permit_number, status) VALUES ($1, $2, $3, $4, 'INV-EXP', 'expired')`, tidA, staleOwnerID, ptGeneralA, invOpenUnitA); err != nil {
		t.Fatal(err)
	}

	t.Run("inventory directory", func(t *testing.T) {
		p, err := svc.PreviewAudience(ctx, tidA, messaging.Audience{
			RecordKind:  messaging.RecordKindInventory,
			SelectedIDs: []uuid.UUID{invSharedUnitA, invOpenUnitA, invRemovedUnitA, invRootA, invUnitB},
		})
		if err != nil {
			t.Fatalf("preview inventory: %v", err)
		}
		assertSameUUIDSet(t, "inventory recipients", recipientIDs(p), []uuid.UUID{aliceID, frankID})
		if p.Exclusions != (messaging.Exclusions{UnknownHolder: 1, Blocked: 2, Unavailable: 1}) {
			t.Fatalf("inventory exclusions = %+v", p.Exclusions)
		}
	})

	// ---- 5. VESSELS directory ----
	var vesselAliceA, vesselViaPermitA, vesselUnknownA, vesselRemovedA, vesselNoTownMemberA, vesselForeignB uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, name, length_ft) VALUES ($1, $2, $3, 'Alice Boat', 24) RETURNING id`, tidA, aliceIdent, vtA).Scan(&vesselAliceA); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2)`, tidA, vesselAliceA); err != nil {
		t.Fatal(err)
	}
	// Linked strictly via permit_vessels (no tenant_vessel_registrations row).
	if err := pool.QueryRow(ctx, `INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, name, length_ft) VALUES ($1, $2, $3, 'Bob Permit Boat', 22) RETURNING id`, tidA, bobIdent, vtA).Scan(&vesselViaPermitA); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO permit_vessels (tenant_id, permit_id, vessel_id, status) VALUES ($1, $2, $3, 'approved')`, tidA, permitFromAppA, vesselViaPermitA); err != nil {
		t.Fatal(err)
	}
	// Unknown owner vessel in Town A.
	if err := pool.QueryRow(ctx, `INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, name, length_ft) VALUES ($1, NULL, $2, 'Mystery Skiff', 16) RETURNING id`, tidA, vtA).Scan(&vesselUnknownA); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2)`, tidA, vesselUnknownA); err != nil {
		t.Fatal(err)
	}
	// Removed vessel in Town A.
	if err := pool.QueryRow(ctx, `INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, name, length_ft, removed_at) VALUES ($1, $2, $3, 'Old Dinghy', 12, now()) RETURNING id`, tidA, frankIdent, vtA).Scan(&vesselRemovedA); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2)`, tidA, vesselRemovedA); err != nil {
		t.Fatal(err)
	}
	// Vessel registered at Town A whose owner identity has NO users row in Town A.
	if err := pool.QueryRow(ctx, `INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, name, length_ft) VALUES ($1, $2, $3, 'Visitor Yacht', 36) RETURNING id`, tidA, townBIdent, vtA).Scan(&vesselNoTownMemberA); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2)`, tidA, vesselNoTownMemberA); err != nil {
		t.Fatal(err)
	}
	// Foreign Town B vessel (must NEVER leak via global vessels table!).
	if err := pool.QueryRow(ctx, `INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, name, length_ft) VALUES ($1, $2, $3, 'Town B Boat', 30) RETURNING id`, tidB, townBIdent, vtB).Scan(&vesselForeignB); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2)`, tidB, vesselForeignB); err != nil {
		t.Fatal(err)
	}

	t.Run("vessels directory", func(t *testing.T) {
		p, err := svc.PreviewAudience(ctx, tidA, messaging.Audience{
			RecordKind:  messaging.RecordKindVessels,
			SelectedIDs: []uuid.UUID{vesselAliceA, vesselViaPermitA, vesselUnknownA, vesselRemovedA, vesselNoTownMemberA, vesselForeignB},
		})
		if err != nil {
			t.Fatalf("preview vessels: %v", err)
		}
		assertSameUUIDSet(t, "vessels recipients", recipientIDs(p), []uuid.UUID{aliceID, bobID})
		if p.Exclusions != (messaging.Exclusions{UnknownHolder: 1, Blocked: 1, Unavailable: 2}) {
			t.Fatalf("vessels exclusions = %+v", p.Exclusions)
		}
	})

	// ---- 6. MOORINGS directory ----
	var mTenureA, mPermitA, mLegacyA, mExpiredStaleA, mUnassignedA, mRemovedAtA, mRemovedStatusA, mRemovedPhysA, mForeignB uuid.UUID
	mkMooring := func(tid uuid.UUID, label, status, phys string, owner *uuid.UUID, removed bool, lon, lat float64) uuid.UUID {
		var id uuid.UUID
		var remSQL string
		if removed {
			remSQL = "now()"
		} else {
			remSQL = "NULL"
		}
		q := fmt.Sprintf(`INSERT INTO moorings (tenant_id, label, status, physical_state, owner_user_id, removed_at, geom)
			VALUES ($1, $2, $3, $4, $5, %s, ST_SetSRID(ST_MakePoint($6, $7), 4326)) RETURNING id`, remSQL)
		if err := pool.QueryRow(ctx, q, tid, label, status, phys, owner, lon, lat).Scan(&id); err != nil {
			t.Fatalf("insert mooring %s: %v", label, err)
		}
		return id
	}
	// Inside Mooring Field A (-70.180..-70.175, 42.045..42.050).
	mTenureA = mkMooring(tidA, "M-TENURE", "assigned", "set_in_service", nil, false, -70.178, 42.047)
	if _, err := pool.Exec(ctx, `INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, vessel_id, source_kind) VALUES ($1, $2, $3, $4, 'grant')`, tidA, mTenureA, aliceID, vesselViaPermitA); err != nil {
		t.Fatal(err)
	}
	// Outside Field A, active permit holder Frank.
	mPermitA = mkMooring(tidA, "M-PERMIT", "assigned", "set_in_service", nil, false, -70.170, 42.047)
	if _, err := pool.Exec(ctx, `INSERT INTO permits (tenant_id, holder_user_id, permit_type_id, mooring_id, permit_number, status) VALUES ($1, $2, $3, $4, 'M-PERMIT-1', 'active')`, tidA, frankID, ptMooringA, mPermitA); err != nil {
		t.Fatal(err)
	}
	// Legacy assigned mooring (no tenure, no permits -> owner_user_id Grace resolves).
	mLegacyA = mkMooring(tidA, "M-LEGACY", "assigned", "set_in_service", &graceID, false, -70.171, 42.047)
	// Expired/released mooring with stale owner_user_id AND an ended tenure row -> must NOT resolve staleOwnerID!
	mExpiredStaleA = mkMooring(tidA, "M-STALE", "assigned", "set_in_service", &staleOwnerID, false, -70.172, 42.047)
	if _, err := pool.Exec(ctx, `INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, ended_recorded_at, end_reason, source_kind) VALUES ($1, $2, $3, now(), 'released', 'grant')`, tidA, mExpiredStaleA, staleOwnerID); err != nil {
		t.Fatal(err)
	}
	// Unassigned mooring inside Mooring Field A.
	mUnassignedA = mkMooring(tidA, "M-OPEN", "available", "set_in_service", nil, false, -70.177, 42.047)
	// Three flavors of removed moorings.
	mRemovedAtA = mkMooring(tidA, "M-REM-AT", "assigned", "set_in_service", &aliceID, true, -70.178, 42.048)
	mRemovedStatusA = mkMooring(tidA, "M-REM-STAT", "removed", "set_in_service", &aliceID, false, -70.178, 42.048)
	mRemovedPhysA = mkMooring(tidA, "M-REM-PHYS", "assigned", "removed", &aliceID, false, -70.178, 42.048)
	// Foreign mooring in Town B.
	mForeignB = mkMooring(tidB, "MB-1", "assigned", "set_in_service", &townBUserID, false, -70.178, 42.047)

	t.Run("moorings directory", func(t *testing.T) {
		p, err := svc.PreviewAudience(ctx, tidA, messaging.Audience{
			RecordKind:  messaging.RecordKindMoorings,
			SelectedIDs: []uuid.UUID{mTenureA, mPermitA, mLegacyA, mExpiredStaleA, mUnassignedA, mRemovedAtA, mRemovedStatusA, mRemovedPhysA, mForeignB},
		})
		if err != nil {
			t.Fatalf("preview moorings: %v", err)
		}
		assertSameUUIDSet(t, "moorings recipients", recipientIDs(p), []uuid.UUID{aliceID, frankID, graceID})
		if p.Exclusions != (messaging.Exclusions{UnknownHolder: 2, Blocked: 3, Unavailable: 1}) {
			t.Fatalf("moorings exclusions = %+v", p.Exclusions)
		}
	})

	// ---- 7. AREAS directory (PostGIS 4 spatial paths) ----
	var fieldA, restrictedA, emptyRestrictedA, archivedFieldA, fieldForeignB uuid.UUID
	// Mooring Field A covers mTenureA (Alice + linked vesselViaPermitA owned by Bob) and mUnassignedA.
	if err := pool.QueryRow(ctx,
		`INSERT INTO mooring_fields (tenant_id, name, geom) VALUES ($1, 'Field A',
		   ST_SetSRID(ST_GeomFromText('POLYGON((-70.180 42.045, -70.175 42.045, -70.175 42.050, -70.180 42.050, -70.180 42.045))'), 4326)) RETURNING id`,
		tidA,
	).Scan(&fieldA); err != nil {
		t.Fatal(err)
	}
	// Restricted Area A (-70.190..-70.181, 42.045..42.050): ZERO moorings, covers:
	//   - Path 2a: invSharedUnitA (own geom -70.186, 42.047) -> active permits for Alice & Frank + unknown-owner vessel linked to invPermitFrank!
	//   - Path 2b: invInheritedUnitA (geom NULL, inherits shares_location parent invRootA -70.189..-70.187) -> active permit for Grace!
	//   - Path 3: ptAreaA (spatial_mode='area', -70.184..-70.182) -> active permit for Heidi!
	//   - Path 4: point-located active permit (mooring_id IS NULL, proposed_point -70.185, 42.047) -> active permit for Ivan!
	if err := pool.QueryRow(ctx,
		`INSERT INTO restricted_areas (tenant_id, name, geom) VALUES ($1, 'Storm Restricted Zone',
		   ST_SetSRID(ST_GeomFromText('POLYGON((-70.190 42.045, -70.181 42.045, -70.181 42.050, -70.190 42.050, -70.190 42.045))'), 4326)) RETURNING id`,
		tidA,
	).Scan(&restrictedA); err != nil {
		t.Fatal(err)
	}
	// Link unknown-owner vessel to invPermitFrank so Path 2 exercises unknown-owner vessel inside restricted area!
	if _, err := pool.Exec(ctx, `INSERT INTO permit_vessels (tenant_id, permit_id, vessel_id, status) VALUES ($1, $2, $3, 'approved')`, tidA, invPermitFrank, vesselUnknownA); err != nil {
		t.Fatal(err)
	}
	// Inherited shares_location unit under invRootA.
	invInheritedUnitA := uuid.New()
	if _, err := pool.Exec(ctx,
		`INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, capacity)
		 VALUES ($1, $2, $3, $3, ARRAY[$3, $1]::uuid[], 'unit', 'Inherited Anchorage Spot', 1)`,
		invInheritedUnitA, tidA, invRootA,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO permits (tenant_id, holder_user_id, permit_type_id, inventory_unit_id, permit_number, status) VALUES ($1, $2, $3, $4, 'INH-1', 'active')`, tidA, graceID, ptGeneralA, invInheritedUnitA); err != nil {
		t.Fatal(err)
	}
	// Area permit type active permit for Heidi.
	if _, err := pool.Exec(ctx, `INSERT INTO permits (tenant_id, holder_user_id, permit_type_id, permit_number, status) VALUES ($1, $2, $3, 'AREA-1', 'active')`, tidA, heidiID, ptAreaA); err != nil {
		t.Fatal(err)
	}
	// Point-located active permit (mooring_id IS NULL) for Ivan inside Restricted Area A.
	var pointAppA uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, proposed_point)
		 VALUES ($1, $2, $3, 3001, 'granted', ST_SetSRID(ST_MakePoint(-70.185, 42.047), 4326)) RETURNING id`,
		tidA, ivanID, ptGeneralA,
	).Scan(&pointAppA); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO permits (tenant_id, application_id, holder_user_id, permit_type_id, permit_number, status) VALUES ($1, $2, $3, $4, 'PT-1', 'active')`, tidA, pointAppA, ivanID, ptGeneralA); err != nil {
		t.Fatal(err)
	}
	// Empty restricted area far away (-70.25..-70.24, 42.10..42.11).
	if err := pool.QueryRow(ctx,
		`INSERT INTO restricted_areas (tenant_id, name, geom) VALUES ($1, 'Empty Zone',
		   ST_SetSRID(ST_GeomFromText('POLYGON((-70.250 42.100, -70.240 42.100, -70.240 42.110, -70.250 42.110, -70.250 42.100))'), 4326)) RETURNING id`,
		tidA,
	).Scan(&emptyRestrictedA); err != nil {
		t.Fatal(err)
	}
	// Archived mooring field.
	if err := pool.QueryRow(ctx,
		`INSERT INTO mooring_fields (tenant_id, name, removed_at, geom) VALUES ($1, 'Archived Field', now(),
		   ST_SetSRID(ST_GeomFromText('POLYGON((-70.180 42.045, -70.175 42.045, -70.175 42.050, -70.180 42.050, -70.180 42.045))'), 4326)) RETURNING id`,
		tidA,
	).Scan(&archivedFieldA); err != nil {
		t.Fatal(err)
	}
	// Foreign Town B field.
	if err := pool.QueryRow(ctx,
		`INSERT INTO mooring_fields (tenant_id, name, geom) VALUES ($1, 'Foreign Field',
		   ST_SetSRID(ST_GeomFromText('POLYGON((-70.180 42.045, -70.175 42.045, -70.175 42.050, -70.180 42.050, -70.180 42.045))'), 4326)) RETURNING id`,
		tidB,
	).Scan(&fieldForeignB); err != nil {
		t.Fatal(err)
	}

	t.Run("areas directory all 4 PostGIS paths", func(t *testing.T) {
		// Mooring Field A alone: Alice (tenure) + Bob (linked vessel on mTenureA).
		pf, err := svc.PreviewAudience(ctx, tidA, messaging.Audience{RecordKind: messaging.RecordKindAreas, SelectedIDs: []uuid.UUID{fieldA}})
		if err != nil {
			t.Fatalf("preview fieldA: %v", err)
		}
		assertSameUUIDSet(t, "fieldA recipients", recipientIDs(pf), []uuid.UUID{aliceID, bobID})
		if pf.Exclusions != (messaging.Exclusions{}) {
			t.Fatalf("fieldA exclusions = %+v, want zero", pf.Exclusions)
		}

		// Restricted Area A alone (no moorings!): Alice + Frank (direct unit) + Grace (shares_location unit) + Heidi (area permit type) + Ivan (point permit) + 1 unknownHolder (unknown-owner vessel).
		pr, err := svc.PreviewAudience(ctx, tidA, messaging.Audience{RecordKind: messaging.RecordKindAreas, SelectedIDs: []uuid.UUID{restrictedA}})
		if err != nil {
			t.Fatalf("preview restrictedA: %v", err)
		}
		assertSameUUIDSet(t, "restrictedA recipients", recipientIDs(pr), []uuid.UUID{aliceID, frankID, graceID, heidiID, ivanID})
		if pr.Exclusions != (messaging.Exclusions{UnknownHolder: 1}) {
			t.Fatalf("restrictedA exclusions = %+v, want UnknownHolder:1", pr.Exclusions)
		}

		// Combined selection across Field A + Restricted A + Empty + Archived + Foreign: Alice deduplicated!
		pAll, err := svc.PreviewAudience(ctx, tidA, messaging.Audience{
			RecordKind:  messaging.RecordKindAreas,
			SelectedIDs: []uuid.UUID{fieldA, restrictedA, emptyRestrictedA, archivedFieldA, fieldForeignB},
		})
		if err != nil {
			t.Fatalf("preview all areas: %v", err)
		}
		assertSameUUIDSet(t, "all areas recipients", recipientIDs(pAll), []uuid.UUID{aliceID, bobID, frankID, graceID, heidiID, ivanID})
		// UnknownHolder = 1 (unknown vessel in restrictedA) + 1 (emptyRestrictedA) = 2; Blocked = 1 (archivedFieldA); Unavailable = 1 (fieldForeignB).
		if pAll.Exclusions != (messaging.Exclusions{UnknownHolder: 2, Blocked: 1, Unavailable: 1}) {
			t.Fatalf("all areas exclusions = %+v", pAll.Exclusions)
		}
	})

	// ---- 8. Phase 2 RelatedPeopleResolver seam across vessels, moorings, and areas ----
	t.Run("RelatedPeopleResolver hook", func(t *testing.T) {
		svc.SetRelatedPeopleResolver(&fakeRelatedResolver{
			byKind: map[string][]messaging.RelatedPersonLink{
				messaging.RecordKindVessels: {
					// Unknown-owner vessel falls back to Manager (eliminates unknownHolder).
					{RecordID: vesselUnknownA, UserID: managerID, Role: "manager"},
					// Alice's vessel also has Alice (dedup) and deactivated Dan as Associate (blocked).
					{RecordID: vesselAliceA, UserID: aliceID, Role: "manager"},
					{RecordID: vesselAliceA, UserID: danID, Role: "associate"},
				},
				messaging.RecordKindMoorings: {
					// Unassigned mooring inside Field A gets Manager.
					{RecordID: mUnassignedA, UserID: managerID, Role: "manager"},
				},
			},
		})
		t.Cleanup(func() { svc.SetRelatedPeopleResolver(nil) })

		pv, err := svc.PreviewAudience(ctx, tidA, messaging.Audience{
			RecordKind:  messaging.RecordKindVessels,
			SelectedIDs: []uuid.UUID{vesselAliceA, vesselUnknownA},
		})
		if err != nil {
			t.Fatalf("vessels with related: %v", err)
		}
		assertSameUUIDSet(t, "vessels related recipients", recipientIDs(pv), []uuid.UUID{aliceID, managerID})
		if pv.Exclusions != (messaging.Exclusions{Blocked: 1}) {
			t.Fatalf("vessels related exclusions = %+v, want Blocked:1 (deactivated Associate)", pv.Exclusions)
		}

		pm, err := svc.PreviewAudience(ctx, tidA, messaging.Audience{
			RecordKind:  messaging.RecordKindMoorings,
			SelectedIDs: []uuid.UUID{mUnassignedA},
		})
		if err != nil {
			t.Fatalf("moorings with related: %v", err)
		}
		assertSameUUIDSet(t, "moorings related recipients", recipientIDs(pm), []uuid.UUID{managerID})
		if pm.Exclusions.Total() != 0 {
			t.Fatalf("moorings related exclusions = %+v, want 0", pm.Exclusions)
		}

		// Restricted Area A now resolves unknown-owner vessel via Manager -> UnknownHolder drops from 1 to 0!
		pa, err := svc.PreviewAudience(ctx, tidA, messaging.Audience{
			RecordKind:  messaging.RecordKindAreas,
			SelectedIDs: []uuid.UUID{restrictedA},
		})
		if err != nil {
			t.Fatalf("areas with related: %v", err)
		}
		assertSameUUIDSet(t, "areas related recipients", recipientIDs(pa), []uuid.UUID{aliceID, frankID, graceID, heidiID, ivanID, managerID})
		if pa.Exclusions.Total() != 0 {
			t.Fatalf("areas related exclusions = %+v, want 0", pa.Exclusions)
		}

		// Field A picks up Manager from mUnassignedA inside Field A!
		pf, err := svc.PreviewAudience(ctx, tidA, messaging.Audience{
			RecordKind:  messaging.RecordKindAreas,
			SelectedIDs: []uuid.UUID{fieldA},
		})
		if err != nil {
			t.Fatalf("fieldA with related: %v", err)
		}
		assertSameUUIDSet(t, "fieldA related recipients", recipientIDs(pf), []uuid.UUID{aliceID, bobID, managerID})
	})

	// ---- 9. Unclaimed email-only delivery, inbox/bell exclusion after claiming, and fingerprint drift ----
	t.Run("unclaimed email-only delivery and fingerprint drift", func(t *testing.T) {
		bobAud := messaging.Audience{RecordKind: messaging.RecordKindPeople, SelectedIDs: []uuid.UUID{bobID}}
		prev, err := svc.PreviewAudience(ctx, tidA, bobAud)
		if err != nil {
			t.Fatal(err)
		}
		if prev.Count != 1 || prev.EmailOnlyCount != 1 || prev.WithInApp != 0 || prev.WithEmail != 1 || prev.WithPhone != 0 {
			t.Fatalf("bob preview = %+v", prev)
		}
		// Refuses in_app-only send for unclaimed email-only recipient.
		var ie *messaging.InputError
		if _, err := svc.Send(ctx, tidA, actor, messaging.SendInput{
			Subject:  "In-app only",
			Body:     "Should fail",
			Channels: []string{messaging.ChannelInApp},
			Audience: bobAud,
		}); !errors.As(err, &ie) || ie.Field != "channels" {
			t.Fatalf("expected channels InputError, got %v", err)
		}
		// Sends email + in_app with matching expectedFingerprint -> email pending, in_app skipped.
		b, err := svc.Send(ctx, tidA, actor, messaging.SendInput{
			Subject:             "Email only notice",
			Body:                "Important notice for unclaimed contact.",
			Channels:            []string{messaging.ChannelEmail, messaging.ChannelInApp},
			Audience:            bobAud,
			ExpectedFingerprint: prev.ResolvedFingerprint,
		})
		if err != nil {
			t.Fatalf("send to unclaimed bob: %v", err)
		}
		if b.RecipientCount != 1 || b.Pending != 1 || b.Skipped != 1 || b.Sent != 0 {
			t.Fatalf("unexpected delivery counts: %+v", b)
		}
		if n, err := svc.DeliverPending(ctx, tidA); err != nil || n != 1 {
			t.Fatalf("DeliverPending: n=%d err=%v", n, err)
		}
		emails := mailer.byRecipient("bob@town-a.test")
		if len(emails) != 1 {
			t.Fatalf("want 1 email to bob, got %d", len(emails))
		}
		if strings.Contains(emails[0].TextBody, "Read it in your account") || strings.Contains(emails[0].HTMLBody, "/account/messages/") {
			t.Fatalf("unclaimed email-only recipient must not get account link button: %s", emails[0].TextBody)
		}
		// Claim Bob's identity later: skipped in_app row must STILL stay out of Inbox, MarkRead, and member inbox queries!
		if _, err := pool.Exec(ctx, `UPDATE identities SET password_hash = '$argon2id$claimed-later' WHERE id = $1`, bobIdent); err != nil {
			t.Fatal(err)
		}
		inboxMsgs, err := svc.Inbox(ctx, tidA, bobID)
		if err != nil || len(inboxMsgs) != 0 {
			t.Fatalf("claimed-later bob must have 0 in-app broadcasts, got %+v err=%v", inboxMsgs, err)
		}
		if err := svc.MarkRead(ctx, tidA, bobID, b.ID); !errors.Is(err, messaging.ErrBroadcastFound) {
			t.Fatalf("MarkRead on skipped in-app broadcast: got %v, want ErrBroadcastFound", err)
		}
		if err := store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
			unread, e := q.CountUnreadInboxForMember(ctx, bobID)
			if e != nil || unread != 0 {
				t.Fatalf("CountUnreadInboxForMember = %d, %v", unread, e)
			}
			rows, e := q.ListInboxForMember(ctx, gen.ListInboxForMemberParams{UserID: bobID, RowLimit: 20})
			if e != nil || len(rows) != 0 {
				t.Fatalf("ListInboxForMember = %d, %v", len(rows), e)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		// Because Bob is now claimed, the old fingerprint from before claiming MUST fail with ErrStaleAudience!
		var beforeCount int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM broadcasts WHERE tenant_id = $1`, tidA).Scan(&beforeCount); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Send(ctx, tidA, actor, messaging.SendInput{
			Subject:             "Stale send",
			Body:                "Should be rejected",
			Channels:            []string{messaging.ChannelEmail},
			Audience:            bobAud,
			ExpectedFingerprint: prev.ResolvedFingerprint,
		}); !errors.Is(err, messaging.ErrStaleAudience) {
			t.Fatalf("stale fingerprint: got %v, want ErrStaleAudience", err)
		}
		var afterCount int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM broadcasts WHERE tenant_id = $1`, tidA).Scan(&afterCount); err != nil {
			t.Fatal(err)
		}
		if afterCount != beforeCount {
			t.Fatalf("stale send must write 0 broadcast rows: before=%d after=%d", beforeCount, afterCount)
		}
	})

	// ---- 10. >25 recipients: Send delivers to ALL recipients, never truncated to 25-row sample ----
	t.Run("more than 25 recipients delivers to all", func(t *testing.T) {
		ids := make([]uuid.UUID, 0, 30)
		for i := range 30 {
			uid, _ := seedPerson(ctx, t, pool, tidA, fmt.Sprintf("bulk-%02d@town-a.test", i), fmt.Sprintf("Bulk Person %02d", i), "", true, "active", "active")
			ids = append(ids, uid)
		}
		aud := messaging.Audience{RecordKind: messaging.RecordKindPeople, SelectedIDs: ids}
		prev, err := svc.PreviewAudience(ctx, tidA, aud)
		if err != nil {
			t.Fatal(err)
		}
		if prev.Count != 30 || len(prev.Sample) != 25 || prev.SelectedCount != 30 {
			t.Fatalf("preview 30 people: count=%d sample=%d selected=%d", prev.Count, len(prev.Sample), prev.SelectedCount)
		}
		b, err := svc.Send(ctx, tidA, actor, messaging.SendInput{
			Subject:             "Large batch notice",
			Body:                "Reaches all 30 people.",
			Channels:            []string{messaging.ChannelInApp},
			Audience:            aud,
			ExpectedFingerprint: prev.ResolvedFingerprint,
		})
		if err != nil {
			t.Fatalf("send to 30 people: %v", err)
		}
		if b.RecipientCount != 30 || b.Sent != 30 {
			t.Fatalf("broadcast 30 people: %+v", b)
		}
		detail, err := svc.Get(ctx, tidA, b.ID)
		if err != nil || len(detail.Recipients) != 30 {
			t.Fatalf("detail 30 recipients: len=%d err=%v", len(detail.Recipients), err)
		}
	})
}
