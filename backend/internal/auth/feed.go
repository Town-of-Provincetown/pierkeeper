package auth

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

// The live activity feed for people: sign-up, new members, role and permission changes,
// deactivation. Each row is written in the action's tenant transaction.

// identityActor is the feed actor of a person acting at this municipality: the membership
// (when it is one here) and the real name (also for a platform super-admin with no
// membership here).
func identityActor(ctx context.Context, q *gen.Queries, a *Identity) (kind string, id *uuid.UUID, name string, err error) {
	if a == nil {
		return feed.Acting(ctx, q)
	}
	kind, id, name = feed.Actor(a.Role, a.RealUserID(), a.RealDisplayName(), a.RealEmail())
	if a.IsAdminHere() {
		kind = feed.ActorStaff
	}
	if id, err = feed.MemberHere(ctx, q, id); err != nil {
		return "", nil, "", err
	}
	if name, err = feed.Name(ctx, q, id, feed.Or(name, "Staff")); err != nil {
		return "", nil, "", err
	}
	return kind, id, name, nil
}

// recordMember writes one feed row about a member (the subject). summary makes the sentence
// from the actor's and the member's names.
func recordMember(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor *Identity, kind string, memberID uuid.UUID,
	summary func(actor, member string) string, detail map[string]any) error {
	return feed.Guard(ctx, q, kind, func() error { return recordMemberRow(ctx, q, tid, actor, kind, memberID, summary, detail) })
}

// recordMemberRow is the body of recordMember; recordMember runs it inside a feed savepoint.
func recordMemberRow(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor *Identity, kind string, memberID uuid.UUID,
	summary func(actor, member string) string, detail map[string]any) error {
	ak, aid, an, err := identityActor(ctx, q, actor)
	if err != nil {
		return err
	}
	// The subject goes through MemberHere: the feed's foreign key accepts only a member of
	// this municipality.
	subject, member, err := feed.MemberAndName(ctx, q, &memberID, "a person")
	if err != nil {
		return err
	}
	var actorIdentID *uuid.UUID
	if actor != nil && actor.RealIdentityID() != uuid.Nil {
		iid := actor.RealIdentityID()
		actorIdentID = &iid
	}
	return feed.Record(ctx, q, tid, feed.Event{
		Kind: kind, ActorKind: ak, ActorUserID: aid, ActorIdentityID: actorIdentID, ActorName: an,
		SubjectUserID: subject, SubjectName: member,
		Summary: summary(an, member), Link: "/admin/users/" + memberID.String(), Detail: detail,
	})
}

// auditMember writes the admin audit row AND its feed row (feed.AuditKind maps the action),
// so the audited sites make no second call.
func auditMember(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor *Identity, action string, memberID uuid.UUID, detail map[string]any) error {
	raw, _ := json.Marshal(detail)
	var actorID, actorIdentID pgtype.UUID
	if uid := actor.RealUserID(); uid != uuid.Nil {
		actorID = pgtype.UUID{Bytes: uid, Valid: true}
	}
	if iid := actor.RealIdentityID(); iid != uuid.Nil {
		actorIdentID = pgtype.UUID{Bytes: iid, Valid: true}
	}
	if err := q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
		TenantID: tid, ActorUserID: actorID, ActorIdentityID: actorIdentID, ActorEmail: actor.RealEmail(), Action: action,
		TargetUserID: pgtype.UUID{Bytes: memberID, Valid: true}, Detail: raw,
	}); err != nil {
		return err
	}
	kind, ok := feed.AuditKind(action)
	if !ok {
		return nil
	}
	return recordMember(ctx, q, tid, actor, kind, memberID, func(a, m string) string {
		return auditSentence(action, a, m, detail)
	}, detail)
}

// auditOrganization writes the admin audit row and Logbook feed row for an organization town
// record in the caller's tenant transaction. TargetUserID stays NULL because organizations
// are never users, and activity_subject_tags stays empty until a later migration adds the
// organization subject kind.
func auditOrganization(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor *Identity, action string, recID uuid.UUID, orgLabel string, detail map[string]any) error {
	raw, _ := json.Marshal(detail)
	var actorID, actorIdentID pgtype.UUID
	var actorEmail string
	if actor != nil {
		if uid := actor.RealUserID(); uid != uuid.Nil && actor.TenantID == tid {
			actorID = pgtype.UUID{Bytes: uid, Valid: true}
		}
		if iid := actor.RealIdentityID(); iid != uuid.Nil {
			actorIdentID = pgtype.UUID{Bytes: iid, Valid: true}
		}
		actorEmail = actor.RealEmail()
	}
	if err := q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
		TenantID:        tid,
		ActorUserID:     actorID,
		ActorIdentityID: actorIdentID,
		ActorEmail:      actorEmail,
		Action:          action,
		TargetUserID:    pgtype.UUID{},
		Detail:          raw,
	}); err != nil {
		return err
	}
	kind, ok := feed.AuditKind(action)
	if !ok {
		return nil
	}
	return recordOrganization(ctx, q, tid, actor, kind, recID, orgLabel, detail)
}

// recordOrganization writes one Logbook row for an organization inside feed.Guard so a feed
// failure never rolls back the organization write.
func recordOrganization(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor *Identity, kind string, recID uuid.UUID, orgLabel string, detail map[string]any) error {
	return feed.Guard(ctx, q, kind, func() error {
		return recordOrganizationRow(ctx, q, tid, actor, kind, recID, orgLabel, detail)
	})
}

func recordOrganizationRow(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor *Identity, kind string, recID uuid.UUID, orgLabel string, detail map[string]any) error {
	ak, aid, an, err := identityActor(ctx, q, actor)
	if err != nil {
		return err
	}
	var actorIdentID *uuid.UUID
	if actor != nil && actor.RealIdentityID() != uuid.Nil {
		iid := actor.RealIdentityID()
		actorIdentID = &iid
	}
	label := feed.Or(orgLabel, "an organization")
	return feed.Record(ctx, q, tid, feed.Event{
		Kind:            kind,
		ActorKind:       ak,
		ActorUserID:     aid,
		ActorIdentityID: actorIdentID,
		ActorName:       an,
		SubjectName:     label,
		Summary:         an + " added the organization " + label,
		Link:            "/console/organizations/" + recID.String(),
		Detail:          detail,
	})
}

// auditSentence is the sentence of an audited member change. Pure.
func auditSentence(action, actor, member string, d map[string]any) string {
	switch action {
	case "member.created":
		return actor + " added " + member + " as a customer"
	case "member.contact":
		switch asString(d["field"]) {
		case "email":
			return actor + " added an email for " + member
		default:
			if asString(d["to"]) == "" {
				return actor + " removed the phone of " + member
			}
			return actor + " changed the phone of " + member
		}
	case "member.invited":
		return actor + " sent an invitation to " + member
	case "member.deactivated":
		return actor + " blocked " + member
	case "member.reactivated":
		return actor + " unblocked " + member
	case "member.role":
		return actor + " changed the role of " + member + " to " + RoleLabel(asString(d["to"]))
	case "member.permissions":
		var parts []string
		if a := asStrings(d["added"]); len(a) > 0 {
			parts = append(parts, "gave "+member+" "+strings.Join(permissionLabels(a), ", "))
		}
		if r := asStrings(d["removed"]); len(r) > 0 {
			parts = append(parts, "took "+strings.Join(permissionLabels(r), ", ")+" from "+member)
		}
		if len(parts) == 0 {
			return actor + " changed the permissions of " + member
		}
		return actor + " " + strings.Join(parts, " and ")
	}
	return actor + " " + strings.ReplaceAll(action, ".", " ") + " " + member
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func asStrings(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// permissionLabels names permissions as people read them ("Send messages to customers").
func permissionLabels(keys []string) []string {
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		label := k
		for _, p := range Permissions {
			if p.Key == k {
				label = p.Label
			}
		}
		out = append(out, label)
	}
	return out
}

// RoleLabel is the label of a role key ("Admin", "Customer"), else the key.
func RoleLabel(key string) string {
	for _, r := range Roles {
		if r.Key == key {
			return r.Label
		}
	}
	return key
}
