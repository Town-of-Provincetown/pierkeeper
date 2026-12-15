package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

type invNode struct {
	Id         string         `json:"id"`
	ParentId   *string        `json:"parentId"`
	Kind       string         `json:"kind"`
	Name       string         `json:"name"`
	Code       string         `json:"code"`
	Active     bool           `json:"active"`
	Status     *string        `json:"status"`
	Traits     map[string]any `json:"traits"`
	OpenCount  int            `json:"openCount"`
	TotalCount int            `json:"totalCount"`
	Holder     *struct {
		PermitNumber string `json:"permitNumber"`
		Name         string `json:"name"`
	} `json:"holder"`
}

type invTree struct {
	Root        invNode   `json:"root"`
	Nodes       []invNode `json:"nodes"`
	LinkedTypes []struct {
		NodeId, PermitTypeId, PermitTypeName string
	} `json:"linkedTypes"`
}

type invAvailable struct {
	PermitTypeId string    `json:"permitTypeId"`
	Slug         string    `json:"slug"`
	TraitDefs    []any     `json:"traitDefs"`
	Nodes        []invNode `json:"nodes"`
}

func findNode(nodes []invNode, id string) *invNode {
	for i := range nodes {
		if nodes[i].Id == id {
			return &nodes[i]
		}
	}
	return nil
}

// TestInventoryE2E builds a beach with two racks and 24 units (bulk + duplicate) through the
// admin API, links two permit types to overlapping nodes, sells one unit, and checks the
// public counts, the cross-type double sale, the retire and delete rules, the holder rules,
// the access rules and the audit log.
func TestInventoryE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// 1. The root + its trait schema.
	var root struct{ Id string }
	decodeStatus(t, admin.post("/api/v1/admin/inventory", obj("name", "Town Beach")), 200, &root)
	{
		var er struct{ Message, Field string }
		decodeStatus(t, admin.post("/api/v1/admin/inventory", obj("name", " ")), 400, &er)
		if er.Field != "name" {
			t.Fatalf("blank root name: %+v", er)
		}
	}
	var tree invTree
	decodeStatus(t, admin.put("/api/v1/admin/inventory/"+root.Id+"/traits", obj("traitDefs", []any{
		obj("key", "level", "label", "Level", "fieldType", "select", "options", []string{"ground", "middle", "top"}),
	})), 200, &tree)

	// 2. Rack 1 with 12 units (Slot 1–4 on the ground), then Rack 2 as a copy.
	var rack1 invNode
	decodeStatus(t, admin.post("/api/v1/admin/inventory/nodes", obj("parentId", root.Id, "kind", "group", "name", "Rack 1")), 200, &rack1)
	var units []invNode
	decodeStatus(t, admin.post("/api/v1/admin/inventory/nodes/bulk", obj("parentId", rack1.Id, "prefix", "Slot ", "start", 1, "count", 4,
		"traits", obj("level", "ground"))), 200, &units)
	var more []invNode
	decodeStatus(t, admin.post("/api/v1/admin/inventory/nodes/bulk", obj("parentId", rack1.Id, "prefix", "Slot ", "start", 5, "count", 8)), 200, &more)
	units = append(units, more...)
	if len(units) != 12 || units[11].Name != "Slot 12" || units[0].Traits["level"] != "ground" || units[0].Status == nil || *units[0].Status != "open" {
		t.Fatalf("bulk units: %d %+v", len(units), units[0])
	}
	{
		var er struct{ Message, Field string }
		decodeStatus(t, admin.post("/api/v1/admin/inventory/nodes/bulk", obj("parentId", rack1.Id, "prefix", "X", "start", 1, "count", 501)), 400, &er)
		if er.Field != "count" {
			t.Fatalf("bulk over 500: %+v", er)
		}
		decodeStatus(t, admin.post("/api/v1/admin/inventory/nodes", obj("parentId", units[0].Id, "kind", "unit", "name", "X")), 400, &er)
		if er.Field != "parentId" {
			t.Fatalf("unit under a unit: %+v", er)
		}
	}
	var rack2 invNode
	decodeStatus(t, admin.post("/api/v1/admin/inventory/nodes/"+rack1.Id+"/duplicate", obj("name", "Rack 2")), 200, &rack2)
	decodeStatus(t, admin.get("/api/v1/admin/inventory/"+root.Id), 200, &tree)
	if tree.Root.TotalCount != 24 || tree.Root.OpenCount != 24 {
		t.Fatalf("tree counts: %d/%d", tree.Root.OpenCount, tree.Root.TotalCount)
	}
	var rack2Slot1 string
	for _, n := range tree.Nodes {
		if n.ParentId != nil && *n.ParentId == rack2.Id && n.Name == "Slot 1" {
			rack2Slot1 = n.Id
		}
	}
	if rack2Slot1 == "" {
		t.Fatal("Rack 2 · Slot 1 not found")
	}
	var roots []struct {
		Id                    string
		OpenCount, TotalCount int
	}
	decodeStatus(t, admin.get("/api/v1/admin/inventory"), 200, &roots)
	if len(roots) != 1 || roots[0].TotalCount != 24 {
		t.Fatalf("roots: %+v", roots)
	}

	// 3. Two types: A sells the whole beach, B sells only Rack 2.
	gl := glCodeID(t, admin, "4500-BEACH")
	mkType := func(name, slug, node string) string {
		t.Helper()
		var pt struct{ Id string }
		decodeStatus(t, admin.post("/api/v1/admin/permit-types", obj(
			"name", name, "slug", slug, "priceCents", 0, "glCodeId", gl, "active", true,
			"billingPeriod", "seasonal", "spatialMode", "inventory",
			"capacityMode", "inventory", "waitlistMode", "none", "inventoryNodeIds", []string{node},
		)), 200, &pt)
		return pt.Id
	}
	typeA := mkType("Kayak rack — resident", "kayak-resident", root.Id)
	typeB := mkType("Kayak rack — visitor", "kayak-visitor", rack2.Id)
	decodeStatus(t, admin.get("/api/v1/admin/inventory/"+root.Id), 200, &tree)
	if len(tree.LinkedTypes) != 2 {
		t.Fatalf("linked types: %+v", tree.LinkedTypes)
	}

	// 4. A resident applies to A for Rack 2 · Slot 1; the admin grants it.
	user := e.client(t, ptown)
	user.ensureCSRF()
	if r := user.post("/api/v1/auth/register", obj("email", "kayak@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	completeProfile(t, user)
	var app struct{ Id, Status string }
	decodeStatus(t, user.post("/api/v1/applications", obj("permitTypeId", typeA, "inventoryUnitId", rack2Slot1)), 200, &app)
	if r := admin.post("/api/v1/admin/applications/"+app.Id+"/grant", obj("permitNumber", "K-1")); r.StatusCode != 204 {
		t.Fatalf("grant: %d", r.StatusCode)
	}

	// 4b. Unit codes: PATCH gives the sold unit the town's code, and the permit's spotLabel
	// shows the code for the unit segment. A second unit cannot take the same code (409), and
	// a multi-row bulk add gives consecutive codes, keeping the width.
	{
		var n invNode
		decodeStatus(t, admin.patch("/api/v1/admin/inventory/nodes/"+rack2Slot1, obj("code", " 097 ")), 200, &n)
		if n.Code != "097" || n.Name != "Slot 1" {
			t.Fatalf("PATCH code: %+v", n)
		}
		var er struct{ Message, Field string }
		decodeStatus(t, admin.patch("/api/v1/admin/inventory/nodes/"+units[1].Id, obj("code", "097")), 409, &er)
		if er.Field != "code" || er.Message != "Code 097 is already used by Rack 2 › 097." {
			t.Fatalf("duplicate code: %+v", er)
		}
		decodeStatus(t, admin.patch("/api/v1/admin/inventory/nodes/"+rack1.Id, obj("code", "R1")), 400, &er)
		if er.Field != "code" {
			t.Fatalf("a group code: %+v", er)
		}
		var mine []struct {
			PermitNumber string  `json:"permitNumber"`
			SpotLabel    *string `json:"spotLabel"`
		}
		decodeStatus(t, user.get("/api/v1/permits/mine"), 200, &mine)
		if len(mine) != 1 || mine[0].SpotLabel == nil || *mine[0].SpotLabel != "Town Beach › Rack 2 › 097" {
			t.Fatalf("spotLabel with a code: %+v", mine)
		}

		var row3 invNode
		decodeStatus(t, admin.post("/api/v1/admin/inventory/nodes", obj("parentId", root.Id, "kind", "group", "name", "Rack 3")), 200, &row3)
		var made []invNode
		decodeStatus(t, admin.post("/api/v1/admin/inventory/nodes/bulk", obj("parentId", row3.Id, "rows", []any{
			obj("prefix", "Top", "start", 1, "count", 2, "codeStart", "0240", "traits", obj("level", "top")),
			obj("prefix", "Ground", "start", 1, "count", 1, "codeStart", "0242", "traits", obj("level", "ground")),
		})), 200, &made)
		if len(made) != 3 || made[1].Code != "0241" || made[2].Code != "0242" || made[2].Name != "Ground 1" || made[2].Traits["level"] != "ground" {
			t.Fatalf("bulk rows: %+v", made)
		}
		decodeStatus(t, admin.post("/api/v1/admin/inventory/nodes/bulk", obj("parentId", row3.Id, "rows", []any{
			obj("prefix", "More", "start", 1, "count", 3, "codeStart", "095"),
		})), 409, &er)
		if er.Field != "code" || !strings.Contains(er.Message, "097") {
			t.Fatalf("bulk collision: %+v", er)
		}
		decodeStatus(t, admin.post("/api/v1/admin/inventory/nodes/bulk", obj("parentId", row3.Id, "prefix", "X", "start", 1, "count", 1, "codeStart", "A1")), 400, &er)
		if er.Field != "codeStart" {
			t.Fatalf("a letter code start: %+v", er)
		}
		var t3 invTree
		decodeStatus(t, admin.get("/api/v1/admin/inventory/"+root.Id), 200, &t3)
		if got := len(t3.Nodes); got != 1+2+24+1+3 {
			t.Fatalf("a refused bulk wrote nodes: %d nodes", got)
		}
		// A row with no prefix names each unit by its code; a row with neither is refused.
		var coded []invNode
		decodeStatus(t, admin.post("/api/v1/admin/inventory/nodes/bulk", obj("parentId", row3.Id, "rows", []any{
			obj("count", 2, "codeStart", "0500"),
		})), 200, &coded)
		if len(coded) != 2 || coded[0].Name != "0500" || coded[1].Name != "0501" || coded[1].Code != "0501" {
			t.Fatalf("no-prefix row: %+v", coded)
		}
		decodeStatus(t, admin.post("/api/v1/admin/inventory/nodes/bulk", obj("parentId", row3.Id, "rows", []any{obj("count", 2)})), 400, &er)
		if er.Field != "prefix" || er.Message != "Give a code start or a name." {
			t.Fatalf("no prefix and no code start: %+v", er)
		}
		// Rack 3 is not under type B and its units stay open; delete it so the counts below hold.
		if r := admin.del("/api/v1/admin/inventory/nodes/" + row3.Id); r.StatusCode != 204 {
			t.Fatalf("delete Rack 3: %d", r.StatusCode)
		}
	}

	available := func() ([]invAvailable, string) {
		t.Helper()
		r := e.client(t, ptown).get("/api/v1/inventory/available")
		defer r.Body.Close()
		raw, _ := io.ReadAll(r.Body)
		if r.StatusCode != 200 {
			t.Fatalf("available: %d %s", r.StatusCode, raw)
		}
		var out []invAvailable
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode available: %v", err)
		}
		return out, string(raw)
	}
	byType := func(list []invAvailable, id string) invAvailable {
		t.Helper()
		for _, a := range list {
			if a.PermitTypeId == id {
				return a
			}
		}
		t.Fatalf("type %s missing from /inventory/available", id)
		return invAvailable{}
	}
	list, raw := available()
	a, b := byType(list, typeA), byType(list, typeB)
	if r := findNode(a.Nodes, root.Id); r == nil || r.OpenCount != 23 || r.TotalCount != 24 {
		t.Fatalf("type A root: %+v", r)
	}
	if len(a.TraitDefs) != 1 {
		t.Fatalf("type A trait defs: %+v", a.TraitDefs)
	}
	if r := findNode(b.Nodes, root.Id); r == nil || r.OpenCount != 11 || r.TotalCount != 12 {
		t.Fatalf("type B root (Rack 2 only): %+v", r)
	}
	if findNode(b.Nodes, rack1.Id) != nil {
		t.Fatal("type B must not include Rack 1")
	}
	if u := findNode(a.Nodes, rack2Slot1); u == nil || u.Status == nil || *u.Status != "taken" {
		t.Fatalf("the sold unit: %+v", u)
	}
	if strings.Contains(raw, `"holder"`) || strings.Contains(raw, "K-1") {
		t.Fatal("the public read carries a holder")
	}
	{ // ?permitTypeId=: a known inventory type gives only that type; any other id gives []
		var one []invAvailable
		decodeStatus(t, e.client(t, ptown).get("/api/v1/inventory/available?permitTypeId="+typeB), 200, &one)
		if len(one) != 1 || one[0].PermitTypeId != typeB {
			t.Fatalf("filtered available: %+v", one)
		}
		var plain struct{ Id string }
		decodeStatus(t, admin.post("/api/v1/admin/permit-types", obj(
			"name", "Parking", "slug", "parking", "priceCents", 0, "glCodeId", gl, "active", true,
			"billingPeriod", "seasonal", "spatialMode", "none")), 200, &plain)
		for _, id := range []string{plain.Id, uuid.NewString()} {
			var none []invAvailable
			decodeStatus(t, e.client(t, ptown).get("/api/v1/inventory/available?permitTypeId="+id), 200, &none)
			if len(none) != 0 {
				t.Fatalf("available for %s: %+v, want []", id, none)
			}
		}
	}
	{ // a bad shape is a 400 on the geom field, on create and on update
		for name, g := range map[string]map[string]any{
			"2-point polygon":    {"type": "Polygon", "coordinates": [][][]float64{{{-70.18, 42.05}, {-70.17, 42.05}}}},
			"bowtie polygon":     {"type": "Polygon", "coordinates": [][][]float64{{{0, 0}, {1, 1}, {1, 0}, {0, 1}, {0, 0}}}},
			"1-coordinate point": {"type": "Point", "coordinates": []float64{-70.18}},
		} {
			var er struct{ Message, Field string }
			decodeStatus(t, admin.post("/api/v1/admin/inventory/nodes", obj("parentId", root.Id, "kind", "unit", "name", "Bad", "geom", g)), 400, &er)
			if er.Field != "geom" {
				t.Fatalf("create with a %s: %+v", name, er)
			}
			decodeStatus(t, admin.patch("/api/v1/admin/inventory/nodes/"+units[5].Id, obj("geom", g)), 400, &er)
			if er.Field != "geom" {
				t.Fatalf("update with a %s: %+v", name, er)
			}
		}
	}
	{ // the Apply read carries the same tree with unit statuses
		var at struct {
			Inventory *struct {
				Nodes []invNode `json:"nodes"`
			} `json:"inventory"`
		}
		decodeStatus(t, e.client(t, ptown).get("/api/v1/apply/permit-types/by-slug/kayak-visitor"), 200, &at)
		if at.Inventory == nil || len(at.Inventory.Nodes) != 14 { // root + Rack 2 + 12 units
			t.Fatalf("apply inventory: %+v", at.Inventory)
		}
		if u := findNode(at.Inventory.Nodes, rack2Slot1); u == nil || *u.Status != "taken" || u.Holder != nil {
			t.Fatalf("apply unit: %+v", u)
		}
	}

	// 5. A second resident applies to B for the same unit → 409 on inventoryUnitId.
	user2 := e.client(t, ptown)
	user2.ensureCSRF()
	if r := user2.post("/api/v1/auth/register", obj("email", "visitor@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register 2: %d", r.StatusCode)
	}
	completeProfile(t, user2)
	{
		var er struct{ Message, Field string }
		decodeStatus(t, user2.post("/api/v1/applications", obj("permitTypeId", typeB, "inventoryUnitId", rack2Slot1)), 409, &er)
		if er.Field != "inventoryUnitId" {
			t.Fatalf("double sale: %+v", er)
		}
	}

	// 6. The database guard: a second ACTIVE permit on the taken unit is refused.
	{
		var holder uuid.UUID
		if err := e.superPool.QueryRow(ctx, `SELECT holder_user_id FROM permits WHERE application_id=$1`, app.Id).Scan(&holder); err != nil {
			t.Fatalf("read holder: %v", err)
		}
		_, err := e.superPool.Exec(ctx, `INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, inventory_unit_id)
			VALUES ($1, $2, $3, '', 'active', $4)`, e.tenantID, typeB, holder, rack2Slot1)
		// The trigger permits_unit_capacity refuses it under the name of the old unique index.
		if !pgerr.IsConstraint(err, "permits_active_unit_key") || !pgerr.IsUniqueViolation(err) {
			t.Fatalf("second active permit on a unit: %v", err)
		}
	}

	// 7. Retire Rack 1: type A loses 12; the public read leaves it out. Then restore it.
	if r := admin.patch("/api/v1/admin/inventory/nodes/"+rack1.Id, obj("active", false)); r.StatusCode != 200 {
		t.Fatalf("retire: %d", r.StatusCode)
	}
	list, _ = available()
	a = byType(list, typeA)
	if r := findNode(a.Nodes, root.Id); r == nil || r.OpenCount != 11 || r.TotalCount != 12 {
		t.Fatalf("after retire: %+v", r)
	}
	if findNode(a.Nodes, rack1.Id) != nil || findNode(a.Nodes, units[0].Id) != nil {
		t.Fatal("a retired rack is in the public read")
	}
	{
		var er struct{ Message, Field string }
		decodeStatus(t, admin.patch("/api/v1/admin/inventory/nodes/"+units[0].Id, obj("active", true, "name", "Slot 1")), 200, &invNode{})
		decodeStatus(t, admin.patch("/api/v1/admin/inventory/nodes/"+units[1].Id, obj("active", false)), 200, &invNode{})
		decodeStatus(t, admin.patch("/api/v1/admin/inventory/nodes/"+units[1].Id, obj("active", true)), 400, &er)
		if er.Field != "active" {
			t.Fatalf("restore under a retired rack: %+v", er)
		}
	}
	var restored invNode
	decodeStatus(t, admin.patch("/api/v1/admin/inventory/nodes/"+rack1.Id, obj("active", true)), 200, &restored)
	if restored.TotalCount != 11 { // Slot 2 stays retired on its own
		t.Fatalf("restored rack: %+v", restored)
	}

	// 8. Delete: the granted unit and a linked node are in use; an unused unit goes.
	{
		var er struct{ Message, Field string }
		decodeStatus(t, admin.del("/api/v1/admin/inventory/nodes/"+rack2Slot1), 409, &er)
		if !strings.Contains(er.Message, "Retire it instead") {
			t.Fatalf("delete a sold unit: %+v", er)
		}
		decodeStatus(t, admin.del("/api/v1/admin/inventory/nodes/"+rack2.Id), 409, &er)
	}
	if r := admin.del("/api/v1/admin/inventory/nodes/" + units[11].Id); r.StatusCode != 204 {
		t.Fatalf("delete an unused unit: %d", r.StatusCode)
	}
	if r := admin.del("/api/v1/admin/inventory/nodes/" + uuid.NewString()); r.StatusCode != 404 {
		t.Fatalf("delete unknown: %d", r.StatusCode)
	}

	// 9. The admin tree shows the holder on the sold unit.
	decodeStatus(t, admin.get("/api/v1/admin/inventory/"+root.Id), 200, &tree)
	if u := findNode(tree.Nodes, rack2Slot1); u == nil || u.Holder == nil || u.Holder.PermitNumber != "K-1" || u.Holder.Name == "" {
		t.Fatalf("admin holder: %+v", u)
	}
	if r := admin.get("/api/v1/admin/inventory/" + rack1.Id); r.StatusCode != 404 {
		t.Fatalf("a non-root tree: %d", r.StatusCode)
	}

	// Traits: removing a used trait is a 409 that names the field.
	{
		var er struct{ Message, Field string }
		decodeStatus(t, admin.put("/api/v1/admin/inventory/"+root.Id+"/traits", obj("traitDefs", []any{})), 409, &er)
		if er.Field != "traitDefs" || !strings.Contains(er.Message, "Level") {
			t.Fatalf("remove a used trait: %+v", er)
		}
	}

	// 10. Access: a resident gets 403 on every admin route; anonymous public read is fine; apex 404.
	adminRoutes := []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/v1/admin/inventory", nil},
		{"POST", "/api/v1/admin/inventory", obj("name", "X")},
		{"GET", "/api/v1/admin/inventory/" + root.Id, nil},
		{"PUT", "/api/v1/admin/inventory/" + root.Id + "/traits", obj("traitDefs", []any{})},
		{"POST", "/api/v1/admin/inventory/nodes", obj("parentId", root.Id, "kind", "group", "name", "X")},
		{"POST", "/api/v1/admin/inventory/nodes/bulk", obj("parentId", root.Id, "prefix", "X", "start", 1, "count", 1)},
		{"POST", "/api/v1/admin/inventory/nodes/" + rack1.Id + "/duplicate", obj("name", "X")},
		{"PATCH", "/api/v1/admin/inventory/nodes/" + rack1.Id, obj("name", "X")},
		{"DELETE", "/api/v1/admin/inventory/nodes/" + units[10].Id, nil},
	}
	for _, rt := range adminRoutes {
		var r *http.Response
		switch rt.method {
		case "GET":
			r = user.get(rt.path)
		case "POST":
			r = user.post(rt.path, rt.body)
		case "PUT":
			r = user.put(rt.path, rt.body)
		case "PATCH":
			r = user.patch(rt.path, rt.body)
		case "DELETE":
			r = user.del(rt.path)
		}
		r.Body.Close()
		if r.StatusCode != 403 {
			t.Fatalf("resident %s %s: %d, want 403", rt.method, rt.path, r.StatusCode)
		}
	}
	if r := e.client(t, ptown).get("/api/v1/inventory/available"); r.StatusCode != 200 {
		t.Fatalf("anonymous available: %d", r.StatusCode)
	}
	if r := e.client(t, "").get("/api/v1/inventory/available"); r.StatusCode != 404 {
		t.Fatalf("apex available: %d", r.StatusCode)
	}

	// 10b. A platform super-admin at the apex (no municipality) gets 403 from a town admin route.
	if _, err := e.superPool.Exec(ctx, `UPDATE identities SET is_platform_admin = true WHERE id = (SELECT identity_id FROM identity_emails WHERE email = $1)`, e.adminEmail); err != nil {
		t.Fatalf("promote to super-admin: %v", err)
	}
	apexAdmin := e.client(t, "")
	apexAdmin.ensureCSRF()
	if r := apexAdmin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("apex login: %d", r.StatusCode)
	}
	if r := apexAdmin.get("/api/v1/admin/inventory"); r.StatusCode != 403 {
		t.Fatalf("apex admin inventory list: %d, want 403", r.StatusCode)
	}
	if r := apexAdmin.post("/api/v1/admin/inventory", obj("name", "Nowhere")); r.StatusCode != 403 {
		t.Fatalf("apex admin create root: %d, want 403", r.StatusCode)
	}

	// 11. Audit: each kind of mutation wrote a row.
	for _, action := range []string{"inventory.root.create", "inventory.traits.save", "inventory.node.create",
		"inventory.node.bulk", "inventory.node.duplicate", "inventory.node.update", "inventory.node.delete"} {
		var n int
		if err := e.superPool.QueryRow(ctx, `SELECT COUNT(*) FROM admin_audit_log WHERE tenant_id=$1 AND action=$2 AND actor_email=$3`,
			e.tenantID, action, e.adminEmail).Scan(&n); err != nil || n == 0 {
			t.Fatalf("audit %s: %d %v", action, n, err)
		}
	}
}
