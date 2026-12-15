package authorityfacts_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/authorityfacts"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

func setupService(t *testing.T) (*authorityfacts.Service, *pgxpool.Pool, authorityfacts.Actor) {
	t.Helper()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("superPool: %v", err)
	}
	t.Cleanup(superPool.Close)

	// Seed an identity for the reviewer/proposer and two towns (neither needs a tenants row).
	var actorID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		WITH i AS (
			INSERT INTO identities (status, is_platform_admin)
			VALUES ('active', true)
			RETURNING id
		), e AS (
			INSERT INTO identity_emails (identity_id, email, is_primary)
			SELECT id, 'reviewer@pierkeeper.com', true FROM i
		)
		SELECT id FROM i`).Scan(&actorID); err != nil {
		t.Fatalf("seed identity: %v", err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO towns (geoid, name, state, suggested_slug, geom, display_geom) VALUES
		('2500155535', 'Provincetown', 'MA', 'provincetown-ma',
		 ST_Multi(ST_GeomFromText('POLYGON((-70.2 42.0,-70.1 42.0,-70.1 42.1,-70.2 42.1,-70.2 42.0))', 4326)),
		 ST_Multi(ST_GeomFromText('POLYGON((-70.2 42.0,-70.1 42.0,-70.1 42.1,-70.2 42.1,-70.2 42.0))', 4326))),
		('2500113450', 'Chatham', 'MA', 'chatham-ma',
		 ST_Multi(ST_GeomFromText('POLYGON((-70.0 41.6,-69.9 41.6,-69.9 41.7,-70.0 41.7,-70.0 41.6))', 4326)),
		 ST_Multi(ST_GeomFromText('POLYGON((-70.0 41.6,-69.9 41.6,-69.9 41.7,-70.0 41.7,-70.0 41.6))', 4326)))`); err != nil {
		t.Fatalf("seed towns: %v", err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatalf("appPool: %v", err)
	}
	t.Cleanup(appPool.Close)

	svc := authorityfacts.NewService(db.NewStore(appPool))
	actor := authorityfacts.Actor{ID: actorID, Name: "reviewer@pierkeeper.com"}
	return svc, superPool, actor
}

func TestSeededFieldsAndAllEightTypesOnNonCustomerTown(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, superPool, actor := setupService(t)

	// Confirm 31 seeded fields exist and are approved + public.
	fields, err := svc.ListFields(ctx, authorityfacts.ListFieldsFilter{})
	if err != nil {
		t.Fatalf("ListFields: %v", err)
	}
	if len(fields) != 31 {
		t.Fatalf("len(fields) = %d, want 31", len(fields))
	}
	for _, f := range fields {
		if f.State != authorityfacts.FieldStateApproved || !f.IsPublic || !f.BuiltIn {
			t.Fatalf("unexpected seeded field state: %+v", f)
		}
	}

	// Propose and approve a custom number field so we also exercise the number value_type.
	unitFt := "ft"
	numField, err := svc.ProposeField(ctx, actor, authorityfacts.ProposeFieldInput{
		Key:        "moorings.max_draft_ft",
		Label:      "Maximum mooring draft",
		GroupKey:   authorityfacts.GroupMoorings,
		ValueType:  authorityfacts.TypeNumber,
		Unit:       &unitFt,
		IsPublic:   true,
		Comparable: true,
		SortOrder:  90,
	})
	if err != nil || numField.State != authorityfacts.FieldStateProposed {
		t.Fatalf("ProposeField: %+v err=%v", numField, err)
	}
	if _, err := svc.ApproveField(ctx, actor, numField.Key); err != nil {
		t.Fatalf("ApproveField: %v", err)
	}

	// Store all 8 value types for non-customer town Provincetown (2500155535) with display_order.
	samples := []struct {
		fieldKey     string
		value        string
		qualifiers   string
		displayOrder int32
	}{
		{"office.address", `"260 Commercial St, Provincetown, MA"`, `{}`, 20},
		{"office.official_website", `"https://www.provincetown-ma.gov"`, `{}`, 10},
		{"office.phone", `"(508) 487-7030"`, `{}`, 30},
		{"office.email", `"harbormaster@provincetown-ma.gov"`, `{}`, 40},
		{"moorings.waitlist", `true`, `{}`, 15},
		{"moorings.max_draft_ft", `14.5`, `{}`, 25},
		{"transient.season", `{"start":"05-15","end":"10-15"}`, `{}`, 5},
		{"moorings.seasonal_fee", `{"amount_cents":20000,"period":"season","basis":"per_vessel","base_length_ft":20,"overage_cents_per_ft":1500}`, `{"residency":"resident"}`, 1},
	}
	for _, s := range samples {
		fact, err := svc.ProposeFact(ctx, actor, authorityfacts.ProposeFactInput{
			TownGeoid:    "2500155535",
			FieldKey:     s.fieldKey,
			Value:        json.RawMessage(s.value),
			Qualifiers:   json.RawMessage(s.qualifiers),
			DisplayOrder: s.displayOrder,
			SourceURL:    "https://www.provincetown-ma.gov/harbor",
			SourceKind:   authorityfacts.SourceOfficial,
			Quote:        "Official town harbor information",
		})
		if err != nil {
			t.Fatalf("ProposeFact(%s): %v", s.fieldKey, err)
		}
		if _, err := svc.ApproveFact(ctx, actor, fact.ID, authorityfacts.ApproveFactInput{}); err != nil {
			t.Fatalf("ApproveFact(%s): %v", s.fieldKey, err)
		}
	}

	approvedState := authorityfacts.FactStateApproved
	rows, err := svc.ListTownFacts(ctx, "2500155535", authorityfacts.ListTownFactsFilter{State: &approvedState})
	if err != nil {
		t.Fatalf("ListTownFacts: %v", err)
	}
	if len(rows) != len(samples) {
		t.Fatalf("len(rows) = %d, want %d", len(rows), len(samples))
	}

	// Verify phone was normalized to E.164 and rate stored/read back unchanged.
	var sawPhone, sawRate, sawOrder bool
	for _, r := range rows {
		if r.FieldKey == "office.phone" {
			sawPhone = string(r.Value) == `"+15084877030"`
		}
		if r.FieldKey == "moorings.seasonal_fee" {
			var rate authorityfacts.RateValue
			if err := json.Unmarshal(r.Value, &rate); err == nil &&
				rate.AmountCents == 20000 && rate.Period == "season" && rate.Basis == "per_vessel" &&
				rate.BaseLengthFt != nil && *rate.BaseLengthFt == 20 &&
				rate.OverageCentsPerFt != nil && *rate.OverageCentsPerFt == 1500 {
				sawRate = true
			}
			sawOrder = r.DisplayOrder == 1
		}
	}
	if !sawPhone || !sawRate || !sawOrder {
		t.Fatalf("checks failed: sawPhone=%v sawRate=%v sawOrder=%v", sawPhone, sawRate, sawOrder)
	}

	// Verify platform audit rows were written.
	var auditCount int
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log WHERE action LIKE 'authority_%'`).Scan(&auditCount); err != nil {
		t.Fatalf("count audit rows: %v", err)
	}
	if auditCount < 10 {
		t.Fatalf("expected >= 10 audit rows, got %d", auditCount)
	}
}

func TestFieldApprovalGateAndStateTransitions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, _, actor := setupService(t)

	// Propose a new field, propose a fact on it, confirm approval is blocked while field is proposed.
	if _, err := svc.ProposeField(ctx, actor, authorityfacts.ProposeFieldInput{
		Key:       "moorings.dinghy_tieup",
		Label:     "Dinghy tie-up",
		GroupKey:  authorityfacts.GroupMoorings,
		ValueType: authorityfacts.TypeBoolean,
		IsPublic:  true,
	}); err != nil {
		t.Fatalf("ProposeField: %v", err)
	}
	fact, err := svc.ProposeFact(ctx, actor, authorityfacts.ProposeFactInput{
		TownGeoid:  "2500155535",
		FieldKey:   "moorings.dinghy_tieup",
		Value:      json.RawMessage(`true`),
		SourceURL:  "https://www.provincetown-ma.gov/harbor",
		SourceKind: authorityfacts.SourceOfficial,
	})
	if err != nil {
		t.Fatalf("ProposeFact on proposed field: %v", err)
	}
	if _, err := svc.ApproveFact(ctx, actor, fact.ID, authorityfacts.ApproveFactInput{}); !errors.Is(err, authorityfacts.ErrFieldNotApproved) {
		t.Fatalf("ApproveFact on unapproved field: err = %v, want ErrFieldNotApproved", err)
	}

	// Approve the field, then approve the fact.
	if _, err := svc.ApproveField(ctx, actor, "moorings.dinghy_tieup"); err != nil {
		t.Fatalf("ApproveField: %v", err)
	}
	approved, err := svc.ApproveFact(ctx, actor, fact.ID, authorityfacts.ApproveFactInput{})
	if err != nil || approved.State != authorityfacts.FactStateApproved {
		t.Fatalf("ApproveFact after field approval: %+v err=%v", approved, err)
	}

	// Reject a second field and verify terminal state blocks approval.
	if _, err := svc.ProposeField(ctx, actor, authorityfacts.ProposeFieldInput{
		Key:       "links.deprecated_pdf",
		Label:     "Deprecated PDF",
		GroupKey:  authorityfacts.GroupLinks,
		ValueType: authorityfacts.TypeLink,
	}); err != nil {
		t.Fatalf("ProposeField 2: %v", err)
	}
	reason := "Not needed"
	if _, err := svc.RejectField(ctx, actor, "links.deprecated_pdf", &reason); err != nil {
		t.Fatalf("RejectField: %v", err)
	}
	if _, err := svc.ApproveField(ctx, actor, "links.deprecated_pdf"); !errors.Is(err, authorityfacts.ErrInvalidTransition) {
		t.Fatalf("ApproveField on rejected field: err=%v, want ErrInvalidTransition", err)
	}
}

func TestAtomicSupersedeAndRejectTerminalStates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, _, actor := setupService(t)

	// Propose and approve first fact in (2500155535, moorings.seasonal_fee, residency=resident&min_length_ft=20).
	f1, err := svc.ProposeFact(ctx, actor, authorityfacts.ProposeFactInput{
		TownGeoid:  "2500155535",
		FieldKey:   "moorings.seasonal_fee",
		Value:      json.RawMessage(`{"amount_cents":18000,"period":"season","basis":"per_vessel"}`),
		Qualifiers: json.RawMessage(`{"residency":"resident","min_length_ft":20}`),
		SourceURL:  "https://www.provincetown-ma.gov/harbor",
		SourceKind: authorityfacts.SourceOfficial,
	})
	if err != nil {
		t.Fatalf("ProposeFact f1: %v", err)
	}
	if _, err := svc.ApproveFact(ctx, actor, f1.ID, authorityfacts.ApproveFactInput{}); err != nil {
		t.Fatalf("ApproveFact f1: %v", err)
	}

	// Propose second fact with logically identical qualifiers in different key order / float format.
	f2, err := svc.ProposeFact(ctx, actor, authorityfacts.ProposeFactInput{
		TownGeoid:  "2500155535",
		FieldKey:   "moorings.seasonal_fee",
		Value:      json.RawMessage(`{"amount_cents":21000,"period":"season","basis":"per_vessel"}`),
		Qualifiers: json.RawMessage(`{"min_length_ft":20.0,"residency":"resident"}`),
		SourceURL:  "https://www.provincetown-ma.gov/harbor-2026",
		SourceKind: authorityfacts.SourceOfficial,
	})
	if err != nil {
		t.Fatalf("ProposeFact f2: %v", err)
	}
	if f1.QualifierKey != f2.QualifierKey {
		t.Fatalf("canonical qualifier keys differ: %q vs %q", f1.QualifierKey, f2.QualifierKey)
	}

	approved2, err := svc.ApproveFact(ctx, actor, f2.ID, authorityfacts.ApproveFactInput{})
	if err != nil || approved2.State != authorityfacts.FactStateApproved {
		t.Fatalf("ApproveFact f2: %+v err=%v", approved2, err)
	}

	// f1 must now be superseded pointing to f2.
	row1, err := svc.GetFact(ctx, f1.ID)
	if err != nil {
		t.Fatalf("GetFact f1: %v", err)
	}
	if row1.State != authorityfacts.FactStateSuperseded || !row1.SupersededByFactID.Valid || uuid.UUID(row1.SupersededByFactID.Bytes) != f2.ID || !row1.SupersededAt.Valid {
		t.Fatalf("f1 not properly superseded: %+v", row1)
	}
	// Terminal superseded state refuses re-approval or rejection.
	if _, err := svc.ApproveFact(ctx, actor, f1.ID, authorityfacts.ApproveFactInput{}); !errors.Is(err, authorityfacts.ErrInvalidTransition) {
		t.Fatalf("re-approve superseded fact: err=%v, want ErrInvalidTransition", err)
	}
	if _, err := svc.RejectFact(ctx, actor, f1.ID, nil); !errors.Is(err, authorityfacts.ErrInvalidTransition) {
		t.Fatalf("reject superseded fact: err=%v, want ErrInvalidTransition", err)
	}

	// Reject a proposed fact and confirm it never shows as approved and cannot be approved.
	f3, err := svc.ProposeFact(ctx, actor, authorityfacts.ProposeFactInput{
		TownGeoid:  "2500155535",
		FieldKey:   "moorings.seasonal_fee",
		Value:      json.RawMessage(`{"amount_cents":99900,"period":"season","basis":"per_vessel"}`),
		Qualifiers: json.RawMessage(`{"residency":"non_resident"}`),
		SourceURL:  "https://www.provincetown-ma.gov/harbor",
		SourceKind: authorityfacts.SourceOfficial,
	})
	if err != nil {
		t.Fatalf("ProposeFact f3: %v", err)
	}
	badReason := "Outdated schedule"
	rejected3, err := svc.RejectFact(ctx, actor, f3.ID, &badReason)
	if err != nil || rejected3.State != authorityfacts.FactStateRejected {
		t.Fatalf("RejectFact f3: %+v err=%v", rejected3, err)
	}
	if _, err := svc.ApproveFact(ctx, actor, f3.ID, authorityfacts.ApproveFactInput{}); !errors.Is(err, authorityfacts.ErrInvalidTransition) {
		t.Fatalf("approve rejected fact: err=%v, want ErrInvalidTransition", err)
	}

	approvedState := authorityfacts.FactStateApproved
	approvedRows, err := svc.ListTownFacts(ctx, "2500155535", authorityfacts.ListTownFactsFilter{State: &approvedState})
	if err != nil {
		t.Fatalf("ListTownFacts approved: %v", err)
	}
	if len(approvedRows) != 1 || approvedRows[0].ID != f2.ID {
		t.Fatalf("approvedRows = %+v, want only f2", approvedRows)
	}
}

func TestConcurrentApproveSlotSerializesCleanly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, _, actor := setupService(t)

	a, err := svc.ProposeFact(ctx, actor, authorityfacts.ProposeFactInput{
		TownGeoid:  "2500155535",
		FieldKey:   "office.hours",
		Value:      json.RawMessage(`"Mon-Fri 8am-4pm"`),
		SourceURL:  "https://www.provincetown-ma.gov/harbor",
		SourceKind: authorityfacts.SourceOfficial,
	})
	if err != nil {
		t.Fatalf("propose a: %v", err)
	}
	b, err := svc.ProposeFact(ctx, actor, authorityfacts.ProposeFactInput{
		TownGeoid:  "2500155535",
		FieldKey:   "office.hours",
		Value:      json.RawMessage(`"Mon-Fri 9am-5pm"`),
		SourceURL:  "https://www.provincetown-ma.gov/harbor",
		SourceKind: authorityfacts.SourceOfficial,
	})
	if err != nil {
		t.Fatalf("propose b: %v", err)
	}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, id := range []uuid.UUID{a.ID, b.ID} {
		wg.Add(1)
		go func(idx int, factID uuid.UUID) {
			defer wg.Done()
			_, errs[idx] = svc.ApproveFact(ctx, actor, factID, authorityfacts.ApproveFactInput{})
		}(i, id)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent ApproveFact[%d] failed: %v", i, err)
		}
	}

	approvedState := authorityfacts.FactStateApproved
	approved, err := svc.ListTownFacts(ctx, "2500155535", authorityfacts.ListTownFactsFilter{State: &approvedState})
	if err != nil {
		t.Fatalf("ListTownFacts approved: %v", err)
	}
	if len(approved) != 1 {
		t.Fatalf("expected 1 approved fact after concurrent approvals, got %d", len(approved))
	}
}

func TestServiceRefusalsAndCrossTownComparison(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, _, actor := setupService(t)

	// Refusal checks through ProposeFact.
	refusalCases := []struct {
		name string
		in   authorityfacts.ProposeFactInput
	}{
		{
			name: "missing http/https source url",
			in: authorityfacts.ProposeFactInput{
				TownGeoid: "2500155535", FieldKey: "office.hours", Value: json.RawMessage(`"9-5"`),
				SourceURL: "ftp://town.gov", SourceKind: authorityfacts.SourceOfficial,
			},
		},
		{
			name: "wrong value type",
			in: authorityfacts.ProposeFactInput{
				TownGeoid: "2500155535", FieldKey: "moorings.waitlist", Value: json.RawMessage(`"yes"`),
				SourceURL: "https://town.gov", SourceKind: authorityfacts.SourceOfficial,
			},
		},
		{
			name: "quote over 300 chars",
			in: authorityfacts.ProposeFactInput{
				TownGeoid: "2500155535", FieldKey: "office.hours", Value: json.RawMessage(`"9-5"`),
				SourceURL: "https://town.gov", SourceKind: authorityfacts.SourceOfficial, Quote: strings.Repeat("x", 301),
			},
		},
		{
			name: "personal email in office.email",
			in: authorityfacts.ProposeFactInput{
				TownGeoid: "2500155535", FieldKey: "office.email", Value: json.RawMessage(`"john.doe@gmail.com"`),
				SourceURL: "https://town.gov", SourceKind: authorityfacts.SourceOfficial,
			},
		},
		{
			name: "person prefix in office.address",
			in: authorityfacts.ProposeFactInput{
				TownGeoid: "2500155535", FieldKey: "office.address", Value: json.RawMessage(`"Attn: Capt. John Smith, Pier 1"`),
				SourceURL: "https://town.gov", SourceKind: authorityfacts.SourceOfficial,
			},
		},
		{
			name: "cell marker in office.phone",
			in: authorityfacts.ProposeFactInput{
				TownGeoid: "2500155535", FieldKey: "office.phone", Value: json.RawMessage(`"508-555-0142 (mobile)"`),
				SourceURL: "https://town.gov", SourceKind: authorityfacts.SourceOfficial,
			},
		},
	}
	for _, tc := range refusalCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.ProposeFact(ctx, actor, tc.in); err == nil {
				t.Fatalf("%s: expected refusal error, got nil", tc.name)
			}
		})
	}

	// Cross-town comparison for a 25 ft resident vessel across Provincetown and Chatham.
	base20 := 20.0
	overage1500 := int64(1500)
	ptownRate, _ := json.Marshal(authorityfacts.RateValue{
		AmountCents: 20000, Period: authorityfacts.PeriodSeason, Basis: authorityfacts.BasisPerVessel,
		BaseLengthFt: &base20, OverageCentsPerFt: &overage1500,
	})
	chathamRate, _ := json.Marshal(authorityfacts.RateValue{
		AmountCents: 1000, Period: authorityfacts.PeriodSeason, Basis: authorityfacts.BasisPerFoot,
	})

	p1, err := svc.ProposeFact(ctx, actor, authorityfacts.ProposeFactInput{
		TownGeoid: "2500155535", FieldKey: "moorings.seasonal_fee", Value: ptownRate,
		Qualifiers: json.RawMessage(`{"residency":"taxpayer"}`), DisplayOrder: 2,
		SourceURL: "https://www.provincetown-ma.gov/fees", SourceKind: authorityfacts.SourceOfficial,
	})
	if err != nil {
		t.Fatalf("propose ptown: %v", err)
	}
	if _, err := svc.ApproveFact(ctx, actor, p1.ID, authorityfacts.ApproveFactInput{}); err != nil {
		t.Fatalf("approve ptown: %v", err)
	}

	c1, err := svc.ProposeFact(ctx, actor, authorityfacts.ProposeFactInput{
		TownGeoid: "2500113450", FieldKey: "moorings.seasonal_fee", Value: chathamRate,
		Qualifiers: json.RawMessage(`{"residency":"resident"}`), DisplayOrder: 1,
		SourceURL: "https://www.chatham-ma.gov/fees", SourceKind: authorityfacts.SourceOfficial,
	})
	if err != nil {
		t.Fatalf("propose chatham: %v", err)
	}
	if _, err := svc.ApproveFact(ctx, actor, c1.ID, authorityfacts.ApproveFactInput{}); err != nil {
		t.Fatalf("approve chatham: %v", err)
	}

	// Update display order and confirm fact.
	if updated, err := svc.UpdateDisplayOrder(ctx, actor, p1.ID, 5); err != nil || updated.DisplayOrder != 5 {
		t.Fatalf("UpdateDisplayOrder: %+v err=%v", updated, err)
	}
	if confirmed, err := svc.ConfirmFact(ctx, actor, p1.ID, nil); err != nil || !confirmed.LastConfirmedAt.Valid {
		t.Fatalf("ConfirmFact: %+v err=%v", confirmed, err)
	}

	ma := "MA"
	cmp, err := svc.CompareFieldByReferenceVessel(ctx, "moorings.seasonal_fee", &ma, authorityfacts.ReferenceVessel{
		LengthFt:  25,
		Residency: authorityfacts.ResidencyResident,
		Seasonal:  true,
	})
	if err != nil {
		t.Fatalf("CompareFieldByReferenceVessel: %v", err)
	}
	// Chatham: 25 * 1000 = 25000; Provincetown: 20000 + 5 * 1500 = 27500.
	if len(cmp.Options) != 2 {
		t.Fatalf("len(cmp.Options) = %d, want 2", len(cmp.Options))
	}
	if cmp.LowestPriceCents == nil || *cmp.LowestPriceCents != 25000 {
		t.Fatalf("LowestPriceCents = %v, want 25000", cmp.LowestPriceCents)
	}
	if cmp.Options[0].TownName != "Chatham" || cmp.Options[1].TownName != "Provincetown" {
		t.Fatalf("unexpected option order: %+v", cmp.Options)
	}

	// Compare on a non-rate field must fail with Refusal.
	_, err = svc.CompareFieldByReferenceVessel(ctx, "office.email", nil, authorityfacts.ReferenceVessel{LengthFt: 25})
	var ref *authorityfacts.Refusal
	if !errors.As(err, &ref) || ref.Error() == "" {
		t.Fatalf("expected Refusal comparing non-rate field, got %v", err)
	}
}

func TestReviewerEditsListFactsAndNotFoundPaths(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, superPool, actor := setupService(t)
	actor.KeyID = uuid.New()

	// Duplicate field key -> ErrFieldExists.
	if _, err := svc.ProposeField(ctx, actor, authorityfacts.ProposeFieldInput{
		Key: "office.hours", Label: "Dup", GroupKey: authorityfacts.GroupOffice, ValueType: authorityfacts.TypeText,
	}); !errors.Is(err, authorityfacts.ErrFieldExists) {
		t.Fatalf("duplicate ProposeField: err=%v, want ErrFieldExists", err)
	}

	// NotFound paths.
	if _, err := svc.GetField(ctx, "office.does_not_exist"); !errors.Is(err, authorityfacts.ErrFieldNotFound) {
		t.Fatalf("GetField missing: err=%v", err)
	}
	if _, err := svc.ApproveField(ctx, actor, "office.does_not_exist"); !errors.Is(err, authorityfacts.ErrFieldNotFound) {
		t.Fatalf("ApproveField missing: err=%v", err)
	}
	if _, err := svc.RejectField(ctx, actor, "office.does_not_exist", nil); !errors.Is(err, authorityfacts.ErrFieldNotFound) {
		t.Fatalf("RejectField missing: err=%v", err)
	}
	missingFact := uuid.New()
	if _, err := svc.GetFact(ctx, missingFact); !errors.Is(err, authorityfacts.ErrFactNotFound) {
		t.Fatalf("GetFact missing: err=%v", err)
	}
	if _, err := svc.ApproveFact(ctx, actor, missingFact, authorityfacts.ApproveFactInput{}); !errors.Is(err, authorityfacts.ErrFactNotFound) {
		t.Fatalf("ApproveFact missing: err=%v", err)
	}
	if _, err := svc.RejectFact(ctx, actor, missingFact, nil); !errors.Is(err, authorityfacts.ErrFactNotFound) {
		t.Fatalf("RejectFact missing: err=%v", err)
	}
	if _, err := svc.UpdateDisplayOrder(ctx, actor, missingFact, 1); !errors.Is(err, authorityfacts.ErrFactNotFound) {
		t.Fatalf("UpdateDisplayOrder missing: err=%v", err)
	}
	if _, err := svc.ConfirmFact(ctx, actor, missingFact, nil); !errors.Is(err, authorityfacts.ErrFactNotFound) {
		t.Fatalf("ConfirmFact missing: err=%v", err)
	}
	if _, err := svc.ProposeFact(ctx, actor, authorityfacts.ProposeFactInput{
		TownGeoid: "9999999999", FieldKey: "office.hours", Value: json.RawMessage(`"9-5"`),
		SourceURL: "https://town.gov", SourceKind: authorityfacts.SourceOfficial,
	}); !errors.Is(err, authorityfacts.ErrTownNotFound) {
		t.Fatalf("ProposeFact unknown town: err=%v", err)
	}
	if _, err := svc.ProposeFact(ctx, actor, authorityfacts.ProposeFactInput{
		TownGeoid: "2500155535", FieldKey: "office.unknown", Value: json.RawMessage(`"9-5"`),
		SourceURL: "https://town.gov", SourceKind: authorityfacts.SourceOfficial,
	}); !errors.Is(err, authorityfacts.ErrFieldNotFound) {
		t.Fatalf("ProposeFact unknown field: err=%v", err)
	}

	// Reviewer edits during ApproveFact set edited_by_reviewer = true and update values/source.
	now := svc
	_ = now
	readAt := func() *authorityfacts.ProposeFactInput {
		return &authorityfacts.ProposeFactInput{
			TownGeoid: "2500155535", FieldKey: "office.hours", Value: json.RawMessage(`"Mon-Fri 8-4"`),
			SourceURL: "https://www.provincetown-ma.gov/harbor", SourceKind: authorityfacts.SourceOfficial,
		}
	}()
	f, err := svc.ProposeFact(ctx, actor, *readAt)
	if err != nil {
		t.Fatalf("ProposeFact: %v", err)
	}
	newOrder := int32(7)
	newURL := "https://www.provincetown-ma.gov/hours"
	newKind := authorityfacts.SourceState
	newLinked := "https://www.provincetown-ma.gov/"
	newQuote := "Updated hours"
	newConf := 0.88
	approved, err := svc.ApproveFact(ctx, actor, f.ID, authorityfacts.ApproveFactInput{
		Value:         json.RawMessage(`"Mon-Fri 8:30am-4:30pm"`),
		Qualifiers:    json.RawMessage(`{"location":"MacMillan Pier"}`),
		DisplayOrder:  &newOrder,
		SourceURL:     &newURL,
		SourceKind:    &newKind,
		LinkedFromURL: &newLinked,
		Quote:         &newQuote,
		Confidence:    &newConf,
	})
	if err != nil {
		t.Fatalf("ApproveFact with edits: %v", err)
	}
	if !approved.EditedByReviewer || approved.DisplayOrder != 7 || approved.SourceKind != authorityfacts.SourceState || approved.QualifierKey != "location=macmillan+pier" {
		t.Fatalf("unexpected edited approval: %+v", approved)
	}

	// ListFacts + filter validations.
	geoid := "2500155535"
	grp := authorityfacts.GroupOffice
	st := authorityfacts.FactStateApproved
	listed, err := svc.ListFacts(ctx, authorityfacts.ListFactsFilter{
		TownGeoid: &geoid, GroupKey: &grp, State: &st,
	})
	if err != nil || len(listed) != 1 || listed[0].ID != approved.ID {
		t.Fatalf("ListFacts = %+v err=%v", listed, err)
	}

	badStr := "invalid"
	if _, err := svc.ListFields(ctx, authorityfacts.ListFieldsFilter{State: &badStr}); err == nil {
		t.Fatal("expected bad state error in ListFields")
	}
	if _, err := svc.ListFields(ctx, authorityfacts.ListFieldsFilter{GroupKey: &badStr}); err == nil {
		t.Fatal("expected bad group error in ListFields")
	}
	if _, err := svc.ListTownFacts(ctx, "2500155535", authorityfacts.ListTownFactsFilter{State: &badStr}); err == nil {
		t.Fatal("expected bad state error in ListTownFacts")
	}
	if _, err := svc.ListFacts(ctx, authorityfacts.ListFactsFilter{State: &badStr}); err == nil {
		t.Fatal("expected bad state error in ListFacts")
	}

	// Confirm apiKey was recorded in platform_audit_log detail.
	var hasAPIKey bool
	if err := superPool.QueryRow(ctx, `
		SELECT detail ? 'apiKey' FROM platform_audit_log
		WHERE action = 'authority_fact.approve' ORDER BY created_at DESC LIMIT 1`).Scan(&hasAPIKey); err != nil || !hasAPIKey {
		t.Fatalf("expected apiKey in audit detail, got %v (%v)", hasAPIKey, err)
	}

	// Semantic JSON equality: passing the exact same value/qualifiers (even with reordered JSON keys)
	// must NOT set edited_by_reviewer = true after Postgres jsonb formatting.
	fSame, err := svc.ProposeFact(ctx, actor, authorityfacts.ProposeFactInput{
		TownGeoid:  "2500155535",
		FieldKey:   "moorings.seasonal_fee",
		Value:      json.RawMessage(`{"amount_cents":30000,"period":"season","basis":"per_vessel"}`),
		Qualifiers: json.RawMessage(`{"residency":"resident","location":"Harbor South"}`),
		SourceURL:  "https://www.provincetown-ma.gov/fees",
		SourceKind: authorityfacts.SourceOfficial,
	})
	if err != nil {
		t.Fatalf("ProposeFact fSame: %v", err)
	}
	approvedSame, err := svc.ApproveFact(ctx, actor, fSame.ID, authorityfacts.ApproveFactInput{
		Value:      json.RawMessage(`{ "basis": "per_vessel", "amount_cents": 30000, "period": "season" }`),
		Qualifiers: json.RawMessage(`{ "location": "Harbor South", "residency": "resident" }`),
	})
	if err != nil {
		t.Fatalf("ApproveFact fSame: %v", err)
	}
	if approvedSame.EditedByReviewer {
		t.Fatalf("EditedByReviewer = true for semantically identical JSON value/qualifiers")
	}
}
