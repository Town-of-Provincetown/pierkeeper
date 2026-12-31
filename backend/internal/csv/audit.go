package csv

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

// AuditAction is the admin_audit_log action and the Logbook kind of every CSV export.
const AuditAction = "records.exported"

type exportFact struct {
	export  string
	records string
	detail  map[string]any
}

// exportFacts tells what a person exported. It names the filters, but it never holds the
// search text, because a search is often the name of a customer.
func exportFacts[T any](cfg Config[T], req Request, cols []Column[T]) exportFact {
	keys := make([]string, len(cols))
	for i, c := range cols {
		keys[i] = c.Key
	}
	name := safeExportName(cfg.Name)
	detail := map[string]any{"export": name, "columns": keys}
	if n := len(req.SelectedIDs); n > 0 {
		detail["requestedCount"] = n
	}
	if f := req.Filters; f != nil && len(req.SelectedIDs) == 0 {
		if f.View != "" {
			detail["view"] = f.View
		}
		if strings.TrimSpace(f.Q) != "" {
			detail["searched"] = true
		}
		if len(f.Criteria) > 0 {
			filters := make([]string, 0, len(f.Criteria))
			for k := range f.Criteria {
				filters = append(filters, k)
			}
			slices.Sort(filters)
			detail["filters"] = filters
		}
	}
	records := strings.TrimSpace(cfg.Records)
	if records == "" {
		records = strings.ReplaceAll(name, "_", " ")
	}
	return exportFact{export: name, records: records, detail: detail}
}

// recordExport writes the audit row and the Logbook row of one export.
func recordExport(ctx context.Context, q *gen.Queries, tid uuid.UUID, id *auth.Identity, f exportFact) error {
	raw, err := json.Marshal(f.detail)
	if err != nil {
		return err
	}
	if err := q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
		TenantID: tid, ActorUserID: optionalID(id.RealUserID()), ActorIdentityID: optionalID(id.RealIdentityID()),
		ActorEmail: id.RealEmail(), Action: AuditAction, Detail: raw,
	}); err != nil {
		return err
	}
	return feed.RecordActing(ctx, q, tid, feed.Event{Kind: AuditAction, Detail: f.detail}, func(actor string) string {
		return actor + " exported " + f.records + " to a CSV file"
	})
}

func optionalID(id uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: id, Valid: id != uuid.Nil}
}
