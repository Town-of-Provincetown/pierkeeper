package auth

import (
	"context"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

var (
	// ErrUnknownPermission: a key not in the catalog.
	ErrUnknownPermission = errors.New("unknown permission")
	// ErrNotAdminMember: permissions belong to admin memberships only.
	ErrNotAdminMember = errors.New("only an admin can hold a permission")
	// ErrPermissionDenied: the actor may only grant or remove a permission they hold.
	ErrPermissionDenied = errors.New("you can only grant or remove a permission you hold")
	// ErrMemberNotFound: no such member at this municipality.
	ErrMemberNotFound = errors.New("member not found")
)

// MemberPermissions returns the role and the granted permissions of a member at this tenant.
func (s *Service) MemberPermissions(ctx context.Context, tid, memberID uuid.UUID) (string, []string, error) {
	var role string
	var perms []string
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		m, e := q.GetMemberPermissions(ctx, memberID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrMemberNotFound
		}
		if e != nil {
			return e
		}
		role, perms = m.Role, m.Permissions
		return nil
	})
	if perms == nil {
		perms = []string{}
	}
	return role, perms, err
}

// SetMemberPermissions replaces an admin member's permissions. The actor may add or remove
// only permissions they hold themselves, so a permission spreads only from someone trusted
// with it. The change is written to the admin audit log.
func (s *Service) SetMemberPermissions(ctx context.Context, tid uuid.UUID, actor *Identity, memberID uuid.UUID, want []string) ([]string, error) {
	return s.setMemberPermissions(ctx, tid, actor, memberID, want, false)
}

// setMemberPermissions is SetMemberPermissions. With console=true the actor is a platform
// super user who acts from the console: he holds no permission in the town, so the rule "only
// a permission you hold" does not apply. Only GrantAllPermissions sets it.
func (s *Service) setMemberPermissions(ctx context.Context, tid uuid.UUID, actor *Identity, memberID uuid.UUID, want []string, console bool) ([]string, error) {
	console = console && actor.IsPlatformAdmin
	next := []string{}
	for _, p := range want {
		if !KnownPermission(p) {
			return nil, ErrUnknownPermission
		}
		if !slices.Contains(next, p) {
			next = append(next, p)
		}
	}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		m, e := q.GetMemberPermissions(ctx, memberID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrMemberNotFound
		}
		if e != nil {
			return e
		}
		if m.Role != RoleAdmin {
			return ErrNotAdminMember
		}
		var added, removed []string
		for _, p := range next {
			if !slices.Contains(m.Permissions, p) {
				added = append(added, p)
			}
		}
		for _, p := range m.Permissions {
			if !slices.Contains(next, p) {
				removed = append(removed, p)
			}
		}
		for _, p := range append(slices.Clone(added), removed...) {
			if !console && !actor.Can(p) {
				return ErrPermissionDenied
			}
		}
		if len(added)+len(removed) == 0 {
			return nil
		}
		if _, e := q.SetMemberPermissions(ctx, gen.SetMemberPermissionsParams{Permissions: next, ID: memberID}); e != nil {
			return e
		}
		return auditMember(ctx, q, tid, actor, "member.permissions", memberID,
			map[string]any{"added": added, "removed": removed, "permissions": next})
	})
	if err != nil {
		return nil, err
	}
	return next, nil
}

// GrantAllPermissions gives an admin member every permission in the catalog. Used when a
// platform super-admin creates a municipality's admin: that first admin must be able to do
// everything, and to pass each permission on.
func (s *Service) GrantAllPermissions(ctx context.Context, tid uuid.UUID, actor *Identity, memberID uuid.UUID) error {
	all := make([]string, 0, len(Permissions))
	for _, p := range Permissions {
		all = append(all, p.Key)
	}
	_, err := s.setMemberPermissions(ctx, tid, actor, memberID, all, true)
	return err
}
