package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

// Input limits.
const (
	MaxBulkUnits   = 500 // the most units one bulk add creates
	MaxNameLen     = 200 // characters in a node name
	MaxPrefixLen   = 100 // characters in a bulk name prefix
	MaxTraitText   = 200 // characters in a text trait value
	maxLockRetries = 5
)

// NodeInput is a new group or unit under a parent group.
type NodeInput struct {
	ParentID uuid.UUID
	Kind     string
	Name     string
	Code     string // units only; "" = no code
	GeomJSON string // "" = no shape
	Traits   map[string]any
	// Units only: how many permits the unit holds. Both nil = 1.
	Capacity  *int
	Unlimited *bool
}

// MaxCapacity is the most permits one place holds with a limit. Over it, use no limit.
const MaxCapacity = 100000

// placeCapacity reads the capacity of a unit from a request: Unlimited true = no limit (nil),
// else Capacity, else def. A group refuses both fields.
func placeCapacity(kind string, capacity *int, unlimited *bool, def *int32) (*int32, error) {
	if capacity == nil && unlimited == nil {
		return def, nil
	}
	if kind != KindUnit {
		return nil, invalid("capacity", "Only a spot or a shared location holds permits. A location with spots has no quantity of its own.")
	}
	if unlimited != nil && *unlimited {
		return nil, nil
	}
	if capacity == nil {
		return nil, invalid("capacity", "Give the number of permits it holds.")
	}
	if *capacity < 1 || *capacity > MaxCapacity {
		return nil, invalid("capacity", fmt.Sprintf("Use a number from 1 to %d, or no limit.", MaxCapacity))
	}
	c := int32(*capacity)
	return &c, nil
}

// one is the capacity of a place that holds one permit, and the stored value of a group.
func one() *int32 {
	c := int32(1)
	return &c
}

// BulkRow is one row of units to add: Count units named Prefix + number from Start. The
// prefix is trimmed; when it ends in a letter or a digit, a space separates it from the number
// ("Slot" → "Slot 1", "A-" → "A-1"). CodeStart, when set, gives the units the codes
// CodeStart, CodeStart+1, … with the same width ("0097" → "0098"). A row with no prefix
// needs a CodeStart: each unit's name is then its code, and Start is not used.
type BulkRow struct {
	Prefix    string
	Start     int
	Count     int
	CodeStart string
	Traits    map[string]any
	// How many permits each unit of the row holds. Both nil = 1.
	Capacity  *int
	Unlimited *bool
}

// BulkInput adds units under a group: the rows in Rows, or, when Rows is empty, the one row
// given by the other fields. All rows go in one transaction, at most MaxBulkUnits units.
type BulkInput struct {
	ParentID  uuid.UUID
	Prefix    string
	Start     int
	Count     int
	CodeStart string
	Traits    map[string]any
	Rows      []BulkRow
}

// UpdateInput changes a node. A nil field stays as it is. ParentID moves the node.
type UpdateInput struct {
	Name           *string
	Code           *string // units only; "" removes the code
	Slug           *string // roots only; renaming a root never changes it
	Position       *int
	GeomJSON       *string
	ClearGeom      bool
	Traits         *map[string]any
	Active         *bool
	SharesLocation *bool // a group shares its own point with the places beneath it
	ParentID       *uuid.UUID
	// Units only: how many permits the unit holds. Unlimited true = no limit.
	Capacity  *int
	Unlimited *bool
}

// TraitDefInput is one trait in a root's schema. Its position is its place in the list.
type TraitDefInput struct {
	Key       string   `json:"key"`
	Label     string   `json:"label"`
	FieldType string   `json:"fieldType"`
	Options   []string `json:"options"`
}

var traitKeyRe = regexp.MustCompile(`^[a-z0-9_]+$`)

// CreateRoot adds a new top-level group (a new tree). slugIn "" derives the slug from the
// name (-2, -3, … on a collision); a supplied slug must be well-formed and free.
func (s *Service) CreateRoot(ctx context.Context, tid uuid.UUID, actor Actor, name, slugIn string) (Node, error) {
	name, err := cleanName("name", name)
	if err != nil {
		return Node{}, err
	}
	if slugIn, err = optionalSlug("slug", slugIn); err != nil {
		return Node{}, err
	}
	var out Node
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if err := q.LockInventoryRootOrder(ctx, tid); err != nil {
			return err
		}
		sl, err := rootSlug(ctx, q, "slug", slugIn, name)
		if err != nil {
			return err
		}
		pos, err := q.MaxInventoryChildPosition(ctx, pgtype.UUID{})
		if err != nil {
			return err
		}
		id := uuid.New()
		if err := q.InsertInventoryNode(ctx, gen.InsertInventoryNodeParams{
			ID: id, TenantID: tid, RootID: id, Path: []uuid.UUID{id}, Kind: KindGroup,
			Name: name, Slug: sl, Position: pos + 1, Active: true, Traits: []byte("{}"), Capacity: one(),
		}); err != nil {
			return mapSlugViolation(err, "slug", sl)
		}
		if err := audit(ctx, q, tid, actor, "inventory.root.create", map[string]any{"id": id, "name": name, "slug": sl}); err != nil {
			return err
		}
		out, err = nodeWithCounts(ctx, q, id)
		return err
	})
	return out, err
}

// CreateNode adds one group or unit under a parent group, last among its siblings.
func (s *Service) CreateNode(ctx context.Context, tid uuid.UUID, actor Actor, in NodeInput) (Node, error) {
	if in.Kind != KindGroup && in.Kind != KindUnit {
		return Node{}, invalid("kind", "Choose a location or a spot.")
	}
	name, err := cleanName("name", in.Name)
	if err != nil {
		return Node{}, err
	}
	if in.Kind == KindGroup && len(in.Traits) > 0 {
		return Node{}, invalid("traits", "Only spots carry traits.")
	}
	code, err := cleanCode(in.Code)
	if err != nil {
		return Node{}, err
	}
	if in.Kind == KindGroup && code != "" {
		return Node{}, invalid("code", "Only spots carry a code.")
	}
	capacity, err := placeCapacity(in.Kind, in.Capacity, in.Unlimited, one())
	if err != nil {
		return Node{}, err
	}
	var out Node
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		parent, err := lockParent(ctx, q, in.ParentID)
		if err != nil {
			return err
		}
		geom, err := normalizeGeom(ctx, q, in.GeomJSON)
		if err != nil {
			return err
		}
		traits, err := checkTraits(ctx, q, parent.RootID, in.Traits)
		if err != nil {
			return err
		}
		if err := checkCodesFree(ctx, q, uuid.Nil, code); err != nil {
			return err
		}
		pos, err := q.MaxInventoryChildPosition(ctx, pgtype.UUID{Bytes: parent.ID, Valid: true})
		if err != nil {
			return err
		}
		id := uuid.New()
		if err := q.InsertInventoryNode(ctx, gen.InsertInventoryNodeParams{
			ID: id, TenantID: tid, ParentID: pgtype.UUID{Bytes: parent.ID, Valid: true}, RootID: parent.RootID,
			Path: append(slices.Clone(parent.Path), id), Kind: in.Kind, Name: name, Code: code,
			Position: pos + 1, Active: true, Geom: geom, Traits: traits, Capacity: capacity,
		}); err != nil {
			return mapCodeViolation(err, code)
		}
		if err := audit(ctx, q, tid, actor, "inventory.node.create", map[string]any{
			"id": id, "parentId": in.ParentID, "kind": in.Kind, "name": name, "code": code, "traits": in.Traits, "hasGeom": geom != "",
			"capacity": capacity, "unlimited": in.Kind == KindUnit && capacity == nil,
		}); err != nil {
			return err
		}
		out, err = nodeWithCounts(ctx, q, id)
		return err
	})
	return out, err
}

// bulkName is the name of one bulk unit: the trimmed prefix, a space when the prefix ends in
// a letter or a digit, then the number.
func bulkName(prefix string, n int) string {
	if prefix == "" {
		return strconv.Itoa(n)
	}
	last, _ := utf8.DecodeLastRuneInString(prefix)
	if unicode.IsLetter(last) || unicode.IsDigit(last) {
		return prefix + " " + strconv.Itoa(n)
	}
	return prefix + strconv.Itoa(n)
}

// bulkPlan is one validated bulk row: the names and codes of its units.
type bulkPlan struct {
	row      BulkRow
	names    []string
	codes    []string // nil = no codes
	capacity *int32   // nil = no limit
}

// planBulk checks the rows and computes every name and code. A code used twice in the
// request refuses with ErrCodeTaken. With several rows, a message names the row.
func planBulk(rows []BulkRow) ([]bulkPlan, error) {
	total := 0
	plans := make([]bulkPlan, 0, len(rows))
	seen := map[string]bool{}
	for i, r := range rows {
		where := ""
		if len(rows) > 1 {
			where = fmt.Sprintf("Row %d: ", i+1)
		}
		r.Prefix = strings.TrimSpace(r.Prefix)
		switch {
		case r.Count < 1 || r.Count > MaxBulkUnits:
			return nil, invalid("count", fmt.Sprintf("%sAdd between 1 and %d spots at a time.", where, MaxBulkUnits))
		case r.Start < 0:
			return nil, invalid("start", where+"Start at 0 or more.")
		case utf8.RuneCountInString(r.Prefix) > MaxPrefixLen:
			return nil, invalid("prefix", fmt.Sprintf("%sUse a prefix of %d characters or fewer.", where, MaxPrefixLen))
		case r.Prefix == "" && strings.TrimSpace(r.CodeStart) == "":
			return nil, invalid("prefix", where+"Give a code start or a name.")
		}
		total += r.Count
		if total > MaxBulkUnits {
			return nil, invalid("count", fmt.Sprintf("Add at most %d spots at a time (all rows together).", MaxBulkUnits))
		}
		codes, err := codeSequence(r.CodeStart, r.Count)
		if err != nil {
			if fe, ok := errors.AsType[*FieldError](err); ok {
				fe.Message = where + fe.Message
			}
			return nil, err
		}
		for _, c := range codes {
			if seen[c] {
				return nil, &FieldError{Field: "code", Err: ErrCodeTaken,
					Message: fmt.Sprintf("Code %s is given to two spots in this request.", c)}
			}
			seen[c] = true
		}
		capacity, err := placeCapacity(KindUnit, r.Capacity, r.Unlimited, one())
		if err != nil {
			if fe, ok := errors.AsType[*FieldError](err); ok {
				fe.Message = where + fe.Message
			}
			return nil, err
		}
		p := bulkPlan{row: r, codes: codes, names: make([]string, r.Count), capacity: capacity}
		for j := range p.names {
			if r.Prefix == "" {
				p.names[j] = codes[j] // no name given: the name is the code
			} else {
				p.names[j] = bulkName(r.Prefix, r.Start+j)
			}
		}
		plans = append(plans, p)
	}
	return plans, nil
}

// BulkCreateUnits adds the units of every row under a group in one transaction: each row's
// units are numbered from its Start and, with a CodeStart, get consecutive codes. A code that
// another unit uses refuses the whole request (ErrCodeTaken); nothing is written.
func (s *Service) BulkCreateUnits(ctx context.Context, tid uuid.UUID, actor Actor, in BulkInput) ([]Node, error) {
	rows := in.Rows
	if rows != nil && len(rows) == 0 {
		return nil, invalid("rows", "Add at least one row.")
	}
	if len(rows) == 0 {
		rows = []BulkRow{{Prefix: in.Prefix, Start: in.Start, Count: in.Count, CodeStart: in.CodeStart, Traits: in.Traits}}
	}
	plans, err := planBulk(rows)
	if err != nil {
		return nil, err
	}
	var out []Node
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		parent, err := lockParent(ctx, q, in.ParentID)
		if err != nil {
			return err
		}
		allCodes := []string{}
		traitsByRow := make([][]byte, len(plans))
		for i, p := range plans {
			if traitsByRow[i], err = checkTraits(ctx, q, parent.RootID, p.row.Traits); err != nil {
				if fe := (*FieldError)(nil); errors.As(err, &fe) && len(plans) > 1 {
					fe.Message = fmt.Sprintf("Row %d: %s", i+1, fe.Message)
				}
				return err
			}
			allCodes = append(allCodes, p.codes...)
		}
		if err := checkCodesFree(ctx, q, uuid.Nil, allCodes...); err != nil {
			return err
		}
		pos, err := q.MaxInventoryChildPosition(ctx, pgtype.UUID{Bytes: parent.ID, Valid: true})
		if err != nil {
			return err
		}
		ids := []uuid.UUID{}
		for i, p := range plans {
			for j, name := range p.names {
				code := ""
				if p.codes != nil {
					code = p.codes[j]
				}
				id := uuid.New()
				pos++
				if err := q.InsertInventoryNode(ctx, gen.InsertInventoryNodeParams{
					ID: id, TenantID: tid, ParentID: pgtype.UUID{Bytes: parent.ID, Valid: true}, RootID: parent.RootID,
					Path: append(slices.Clone(parent.Path), id), Kind: KindUnit, Name: name, Code: code,
					Position: pos, Active: true, Traits: traitsByRow[i], Capacity: p.capacity,
				}); err != nil {
					return mapCodeViolation(err, code)
				}
				ids = append(ids, id)
			}
		}
		detail := make([]map[string]any, 0, len(plans))
		for _, p := range plans {
			detail = append(detail, map[string]any{"prefix": p.row.Prefix, "start": p.row.Start, "count": p.row.Count,
				"codeStart": p.row.CodeStart, "traits": p.row.Traits, "capacity": p.capacity, "unlimited": p.capacity == nil})
		}
		if err := audit(ctx, q, tid, actor, "inventory.node.bulk", map[string]any{
			"parentId": in.ParentID, "rows": detail, "units": len(ids),
		}); err != nil {
			return err
		}
		out, err = pick(ctx, q, parent.RootID, ids)
		return err
	})
	return out, err
}

// Duplicate copies a node and its whole subtree with new ids: names, traits, shapes and
// retired flags, but no permits. The copies get EMPTY codes, because a code is unique in the
// municipality. The copy goes right after the source among its siblings.
// A copy of a root is a new tree with a copy of the trait schema and its own slug: slugIn,
// or, when slugIn is "", one derived from the new name. A slug for a copy of a non-root
// refuses.
func (s *Service) Duplicate(ctx context.Context, tid uuid.UUID, actor Actor, nodeID uuid.UUID, newName, slugIn string) (Node, error) {
	newName, err := cleanName("name", newName)
	if err != nil {
		return Node{}, err
	}
	if slugIn, err = optionalSlug("slug", slugIn); err != nil {
		return Node{}, err
	}
	var out Node
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if err := lockRootOrderIfRoot(ctx, q, tid, nodeID); err != nil {
			return err
		}
		src, err := lockNode(ctx, q, nodeID)
		if err != nil {
			return err
		}
		sub, err := q.ListInventorySubtree(ctx, nodeID)
		if err != nil {
			return err
		}
		if err := q.ShiftInventorySiblings(ctx, gen.ShiftInventorySiblingsParams{ParentID: src.ParentID, FromPosition: src.Position + 1}); err != nil {
			return err
		}
		isRoot := !src.ParentID.Valid
		newSlug := ""
		if isRoot {
			if newSlug, err = rootSlug(ctx, q, "slug", slugIn, newName); err != nil {
				return err
			}
		} else if slugIn != "" {
			return invalid("slug", "Only a top-level location has a link.")
		}
		newIDs := make(map[uuid.UUID]uuid.UUID, len(sub))
		for _, n := range sub {
			newIDs[n.ID] = uuid.New()
		}
		prefix := src.Path[:len(src.Path)-1] // the source's ancestors (empty for a root)
		rootID := src.RootID
		if isRoot {
			rootID = newIDs[src.ID]
		}
		for _, n := range sub {
			path := slices.Clone(prefix)
			for _, id := range n.Path[len(prefix):] {
				path = append(path, newIDs[id])
			}
			parent := n.ParentID
			if mapped, ok := newIDs[uuid.UUID(n.ParentID.Bytes)]; ok && n.ID != src.ID {
				parent = pgtype.UUID{Bytes: mapped, Valid: true}
			}
			name, pos, sl := n.Name, n.Position, ""
			if n.ID == src.ID {
				name, pos, sl = newName, src.Position+1, newSlug
			}
			if err := q.InsertInventoryNode(ctx, gen.InsertInventoryNodeParams{
				ID: newIDs[n.ID], TenantID: tid, ParentID: parent, RootID: rootID, Path: path,
				Kind: n.Kind, Name: name, Slug: sl, Position: pos, Active: n.Active, Geom: n.GeomJson, Traits: n.Traits, Capacity: n.Capacity,
			}); err != nil {
				return mapSlugViolation(err, "slug", sl)
			}
		}
		if isRoot {
			defs, err := q.ListInventoryTraitDefs(ctx, pgtype.UUID{Bytes: src.ID, Valid: true})
			if err != nil {
				return err
			}
			for _, d := range defs {
				if err := q.InsertInventoryTraitDef(ctx, gen.InsertInventoryTraitDefParams{
					TenantID: tid, RootID: rootID, Key: d.Key, Label: d.Label, FieldType: d.FieldType, Options: d.Options, Position: d.Position,
				}); err != nil {
					return err
				}
			}
		}
		if err := audit(ctx, q, tid, actor, "inventory.node.duplicate", map[string]any{
			"sourceId": nodeID, "id": newIDs[src.ID], "name": newName, "slug": newSlug, "nodes": len(sub),
		}); err != nil {
			return err
		}
		out, err = nodeWithCounts(ctx, q, newIDs[src.ID])
		return err
	})
	return out, err
}

// UpdateNode renames, reorders, reshapes, retires/restores, changes traits, or moves a node.
// Retiring a group retires everything under it (the sell queries check every ancestor), and
// restoring it brings back what was not retired on its own. A permit on a retired unit stays
// valid. An explicit position moves the siblings at and after it down one.
func (s *Service) UpdateNode(ctx context.Context, tid uuid.UUID, actor Actor, id uuid.UUID, in UpdateInput) (Node, error) {
	if in.Name != nil {
		n, err := cleanName("name", *in.Name)
		if err != nil {
			return Node{}, err
		}
		in.Name = &n
	}
	if in.Position != nil && *in.Position < 0 {
		return Node{}, invalid("position", "Use a position of 0 or more.")
	}
	if in.Code != nil {
		c, err := cleanCode(*in.Code)
		if err != nil {
			return Node{}, err
		}
		in.Code = &c
	}
	if in.Slug != nil {
		sl, err := cleanSlug("slug", *in.Slug)
		if err != nil {
			return Node{}, err
		}
		in.Slug = &sl
	}
	if in.GeomJSON != nil && (in.ClearGeom || *in.GeomJSON == "") {
		in.GeomJSON = nil
	}
	var out Node
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if in.Position != nil {
			if err := lockRootOrderIfRoot(ctx, q, tid, id); err != nil {
				return err
			}
		}
		cur, np, err := lockForUpdate(ctx, q, id, in.ParentID)
		if err != nil {
			return err
		}
		var geom *string
		if in.GeomJSON != nil {
			g, err := normalizeGeom(ctx, q, *in.GeomJSON)
			if err != nil {
				return err
			}
			geom = &g
		}
		rootID := cur.RootID
		parentID := cur.ParentID // the parent the node has after this update

		// A move: checked first, because the traits below are checked against the new root.
		if np != nil {
			if !cur.ParentID.Valid {
				return invalid("parentId", "A top-level location cannot move. Move the locations and spots inside it instead.")
			}
			if np.Kind != KindGroup {
				return invalid("parentId", "A spot cannot contain other spots or locations.")
			}
			if slices.Contains(np.Path, cur.ID) {
				return invalid("parentId", "A location cannot move inside itself.")
			}
			if np.RootID != cur.RootID {
				if err := checkSubtreeTraits(ctx, q, cur.ID, np.RootID, in.Traits); err != nil {
					return err
				}
			}
			npID := pgtype.UUID{Bytes: np.ID, Valid: true}
			if in.Position == nil {
				// The node is not yet a child of the new parent, so this max is the true end.
				max, err := q.MaxInventoryChildPosition(ctx, npID)
				if err != nil {
					return err
				}
				p := int(max) + 1
				in.Position = &p
			} else if err := q.ShiftInventorySiblings(ctx, gen.ShiftInventorySiblingsParams{ParentID: npID, FromPosition: int32(*in.Position)}); err != nil {
				return err
			}
			if err := q.MoveInventorySubtree(ctx, gen.MoveInventorySubtreeParams{
				NewParentPath: np.Path, NodeID: cur.ID, NewRootID: np.RootID, NewParentID: np.ID,
			}); err != nil {
				return err
			}
			rootID, parentID = np.RootID, npID
		} else if in.Position != nil {
			if err := q.ShiftInventorySiblings(ctx, gen.ShiftInventorySiblingsParams{ParentID: parentID, FromPosition: int32(*in.Position)}); err != nil {
				return err
			}
		}

		var traits []byte
		if in.Traits != nil {
			if cur.Kind != KindUnit && len(*in.Traits) > 0 {
				return invalid("traits", "Only spots carry traits.")
			}
			if traits, err = checkTraits(ctx, q, rootID, *in.Traits); err != nil {
				return err
			}
		}
		if in.Code != nil && *in.Code != "" {
			if cur.Kind != KindUnit {
				return invalid("code", "Only spots carry a code.")
			}
			if err := checkCodesFree(ctx, q, id, *in.Code); err != nil {
				return err
			}
		}
		if in.Slug != nil {
			if cur.ParentID.Valid {
				return invalid("slug", "Only a top-level location has a link.")
			}
			if err := checkSlugFree(ctx, q, "slug", id, *in.Slug); err != nil {
				return err
			}
		}
		if in.Active != nil && *in.Active && !cur.Active {
			retired, err := q.InventoryHasRetiredAncestor(ctx, id)
			if err != nil {
				return err
			}
			if retired {
				return invalid("active", "Restore its parent first.")
			}
		}
		// Sharing a location: a group hands its own point to every place beneath it. Only a
		// group that has its own shape can share it; turning sharing off is always allowed.
		if in.SharesLocation != nil && *in.SharesLocation {
			if cur.Kind != KindGroup {
				return invalid("sharesLocation", "Only a location can share its map point with the spots inside it.")
			}
			if cur.GeomJson == "" {
				return invalid("sharesLocation", "Give this location a point on the map first, then share it.")
			}
		}
		// The quantity of a place. A new limit below the permits the place holds now refuses:
		// the town ends or moves a permit first.
		setCapacity := in.Capacity != nil || in.Unlimited != nil
		var capacity *int32
		if setCapacity {
			if capacity, err = placeCapacity(cur.Kind, in.Capacity, in.Unlimited, nil); err != nil {
				return err
			}
			if capacity != nil {
				held, err := q.CountActivePermitsOnUnit(ctx, pgtype.UUID{Bytes: id, Valid: true})
				if err != nil {
					return err
				}
				if held > int64(*capacity) {
					return &FieldError{Field: "capacity", Err: ErrInUse,
						Message: fmt.Sprintf("It holds %d active permits now. Use %d or more, or end a permit first.", held, held)}
				}
			}
		}
		var pos *int32
		if in.Position != nil {
			p := int32(*in.Position)
			pos = &p
		}
		if err := q.UpdateInventoryNode(ctx, gen.UpdateInventoryNodeParams{
			SetCapacity: setCapacity, Capacity: capacity,
			ID: id, Name: in.Name, Code: in.Code, Slug: in.Slug, Position: pos, Active: in.Active, SharesLocation: in.SharesLocation, Traits: traits,
			ClearGeom: in.ClearGeom, Geom: geom,
		}); err != nil {
			if in.Slug != nil {
				err = mapSlugViolation(err, "slug", *in.Slug)
			}
			if in.Code != nil {
				return mapCodeViolation(err, *in.Code)
			}
			return err
		}
		detail := map[string]any{"id": id, "name": in.Name, "code": in.Code, "slug": in.Slug, "position": in.Position, "active": in.Active,
			"traits": in.Traits, "parentId": in.ParentID, "clearGeom": in.ClearGeom, "geomChanged": geom != nil, "sharesLocation": in.SharesLocation}
		if setCapacity {
			detail["capacity"], detail["unlimited"] = capacity, capacity == nil
		}
		if err := audit(ctx, q, tid, actor, "inventory.node.update", detail); err != nil {
			return err
		}
		out, err = nodeWithCounts(ctx, q, id)
		return err
	})
	return out, err
}

// LinkPermitType makes a permit type sell a node and everything under it, from the place panel
// (issue #275), so the admin does not go to the permit builder. A type that sold no place
// starts to sell places: it then takes its quantity from them. A type with its own mapped
// area, and the mooring type, refuse: the admin changes those in the permit builder. A link
// that exists already is not an error.
func (s *Service) LinkPermitType(ctx context.Context, tid uuid.UUID, actor Actor, nodeID, typeID uuid.UUID) (Tree, error) {
	var out Tree
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		node, err := getNode(ctx, q, nodeID)
		if err != nil {
			return err
		}
		pt, err := q.GetPermitTypeForLink(ctx, typeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return invalid("permitTypeId", "Choose a permit.")
		}
		if err != nil {
			return err
		}
		switch pt.SpatialMode {
		case "inventory":
		case "none":
			if err := q.SetPermitTypeSellsPlaces(ctx, typeID); err != nil {
				return err
			}
		case "mooring":
			return invalid("permitTypeId", "The mooring permit sells moorings. It cannot sell this location.")
		default:
			return invalid("permitTypeId", fmt.Sprintf("%s has its own area on the map. Change it in the permit settings first.", pt.Name))
		}
		if err := q.LinkPermitTypeToNode(ctx, gen.LinkPermitTypeToNodeParams{TenantID: tid, PermitTypeID: typeID, NodeID: nodeID}); err != nil {
			return err
		}
		if err := audit(ctx, q, tid, actor, "inventory.node.link", map[string]any{
			"id": nodeID, "rootId": node.RootID, "name": node.Name, "permitTypeId": typeID, "permitTypeName": pt.Name,
			"startedSellingPlaces": pt.SpatialMode == "none",
		}); err != nil {
			return err
		}
		out, err = treeTx(ctx, q, node.RootID, true)
		return err
	})
	return out, err
}

// UnlinkPermitType makes a permit type stop selling a node. The permits it sold there stand.
// When it was the type's last node, the type sells no place any more: it becomes a permit
// with no location and no limit on its quantity, until the admin sets one. A link that does
// not exist is ErrNotFound.
func (s *Service) UnlinkPermitType(ctx context.Context, tid uuid.UUID, actor Actor, nodeID, typeID uuid.UUID) (Tree, error) {
	var out Tree
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		node, err := getNode(ctx, q, nodeID)
		if err != nil {
			return err
		}
		pt, err := q.GetPermitTypeForUnlink(ctx, typeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		n, err := q.UnlinkPermitTypeFromNode(ctx, gen.UnlinkPermitTypeFromNodeParams{PermitTypeID: typeID, NodeID: nodeID})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		left, err := q.PermitTypeHasInventoryLinks(ctx, typeID)
		if err != nil {
			return err
		}
		if !left {
			if err := q.SetPermitTypeSellsNoPlaces(ctx, typeID); err != nil {
				return err
			}
		}
		if err := audit(ctx, q, tid, actor, "inventory.node.unlink", map[string]any{
			"id": nodeID, "rootId": node.RootID, "name": node.Name, "permitTypeId": typeID, "permitTypeName": pt.Name,
			"stoppedSellingPlaces": !left,
		}); err != nil {
			return err
		}
		out, err = treeTx(ctx, q, node.RootID, true)
		return err
	})
	return out, err
}

// DeleteNode soft-deletes a node and its subtree. It refuses (ErrInUse) when a permit or an
// application names a unit in it, or an active permit type links to a node in it.
func (s *Service) DeleteNode(ctx context.Context, tid uuid.UUID, actor Actor, id uuid.UUID) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		cur, err := lockNode(ctx, q, id)
		if err != nil {
			return err
		}
		// Lock the subtree rows before the in-use check: a grant that is adding a permit on
		// one of these units holds a key-share lock through its foreign key, so this waits
		// for it, and the check below then sees its permit.
		if _, err := q.LockInventorySubtree(ctx, id); err != nil {
			return err
		}
		used, err := q.InventorySubtreeInUse(ctx, id)
		if err != nil {
			return err
		}
		if used {
			return ErrInUse
		}
		n, err := q.DeleteInventorySubtree(ctx, id)
		if pgerr.IsForeignKeyViolation(err) {
			return ErrInUse // a reference the check above does not know about
		}
		if err != nil {
			return err
		}
		detail := map[string]any{"id": id, "name": cur.Name, "nodes": n}
		if cur.ParentID.Valid {
			detail["rootId"] = cur.RootID
		}
		return audit(ctx, q, tid, actor, "inventory.node.delete", detail)
	})
}

// RestoreNode restores a soft-deleted node and any descendants deleted alongside it, optionally
// updating its name, code (units only), or slug (roots only). Ancestor archival, invalid input,
// or active code/slug conflicts return *FieldError (→ 400).
func (s *Service) RestoreNode(ctx context.Context, tid uuid.UUID, actor Actor, id uuid.UUID, newName, newCode, newSlug *string) (Node, error) {
	if newName != nil {
		n, err := cleanName("name", *newName)
		if err != nil {
			return Node{}, err
		}
		newName = &n
	}
	if newCode != nil {
		c, err := cleanCode(*newCode)
		if err != nil {
			return Node{}, err
		}
		newCode = &c
	}
	if newSlug != nil {
		sl, err := cleanSlug("slug", *newSlug)
		if err != nil {
			return Node{}, err
		}
		newSlug = &sl
	}

	var out Node
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var cur gen.GetInventoryNodeForRestoreRow
		var locked bool
		for range maxLockRetries {
			info, err := q.GetArchivedInventoryNodeRootInfo(ctx, id)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			if !info.ParentID.Valid {
				if err := q.LockInventoryRootOrder(ctx, tid); err != nil {
					return err
				}
			}
			if _, err := q.LockInventoryRootForRestore(ctx, info.RootID); errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			} else if err != nil {
				return err
			}
			again, err := q.GetInventoryNodeForRestore(ctx, id)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			if again.RootID == info.RootID {
				cur = again
				locked = true
				break
			}
		}
		if !locked {
			return errors.New("inventory: the tree kept changing; try again")
		}

		ancestor, err := q.InventoryHasArchivedAncestor(ctx, id)
		if err != nil {
			return err
		}
		if ancestor != "" {
			return invalid("parentId", fmt.Sprintf("Restore %s first.", ancestor))
		}
		if newSlug != nil && cur.ParentID.Valid {
			return invalid("slug", "Only a top-level location has a link.")
		}
		if newCode != nil && cur.Kind != KindUnit {
			return invalid("code", "Only spots carry a code.")
		}

		sub, err := q.ListInventorySubtreeForRestore(ctx, gen.ListInventorySubtreeForRestoreParams{
			NodeID: id,
			Since:  cur.RemovedAt,
		})
		if err != nil {
			return err
		}

		effectiveSlug := cur.Slug
		if newSlug != nil {
			effectiveSlug = *newSlug
		}
		if !cur.ParentID.Valid && effectiveSlug != "" {
			if _, err := q.InventorySlugTaken(ctx, gen.InventorySlugTakenParams{Slug: effectiveSlug, Self: id}); err == nil {
				return invalid("slug", fmt.Sprintf("An active location already uses the link %q. Enter a new link to restore this one.", effectiveSlug))
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}

		effectiveCode := cur.Code
		if newCode != nil {
			effectiveCode = *newCode
		}
		if cur.Kind == KindUnit && effectiveCode != "" {
			if _, err := q.FirstInventoryCodeTaken(ctx, gen.FirstInventoryCodeTakenParams{Codes: []string{effectiveCode}, Self: id}); err == nil {
				return invalid("code", fmt.Sprintf("An active spot already uses the code %q. Enter a new code to restore this one.", effectiveCode))
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}

		var descCodes []string
		descCodeToName := map[string]string{}
		for _, n := range sub {
			if n.ID == id || n.Kind != KindUnit || n.Code == "" {
				continue
			}
			descCodes = append(descCodes, n.Code)
			descCodeToName[n.Code] = n.Name
		}
		if len(descCodes) > 0 {
			if taken, err := q.FirstInventoryCodeTaken(ctx, gen.FirstInventoryCodeTakenParams{Codes: descCodes, Self: id}); err == nil {
				return invalid("", fmt.Sprintf("Cannot restore %s because spot %s uses code %q, which is already used by an active spot.", cur.Name, descCodeToName[taken.Code], taken.Code))
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}

		if err := q.RestoreInventoryNode(ctx, gen.RestoreInventoryNodeParams{
			ID:   id,
			Name: newName,
			Code: newCode,
			Slug: newSlug,
		}); err != nil {
			if pgerr.IsConstraint(err, slugIndex) {
				return invalid("slug", fmt.Sprintf("An active location already uses the link %q. Enter a new link to restore this one.", effectiveSlug))
			}
			if pgerr.IsConstraint(err, codeIndex) {
				return invalid("code", fmt.Sprintf("An active spot already uses the code %q. Enter a new code to restore this one.", effectiveCode))
			}
			return err
		}
		descCount, err := q.RestoreInventoryDescendants(ctx, gen.RestoreInventoryDescendantsParams{
			NodeID: id,
			Since:  cur.RemovedAt,
		})
		if err != nil {
			if pgerr.IsConstraint(err, codeIndex) {
				return invalid("", fmt.Sprintf("Cannot restore %s because one of its spots uses a code already used by an active spot.", cur.Name))
			}
			return err
		}

		effectiveName := cur.Name
		if newName != nil {
			effectiveName = *newName
		}
		if err := audit(ctx, q, tid, actor, "inventory.node.restore", map[string]any{
			"id":     id,
			"rootId": cur.RootID,
			"name":   effectiveName,
			"code":   effectiveCode,
			"slug":   effectiveSlug,
			"nodes":  1 + descCount,
		}); err != nil {
			return err
		}
		out, err = nodeWithCounts(ctx, q, id)
		return err
	})
	return out, err
}

// SaveTraitDefs replaces a root's trait schema. Keys are lowercase letters, digits and "_".
// Removing a key that a unit still carries refuses with ErrTraitInUse; a schema that an
// existing unit value does not fit refuses with a 400 that names the unit and the trait.
func (s *Service) SaveTraitDefs(ctx context.Context, tid uuid.UUID, actor Actor, rootID uuid.UUID, defs []TraitDefInput) (Tree, error) {
	seen, err := cleanTraitDefs(defs, true)
	if err != nil {
		return Tree{}, err
	}
	var out Tree
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if err := lockRoots(ctx, q, rootID); err != nil {
			return err // ErrNotFound: not a root here
		}
		old, err := loadTraitDefs(ctx, q, &rootID)
		if err != nil {
			return err
		}
		for _, o := range old {
			if seen[o.Key] {
				continue
			}
			inUse, err := q.InventoryTraitKeyInUse(ctx, gen.InventoryTraitKeyInUseParams{RootID: rootID, Key: o.Key})
			if err != nil {
				return err
			}
			if inUse {
				return &FieldError{Field: "traitDefs", Err: ErrTraitInUse,
					Message: fmt.Sprintf("Spots still use the trait %q. Clear it from them first.", o.Label)}
			}
		}
		next := make([]TraitDef, 0, len(defs))
		for i, d := range defs {
			next = append(next, TraitDef{RootID: rootID, Key: d.Key, Label: d.Label, FieldType: d.FieldType, Options: nonNil(d.Options), Position: i})
		}
		// The units' values must still fit (a changed type or a dropped choice).
		sub, err := q.ListInventorySubtree(ctx, rootID)
		if err != nil {
			return err
		}
		for _, n := range sub {
			if msg := traitMismatch(n.Name, next, decodeTraits(n.Traits)); msg != "" {
				return invalid("traitDefs", msg+" Change it first.")
			}
		}
		if err := writeTraitDefs(ctx, q, tid, rootID, next); err != nil {
			return err
		}
		if err := audit(ctx, q, tid, actor, "inventory.traits.save", map[string]any{"rootId": rootID, "traitDefs": defs}); err != nil {
			return err
		}
		out, err = treeTx(ctx, q, rootID, true)
		return err
	})
	return out, err
}

// cleanTraitDefs trims and checks trait definitions in place (keys are lowercase letters,
// digits and "_"; with requireChoices, a select has at least one choice) and returns the set
// of keys.
func cleanTraitDefs(defs []TraitDefInput, requireChoices bool) (map[string]bool, error) {
	seen := map[string]bool{}
	for i := range defs {
		d := &defs[i]
		d.Key, d.Label = strings.TrimSpace(d.Key), strings.TrimSpace(d.Label)
		switch {
		case !traitKeyRe.MatchString(d.Key):
			return nil, invalid("traitDefs", fmt.Sprintf("The key %q must use lowercase letters, digits and \"_\" only.", d.Key))
		case seen[d.Key]:
			return nil, invalid("traitDefs", fmt.Sprintf("The key %q is used twice.", d.Key))
		case d.Label == "":
			return nil, invalid("traitDefs", fmt.Sprintf("Enter a label for the trait %q.", d.Key))
		case utf8.RuneCountInString(d.Label) > MaxNameLen:
			return nil, invalid("traitDefs", fmt.Sprintf("Use a label of %d characters or fewer.", MaxNameLen))
		case !slices.Contains([]string{"text", "number", "select", "boolean"}, d.FieldType):
			return nil, invalid("traitDefs", fmt.Sprintf("Choose a type for the trait %q.", d.Label))
		case requireChoices && d.FieldType == "select" && len(d.Options) == 0:
			return nil, invalid("traitDefs", fmt.Sprintf("Add at least one choice for the trait %q.", d.Label))
		}
		seen[d.Key] = true
		if d.FieldType != "select" {
			d.Options = nil
		}
	}
	return seen, nil
}

// writeTraitDefs replaces a root's trait definitions with defs, in order.
func writeTraitDefs(ctx context.Context, q *gen.Queries, tid, rootID uuid.UUID, defs []TraitDef) error {
	if err := q.DeleteInventoryTraitDefs(ctx, rootID); err != nil {
		return err
	}
	for i, d := range defs {
		opts, _ := json.Marshal(nonNil(d.Options))
		if err := q.InsertInventoryTraitDef(ctx, gen.InsertInventoryTraitDefParams{
			TenantID: tid, RootID: rootID, Key: d.Key, Label: d.Label, FieldType: d.FieldType, Options: opts, Position: int32(i),
		}); err != nil {
			return err
		}
	}
	return nil
}

// --- locking -------------------------------------------------------------------------

// lockRoots takes the row lock on each root, in uuid order so that two transactions that lock
// the same two roots cannot deadlock. A missing root gives ErrNotFound.
func lockRoots(ctx context.Context, q *gen.Queries, roots ...uuid.UUID) error {
	ids := slices.Clone(roots)
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	ids = slices.Compact(ids)
	for _, id := range ids {
		if _, err := q.LockInventoryRoot(ctx, id); errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
	}
	return nil
}

// lockRootOrderIfRoot takes the municipality's root-order lock when the node is a root. A
// root never stops being a root (roots cannot move), so the unlocked read is safe. It runs
// before any root row lock.
func lockRootOrderIfRoot(ctx context.Context, q *gen.Queries, tid, id uuid.UUID) error {
	n, err := getNode(ctx, q, id)
	if err != nil {
		return err
	}
	if n.ParentID.Valid {
		return nil
	}
	return q.LockInventoryRootOrder(ctx, tid)
}

// lockNode locks the tree that holds a node, then reads the node again. A concurrent move to
// another tree can change the root between the read and the lock; then it tries again.
//
// The retry loops here and in lockForUpdate keep the locks they already hold, so a retry can
// lock a second root out of uuid order. That is acceptable: it needs a move to another tree
// to land between the read and the lock, which is rare, and if two transactions then wait on
// each other, Postgres detects the deadlock and fails one of them (the caller sees an error
// and can try again). After maxLockRetries failed tries the call returns an error.
func lockNode(ctx context.Context, q *gen.Queries, id uuid.UUID) (gen.GetInventoryNodeRow, error) {
	for range maxLockRetries {
		n, err := getNode(ctx, q, id)
		if err != nil {
			return n, err
		}
		if err := lockRoots(ctx, q, n.RootID); err != nil {
			return n, err
		}
		again, err := getNode(ctx, q, id)
		if err != nil || again.RootID == n.RootID {
			return again, err
		}
	}
	return gen.GetInventoryNodeRow{}, errors.New("inventory: the tree kept changing; try again")
}

// lockParent locks the tree of a new node's parent. The parent must exist and be a group.
func lockParent(ctx context.Context, q *gen.Queries, id uuid.UUID) (gen.GetInventoryNodeRow, error) {
	p, err := lockNode(ctx, q, id)
	if errors.Is(err, ErrNotFound) {
		return p, invalid("parentId", "The parent location does not exist.")
	}
	if err != nil {
		return p, err
	}
	if p.Kind != KindGroup {
		return p, invalid("parentId", "A spot cannot contain other spots or locations.")
	}
	return p, nil
}

// lockForUpdate locks the node's tree, and for a move also the new parent's tree, then reads
// both again. np is nil when the update is not a move (no parent given, or the same parent).
func lockForUpdate(ctx context.Context, q *gen.Queries, id uuid.UUID, newParent *uuid.UUID) (gen.GetInventoryNodeRow, *gen.GetInventoryNodeRow, error) {
	if newParent == nil {
		cur, err := lockNode(ctx, q, id)
		return cur, nil, err
	}
	for range maxLockRetries {
		cur, err := getNode(ctx, q, id)
		if err != nil {
			return cur, nil, err
		}
		np, err := getNode(ctx, q, *newParent)
		if errors.Is(err, ErrNotFound) {
			return cur, nil, invalid("parentId", "The new parent location does not exist.")
		}
		if err != nil {
			return cur, nil, err
		}
		if err := lockRoots(ctx, q, cur.RootID, np.RootID); err != nil {
			return cur, nil, err
		}
		cur2, err := getNode(ctx, q, id)
		if err != nil {
			return cur2, nil, err
		}
		np2, err := getNode(ctx, q, *newParent)
		if errors.Is(err, ErrNotFound) {
			return cur2, nil, invalid("parentId", "The new parent location does not exist.")
		}
		if err != nil {
			return cur2, nil, err
		}
		if cur2.RootID != cur.RootID || np2.RootID != np.RootID {
			continue // a concurrent move changed a tree; lock again
		}
		if cur2.ParentID.Valid && uuid.UUID(cur2.ParentID.Bytes) == np2.ID {
			return cur2, nil, nil // already there: not a move
		}
		return cur2, &np2, nil
	}
	return gen.GetInventoryNodeRow{}, nil, errors.New("inventory: the tree kept changing; try again")
}

func getNode(ctx context.Context, q *gen.Queries, id uuid.UUID) (gen.GetInventoryNodeRow, error) {
	n, err := q.GetInventoryNode(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return n, ErrNotFound
	}
	return n, err
}

// --- validation ----------------------------------------------------------------------

// cleanName trims a name and refuses one that is blank or too long.
func cleanName(field, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", invalid(field, "Enter a name.")
	}
	if utf8.RuneCountInString(s) > MaxNameLen {
		return "", invalid(field, fmt.Sprintf("Use a name of %d characters or fewer.", MaxNameLen))
	}
	return s, nil
}

// checkTraits validates trait values against a root's schema and returns them as JSON.
func checkTraits(ctx context.Context, q *gen.Queries, rootID uuid.UUID, values map[string]any) ([]byte, error) {
	defs, err := loadTraitDefs(ctx, q, &rootID)
	if err != nil {
		return nil, err
	}
	if err := validateTraits(defs, values); err != nil {
		return nil, err
	}
	if values == nil {
		values = map[string]any{}
	}
	return json.Marshal(values)
}

// The ways a trait value can fail its definition.
const (
	traitOK = iota
	traitNotChoice
	traitNotNumber
	traitNotBool
	traitNotText
	traitTooLong
)

// traitProblem checks one value against its definition. An empty value is always fine (no
// trait is required).
func traitProblem(d TraitDef, v any) int {
	if v == nil {
		return traitOK
	}
	if s, ok := v.(string); ok && s == "" {
		return traitOK
	}
	if d.FieldType == "text" {
		s, ok := v.(string)
		switch {
		case !ok:
			return traitNotText
		case utf8.RuneCountInString(s) > MaxTraitText:
			return traitTooLong
		}
		return traitOK
	}
	if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
		switch d.FieldType {
		case "select":
			if !slices.Contains(d.Options, s) {
				return traitNotChoice
			}
			return traitOK
		case "number":
			return traitNotNumber
		default:
			return traitNotBool
		}
	}
	err := fields.ValidateFieldValues([]fields.FieldDef{{ID: d.Key, Type: d.FieldType, Options: d.Options}}, map[string]any{d.Key: v})
	if err == nil {
		return traitOK
	}
	switch d.FieldType {
	case "select":
		return traitNotChoice
	case "number":
		return traitNotNumber
	default:
		return traitNotBool
	}
}

// validateTraits refuses an unknown key or a value that does not fit its trait.
func validateTraits(defs []TraitDef, values map[string]any) error {
	byKey := make(map[string]TraitDef, len(defs))
	for _, d := range defs {
		byKey[d.Key] = d
	}
	for _, k := range sortedKeys(values) {
		d, ok := byKey[k]
		if !ok {
			return invalid("traits", fmt.Sprintf("Unknown trait: %s.", k))
		}
		switch traitProblem(d, values[k]) {
		case traitNotChoice:
			return invalid("traits", fmt.Sprintf("%s must be one of: %s.", d.Label, strings.Join(d.Options, ", ")))
		case traitNotNumber:
			return invalid("traits", fmt.Sprintf("%s must be a number.", d.Label))
		case traitNotBool:
			return invalid("traits", fmt.Sprintf("%s must be yes or no.", d.Label))
		case traitNotText:
			return invalid("traits", fmt.Sprintf("%s must be text.", d.Label))
		case traitTooLong:
			return invalid("traits", fmt.Sprintf("%s can have at most %d characters.", d.Label, MaxTraitText))
		}
	}
	return nil
}

// traitMismatch says why a node's stored values do not fit a trait schema, naming the node
// and the trait ("Slot 3 has Level = \"top\", which is no longer a choice."). "" = they fit.
func traitMismatch(name string, defs []TraitDef, values map[string]any) string {
	byKey := make(map[string]TraitDef, len(defs))
	for _, d := range defs {
		byKey[d.Key] = d
	}
	for _, k := range sortedKeys(values) {
		d, ok := byKey[k]
		if !ok {
			return fmt.Sprintf("%s has a value for %q, which is not a trait there.", name, k)
		}
		val, _ := json.Marshal(values[k])
		why := ""
		switch traitProblem(d, values[k]) {
		case traitNotChoice:
			why = "which is no longer a choice"
		case traitNotNumber:
			why = "which is not a number"
		case traitNotBool:
			why = "which is not yes or no"
		case traitNotText:
			why = "which is not text"
		case traitTooLong:
			why = fmt.Sprintf("which is longer than %d characters", MaxTraitText)
		}
		if why != "" {
			return fmt.Sprintf("%s has %s = %s, %s.", name, d.Label, val, why)
		}
	}
	return ""
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// checkSubtreeTraits checks every node under nodeID against rootID's schema (a move to
// another tree). override, when set, replaces the values of nodeID itself.
func checkSubtreeTraits(ctx context.Context, q *gen.Queries, nodeID, rootID uuid.UUID, override *map[string]any) error {
	defs, err := loadTraitDefs(ctx, q, &rootID)
	if err != nil {
		return err
	}
	sub, err := q.ListInventorySubtree(ctx, nodeID)
	if err != nil {
		return err
	}
	for _, n := range sub {
		values := decodeTraits(n.Traits)
		if n.ID == nodeID && override != nil {
			values = *override
		}
		if msg := traitMismatch(n.Name, defs, values); msg != "" {
			return invalid("parentId", msg+" The traits must fit the new location first.")
		}
	}
	return nil
}

// checkGeom is the cheap first check: a GeoJSON Point, Polygon or MultiPolygon with
// coordinates. hasCRS reports an embedded crs member. normalizeGeom does the full check in
// the database.
func checkGeom(geojson string) (hasCRS bool, err error) {
	_, hasCRS, err = stripCRS84(geojson)
	if err != nil {
		return false, err
	}
	var g struct {
		Type        string          `json:"type"`
		Coordinates json.RawMessage `json:"coordinates"`
		CRS         json.RawMessage `json:"crs"`
	}
	if err := json.Unmarshal([]byte(geojson), &g); err != nil {
		return false, invalid("geom", "The shape is not valid GeoJSON.")
	}
	var coords []any
	if !slices.Contains([]string{"Point", "Polygon", "MultiPolygon"}, g.Type) ||
		json.Unmarshal(g.Coordinates, &coords) != nil || len(coords) == 0 {
		return false, invalid("geom", "The shape must be a point or a polygon.")
	}
	return hasCRS, nil
}

// crs84Names are the OGC names for lng/lat on WGS 84, which is EPSG:4326 in lng/lat order.
var crs84Names = []string{"urn:ogc:def:crs:OGC:1.3:CRS84", "urn:ogc:def:crs:OGC::CRS84", "OGC:CRS84"}

// stripCRS84 removes a crs member that names CRS84, because PostGIS does not know these names
// and would read the shape as SRID 0. hasCRS reports a crs member that is still present.
func stripCRS84(geojson string) (out string, hasCRS bool, err error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(geojson), &m); err != nil {
		return "", false, invalid("geom", "The shape is not valid GeoJSON.")
	}
	raw, ok := m["crs"]
	if !ok || string(raw) == "null" {
		return geojson, false, nil
	}
	var crs struct {
		Properties struct {
			Name string `json:"name"`
		} `json:"properties"`
	}
	_ = json.Unmarshal(raw, &crs)
	if !slices.Contains(crs84Names, strings.TrimSpace(crs.Properties.Name)) {
		return geojson, true, nil
	}
	delete(m, "crs")
	b, err := json.Marshal(m)
	if err != nil {
		return "", false, err
	}
	return string(b), false, nil
}

// normalizeGeom checks a shape in the database and returns it as GeoJSON in lng/lat (SRID
// 4326) to store. "" stays "". It must parse as a Point, Polygon or MultiPolygon, be valid
// (no self-crossing ring) and not empty, and lie within lng -180..180, lat -90..90. A shape
// in another SRID is reprojected, never relabeled. The check runs in a savepoint, so a shape
// that does not parse is refused without ending the transaction.
func normalizeGeom(ctx context.Context, q *gen.Queries, geojson string) (string, error) {
	if geojson == "" {
		return "", nil
	}
	hasCRS, err := checkGeom(geojson)
	if err != nil {
		return "", err
	}
	if geojson, _, err = stripCRS84(geojson); err != nil {
		return "", err
	}
	if err := q.SavepointGeomCheck(ctx); err != nil {
		return "", err
	}
	row, err := q.CheckGeoJSON(ctx, geojson)
	if err != nil {
		if pgerr.IsPgError(err) {
			if rb := q.RollbackGeomCheck(ctx); rb != nil {
				return "", rb
			}
			_ = q.ReleaseGeomCheck(ctx)
			return "", invalid("geom", "The shape could not be read. Draw it again.")
		}
		return "", err
	}
	if err := q.ReleaseGeomCheck(ctx); err != nil {
		return "", err
	}
	switch {
	case !slices.Contains([]string{"POINT", "POLYGON", "MULTIPOLYGON"}, row.GeomType):
		return "", invalid("geom", "The shape must be a point or a polygon.")
	case hasCRS && row.SourceSrid == 0:
		// PostGIS reads an unknown crs as SRID 0; storing it as lng/lat would relabel it.
		return "", invalid("geom", "The shape names a coordinate system that the map does not know. Export it in lng/lat (EPSG:4326).")
	case row.IsEmpty:
		return "", invalid("geom", "The shape is empty. Draw it again.")
	case !row.IsValid:
		return "", invalid("geom", "The shape is not valid: its edges cross or it has too few corners. Draw it again.")
	case row.Xmin < -180 || row.Xmax > 180 || row.Ymin < -90 || row.Ymax > 90:
		return "", invalid("geom", "The shape is outside the map (longitude -180 to 180, latitude -90 to 90).")
	}
	return row.Geojson4326, nil
}

// --- helpers -------------------------------------------------------------------------

// pick reads the given nodes of one root with their counts, in the order of ids.
func pick(ctx context.Context, q *gen.Queries, rootID uuid.UUID, ids []uuid.UUID) ([]Node, error) {
	nodes, err := loadNodes(ctx, q, &rootID, true)
	if err != nil {
		return nil, err
	}
	RollUp(nodes)
	by := make(map[uuid.UUID]Node, len(nodes))
	for _, n := range nodes {
		by[n.ID] = n
	}
	out := make([]Node, 0, len(ids))
	for _, id := range ids {
		out = append(out, by[id])
	}
	return out, nil
}

func audit(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor Actor, action string, detail any) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	if err := q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
		TenantID: tid, ActorUserID: uuidArg(actor.UserID), ActorIdentityID: uuidArg(actor.IdentityID),
		ActorEmail: actor.Email, Action: action, Detail: b,
	}); err != nil {
		return err
	}
	return recordAudit(ctx, q, tid, actor, action, detail)
}

// recordAudit writes the feed row of an audited inventory change (feed.AuditKind:
// inventory.* → setup.inventory), in the same tx, so a site makes no second call.
func recordAudit(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor Actor, action string, detail any) error {
	return feed.Guard(ctx, q, action, func() error { return recordAuditRow(ctx, q, tid, actor, action, detail) })
}

// recordAuditRow is the body of recordAudit; recordAudit runs it inside a feed savepoint.
func recordAuditRow(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor Actor, action string, detail any) error {
	kind, ok := feed.AuditKind(action)
	if !ok {
		return nil
	}
	id, err := feed.MemberHere(ctx, q, actor.UserID)
	if err != nil {
		return err
	}
	name, err := feed.Name(ctx, q, id, feed.CtxName(ctx, feed.Or(actor.Email, "Staff")))
	if err != nil {
		return err
	}
	d, _ := detail.(map[string]any)
	fd := map[string]any{"action": action}
	maps.Copy(fd, d)
	return feed.Record(ctx, q, tid, feed.Event{
		Kind: kind, ActorKind: feed.ActorStaff, ActorUserID: id, ActorIdentityID: actor.IdentityID, ActorName: name,
		Summary: name + " " + inventorySentence(action, d), Link: inventoryLink(d), Detail: fd,
	})
}

// inventorySentence is the rest of the sentence of an audited inventory change. Pure.
func inventorySentence(action string, d map[string]any) string {
	str := func(k string) string {
		if s, ok := d[k].(string); ok {
			return s
		}
		return ""
	}
	name := str("name")
	if name != "" {
		name = " " + name
	}
	switch action {
	case "inventory.root.create":
		return "created the location" + name
	case "inventory.node.create":
		return "added" + feed.Or(name, " a location or a spot")
	case "inventory.node.bulk":
		return "added spots to a location"
	case "inventory.node.duplicate":
		return "copied" + feed.Or(name, " a location")
	case "inventory.node.update":
		return "changed" + feed.Or(name, " a location or a spot")
	case "inventory.node.link":
		return "started to sell" + feed.Or(name, " a location") + feed.Or(" with the permit "+str("permitTypeName"), "")
	case "inventory.node.unlink":
		return "stopped selling" + feed.Or(name, " a location") + feed.Or(" with the permit "+str("permitTypeName"), "")
	case "inventory.node.delete":
		return "deleted" + feed.Or(name, " a location or a spot")
	case "inventory.node.restore":
		return "restored" + feed.Or(name, " a location or a spot")
	case "inventory.traits.save":
		return "changed the traits of a location"
	case "inventory.import":
		return "imported spots into the location" + feed.Or(" "+str("rootName"), "")
	}
	return strings.ReplaceAll(action, ".", " ")
}

// inventoryLink opens the tree the change is in, when the detail names it.
func inventoryLink(d map[string]any) string {
	for _, k := range []string{"rootId"} {
		switch v := d[k].(type) {
		case uuid.UUID:
			return "/admin/inventory/" + v.String()
		case string:
			if v != "" {
				return "/admin/inventory/" + v
			}
		}
	}
	return "/admin/inventory"
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
