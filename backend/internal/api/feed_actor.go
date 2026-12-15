package api

import (
	"net/http"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

// feedActor puts the signed-in person in the request context as the live feed's actor
// (feed.WithActor), so a service names who acted. An anonymous request has none: a write it
// makes is recorded as the system unless the site names the actor itself.
func feedActor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, ok := auth.IdentityFrom(r.Context()); ok {
			kind, mid, name := feed.Actor(id.Role, id.MembershipID, id.DisplayName, id.Email)
			if name == "" {
				name = feed.PersonName(id.DisplayName, id.Email, id.Phone)
			}
			if id.IsAdminHere() {
				kind = feed.ActorStaff
			}
			iid := id.IdentityID
			if id.Impersonator != nil {
				impName := feed.PersonName(id.Impersonator.DisplayName, id.Impersonator.Email, id.Impersonator.Phone)
				r = r.WithContext(feed.WithImpersonator(r.Context(), kind, mid, &iid, name, id.Impersonator.IdentityID, impName))
			} else {
				r = r.WithContext(feed.WithActorIdentity(r.Context(), kind, mid, &iid, name))
			}
		}
		next.ServeHTTP(w, r)
	})
}

// platformFeedActor runs on the platform console's routes, after RequireSuperAdmin. Console
// work that a town's Logbook records (for example the start view of the harbor map) is the
// platform's work, so the actor is staff, not a resident. It names no town record: the super
// user may have none in that town. It gives no access: the route guards decide that.
func platformFeedActor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, ok := auth.IdentityFrom(r.Context()); ok && id.IsPlatformAdmin && !id.IsImpersonating() {
			name := id.DisplayName
			if name == "" {
				name = id.Email
			}
			iid := id.IdentityID
			r = r.WithContext(feed.WithActorIdentity(r.Context(), feed.ActorStaff, nil, &iid, name))
		}
		next.ServeHTTP(w, r)
	})
}
