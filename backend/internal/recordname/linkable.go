package recordname

import (
	"context"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// Linkable is a person or a vessel that a staff text can name with "@".
type Linkable struct {
	Kind    string // "person" or "vessel"
	ID      uuid.UUID
	Label   string   // the name that no other record of its kind shares, as Vessels and People give it
	Details []string // what else a person can know the record by: numbers and owner, or email and phone
	Removed bool
}

// AllLinkable returns every person and vessel of the municipality that has a label. The page
// keeps the list, so that it can match a name at each key without a request.
func AllLinkable(ctx context.Context, q *gen.Queries) ([]Linkable, error) {
	vessels, err := q.ListLinkableVessels(ctx)
	if err != nil {
		return nil, err
	}
	people, err := q.ListLinkablePeople(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Linkable, 0, len(vessels)+len(people))
	add := func(r Linkable, details ...string) {
		if r.Label == "" {
			return
		}
		r.Details = make([]string, 0, len(details))
		for _, d := range details {
			if d != "" && d != r.Label {
				r.Details = append(r.Details, d)
			}
		}
		out = append(out, r)
	}
	for _, v := range vessels {
		number := ""
		if len(v.Numbers) > 0 {
			number = v.Numbers[0]
		}
		l := label(v.Name, v.NameShared, number, v.Owner)
		if v.Name == "" {
			l = number // a small boat with no name
		}
		add(Linkable{Kind: "vessel", ID: v.ID, Label: l, Removed: v.Removed}, append(v.Numbers, v.Owner)...)
	}
	for _, p := range people {
		contact := p.Email
		if contact == "" {
			contact = p.Phone
		}
		add(Linkable{Kind: "person", ID: p.ID, Label: label(p.Name, p.NameShared, contact)}, p.Email, p.Phone)
	}
	return out, nil
}
