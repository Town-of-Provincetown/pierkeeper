package api

import (
	"github.com/google/uuid"
	"testing"
)

func TestValidAdminNavigation(t *testing.T) {
	root := uuid.New()
	current := "inventory:provincetown:" + root.String()
	foreign := "inventory:gloucester:" + uuid.NewString()
	sections := []string{"section:work", "section:cargo", "section:setup", "section:platform"}
	for _, test := range []struct {
		name            string
		order, previous []string
		roots           []uuid.UUID
		want            bool
	}{
		{"defaults", []string{}, nil, nil, true},
		{"nil", nil, nil, nil, false},
		{"four sections", sections, nil, nil, true},
		{"five sections with compliance", append(append([]string{}, sections...), "section:compliance", "/admin/compliance", "/admin/compliance/program", "/admin/compliance/evidence", "/admin/compliance/providers", "/admin/compliance/devices", "/admin/compliance/training", "/admin/compliance/offboarding", "/admin/compliance/incidents", "/admin/compliance/monitoring", "/admin/platform/people"), nil, nil, true},
		{"six sections with the tracker", append(append([]string{}, sections...), "section:compliance", "/admin/compliance", "section:tracker", "/admin/tracker", "/admin/tracker/progress"), nil, nil, true},
		{"six sections with console tracker progress", append(append([]string{}, sections...), "section:compliance", "/console/compliance", "section:tracker", "/console/tracker", "/console/tracker/progress"), nil, nil, true},
		{"tracker without compliance", append(append([]string{}, sections...), "section:tracker", "/admin/tracker"), nil, nil, false},
		{"compliance without cargo", []string{"section:work", "section:setup", "section:platform", "section:compliance"}, nil, nil, false},
		{"legacy sections", []string{"section:setup", "/admin/activity", "section:work", "section:platform"}, nil, nil, true},
		{"legacy links", []string{"/admin/users", "/admin/activity"}, nil, nil, true},
		{"moorings directory link", append(append([]string{}, sections...), "/console/moorings"), nil, nil, true},
		{"manifest directory links", append(append([]string{}, sections...), "/console/areas", "/console/waitlists", "/console/permits?tab=permits"), nil, nil, true},
		{"console desk and security links", append(append([]string{}, sections...), "/console/desk", "/console/security", "/console/platform/two-factor"), nil, nil, true},
		{"full current catalog with current and foreign roots", []string{
			"section:work", "/console/activity", "/console/desk", "/console/issue", "/console/sell", "/console/permits?tab=queue", "/console/messages",
			"section:cargo", current, foreign, "/console/accounting", "/console/users", "/console/vessels", "/console/moorings", "/console/areas", "/console/waitlists", "/console/permits?tab=permits", "/console/patons",
			"section:setup", "/console/harbor", "/console/security", "/console/finances", "/console/permit-types", "/console/products", "/console/inventory", "/console/vessel-types", "/console/profile-fields",
			"section:platform", "/console/authorities", "/console/platform/people", "/console/platform/two-factor",
			"section:compliance", "/console/compliance",
			"section:tracker", "/console/tracker",
		}, []string{foreign}, []uuid.UUID{root}, true},
		{"current root", append(append([]string{}, sections...), current), nil, []uuid.UUID{root}, true},
		{"unknown root", []string{current}, nil, nil, false},
		{"removed root", []string{current}, []string{current}, nil, false},
		{"saved foreign", []string{foreign}, []string{foreign}, nil, true},
		{"invented foreign", []string{foreign}, nil, nil, false},
		{"foreign root in current namespace", []string{"inventory:provincetown:" + uuid.NewString()}, []string{foreign}, []uuid.UUID{root}, false},
		{"malformed saved foreign", []string{"inventory:gloucester:not-a-uuid"}, []string{"inventory:gloucester:not-a-uuid"}, nil, false},
		{"missing section", []string{"section:cargo", "section:work", "section:setup"}, nil, nil, false},
		{"first marker", []string{"/admin/users", "section:work", "section:cargo", "section:setup", "section:platform"}, nil, nil, false},
		{"duplicate marker", []string{"section:work", "section:cargo", "section:setup", "section:platform", "section:cargo"}, nil, nil, false},
		{"duplicate link", []string{"/admin/users", "/admin/users"}, nil, nil, false},
		{"invalid link", []string{"https://evil.example"}, nil, nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := validAdminNavigation(test.order, test.previous, "provincetown", test.roots); got != test.want {
				t.Fatalf("valid=%v, want %v", got, test.want)
			}
		})
	}
	roots := make([]uuid.UUID, 100)
	order := append([]string{}, sections...)
	for i := range roots {
		roots[i] = uuid.New()
		order = append(order, "inventory:provincetown:"+roots[i].String())
	}
	if !validAdminNavigation(order, nil, "provincetown", roots) {
		t.Fatal("100 tree entries refused")
	}
	if validAdminNavigation(make([]string, 4097), nil, "provincetown", roots) {
		t.Fatal("unbounded request accepted")
	}
	if !validAdminNavigation([]string{foreign}, []string{foreign}, "", nil) {
		t.Fatal("apex must retain saved tenant placements")
	}
}
