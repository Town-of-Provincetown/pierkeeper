package feed

import (
	"context"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// exportBatch is the number of rows that Export reads at a time.
const exportBatch = 500

// Export gives every row that matches the filter to emit, one batch at a time, in the order of
// the Logbook page. The paging fields of the filter are not used. The caller owns the tenant
// transaction. A bad filter returns *Error before the first batch.
func Export(ctx context.Context, q *gen.Queries, f Filter, emit func([]gen.ActivityFeed) error) error {
	a, err := f.check()
	if err != nil {
		return err
	}
	if err := refreshCorrectedEntries(ctx, q); err != nil {
		return err
	}
	var cursor *int64
	for {
		var rows []gen.ActivityFeed
		if f.Order == OrderOldest {
			rows, err = q.ListActivityOldest(ctx, gen.ListActivityOldestParams{
				FromAt: a.from, ToAt: a.to, Person: a.person, Vessel: a.vessel, Mooring: a.mooring, Permit: a.permit, Categories: a.categories,
				Q: a.q, IncludeMinor: f.IncludeMinor, AfterID: cursor, RowLimit: exportBatch,
			})
		} else {
			rows, err = q.ListActivityNewest(ctx, gen.ListActivityNewestParams{
				FromAt: a.from, ToAt: a.to, Person: a.person, Vessel: a.vessel, Mooring: a.mooring, Permit: a.permit, Categories: a.categories,
				Q: a.q, IncludeMinor: f.IncludeMinor, BeforeID: cursor, RowLimit: exportBatch,
			})
		}
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		if err := emit(rows); err != nil {
			return err
		}
		if len(rows) < exportBatch {
			return nil
		}
		last := rows[len(rows)-1].ID
		cursor = &last
	}
}

// Validate reports the first filter that a read refuses (*Error), or nil.
func (f Filter) Validate() error {
	_, err := f.check()
	return err
}
