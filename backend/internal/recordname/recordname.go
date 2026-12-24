// Package recordname gives a vessel or a person a name that no other record of the municipality
// shares. Vessels often have the same name, so "Sea Breeze" becomes "Sea Breeze MS1234".
package recordname

import (
	"context"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// Name is the plain name of a record and the label that tells it from the others.
type Name struct {
	Name, Label string
	Number      string // the first known number of a vessel: state registration, USCG documentation, hull ID, serial
}

// label adds the first detail that is known to a name that another record shares.
func label(name string, shared bool, details ...string) string {
	if !shared {
		return name
	}
	for _, d := range details {
		if d != "" && d != name {
			return name + " " + d
		}
	}
	return name
}

// Vessels returns the names of these vessels. It leaves out a vessel that the municipality of
// the transaction does not know.
func Vessels(ctx context.Context, q *gen.Queries, ids []uuid.UUID) (map[uuid.UUID]Name, error) {
	out := make(map[uuid.UUID]Name, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.ListVesselNames(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		n := Name{Name: r.Name, Number: r.Number, Label: label(r.Name, r.NameShared, r.Number, r.Owner)}
		if r.Name == "" {
			n.Label = r.Number // a small boat with no name
		}
		out[r.ID] = n
	}
	return out, nil
}

// People returns the names of these people, by the id of their record in the municipality.
func People(ctx context.Context, q *gen.Queries, ids []uuid.UUID) (map[uuid.UUID]Name, error) {
	out := make(map[uuid.UUID]Name, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.ListPersonNames(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ID] = Name{Name: r.Name, Label: label(r.Name, r.NameShared, r.Contact)}
	}
	return out, nil
}
