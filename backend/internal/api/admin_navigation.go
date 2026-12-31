package api

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// This catalog validates preferences only. Routes still enforce their own permissions.
var adminNavigationLinks = map[string]bool{
	"section:work": true, "section:cargo": true, "section:setup": true, "section:platform": true, "section:compliance": true,
	"section:tracker": true,
	"/console/desk": true, "/console/issue": true, "/console/sell": true, "/console/activity": true,
	"/console/permits?tab=queue": true, "/console/permits?tab=permits": true, "/console/messages": true, "/console/accounting": true,
	"/console/users": true, "/console/vessels": true, "/console/moorings": true, "/console/areas": true, "/console/waitlists": true, "/console/patons": true, "/console/harbor": true,
	"/console/security": true, "/console/finances": true, "/console/permit-types": true, "/console/products": true,
	"/console/inventory": true, "/console/vessel-types": true, "/console/profile-fields": true, "/console/schema": true,
	"/console/authorities": true, "/console/platform/people": true, "/console/platform/schema": true, "/console/platform/two-factor": true, "/console/platform/map-catalogs": true,
	"/console/compliance": true, "/console/compliance/program": true, "/console/compliance/evidence": true,
	"/console/compliance/providers": true, "/console/compliance/devices": true,
	"/console/compliance/training": true, "/console/compliance/offboarding": true, "/console/compliance/incidents": true,
	"/console/compliance/monitoring": true,
	"/console/tracker": true, "/console/tracker/progress": true,
}

func normalizeAdminNavigationEntry(entry string) string {
	if strings.HasPrefix(entry, "/admin/") {
		entry = "/console/" + strings.TrimPrefix(entry, "/admin/")
	}
	if entry == "/console/municipalities" {
		return "/console/authorities"
	}
	return entry
}

func (s *Server) SaveAdminNavigation(ctx context.Context, req SaveAdminNavigationRequestObject) (SaveAdminNavigationResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return SaveAdminNavigation401Response{}, nil
	}
	// The route is shared with the console. Inside a town, a town admin or Superuser may save;
	// at the root, only a Superuser may save.
	_, atTown := tenancy.FromContext(ctx)
	if !id.IsAdminHere() && !id.IsPlatformAdmin {
		return SaveAdminNavigation403Response{}, nil
	}
	_ = atTown
	field := "order"
	invalid := func() (SaveAdminNavigationResponseObject, error) {
		return SaveAdminNavigation400JSONResponse{Message: "Choose each known menu item at most once.", Field: &field}, nil
	}
	if req.Body == nil || req.Body.Order == nil || len(req.Body.Order) > 4096 {
		return invalid()
	}
	order := make([]string, len(req.Body.Order))
	for i, entry := range req.Body.Order {
		order[i] = normalizeAdminNavigationEntry(entry)
	}
	detail, _ := json.Marshal(map[string]any{"order": order})
	tenant, atTenant := tenancy.FromContext(ctx)
	valid := false
	save := func(q *gen.Queries) error {
		// Read the persisted identity inside the save transaction. Foreign tree entries
		// may only be retained, never introduced from a different municipality.
		previous, err := q.GetIdentityByID(ctx, id.IdentityID)
		if err != nil {
			return err
		}
		var roots []uuid.UUID
		municipality := ""
		if atTenant {
			municipality = tenant.Slug
			roots, err = q.ListInventoryRootIDs(ctx)
			if err != nil {
				return err
			}
		}
		if !validAdminNavigation(order, previous.AdminNavigationOrder, municipality, roots) {
			return nil
		}
		valid = true

		changed, err := q.SetIdentityAdminNavigation(ctx, gen.SetIdentityAdminNavigationParams{ID: id.IdentityID, AdminNavigationOrder: order})
		if err != nil || changed == 0 {
			return err
		}
		actorID := pgtype.UUID{Bytes: id.RealUserID(), Valid: id.RealUserID() != uuid.Nil}
		actorIdentID := pgtype.UUID{Bytes: id.RealIdentityID(), Valid: id.RealIdentityID() != uuid.Nil}
		if !atTenant {
			return q.InsertPlatformAudit(ctx, gen.InsertPlatformAuditParams{
				ActorAdminID: actorIdentID, ActorEmail: id.RealEmail(),
				Action: "person.navigation_updated", Detail: detail,
			})
		}
		if err := q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
			TenantID: tenant.ID, ActorUserID: actorID, ActorIdentityID: actorIdentID, ActorEmail: id.RealEmail(),
			Action: "person.navigation_updated", TargetUserID: pgtype.UUID{Bytes: id.MembershipID, Valid: id.HasTownRecord()}, Detail: detail,
		}); err != nil {
			return err
		}
		kind, mid, name := feed.Actor(id.Role, id.MembershipID, id.DisplayName, id.Email)
		if id.IsAdminHere() {
			kind = feed.ActorStaff
		}
		iid := id.RealIdentityID()
		return feed.Record(ctx, q, tenant.ID, feed.Event{
			Kind: "person.navigation_updated", ActorKind: kind, ActorUserID: mid, ActorIdentityID: &iid, ActorName: name,
			SubjectUserID: mid, SubjectName: name, Summary: name + " updated their admin menu order",
			Detail: map[string]any{"order": order},
		})
	}
	var err error
	if atTenant {
		err = s.store.WithTenantTx(ctx, tenant.ID, save)
	} else {
		err = s.store.WithTx(ctx, save)
	}
	if err != nil {
		return nil, err
	}
	if !valid {
		return invalid()
	}
	return SaveAdminNavigation200JSONResponse{Order: order}, nil
}

var inventoryNavigationPattern = regexp.MustCompile(`^inventory:[a-z0-9][a-z0-9-]*:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// A root's UUID, rather than its name or editable slug, identifies its placement.
// Other municipalities' saved entries remain opaque to this host. Its own stale roots
// cannot be saved. The inventory read uses the same tenant transaction and RLS.
func validAdminNavigation(order, previous []string, municipality string, roots []uuid.UUID) bool {
	if order == nil || len(order) > 4096 {
		return false
	}
	allowed := map[string]bool{}
	for _, root := range roots {
		allowed["inventory:"+municipality+":"+root.String()] = true
	}
	for _, entry := range previous {
		if inventoryNavigationPattern.MatchString(entry) && !strings.HasPrefix(entry, "inventory:"+municipality+":") {
			allowed[entry] = true
		}
	}
	seen := map[string]bool{}
	sections := 0
	for _, entry := range order {
		entry = normalizeAdminNavigationEntry(entry)
		if len(entry) > 160 || seen[entry] || (!adminNavigationLinks[entry] && !allowed[entry]) {
			return false
		}
		seen[entry] = true
		if strings.HasPrefix(entry, "section:") {
			sections++
		}
	}
	if sections == 0 {
		return true
	}
	if !strings.HasPrefix(order[0], "section:") {
		return false
	}
	// Accept the older three-, four- and five-heading layouts; the fifth heading is Compliance
	// (#266), the sixth is Tracker (#301).
	return seen["section:work"] && seen["section:setup"] && seen["section:platform"] &&
		((sections == 3 && !seen["section:cargo"] && !seen["section:compliance"] && !seen["section:tracker"]) ||
			(sections == 4 && seen["section:cargo"] && !seen["section:compliance"] && !seen["section:tracker"]) ||
			(sections == 5 && seen["section:cargo"] && seen["section:compliance"] && !seen["section:tracker"]) ||
			(sections == 6 && seen["section:cargo"] && seen["section:compliance"] && seen["section:tracker"]))
}
