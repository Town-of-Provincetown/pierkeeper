package messaging

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

// recordBroadcast writes broadcast.sent in the Send transaction (the live activity feed). The
// per-recipient deliveries are exempt: this row carries the counts.
func recordBroadcast(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor *auth.Identity, b Broadcast) error {
	return feed.Guard(ctx, q, "broadcast.sent", func() error { return recordBroadcastRow(ctx, q, tid, actor, b) })
}

// recordBroadcastRow is the body of recordBroadcast; recordBroadcast runs it inside a feed savepoint.
func recordBroadcastRow(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor *auth.Identity, b Broadcast) error {
	kind, id, name := feed.Actor(actor.Role, actor.MembershipID, actor.DisplayName, actor.Email)
	if actor.IsAdminHere() {
		kind = feed.ActorStaff
	}
	if n, err := feed.Name(ctx, q, id, ""); err != nil {
		return err
	} else if n != "" {
		name = n
	}
	var actorIdentID *uuid.UUID
	if actor.IdentityID != uuid.Nil {
		iid := actor.IdentityID
		actorIdentID = &iid
	}
	people := "people"
	if b.RecipientCount == 1 {
		people = "person"
	}
	return feed.Record(ctx, q, tid, feed.Event{
		Kind: "broadcast.sent", ActorKind: kind, ActorUserID: id, ActorIdentityID: actorIdentID, ActorName: feed.Or(name, "Staff"),
		Summary: fmt.Sprintf("%s sent the message “%s” to %d %s", feed.Or(name, "Staff"), b.Subject, b.RecipientCount, people),
		Link:    "/admin/messages/" + b.ID.String(),
		Detail:  map[string]any{"recipientCount": b.RecipientCount, "channels": b.Channels, "audience": b.AudienceSummary},
	})
}
