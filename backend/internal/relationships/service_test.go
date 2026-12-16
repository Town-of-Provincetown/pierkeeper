package relationships

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

type relFixture struct {
	store     *db.Store
	svc       *Service
	superPool *pgxpool.Pool
	tidA      uuid.UUID
	tidB      uuid.UUID
	identA    uuid.UUID
	identB    uuid.UUID
	userA1    uuid.UUID
	userA2    uuid.UUID
	userB1    uuid.UUID
	otrA      uuid.UUID
	otrB      uuid.UUID
	vesselA   uuid.UUID
	vesselB   uuid.UUID
	mooringA  uuid.UUID
	mooringB  uuid.UUID
}

func newRelFixture(t *testing.T) *relFixture {
	t.Helper()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(superPool.Close)

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)

	f := &relFixture{
		store:     db.NewStore(appPool),
		svc:       NewService(db.NewStore(appPool)),
		superPool: superPool,
		tidA:      uuid.New(),
		tidB:      uuid.New(),
	}

	if _, err := superPool.Exec(ctx, `
		INSERT INTO tenants (id, slug, name) VALUES
			($1, 'rel-a', 'Town A'),
			($2, 'rel-b', 'Town B')`, f.tidA, f.tidB); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (display_name, phone, status) VALUES ('Elena Vance', '+15085550101', 'active') RETURNING id),
		     e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'elena@rel.test', true, now() FROM i)
		SELECT id FROM i`).Scan(&f.identA); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (display_name, phone, status) VALUES ('Marcus Cole', '+15085550102', 'active') RETURNING id),
		     e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'marcus@rel.test', true, now() FROM i)
		SELECT id FROM i`).Scan(&f.identB); err != nil {
		t.Fatal(err)
	}
	var identPhone uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO identities (display_name, phone, status) VALUES ('Walter Reed', '+15085550103', 'active') RETURNING id`).Scan(&identPhone); err != nil {
		t.Fatal(err)
	}

	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, 'elena@rel.test', 'admin', 'active') RETURNING id`,
		f.tidA, f.identA).Scan(&f.userA1); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active') RETURNING id`,
		f.tidA, identPhone).Scan(&f.userA2); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, 'marcus@rel.test', 'admin', 'active') RETURNING id`,
		f.tidB, f.identB).Scan(&f.userB1); err != nil {
		t.Fatal(err)
	}

	var orgID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO organizations (legal_name, normalized_name, state, entity_kind, status)
		VALUES ('Menantic Marine LLC', 'menantic marine llc', 'MA', 'llc', 'active') RETURNING id`).Scan(&orgID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO organization_town_records (tenant_id, organization_id, status) VALUES ($1, $2, 'active') RETURNING id`,
		f.tidA, orgID).Scan(&f.otrA); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO organization_town_records (tenant_id, organization_id, status) VALUES ($1, $2, 'active') RETURNING id`,
		f.tidB, orgID).Scan(&f.otrB); err != nil {
		t.Fatal(err)
	}

	var vtA, vtB uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO vessel_types (tenant_id, name, slug, position, built_in, active, insurance_show, insurance_required)
		VALUES ($1, 'Sailboat', 'sailboat', 1, true, true, 'always', 'optional') RETURNING id`, f.tidA).Scan(&vtA); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO vessel_types (tenant_id, name, slug, position, built_in, active, insurance_show, insurance_required)
		VALUES ($1, 'Sailboat', 'sailboat', 1, true, true, 'always', 'optional') RETURNING id`, f.tidB).Scan(&vtB); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Sailboat', 'sailboat', 'S/V Heron', 28) RETURNING id`, f.tidA, f.identA, vtA).Scan(&f.vesselA); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Sailboat', 'sailboat', 'R/V Gull', 34) RETURNING id`, f.tidB, f.identB, vtB).Scan(&f.vesselB); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2), ($3, $4)`,
		f.tidA, f.vesselA, f.tidB, f.vesselB); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, label, geom) VALUES ($1, 'M-1', ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326)) RETURNING id`,
		f.tidA).Scan(&f.mooringA); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, label, geom) VALUES ($1, 'M-2', ST_SetSRID(ST_MakePoint(-70.19, 42.06), 4326)) RETURNING id`,
		f.tidB).Scan(&f.mooringB); err != nil {
		t.Fatal(err)
	}

	return f
}

func TestPureHelpers(t *testing.T) {
	t.Parallel()

	if !IsValidRole(RoleManager) || !IsValidRole(RoleAssociate) || IsValidRole("owner") || IsValidRole("") {
		t.Fatal("IsValidRole must accept only manager and associate")
	}
	if !IsValidEndpointKind(EndpointPerson) || !IsValidEndpointKind(EndpointOrganization) ||
		!IsValidEndpointKind(EndpointVessel) || !IsValidEndpointKind(EndpointMooring) || IsValidEndpointKind("permit") {
		t.Fatal("unexpected IsValidEndpointKind")
	}
	if !IsValidSourceKind(SourceStaffEntry) || !IsValidSourceKind(SourceApplication) ||
		!IsValidSourceKind(SourceDocumentEvidence) || !IsValidSourceKind(SourceImportMigration) ||
		!IsValidSourceKind(SourceSelfService) || IsValidSourceKind("guess") {
		t.Fatal("unexpected IsValidSourceKind")
	}
	if !IsValidStatus(StatusActive) || !IsValidStatus(StatusHistorical) || !IsValidStatus(StatusAll) || IsValidStatus("ended") {
		t.Fatal("unexpected IsValidStatus")
	}
	if RoleLabel(RoleManager) != "Manager" || RoleLabel(RoleAssociate) != "Associate" || RoleLabel("owner") != "" {
		t.Fatal("unexpected RoleLabel")
	}
	for kind, want := range map[string]string{
		ContextNone:      "",
		ContextEmergency: "Emergency contact",
		ContextHousehold: "Household",
		ContextAgent:     "Agent",
		ContextCrew:      "Crew",
		ContextServicer:  "Servicer",
		ContextCaptain:   "Captain",
		ContextBilling:   "Billing contact",
		ContextOther:     "Other",
	} {
		if !IsValidContextKind(kind) || ContextLabel(kind) != want {
			t.Fatalf("context %q: valid=%v label=%q want %q", kind, IsValidContextKind(kind), ContextLabel(kind), want)
		}
	}
	if IsValidContextKind("owner") {
		t.Fatal("owner must not be a valid context kind")
	}
	if got := ReciprocalLabel(RoleAssociate, ContextEmergency, true); got != "Associate for (Emergency contact)" {
		t.Fatalf("ReciprocalLabel subject associate with ctx = %q", got)
	}
	if got := ReciprocalLabel(RoleManager, ContextNone, true); got != "Manager for" {
		t.Fatalf("ReciprocalLabel subject manager = %q", got)
	}
	if got := ReciprocalLabel(RoleManager, ContextCaptain, true); got != "Manager for (Captain)" {
		t.Fatalf("ReciprocalLabel subject manager with ctx = %q", got)
	}
	if got := ReciprocalLabel("bad", ContextEmergency, true); got != "Emergency contact" {
		t.Fatalf("ReciprocalLabel unknown role subject = %q", got)
	}
	if got := ReciprocalLabel(RoleManager, ContextCaptain, false); got != "Manager (Captain)" {
		t.Fatalf("ReciprocalLabel object manager with ctx = %q", got)
	}
	if got := ReciprocalLabel(RoleManager, ContextNone, false); got != "Manager" {
		t.Fatalf("ReciprocalLabel object manager = %q", got)
	}
	if got := ReciprocalLabel(RoleAssociate, ContextCrew, false); got != "Associate (Crew)" {
		t.Fatalf("ReciprocalLabel object associate with ctx = %q", got)
	}
	if got := ReciprocalLabel(RoleAssociate, ContextNone, false); got != "Associate" {
		t.Fatalf("ReciprocalLabel object associate = %q", got)
	}
	if got := ReciprocalLabel("bad", ContextAgent, false); got != "Agent" {
		t.Fatalf("ReciprocalLabel unknown role object = %q", got)
	}

	subjEP := Endpoint{Kind: EndpointPerson, ID: uuid.New()}
	objEP := Endpoint{Kind: EndpointVessel, ID: uuid.New()}
	otherEP := Endpoint{Kind: EndpointMooring, ID: uuid.New()}
	sample := Relationship{Subject: subjEP, Object: objEP, Role: RoleManager, ContextKind: ContextCaptain}
	if p, ok := sample.Project(subjEP); !ok || p.Direction != DirectionOutgoing || p.Counterparty != objEP || p.Label != "Manager for (Captain)" {
		t.Fatalf("Project subject = %+v ok=%v", p, ok)
	}
	if p, ok := sample.Project(objEP); !ok || p.Direction != DirectionIncoming || p.Counterparty != subjEP || p.Label != "Manager (Captain)" {
		t.Fatalf("Project object = %+v ok=%v", p, ok)
	}
	if _, ok := sample.Project(otherEP); ok {
		t.Fatal("Project unrelated endpoint must return false")
	}

	if (&ValidationError{Field: "role", Message: "bad"}).Error() != "bad" {
		t.Fatal("ValidationError.Error mismatch")
	}
	if (&EndpointNotFoundError{Field: "objectId"}).Error() != ErrEndpointNotFound.Error() {
		t.Fatal("EndpointNotFoundError.Error mismatch")
	}
	if _, err := cleanSourceRef(ptrStr("  \x00bad  ")); err == nil {
		t.Fatal("expected NUL sourceRef error")
	}
	if got, err := cleanSourceRef(ptrStr("   ")); err != nil || got != nil {
		t.Fatalf("blank sourceRef: got %v err=%v", got, err)
	}
	if _, err := cleanNotes("bad\x00note"); err == nil {
		t.Fatal("expected NUL notes error")
	}

	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t1 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	if !IsActiveAt(t0, &t1, t0) {
		t.Fatal("interval must include startAt")
	}
	if IsActiveAt(t0, &t1, t1) {
		t.Fatal("half-open interval must exclude endAt")
	}
	if IsActiveAt(t0, &t1, t0.Add(-time.Second)) {
		t.Fatal("interval must exclude timestamps before startAt")
	}
	if !IsActiveAt(t0, nil, t1.Add(time.Hour)) {
		t.Fatal("open-ended interval must stay active after startAt")
	}
}

func ptrStr(s string) *string { return &s }

func TestServiceLifecycleAndValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newRelFixture(t)
	actor := Actor{IdentityID: &f.identA, UserID: &f.userA1}

	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t1 := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)

	// Standalone ValidateEndpoint checks.
	if err := f.svc.ValidateEndpoint(ctx, f.tidA, Endpoint{Kind: EndpointPerson, ID: f.userA1}); err != nil {
		t.Fatalf("ValidateEndpoint valid person: %v", err)
	}
	if err := f.svc.ValidateEndpoint(ctx, f.tidA, Endpoint{Kind: "bad", ID: f.userA1}); err == nil {
		t.Fatal("ValidateEndpoint invalid kind must fail")
	}
	if err := f.svc.ValidateEndpoint(ctx, f.tidA, Endpoint{Kind: EndpointPerson, ID: uuid.Nil}); err == nil {
		t.Fatal("ValidateEndpoint nil ID must fail")
	}
	if err := f.svc.ValidateEndpoint(ctx, f.tidA, Endpoint{Kind: EndpointPerson, ID: f.userB1}); !errors.Is(err, ErrEndpointNotFound) {
		t.Fatalf("ValidateEndpoint cross-town: got %v, want ErrEndpointNotFound", err)
	}

	// Input validation errors on Create.
	var valErr *ValidationError
	for _, tc := range []struct {
		name  string
		in    CreateInput
		field string
	}{
		{"bad_subject_kind", CreateInput{Subject: Endpoint{Kind: "bad", ID: f.userA1}, Object: Endpoint{Kind: EndpointVessel, ID: f.vesselA}, Role: RoleManager}, "subjectKind"},
		{"nil_subject_id", CreateInput{Subject: Endpoint{Kind: EndpointPerson, ID: uuid.Nil}, Object: Endpoint{Kind: EndpointVessel, ID: f.vesselA}, Role: RoleManager}, "subjectId"},
		{"bad_object_kind", CreateInput{Subject: Endpoint{Kind: EndpointPerson, ID: f.userA1}, Object: Endpoint{Kind: "bad", ID: f.vesselA}, Role: RoleManager}, "objectKind"},
		{"nil_object_id", CreateInput{Subject: Endpoint{Kind: EndpointPerson, ID: f.userA1}, Object: Endpoint{Kind: EndpointVessel, ID: uuid.Nil}, Role: RoleManager}, "objectId"},
		{"owner_role", CreateInput{Subject: Endpoint{Kind: EndpointPerson, ID: f.userA1}, Object: Endpoint{Kind: EndpointVessel, ID: f.vesselA}, Role: "owner"}, "role"},
		{"bad_context", CreateInput{Subject: Endpoint{Kind: EndpointPerson, ID: f.userA1}, Object: Endpoint{Kind: EndpointVessel, ID: f.vesselA}, Role: RoleManager, ContextKind: "owner"}, "contextKind"},
		{"bad_source_kind", CreateInput{Subject: Endpoint{Kind: EndpointPerson, ID: f.userA1}, Object: Endpoint{Kind: EndpointVessel, ID: f.vesselA}, Role: RoleManager, SourceKind: "guess"}, "sourceKind"},
		{"end_before_start", CreateInput{Subject: Endpoint{Kind: EndpointPerson, ID: f.userA1}, Object: Endpoint{Kind: EndpointVessel, ID: f.vesselA}, Role: RoleManager, StartAt: &t2, EndAt: &t1}, "endAt"},
		{"long_source_ref", CreateInput{Subject: Endpoint{Kind: EndpointPerson, ID: f.userA1}, Object: Endpoint{Kind: EndpointVessel, ID: f.vesselA}, Role: RoleManager, SourceRef: ptrStr(strings.Repeat("x", MaxSourceRefLen+1))}, "sourceRef"},
		{"long_notes", CreateInput{Subject: Endpoint{Kind: EndpointPerson, ID: f.userA1}, Object: Endpoint{Kind: EndpointVessel, ID: f.vesselA}, Role: RoleManager, Notes: strings.Repeat("n", MaxNotesLen+1)}, "notes"},
	} {
		if _, err := f.svc.Create(ctx, f.tidA, actor, tc.in); !errors.As(err, &valErr) || valErr.Field != tc.field {
			t.Fatalf("%s: got %v, want ValidationError(field=%s)", tc.name, err, tc.field)
		}
	}

	if _, err := f.svc.Create(ctx, f.tidA, actor, CreateInput{
		Subject: Endpoint{Kind: EndpointPerson, ID: f.userA1},
		Object:  Endpoint{Kind: EndpointPerson, ID: f.userA1},
		Role:    RoleAssociate,
	}); !errors.Is(err, ErrSelfLink) {
		t.Fatalf("self link: got %v, want ErrSelfLink", err)
	}

	// List/Get/End validation errors.
	if _, err := f.svc.GetByID(ctx, f.tidA, uuid.Nil, nil); !errors.As(err, &valErr) || valErr.Field != "id" {
		t.Fatalf("GetByID nil: got %v", err)
	}
	if _, err := f.svc.End(ctx, f.tidA, actor, uuid.Nil, nil); !errors.As(err, &valErr) || valErr.Field != "id" {
		t.Fatalf("End nil: got %v", err)
	}
	if _, err := f.svc.End(ctx, f.tidA, actor, uuid.New(), nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("End missing: got %v, want ErrNotFound", err)
	}
	if _, err := f.svc.ListBySubject(ctx, f.tidA, Endpoint{Kind: "bad", ID: f.userA1}, StatusActive, nil); !errors.As(err, &valErr) || valErr.Field != "endpointKind" {
		t.Fatalf("ListBySubject bad kind: got %v", err)
	}
	if _, err := f.svc.ListByObject(ctx, f.tidA, Endpoint{Kind: EndpointVessel, ID: uuid.Nil}, StatusActive, nil); !errors.As(err, &valErr) || valErr.Field != "endpointId" {
		t.Fatalf("ListByObject nil id: got %v", err)
	}
	if _, err := f.svc.ListForEndpoint(ctx, f.tidA, Endpoint{Kind: EndpointVessel, ID: f.vesselA}, "invalid", nil); !errors.As(err, &valErr) || valErr.Field != "status" {
		t.Fatalf("ListForEndpoint bad status: got %v", err)
	}
	if _, err := f.svc.ListActiveForObjects(ctx, f.tidA, "bad", []uuid.UUID{f.vesselA}, nil); !errors.As(err, &valErr) || valErr.Field != "objectKind" {
		t.Fatalf("ListActiveForObjects bad kind: got %v", err)
	}

	// Cross-town endpoint rejection on all four endpoint kinds.
	for _, tc := range []struct {
		name  string
		in    CreateInput
		field string
	}{
		{
			name: "foreign_subject_person",
			in: CreateInput{
				Subject: Endpoint{Kind: EndpointPerson, ID: f.userB1},
				Object:  Endpoint{Kind: EndpointVessel, ID: f.vesselA},
				Role:    RoleManager,
			},
			field: "subjectId",
		},
		{
			name: "foreign_object_org",
			in: CreateInput{
				Subject: Endpoint{Kind: EndpointPerson, ID: f.userA1},
				Object:  Endpoint{Kind: EndpointOrganization, ID: f.otrB},
				Role:    RoleManager,
			},
			field: "objectId",
		},
		{
			name: "foreign_object_vessel",
			in: CreateInput{
				Subject: Endpoint{Kind: EndpointPerson, ID: f.userA1},
				Object:  Endpoint{Kind: EndpointVessel, ID: f.vesselB},
				Role:    RoleManager,
			},
			field: "objectId",
		},
		{
			name: "foreign_object_mooring",
			in: CreateInput{
				Subject: Endpoint{Kind: EndpointOrganization, ID: f.otrA},
				Object:  Endpoint{Kind: EndpointMooring, ID: f.mooringB},
				Role:    RoleAssociate,
			},
			field: "objectId",
		},
	} {
		_, err := f.svc.Create(ctx, f.tidA, actor, tc.in)
		var epErr *EndpointNotFoundError
		if !errors.Is(err, ErrEndpointNotFound) || !errors.As(err, &epErr) || epErr.Field != tc.field {
			t.Fatalf("%s: got %v, want EndpointNotFoundError(field=%s)", tc.name, err, tc.field)
		}
	}

	// Create valid active link: person A1 -> vessel A as manager.
	ref := "app-2026-0001"
	r1, err := f.svc.Create(ctx, f.tidA, actor, CreateInput{
		Subject:     Endpoint{Kind: EndpointPerson, ID: f.userA1},
		Object:      Endpoint{Kind: EndpointVessel, ID: f.vesselA},
		Role:        RoleManager,
		ContextKind: ContextCaptain,
		Notes:       "Primary captain",
		StartAt:     &t0,
		SourceKind:  SourceApplication,
		SourceRef:   &ref,
	})
	if err != nil {
		t.Fatalf("create r1: %v", err)
	}
	if r1.Role != RoleManager || r1.ContextKind != ContextCaptain || r1.EndAt != nil || r1.SourceRef == nil || *r1.SourceRef != ref {
		t.Fatalf("unexpected r1: %+v", r1)
	}

	// Duplicate active link returns ErrDuplicateActive.
	if _, err := f.svc.Create(ctx, f.tidA, actor, CreateInput{
		Subject: Endpoint{Kind: EndpointPerson, ID: f.userA1},
		Object:  Endpoint{Kind: EndpointVessel, ID: f.vesselA},
		Role:    RoleManager,
		StartAt: &t1,
	}); !errors.Is(err, ErrDuplicateActive) {
		t.Fatalf("duplicate active: got %v, want ErrDuplicateActive", err)
	}

	// End r1 at t1 (preserving row, setting ended audit fields).
	if _, err := f.svc.End(ctx, f.tidA, actor, r1.ID, ptrTime(t0.Add(-time.Hour))); !errors.As(err, &valErr) || valErr.Field != "endAt" {
		t.Fatalf("end before start: got %v, want ValidationError on endAt", err)
	}
	ended, err := f.svc.End(ctx, f.tidA, actor, r1.ID, &t1)
	if err != nil {
		t.Fatalf("end r1: %v", err)
	}
	if ended.EndAt == nil || !ended.EndAt.Equal(t1) || ended.EndedRecordedAt == nil || ended.EndedByUserID == nil || *ended.EndedByUserID != f.userA1 {
		t.Fatalf("unexpected ended r1: %+v", ended)
	}

	// Ending an already-ended link returns ErrAlreadyEnded.
	if _, err := f.svc.End(ctx, f.tidA, actor, r1.ID, &t2); !errors.Is(err, ErrAlreadyEnded) {
		t.Fatalf("double end: got %v, want ErrAlreadyEnded", err)
	}

	// Backdated overlapping link returns ErrOverlap.
	mid := t0.Add(48 * time.Hour)
	if _, err := f.svc.Create(ctx, f.tidA, actor, CreateInput{
		Subject: Endpoint{Kind: EndpointPerson, ID: f.userA1},
		Object:  Endpoint{Kind: EndpointVessel, ID: f.vesselA},
		Role:    RoleManager,
		StartAt: &mid,
		EndAt:   &t2,
	}); !errors.Is(err, ErrOverlap) {
		t.Fatalf("overlapping backdated link: got %v, want ErrOverlap", err)
	}

	// Seamless boundary handoff at t1 succeeds!
	r2, err := f.svc.Create(ctx, f.tidA, actor, CreateInput{
		Subject: Endpoint{Kind: EndpointPerson, ID: f.userA1},
		Object:  Endpoint{Kind: EndpointVessel, ID: f.vesselA},
		Role:    RoleManager,
		StartAt: &t1,
	})
	if err != nil {
		t.Fatalf("handoff r2: %v", err)
	}

	// Add an org -> mooring servicer associate link as well.
	rMooring, err := f.svc.Create(ctx, f.tidA, actor, CreateInput{
		Subject:     Endpoint{Kind: EndpointOrganization, ID: f.otrA},
		Object:      Endpoint{Kind: EndpointMooring, ID: f.mooringA},
		Role:        RoleAssociate,
		ContextKind: ContextServicer,
		StartAt:     &t0,
	})
	if err != nil {
		t.Fatalf("create mooring servicer link: %v", err)
	}

	// Verify half-open as_of queries on subject, object, endpoint, and batch objects.
	activeAtT1, err := f.svc.ListBySubject(ctx, f.tidA, Endpoint{Kind: EndpointPerson, ID: f.userA1}, StatusActive, &t1)
	if err != nil || len(activeAtT1) != 1 || activeAtT1[0].ID != r2.ID || !activeAtT1[0].Active {
		t.Fatalf("ListBySubject active@t1: %+v err=%v", activeAtT1, err)
	}
	histAtT1, err := f.svc.ListByObject(ctx, f.tidA, Endpoint{Kind: EndpointVessel, ID: f.vesselA}, StatusHistorical, &t1)
	if err != nil || len(histAtT1) != 1 || histAtT1[0].ID != r1.ID || histAtT1[0].Active {
		t.Fatalf("ListByObject historical@t1: %+v err=%v", histAtT1, err)
	}
	allForVessel, err := f.svc.ListForEndpoint(ctx, f.tidA, Endpoint{Kind: EndpointVessel, ID: f.vesselA}, StatusAll, &t1)
	if err != nil || len(allForVessel) != 2 {
		t.Fatalf("ListForEndpoint all: len=%d err=%v", len(allForVessel), err)
	}
	batchMooring, err := f.svc.ListActiveForObjects(ctx, f.tidA, EndpointMooring, []uuid.UUID{f.mooringA}, &t1)
	if err != nil || len(batchMooring) != 1 || batchMooring[0].ID != rMooring.ID {
		t.Fatalf("ListActiveForObjects mooring: %+v err=%v", batchMooring, err)
	}
	emptyBatch, err := f.svc.ListActiveForObjects(ctx, f.tidA, EndpointMooring, nil, &t1)
	if err != nil || len(emptyBatch) != 0 {
		t.Fatalf("ListActiveForObjects empty: %+v err=%v", emptyBatch, err)
	}

	// Verify one stored row projects accurate reciprocal labels from both endpoints.
	orgEP := Endpoint{Kind: EndpointOrganization, ID: f.otrA}
	mooringEP := Endpoint{Kind: EndpointMooring, ID: f.mooringA}
	fromOrg, err := f.svc.ListForEndpoint(ctx, f.tidA, orgEP, "", &t1)
	if err != nil || len(fromOrg) != 1 {
		t.Fatalf("ListForEndpoint org default status: %+v err=%v", fromOrg, err)
	}
	if p, ok := fromOrg[0].Project(orgEP); !ok || p.Direction != DirectionOutgoing || p.Counterparty != mooringEP || p.Label != "Associate for (Servicer)" {
		t.Fatalf("org perspective: %+v ok=%v", p, ok)
	}
	fromMooring, err := f.svc.ListForEndpoint(ctx, f.tidA, mooringEP, StatusActive, &t1)
	if err != nil || len(fromMooring) != 1 || fromMooring[0].ID != fromOrg[0].ID {
		t.Fatalf("ListForEndpoint mooring: %+v err=%v", fromMooring, err)
	}
	if p, ok := fromMooring[0].Project(mooringEP); !ok || p.Direction != DirectionIncoming || p.Counterparty != orgEP || p.Label != "Associate (Servicer)" {
		t.Fatalf("mooring perspective: %+v ok=%v", p, ok)
	}

	// Cross-town GetByID returns ErrNotFound under RLS.
	if _, err := f.svc.GetByID(ctx, f.tidB, r2.ID, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-town GetByID: got %v, want ErrNotFound", err)
	}
	if got, err := f.svc.GetByID(ctx, f.tidA, r2.ID, &t1); err != nil || got.ID != r2.ID {
		t.Fatalf("same-town GetByID: %+v err=%v", got, err)
	}

	// Linking an email-less person as manager never grants credentials or staff roles.
	rPhoneMgr, err := f.svc.Create(ctx, f.tidA, actor, CreateInput{
		Subject: Endpoint{Kind: EndpointPerson, ID: f.userA2},
		Object:  Endpoint{Kind: EndpointOrganization, ID: f.otrA},
		Role:    RoleManager,
		StartAt: &t0,
	})
	if err != nil {
		t.Fatalf("create email-less manager link: %v", err)
	}
	var userRole string
	var hasPassword bool
	if err := f.superPool.QueryRow(ctx, `
		SELECT u.role, i.password_hash IS NOT NULL
		FROM users u JOIN identities i ON i.id = u.identity_id
		WHERE u.id = $1`, f.userA2).Scan(&userRole, &hasPassword); err != nil {
		t.Fatalf("check userA2 role/credentials: %v", err)
	}
	if userRole != "user" || hasPassword {
		t.Fatalf("relationship must not grant staff role or password: role=%q hasPassword=%v", userRole, hasPassword)
	}

	// End with nil endAt defaults to service clock now without deleting history.
	endedNow, err := f.svc.End(ctx, f.tidA, actor, rPhoneMgr.ID, nil)
	if err != nil || endedNow.EndAt == nil || endedNow.EndedRecordedAt == nil {
		t.Fatalf("end with default endAt: %+v err=%v", endedNow, err)
	}
}

func TestConcurrentOverlappingBackdatedCreate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newRelFixture(t)
	actor := Actor{IdentityID: &f.identA, UserID: &f.userA1}

	t0 := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	t1 := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)

	// Race overlapping ended intervals (not covered by partial unique index; serialized by trigger advisory lock).
	const workers = 6
	gate := make(chan struct{})
	results := make(chan error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		start := t0.Add(time.Duration(i) * 24 * time.Hour)
		end := t1.Add(time.Duration(i) * 24 * time.Hour)
		go func() {
			defer wg.Done()
			<-gate
			_, e := f.svc.Create(ctx, f.tidA, actor, CreateInput{
				Subject: Endpoint{Kind: EndpointPerson, ID: f.userA2},
				Object:  Endpoint{Kind: EndpointOrganization, ID: f.otrA},
				Role:    RoleAssociate,
				StartAt: &start,
				EndAt:   &end,
			})
			results <- e
		}()
	}
	close(gate)
	wg.Wait()
	close(results)

	var okCount, overlapCount int
	for e := range results {
		switch {
		case e == nil:
			okCount++
		case errors.Is(e, ErrOverlap):
			overlapCount++
		default:
			t.Fatalf("unexpected concurrent backdated error: %v", e)
		}
	}
	if okCount != 1 || overlapCount != workers-1 {
		t.Fatalf("concurrent overlapping backdated: ok=%d overlap=%d, want 1 and %d", okCount, overlapCount, workers-1)
	}
}

func ptrTime(t time.Time) *time.Time { return &t }
