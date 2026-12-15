package auth_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

// A platform superuser holds standing town-admin access when scoped to a town (TenantID != Nil),
// and holds no town-admin power at the root apex (TenantID == Nil).
func TestIsAdminHere(t *testing.T) {
	town := uuid.New()
	for _, c := range []struct {
		name     string
		role     string
		platform bool
		tenantID uuid.UUID
		want     bool
	}{
		{"town admin", "admin", false, town, true},
		{"superuser at apex without tenant", "", true, uuid.Nil, false},
		{"superuser with user role at apex", "user", true, uuid.Nil, false},
		{"superuser in a town with no users row", "", true, town, true},
		{"superuser in a town with user role", "user", true, town, true},
		{"superuser with admin role in a town", "admin", true, town, true},
		{"plain user in a town", "user", false, town, false},
		{"anonymous", "", false, town, false},
	} {
		id := &auth.Identity{Role: c.role, IsPlatformAdmin: c.platform, TenantID: c.tenantID}
		if got := id.IsAdminHere(); got != c.want {
			t.Errorf("%s: IsAdminHere = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestCan(t *testing.T) {
	town := uuid.New()
	perm := auth.PermissionRecordSales
	for _, c := range []struct {
		name string
		id   auth.Identity
		want bool
	}{
		{"superuser at apex holds no town permission", auth.Identity{IsPlatformAdmin: true}, false},
		{"superuser at apex with stale perm holds no town permission", auth.Identity{IsPlatformAdmin: true, Permissions: []string{perm}}, false},
		{"superuser in town holds every permission", auth.Identity{IsPlatformAdmin: true, TenantID: town}, true},
		{"admin with the permission", auth.Identity{Role: auth.RoleAdmin, TenantID: town, Permissions: []string{perm}}, true},
		{"admin without the permission", auth.Identity{Role: auth.RoleAdmin, TenantID: town}, false},
		{"admin and superuser in town without explicit list", auth.Identity{Role: auth.RoleAdmin, IsPlatformAdmin: true, TenantID: town}, true},
		{"admin and superuser with the permission", auth.Identity{Role: auth.RoleAdmin, IsPlatformAdmin: true, TenantID: town, Permissions: []string{perm}}, true},
	} {
		if got := c.id.Can(perm); got != c.want {
			t.Errorf("%s: Can = %v, want %v", c.name, got, c.want)
		}
	}
	if got := (&auth.Identity{IsPlatformAdmin: true}).EffectivePermissions(); len(got) != 0 {
		t.Errorf("superuser at apex holds no town permissions: %v", got)
	}
	if got := (&auth.Identity{IsPlatformAdmin: true, TenantID: town}).EffectivePermissions(); len(got) != len(auth.Permissions) {
		t.Errorf("superuser in town holds all %d permissions, got %v", len(auth.Permissions), got)
	}
}
