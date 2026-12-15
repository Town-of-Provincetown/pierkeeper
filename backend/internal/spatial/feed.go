package spatial

import (
	"context"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

// The live activity feed: every harbor editor, harbor settings and survey change writes a
// setup row (setup.harbor or setup.survey) in the SAME tenant transaction, with the
// request's actor (feed.Acting).

// recordHarbor writes setup.harbor. what is the rest of the sentence after the actor's name.
func recordHarbor(ctx context.Context, q *gen.Queries, tid uuid.UUID, what string, detail map[string]any) error {
	return feed.RecordActing(ctx, q, tid, feed.Event{Kind: "setup.harbor", Link: "/admin/harbor", Detail: detail},
		func(actor string) string { return actor + " " + what })
}

// recordHarborForMooring writes setup.harbor linked to a specific mooring row.
func recordHarborForMooring(ctx context.Context, q *gen.Queries, tid, mooringID uuid.UUID, what string, detail map[string]any) error {
	return feed.RecordActing(ctx, q, tid, feed.Event{Kind: "setup.harbor", Link: "/admin/harbor", MooringID: &mooringID, Detail: detail},
		func(actor string) string { return actor + " " + what })
}

// recordSurvey writes setup.survey.
func recordSurvey(ctx context.Context, q *gen.Queries, tid uuid.UUID, what string, detail map[string]any) error {
	return feed.RecordActing(ctx, q, tid, feed.Event{Kind: "setup.survey", Link: "/admin/harbor", Detail: detail},
		func(actor string) string { return actor + " " + what })
}

// named is " Name" (with a leading space), or "" for an empty name.
func named(name string) string {
	if name == "" {
		return ""
	}
	return " " + name
}

func strOr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
