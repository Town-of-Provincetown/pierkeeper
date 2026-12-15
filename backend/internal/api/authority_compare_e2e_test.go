package api_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

func TestAuthorityCompareE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()

	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `
		WITH i AS (
			INSERT INTO identities (password_hash, is_platform_admin, status)
			VALUES ($1, true, 'active')
			RETURNING id
		)
		INSERT INTO identity_emails (identity_id, email, is_primary, verified_at)
		SELECT id, 'ops@harbor.app', true, now() FROM i`, hash); err != nil {
		t.Fatal(err)
	}

	const poly = `ST_Multi(ST_GeomFromText('POLYGON((-70.1 41.9,-70.0 41.9,-70.0 42.0,-70.1 42.0,-70.1 41.9))', 4326))`
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO towns (geoid, name, state, census_kind, suggested_slug, coastal, hidden, website, geom, display_geom) VALUES
		('2500155500', 'Provincetown', 'MA', 'town', 'provincetown-ma', true, false, 'https://www.provincetown-ma.gov', `+poly+`, `+poly+`),
		('2500174385', 'Wellfleet', 'MA', 'town', 'wellfleet-ma', true, false, 'https://www.wellfleet-ma.gov', `+poly+`, `+poly+`),
		('2500170605', 'Truro', 'MA', 'town', 'truro-ma', true, true, 'https://www.truro-ma.gov', `+poly+`, `+poly+`),
		('2300557955', 'Portland', 'ME', 'city', 'portland-me', true, false, 'https://www.portlandmaine.gov', `+poly+`, `+poly+`),
		('2502782000', 'Worcester', 'MA', 'city', 'worcester-ma', false, false, NULL, `+poly+`, `+poly+`)
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE tenants SET town_geoid = '2500155500' WHERE id = $1`, e.tenantID); err != nil {
		t.Fatal(err)
	}

	// Proposed and rejected comparable fields must NOT appear in comparable fields picker or be accepted.
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO authority_fields (key, label, group_key, value_type, is_public, comparable, state, built_in, sort_order) VALUES
		('moorings.proposed_fee', 'Proposed fee', 'moorings', 'rate', true, true, 'proposed', false, 90),
		('moorings.rejected_fee', 'Rejected fee', 'moorings', 'rate', true, true, 'rejected', false, 91),
		('moorings.custom_count', 'Custom count', 'moorings', 'number', true, true, 'approved', false, 92)
	`); err != nil {
		t.Fatal(err)
	}

	// Seed approved, proposed, rejected, and superseded facts across towns.
	// Provincetown (active tenant slug = ptown):
	//   - two matching non-resident seasonal rates: $300 + $25/ft over 20 ft (25 ft => $425.00 = 42500 cents)
	//     and $120/month (5x => $600.00 = 60000 cents) -> lowest 42500, matchCount 2.
	//   - one resident-only seasonal rate ($150/season) -> matches taxpayer=true!
	//   - one commercial-only seasonal rate ($900/season) -> excluded for recreational.
	// Wellfleet (non-customer slug = wellfleet-ma):
	//   - one resident-only seasonal rate ($200/season) -> for taxpayer=false, status="no_matching_rate".
	//   - one proposed non-resident rate ($50/season) -> must be ignored!
	//   - one rejected non-resident rate ($40/season) -> must be ignored!
	//   - one superseded non-resident rate ($30/season) -> must be ignored!
	// Portland (ME):
	//   - one per-foot rate ($20/ft, minimum $1,000.00 = 100000 cents; 25 ft => 50000 clamped to 100000; 60 ft => 120000).
	// Truro (hidden):
	//   - one approved seasonal rate ($100/season).
	// Worcester (MA):
	//   - only proposed/rejected facts -> status="missing".
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO authority_facts (id, town_geoid, field_key, value, qualifiers, qualifier_key, display_order, source_url, source_kind, quote, last_confirmed_at, state) VALUES
		('11111111-1111-1111-1111-111111111101', '2500155500', 'moorings.seasonal_fee', '{"amount_cents":30000,"period":"season","basis":"per_vessel","base_length_ft":20,"overage_cents_per_ft":2500}', '{"residency":"non_resident","use":"recreational","vessel_type":"sailboat"}', 'res=non_resident|use=recreational|vt=sailboat', 0, 'https://www.provincetown-ma.gov/moorings', 'official', 'Non-resident mooring fee', '2026-11-15T12:00:00Z', 'approved'),
		('11111111-1111-1111-1111-111111111102', '2500155500', 'moorings.seasonal_fee', '{"amount_cents":12000,"period":"month","basis":"per_vessel"}', '{"residency":"non_taxpayer","use":"recreational"}', 'res=non_taxpayer|use=recreational', 1, 'https://www.provincetown-ma.gov/monthly', 'official', 'Monthly mooring fee', '2026-11-10T12:00:00Z', 'approved'),
		('11111111-1111-1111-1111-111111111103', '2500155500', 'moorings.seasonal_fee', '{"amount_cents":15000,"period":"season","basis":"per_vessel"}', '{"residency":"resident","use":"recreational"}', 'res=resident|use=recreational', 2, 'https://www.provincetown-ma.gov/resident', 'official', 'Resident mooring fee', '2026-11-12T12:00:00Z', 'approved'),
		('11111111-1111-1111-1111-111111111104', '2500155500', 'moorings.seasonal_fee', '{"amount_cents":90000,"period":"season","basis":"per_vessel"}', '{"use":"commercial"}', 'use=commercial', 3, 'https://www.provincetown-ma.gov/commercial', 'official', 'Commercial mooring fee', '2026-11-12T12:00:00Z', 'approved'),
		('11111111-1111-1111-1111-111111111105', '2500174385', 'moorings.seasonal_fee', '{"amount_cents":20000,"period":"season","basis":"per_vessel"}', '{"residency":"taxpayer"}', 'res=taxpayer', 0, 'https://www.wellfleet-ma.gov/harbor', 'official', 'Taxpayer fee', '2026-11-18T12:00:00Z', 'approved'),
		('11111111-1111-1111-1111-111111111106', '2500174385', 'moorings.seasonal_fee', '{"amount_cents":5000,"period":"season","basis":"per_vessel"}', '{"residency":"non_resident"}', 'res=non_resident', 0, 'https://www.wellfleet-ma.gov/harbor', 'official', 'Proposed fee', '2026-11-19T12:00:00Z', 'proposed'),
		('11111111-1111-1111-1111-111111111107', '2500174385', 'moorings.seasonal_fee', '{"amount_cents":4000,"period":"season","basis":"per_vessel"}', '{"residency":"non_resident"}', 'res=non_resident|loc=old', 0, 'https://www.wellfleet-ma.gov/harbor', 'official', 'Rejected fee', '2026-11-19T12:00:00Z', 'rejected'),
		('11111111-1111-1111-1111-111111111109', '2300557955', 'moorings.seasonal_fee', '{"amount_cents":2000,"period":"season","basis":"per_foot","minimum_cents":100000}', '{}', '', 0, 'https://www.portlandmaine.gov/moorings', 'official', 'Per foot with min', '2026-11-20T12:00:00Z', 'approved'),
		('11111111-1111-1111-1111-111111111110', '2500170605', 'moorings.seasonal_fee', '{"amount_cents":10000,"period":"season","basis":"per_vessel"}', '{}', '', 0, 'https://www.truro-ma.gov/moorings', 'official', 'Hidden town fee', '2026-11-21T12:00:00Z', 'approved'),
		('11111111-1111-1111-1111-111111111111', '2502782000', 'moorings.seasonal_fee', '{"amount_cents":1000,"period":"season","basis":"per_vessel"}', '{}', '', 0, 'https://www.worcesterma.gov/harbor', 'official', 'Proposed only', '2026-11-21T12:00:00Z', 'proposed'),
		('11111111-1111-1111-1111-111111111112', '2500155500', 'moorings.waitlist', 'true', '{}', '', 0, 'https://www.provincetown-ma.gov/waitlist', 'official', 'Waitlist open', '2026-11-15T12:00:00Z', 'approved'),
		('11111111-1111-1111-1111-111111111113', '2500174385', 'moorings.waitlist', 'false', '{}', '', 0, 'https://www.wellfleet-ma.gov/waitlist', 'official', 'No waitlist', '2026-11-16T12:00:00Z', 'approved'),
		('11111111-1111-1111-1111-111111111114', '2500155500', 'transient.night_rate', '{"amount_cents":5500,"period":"night","basis":"per_vessel"}', '{}', '', 0, 'https://www.provincetown-ma.gov/transient', 'official', '$55/night', '2026-11-15T12:00:00Z', 'approved'),
		('11111111-1111-1111-1111-111111111115', '2500155500', 'transient.season', '{"start":"05-15","end":"10-15"}', '{}', '', 0, 'https://www.provincetown-ma.gov/transient', 'official', 'May 15 to Oct 15', '2026-11-15T12:00:00Z', 'approved'),
		('11111111-1111-1111-1111-111111111116', '2500155500', 'moorings.custom_count', '42', '{}', '', 0, 'https://www.provincetown-ma.gov/moorings', 'official', '42 moorings', '2026-11-15T12:00:00Z', 'approved')
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO authority_facts (id, town_geoid, field_key, value, qualifiers, qualifier_key, display_order, source_url, source_kind, quote, last_confirmed_at, state, superseded_by_fact_id, superseded_at)
		VALUES ('11111111-1111-1111-1111-111111111108', '2500174385', 'moorings.seasonal_fee', '{"amount_cents":3000,"period":"season","basis":"per_vessel"}', '{"residency":"non_resident"}', 'res=non_resident|loc=sup', 0, 'https://www.wellfleet-ma.gov/harbor', 'official', 'Superseded fee', '2026-11-19T12:00:00Z', 'superseded', '11111111-1111-1111-1111-111111111105', now())
	`); err != nil {
		t.Fatal(err)
	}

	// 1. Auth guards: anon -> 401, town admin -> 403.
	anon := e.anon(t, "")
	if r := anon.get("/api/v1/admin/authorities/compare"); r.StatusCode != 401 {
		t.Fatalf("anon compare: %d, want 401", r.StatusCode)
	}
	townAdmin := e.anon(t, "ptown")
	if r := townAdmin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("townAdmin login: %d", r.StatusCode)
	}
	if r := townAdmin.get("/api/v1/admin/authorities/compare"); r.StatusCode != 403 {
		t.Fatalf("townAdmin compare: %d, want 403", r.StatusCode)
	}

	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("ops login: %d", r.StatusCode)
	}

	// 2. 400 ErrorResponse validation across all query params.
	badCases := []struct {
		query string
		field string
	}{
		{"?field=no.such_field", "field"},
		{"?field=", "field"},
		{"?field=moorings.proposed_fee", "field"},
		{"?field=moorings.rejected_fee", "field"},
		{"?field=office.phone", "field"},
		{"?lengthFt=0", "lengthFt"},
		{"?lengthFt=-5", "lengthFt"},
		{"?lengthFt=NaN", "lengthFt"},
		{"?lengthFt=abc", "lengthFt"},
		{"?lengthFt=10001", "lengthFt"},
		{"?lengthFt=1e18", "lengthFt"},
		{"?lengthFt=10001&field=moorings.waitlist", "lengthFt"},
		{"?vesselType=submarine", "vesselType"},
		{"?use=military", "use"},
		{"?state=CA", "state"},
	}
	for _, tc := range badCases {
		var bad refusalBody
		decodeStatus(t, ops.get("/api/v1/admin/authorities/compare"+tc.query), 400, &bad)
		if bad.Field != tc.field {
			t.Fatalf("GET compare%s: field=%q, want %q (msg=%q)", tc.query, bad.Field, tc.field, bad.Message)
		}
	}

	// 3. Default request (omitted field, default 25 ft, taxpayer=false, recreational, includeHidden=false).
	type compareRow struct {
		Geoid              string          `json:"geoid"`
		Name               string          `json:"name"`
		State              string          `json:"state"`
		Slug               string          `json:"slug"`
		Active             bool            `json:"active"`
		Hidden             bool            `json:"hidden"`
		Status             string          `json:"status"`
		CalculatedCents    *int64          `json:"calculatedCents"`
		Seasonal           bool            `json:"seasonal"`
		RatePeriod         *string         `json:"ratePeriod"`
		MatchCount         int32           `json:"matchCount"`
		TotalApprovedCount int32           `json:"totalApprovedCount"`
		Value              json.RawMessage `json:"value"`
		SourceUrl          *string         `json:"sourceUrl"`
		LastConfirmedAt    *string         `json:"lastConfirmedAt"`
	}
	type compareResp struct {
		Fields []struct {
			Key        string `json:"key"`
			ValueType  string `json:"valueType"`
			Comparable bool   `json:"comparable"`
			State      string `json:"state"`
		} `json:"fields"`
		Field *struct {
			Key       string `json:"key"`
			ValueType string `json:"valueType"`
		} `json:"field"`
		LengthFt      float64      `json:"lengthFt"`
		Taxpayer      bool         `json:"taxpayer"`
		Use           string       `json:"use"`
		IncludeHidden bool         `json:"includeHidden"`
		Rows          []compareRow `json:"rows"`
	}

	var def compareResp
	decodeStatus(t, ops.get("/api/v1/admin/authorities/compare"), 200, &def)
	if def.Field == nil || def.Field.Key != "moorings.seasonal_fee" || def.LengthFt != 25 || def.Taxpayer || def.Use != "recreational" || def.IncludeHidden {
		t.Fatalf("unexpected default metadata: %+v", def)
	}
	for _, f := range def.Fields {
		if !f.Comparable || f.State != "approved" {
			t.Fatalf("non-comparable or unapproved field in picker: %+v", f)
		}
		if f.Key == "moorings.proposed_fee" || f.Key == "moorings.rejected_fee" || f.Key == "office.phone" {
			t.Fatalf("unexpected field %q in picker", f.Key)
		}
	}
	byGeoid := map[string]compareRow{}
	for _, r := range def.Rows {
		byGeoid[r.Geoid] = r
	}
	if _, hasTruro := byGeoid["2500170605"]; hasTruro {
		t.Fatal("hidden town Truro must be excluded by default")
	}
	pt := byGeoid["2500155500"]
	if pt.Slug != "ptown" || !pt.Active || pt.Status != "matched" || pt.CalculatedCents == nil || *pt.CalculatedCents != 42500 || pt.MatchCount != 2 || !pt.Seasonal {
		t.Fatalf("provincetown default row = %+v, want matched 42500 matchCount=2 slug=ptown", pt)
	}
	wf := byGeoid["2500174385"]
	if wf.Slug != "wellfleet-ma" || wf.Status != "no_matching_rate" || wf.CalculatedCents != nil || wf.MatchCount != 0 || wf.TotalApprovedCount != 1 {
		t.Fatalf("wellfleet default row = %+v, want no_matching_rate (proposed/rejected/superseded excluded)", wf)
	}
	pl := byGeoid["2300557955"]
	if pl.Status != "matched" || pl.CalculatedCents == nil || *pl.CalculatedCents != 100000 {
		t.Fatalf("portland minimum_cents row = %+v, want 100000", pl)
	}
	wo := byGeoid["2502782000"]
	if wo.Status != "missing" || wo.TotalApprovedCount != 0 {
		t.Fatalf("worcester row = %+v, want missing (proposed ignored)", wo)
	}

	// 4. vesselType=powerboat excludes Provincetown's sailboat-only overage rate -> picks monthly rate (5 * 12000 = 60000, matchCount=1).
	var pwr compareResp
	decodeStatus(t, ops.get("/api/v1/admin/authorities/compare?field=moorings.seasonal_fee&vesselType=powerboat&lengthFt=25"), 200, &pwr)
	for _, r := range pwr.Rows {
		if r.Geoid == "2500155500" {
			if r.Status != "matched" || r.CalculatedCents == nil || *r.CalculatedCents != 60000 || r.MatchCount != 1 {
				t.Fatalf("provincetown powerboat = %+v, want 60000 matchCount=1", r)
			}
		}
	}

	// 5. taxpayer=true matches resident/taxpayer rates (Provincetown 15000, Wellfleet 20000).
	var tax compareResp
	decodeStatus(t, ops.get("/api/v1/admin/authorities/compare?field=moorings.seasonal_fee&taxpayer=true&state=MA&includeHidden=true"), 200, &tax)
	if len(tax.Rows) != 4 {
		t.Fatalf("MA + includeHidden row count = %d, want 4", len(tax.Rows))
	}
	taxByGeoid := map[string]compareRow{}
	for _, r := range tax.Rows {
		taxByGeoid[r.Geoid] = r
	}
	if taxByGeoid["2500155500"].CalculatedCents == nil || *taxByGeoid["2500155500"].CalculatedCents != 15000 {
		t.Fatalf("provincetown taxpayer = %+v, want 15000", taxByGeoid["2500155500"])
	}
	if taxByGeoid["2500174385"].Status != "matched" || taxByGeoid["2500174385"].CalculatedCents == nil || *taxByGeoid["2500174385"].CalculatedCents != 20000 {
		t.Fatalf("wellfleet taxpayer = %+v, want 20000", taxByGeoid["2500174385"])
	}
	if tr := taxByGeoid["2500170605"]; !tr.Hidden || tr.Status != "matched" || tr.CalculatedCents == nil || *tr.CalculatedCents != 10000 {
		t.Fatalf("truro hidden included = %+v, want hidden matched 10000", tr)
	}

	// 6. use=commercial matches commercial rate (90000) and excludes recreational-only rates.
	var comm compareResp
	decodeStatus(t, ops.get("/api/v1/admin/authorities/compare?field=moorings.seasonal_fee&use=commercial"), 200, &comm)
	for _, r := range comm.Rows {
		if r.Geoid == "2500155500" && (r.CalculatedCents == nil || *r.CalculatedCents != 90000 || r.MatchCount != 1) {
			t.Fatalf("provincetown commercial = %+v, want 90000 matchCount=1", r)
		}
	}

	// 6b. lengthFt=60 scales per-foot above minimum (60 * 2000 = 120000) and per-vessel overage (30000 + 40*2500 = 130000).
	var len60 compareResp
	decodeStatus(t, ops.get("/api/v1/admin/authorities/compare?field=moorings.seasonal_fee&lengthFt=60"), 200, &len60)
	for _, r := range len60.Rows {
		if r.Geoid == "2300557955" && (r.CalculatedCents == nil || *r.CalculatedCents != 120000) {
			t.Fatalf("portland 60ft = %+v, want 120000", r)
		}
		if r.Geoid == "2500155500" && (r.CalculatedCents == nil || *r.CalculatedCents != 60000) {
			t.Fatalf("provincetown 60ft = %+v, want 60000 (monthly beats overage)", r)
		}
	}

	// 7. Non-seasonal rate field (transient.night_rate) and non-rate fields (boolean, date_range, number).
	var night compareResp
	decodeStatus(t, ops.get("/api/v1/admin/authorities/compare?field=transient.night_rate"), 200, &night)
	for _, r := range night.Rows {
		if r.Geoid == "2500155500" {
			if r.Status != "matched" || r.Seasonal || r.CalculatedCents == nil || *r.CalculatedCents != 5500 || r.RatePeriod == nil || *r.RatePeriod != "night" {
				t.Fatalf("transient.night_rate ptown = %+v, want 5500/night non-seasonal", r)
			}
		}
	}

	var waitlist compareResp
	decodeStatus(t, ops.get("/api/v1/admin/authorities/compare?field=moorings.waitlist"), 200, &waitlist)
	wByGeoid := map[string]compareRow{}
	for _, r := range waitlist.Rows {
		wByGeoid[r.Geoid] = r
	}
	if string(wByGeoid["2500155500"].Value) != "true" || string(wByGeoid["2500174385"].Value) != "false" || wByGeoid["2300557955"].Status != "missing" {
		t.Fatalf("waitlist values unexpected: pt=%s wf=%s pl=%+v", wByGeoid["2500155500"].Value, wByGeoid["2500174385"].Value, wByGeoid["2300557955"])
	}

	var season compareResp
	decodeStatus(t, ops.get("/api/v1/admin/authorities/compare?field=transient.season"), 200, &season)
	for _, r := range season.Rows {
		if r.Geoid == "2500155500" {
			var dr struct {
				Start string `json:"start"`
				End   string `json:"end"`
			}
			if err := json.Unmarshal(r.Value, &dr); err != nil || dr.Start != "05-15" || dr.End != "10-15" {
				t.Fatalf("transient.season value = %s (err=%v)", r.Value, err)
			}
		}
	}

	var numField compareResp
	decodeStatus(t, ops.get("/api/v1/admin/authorities/compare?field=moorings.custom_count"), 200, &numField)
	for _, r := range numField.Rows {
		if r.Geoid == "2500155500" && string(r.Value) != "42" {
			t.Fatalf("moorings.custom_count value = %s", r.Value)
		}
	}
}
