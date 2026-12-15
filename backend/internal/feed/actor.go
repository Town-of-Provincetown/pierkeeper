package feed

import (
	"context"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// The request's actor. The API puts the signed-in person in the request context
// (WithActor), so a service can name who acted without a new parameter on every method. A
// context with no actor (a webhook, a background worker) is the system.

type actorKey struct{}

// RequestActor is the person who made the request.
type RequestActor struct {
	Kind                   string     // resident | staff
	ID                     *uuid.UUID // the membership at the request's municipality; nil when there is none
	IdentityID             *uuid.UUID // the global identity of the acting person (real Superuser when impersonating)
	Name                   string     // the display name, else the email, else the phone
	ImpersonatorIdentityID *uuid.UUID // non-nil during Superuser impersonation
	ImpersonatorName       string     // Superuser display name, else email
	ImpersonatedIdentityID *uuid.UUID // target person's global identity during impersonation
	ImpersonatedName       string     // target person's display name, else email, else phone
}

// WithActor returns ctx with the request's actor.
func WithActor(ctx context.Context, kind string, id *uuid.UUID, name string) context.Context {
	return context.WithValue(ctx, actorKey{}, RequestActor{Kind: kind, ID: id, Name: name})
}

// WithActorIdentity returns ctx with the request's actor and global identity id.
func WithActorIdentity(ctx context.Context, kind string, id, identityID *uuid.UUID, name string) context.Context {
	return context.WithValue(ctx, actorKey{}, RequestActor{Kind: kind, ID: id, IdentityID: identityID, Name: name})
}

// WithImpersonator returns ctx with an impersonating Superuser as the real actor while
// preserving the target person's town context and display name.
func WithImpersonator(ctx context.Context, kind string, id, targetIdentityID *uuid.UUID, targetName string, impID uuid.UUID, impName string) context.Context {
	return context.WithValue(ctx, actorKey{}, RequestActor{
		Kind:                   kind,
		ID:                     id,
		IdentityID:             &impID,
		Name:                   targetName,
		ImpersonatorIdentityID: &impID,
		ImpersonatorName:       impName,
		ImpersonatedIdentityID: targetIdentityID,
		ImpersonatedName:       targetName,
	})
}

// CtxIdentityID returns the global identity id of the request's actor, or nil when absent.
func CtxIdentityID(ctx context.Context) *uuid.UUID {
	if a, ok := ActorFrom(ctx); ok && a.IdentityID != nil && *a.IdentityID != uuid.Nil {
		id := *a.IdentityID
		return &id
	}
	return nil
}

// ActorFrom returns the request's actor, if the context has one.
func ActorFrom(ctx context.Context) (RequestActor, bool) {
	a, ok := ctx.Value(actorKey{}).(RequestActor)
	return a, ok
}

// CtxName returns the name of the request's actor, else fallback. Use it as the fallback name
// of a staff actor with no membership here (a platform super-admin), so the row shows their
// real name, not "Staff".
func CtxName(ctx context.Context, fallback string) string {
	if a, ok := ActorFrom(ctx); ok {
		if a.ImpersonatorIdentityID != nil && a.ImpersonatorName != "" {
			return a.ImpersonatorName
		}
		if a.Name != "" {
			return a.Name
		}
	}
	return fallback
}

// Acting returns the actor of the request, checked against this municipality: the id only
// when it is a member here, and the member's name now (else the name the request carried).
// A context with no actor gives the system.
func Acting(ctx context.Context, q *gen.Queries) (kind string, id *uuid.UUID, name string, err error) {
	a, ok := ActorFrom(ctx)
	if !ok {
		return ActorSystem, nil, SystemName, nil
	}
	if a.ImpersonatorIdentityID != nil {
		if id, err = MemberHere(ctx, q, a.ID); err != nil {
			return "", nil, "", err
		}
		targetName, err := Name(ctx, q, id, Or(a.ImpersonatedName, "a customer"))
		if err != nil {
			return "", nil, "", err
		}
		return a.Kind, nil, Or(a.ImpersonatorName, "Superuser") + " on behalf of " + targetName, nil
	}
	if id, err = MemberHere(ctx, q, a.ID); err != nil {
		return "", nil, "", err
	}
	fallback := Or(a.Name, "Staff")
	if a.Kind == ActorResident {
		fallback = Or(a.Name, "A resident")
	}
	if name, err = Name(ctx, q, id, fallback); err != nil {
		return "", nil, "", err
	}
	return a.Kind, id, name, nil
}

// RecordActing writes e with the request's actor (see Acting). summary makes the sentence
// from the actor's name. Like Record, it never fails the action (Guard).
func RecordActing(ctx context.Context, q *gen.Queries, tid uuid.UUID, e Event, summary func(actor string) string) error {
	return Guard(ctx, q, e.Kind, func() error {
		kind, id, name, err := Acting(ctx, q)
		if err != nil {
			return err
		}
		e.ActorKind, e.ActorUserID, e.ActorIdentityID, e.ActorName = kind, id, CtxIdentityID(ctx), name
		e.Summary = summary(name)
		return Record(ctx, q, tid, e)
	})
}
