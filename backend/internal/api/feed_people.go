package api

import (
	"context"
	"log/slog"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// The live activity feed for sign-in and account claims. These have no transaction for the
// request's municipality (the credential is global), so they use RecordNow (best-effort,
// logged).
//
// A sign-in and a lockout at the root (no town in the path) go to the feed of EACH town where
// the identity has an active membership. Each of these towns already knows the person, so the
// row tells its staff nothing new about other towns. The compliance monitoring counts the
// lockouts from these rows.

// memberTowns returns one context for each town where the identity has an active membership.
// Each context carries that town, so Resolve finds the membership there. A failed read is
// logged and returns no towns: a feed write never fails the action.
func (s *Server) memberTowns(ctx context.Context, identityID uuid.UUID) []context.Context {
	ms, err := s.auth.ListMemberships(ctx, identityID)
	if err != nil {
		slog.Warn("feed: read memberships failed", "identity", identityID, "err", err)
		return nil
	}
	out := make([]context.Context, 0, len(ms))
	for _, m := range ms {
		out = append(out, tenancy.WithTenant(ctx, &tenancy.Tenant{ID: m.TenantID, Slug: m.Slug, Name: m.Name}))
	}
	return out
}

// recordSignIn writes person.signed_in (minor). In a town, an identity with no membership
// there is recorded with no member id and its name. At the root, the row goes to each town
// where the identity is a member.
func (s *Server) recordSignIn(ctx context.Context, id *auth.Identity, how string) {
	if id == nil {
		return
	}
	if t, ok := tenancy.FromContext(ctx); ok {
		s.recordSignInAt(ctx, t.ID, id, how)
		return
	}
	for _, tctx := range s.memberTowns(ctx, id.IdentityID) {
		t, _ := tenancy.FromContext(tctx)
		if here := s.auth.Resolve(tctx, id.IdentityID); here != nil && here.MembershipID != uuid.Nil {
			s.recordSignInAt(tctx, t.ID, here, how)
		}
	}
}

// recordSignInAt writes person.signed_in to the feed of the town tid.
func (s *Server) recordSignInAt(ctx context.Context, tid uuid.UUID, id *auth.Identity, how string) {
	kind, mid, name := feed.Actor(id.Role, id.MembershipID, id.DisplayName, id.Email)
	if id.IsAdminHere() {
		kind = feed.ActorStaff
	}
	var iid *uuid.UUID
	if id.IdentityID != uuid.Nil {
		v := id.IdentityID
		iid = &v
	}
	e := feed.Event{
		Kind: "person.signed_in", ActorKind: kind, ActorUserID: mid, ActorIdentityID: iid, ActorName: name,
		SubjectUserID: mid, SubjectName: name, Summary: name + " signed in" + how,
		Detail: map[string]any{"email": id.Email},
	}
	if s.sessions.GetString(ctx, auth.TestLoginGrantKey) != "" {
		e.Detail["method"] = "test_login"
	}
	if mid != nil {
		e.Link = "/admin/users/" + mid.String()
	}
	s.feed.RecordNow(ctx, tid, e)
}

// recordLockout writes person.locked_out (major, actor system) when wrong passwords lock an
// account, so staff can review it (201 CMR 17.04(4), #10). Only in a town where the person has
// a membership: in another town, a row would tell that town's staff that the email has an
// account somewhere. At the root, the row goes to each town where the person is a member. These
// town rows are for the Logbook only. The platform audit row, written for every lock by
// `auth.Service.LoginIdentity`, is the count of record. The log line names only the identity id.
func (s *Server) recordLockout(ctx context.Context, identityID uuid.UUID, lock string) {
	slog.Warn("auth: account locked after wrong passwords", "identity", identityID)
	// The rows written for one lock share its id in their detail ("lock") with the platform
	// audit row that LoginIdentity wrote, so the monitoring counts the lock once
	// (compliance.PlatformLocks).
	if _, ok := tenancy.FromContext(ctx); ok {
		s.recordLockoutAt(ctx, identityID, lock)
		return
	}
	for _, tctx := range s.memberTowns(ctx, identityID) {
		s.recordLockoutAt(tctx, identityID, lock)
	}
}

// recordLockoutAt writes person.locked_out to the feed of the town in ctx, when the person is
// a member there. lock is the id that all rows of this one lock share.
func (s *Server) recordLockoutAt(ctx context.Context, identityID uuid.UUID, lock string) {
	t, _ := tenancy.FromContext(ctx)
	id := s.auth.Resolve(ctx, identityID)
	if id == nil || id.MembershipID == uuid.Nil {
		return
	}
	_, mid, name := feed.Actor(id.Role, id.MembershipID, id.DisplayName, id.Email)
	s.feed.RecordNow(ctx, t.ID, feed.Event{
		Kind: "person.locked_out", ActorKind: feed.ActorSystem, ActorName: feed.SystemName,
		SubjectUserID: mid, SubjectName: name, Link: "/admin/users/" + id.MembershipID.String(),
		Summary: name + "'s account was locked for 15 minutes after 5 wrong passwords",
		Detail:  map[string]any{"lock": lock},
	})
}

// recordClaimed writes person.claimed: the person set the first password of an account that
// was made for them.
func (s *Server) recordClaimed(ctx context.Context, identityID uuid.UUID) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return
	}
	id := s.auth.Resolve(ctx, identityID)
	if id == nil {
		return
	}
	_, mid, name := feed.Actor(id.Role, id.MembershipID, id.DisplayName, id.Email)
	var iid *uuid.UUID
	if id.IdentityID != uuid.Nil {
		v := id.IdentityID
		iid = &v
	}
	e := feed.Event{
		Kind: "person.claimed", ActorKind: feed.ActorResident, ActorUserID: mid, ActorIdentityID: iid, ActorName: name,
		SubjectUserID: mid, SubjectName: name, Summary: name + " set a password and claimed their account",
	}
	if id.IsAdminHere() {
		e.ActorKind = feed.ActorStaff
	}
	if mid != nil {
		e.Link = "/admin/users/" + mid.String()
	}
	s.feed.RecordNow(ctx, t.ID, e)
}

// recordPersonal writes a feed row for a person's own global record (a vessel, an insurance
// policy, a document). The record is global (or written in the vessel's origin municipality),
// so the row goes to the REQUEST's municipality through RecordNow, after the write succeeded
// (best-effort). The person did it on this municipality's site, so its harbormaster may see it.
// what is the rest of the sentence after the actor's name ("added the vessel Sea Breeze").
func (s *Server) recordPersonal(ctx context.Context, kind string, vesselID *uuid.UUID, vesselName, what string, detail map[string]any) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return
	}
	a, ok := feed.ActorFrom(ctx)
	if !ok {
		return
	}
	name := feed.Or(a.Name, "A resident")
	e := feed.Event{
		Kind: kind, ActorKind: a.Kind, ActorUserID: a.ID, ActorName: name,
		SubjectUserID: a.ID, SubjectName: name, VesselID: vesselID, VesselName: vesselName,
		Summary: name + " " + what, Detail: detail,
	}
	if a.ID != nil {
		e.Link = "/admin/users/" + a.ID.String()
	}
	s.feed.RecordNow(ctx, t.ID, e)
}
