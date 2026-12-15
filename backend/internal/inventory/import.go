package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

// The spreadsheet import: the web parses the town's sheet and sends only the place columns.
// One request loads (or reloads) one tree, all or nothing.

const (
	// MaxImportUnits is the most units one import carries.
	MaxImportUnits = 5000
	// maxRowErrors is the most row problems one refusal lists.
	maxRowErrors = 100
)

// ImportUnit is one unit of an import. The code finds the unit in the municipality.
type ImportUnit struct {
	Code   string
	Group  string // the group under the root; "" = none
	Traits map[string]any
	Point  []float64 // [lng, lat]; nil = no point
}

// ImportInput is one import: exactly one of RootID (an existing tree) and RootName (a new tree).
type ImportInput struct {
	RootID    *uuid.UUID
	RootName  string
	RootSlug  string // with RootName only; "" = derive from the name
	TraitDefs []TraitDefInput
	Units     []ImportUnit
}

// ImportResult says what an import did.
type ImportResult struct {
	RootID        uuid.UUID
	Created       int
	Updated       int
	GroupsCreated int
}

// RowError is a problem with one unit of the request. Index is its place in Units (from 0).
type RowError struct {
	Index   int
	Code    string
	Field   string // code | group | traits | point
	Message string
}

// ImportError refuses an import because of row problems. Rows holds at most maxRowErrors;
// Total counts them all. Nothing is written. It wraps ErrInvalid (a 400).
type ImportError struct {
	Total int
	Rows  []RowError
}

func (e *ImportError) Error() string {
	if e.Total == 1 {
		return "1 unit has a problem. Nothing was imported."
	}
	return fmt.Sprintf("%d units have problems. Nothing was imported.", e.Total)
}

func (e *ImportError) Unwrap() error { return ErrInvalid }

func (e *ImportError) add(i int, code, field, msg string) {
	e.Total++
	if len(e.Rows) < maxRowErrors {
		e.Rows = append(e.Rows, RowError{Index: i, Code: code, Field: field, Message: msg})
	}
}

// importRow is one unit after the checks that need no database.
type importRow struct {
	code   string
	group  string
	traits map[string]any // the non-empty values only
	geom   string         // a GeoJSON Point, or ""
	bad    bool           // a check already failed
}

// Import loads units into one tree in one transaction. It creates the root when RootName is
// given, merges the trait definitions into the root's schema (a new key is added, an existing
// key keeps its type, new choices are appended), finds or creates each group by name under the
// root, and finds each unit by its code: a new code creates a unit (name = code) last in its
// group; a code under this root updates the unit's traits (the file's non-empty values win),
// its point (when given) and its group (when given and different). A code under another root,
// a code twice in the request, or a value that does not fit refuses the whole import with an
// *ImportError; nothing is written.
func (s *Service) Import(ctx context.Context, tid uuid.UUID, actor Actor, in ImportInput) (ImportResult, error) {
	rootName := strings.TrimSpace(in.RootName)
	switch {
	case in.RootID != nil && rootName != "":
		return ImportResult{}, invalid("rootId", "Choose a location that exists or name a new one, not both.")
	case in.RootID == nil && rootName == "":
		return ImportResult{}, invalid("rootId", "Choose a location or name a new one.")
	case len(in.Units) == 0:
		return ImportResult{}, invalid("units", "The file has no spots to import.")
	case len(in.Units) > MaxImportUnits:
		return ImportResult{}, invalid("units", fmt.Sprintf("Import at most %d spots at a time. This file has %d.", MaxImportUnits, len(in.Units)))
	}
	if rootName != "" {
		var err error
		if rootName, err = cleanName("rootName", rootName); err != nil {
			return ImportResult{}, err
		}
	}
	rootSlugIn, err := optionalSlug("rootSlug", in.RootSlug)
	if err != nil {
		return ImportResult{}, err
	}
	if rootSlugIn != "" && in.RootID != nil {
		return ImportResult{}, invalid("rootSlug", "Give a link only for a new location.")
	}
	if _, err := cleanTraitDefs(in.TraitDefs, false); err != nil {
		return ImportResult{}, err
	}
	rows, rowErrs := checkImportRows(in.Units)
	if rowErrs.Total > 0 {
		return ImportResult{}, rowErrs // the cheap problems first: no lock, no write
	}

	var res ImportResult
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rootID, rootLabel, newSlug, err := importRoot(ctx, q, tid, in.RootID, rootName, rootSlugIn)
		if err != nil {
			return err
		}
		res.RootID = rootID
		defs, added, err := mergeTraitDefs(ctx, q, tid, rootID, in.TraitDefs)
		if err != nil {
			return err
		}

		// The tree as it is: the groups right under the root, the last position under each
		// parent, and every node.
		sub, err := q.ListInventorySubtree(ctx, rootID)
		if err != nil {
			return err
		}
		type group struct {
			id     uuid.UUID
			active bool
		}
		groups := map[string]group{}
		maxPos := map[uuid.UUID]int32{}
		nodes := make(map[uuid.UUID]gen.ListInventorySubtreeRow, len(sub))
		for _, n := range sub {
			nodes[n.ID] = n
			if !n.ParentID.Valid {
				continue
			}
			parent := uuid.UUID(n.ParentID.Bytes)
			if p, ok := maxPos[parent]; !ok || n.Position > p {
				maxPos[parent] = n.Position
			}
			if parent == rootID && n.Kind == KindGroup {
				// Two groups with one name: the first active one wins, else the first one.
				if g, seen := groups[n.Name]; !seen || (!g.active && n.Active) {
					groups[n.Name] = group{id: n.ID, active: n.Active}
				}
			}
		}
		nextPos := func(parent uuid.UUID) int32 {
			p, ok := maxPos[parent]
			if !ok {
				p = -1
			}
			maxPos[parent] = p + 1
			return p + 1
		}

		codes := make([]string, 0, len(rows))
		for _, r := range rows {
			if r.code != "" {
				codes = append(codes, r.code)
			}
		}
		found, err := q.ListInventoryNodesByCodes(ctx, codes)
		if err != nil {
			return err
		}
		byCode := make(map[string]gen.ListInventoryNodesByCodesRow, len(found))
		for _, f := range found {
			byCode[f.Code] = f
		}

		// The checks that need the tree: codes under another root, and trait values.
		existing := make([]*gen.ListInventorySubtreeRow, len(rows))
		merged := make([]map[string]any, len(rows))
		for i, r := range rows {
			if r.code == "" {
				continue
			}
			f, ok := byCode[r.code]
			if ok && (f.RootID != rootID || f.Kind != KindUnit) {
				holder := ""
				if len(rowErrs.Rows) < maxRowErrors {
					if holder, err = nodeLabel(ctx, q, f.ID); err != nil {
						return err
					}
				}
				rowErrs.add(i, r.code, "code", codeTaken(r.code, holder).Error()+" It is in another inventory.")
				continue
			}
			values := map[string]any{}
			if ok {
				n := nodes[f.ID]
				existing[i] = &n
				values = decodeTraits(n.Traits)
			}
			// A retired group sells nothing: no new unit goes in, and no unit moves in.
			if g, named := groups[r.group]; r.group != "" && named && !g.active &&
				(existing[i] == nil || uuid.UUID(existing[i].ParentID.Bytes) != g.id) {
				rowErrs.add(i, r.code, "group", fmt.Sprintf("%s is retired. Restore it or use another group name.", r.group))
				continue
			}
			maps.Copy(values, r.traits)
			if err := validateTraits(defs, values); err != nil {
				rowErrs.add(i, r.code, "traits", err.Error())
				continue
			}
			merged[i] = values
		}
		if rowErrs.Total > 0 {
			return rowErrs
		}

		// The groups: found by name, else created last under the root, in file order.
		groupID := func(name string) (uuid.UUID, error) {
			if g, ok := groups[name]; ok {
				return g.id, nil
			}
			id := uuid.New()
			if err := q.InsertInventoryNode(ctx, gen.InsertInventoryNodeParams{
				ID: id, TenantID: tid, ParentID: pgtype.UUID{Bytes: rootID, Valid: true}, RootID: rootID,
				Path: []uuid.UUID{rootID, id}, Kind: KindGroup, Name: name, Position: nextPos(rootID),
				Active: true, Traits: []byte("{}"), Capacity: one(),
			}); err != nil {
				return uuid.Nil, err
			}
			groups[name] = group{id: id, active: true}
			res.GroupsCreated++
			return id, nil
		}

		var ins gen.InsertInventoryUnitsParams
		ins.TenantID = tid
		var upd gen.UpdateInventoryUnitsParams
		for i, r := range rows {
			traits, err := json.Marshal(merged[i])
			if err != nil {
				return err
			}
			parent := rootID
			if r.group != "" {
				if parent, err = groupID(r.group); err != nil {
					return err
				}
			}
			if cur := existing[i]; cur != nil {
				pos := int32(-1)
				curParent := uuid.UUID(cur.ParentID.Bytes)
				if r.group == "" || parent == curParent {
					parent = curParent // no group named, or already there: it stays
				} else {
					pos = nextPos(parent)
				}
				upd.Ids = append(upd.Ids, cur.ID)
				upd.ParentIds = append(upd.ParentIds, parent)
				upd.Positions = append(upd.Positions, pos)
				upd.Geoms = append(upd.Geoms, r.geom)
				upd.Traits = append(upd.Traits, string(traits))
				continue
			}
			ins.Ids = append(ins.Ids, uuid.New())
			ins.ParentIds = append(ins.ParentIds, parent)
			ins.Codes = append(ins.Codes, r.code)
			ins.Positions = append(ins.Positions, nextPos(parent))
			ins.Geoms = append(ins.Geoms, r.geom)
			ins.Traits = append(ins.Traits, string(traits))
		}
		if len(ins.Ids) > 0 {
			n, err := q.InsertInventoryUnits(ctx, ins)
			if pgerr.IsConstraint(err, codeIndex) {
				// Another change took one of the new codes after the check above.
				return &FieldError{Field: "code", Err: ErrCodeTaken,
					Message: "Another change used one of these codes at the same time. Import the file again."}
			}
			if err != nil {
				return err
			}
			if int(n) != len(ins.Ids) {
				return fmt.Errorf("inventory import: inserted %d of %d units", n, len(ins.Ids))
			}
		}
		if len(upd.Ids) > 0 {
			n, err := q.UpdateInventoryUnits(ctx, upd)
			if err != nil {
				return err
			}
			if int(n) != len(upd.Ids) {
				return fmt.Errorf("inventory import: updated %d of %d units", n, len(upd.Ids))
			}
		}
		res.Created, res.Updated = len(ins.Ids), len(upd.Ids)
		return audit(ctx, q, tid, actor, "inventory.import", map[string]any{
			"rootId": rootID, "rootName": rootLabel, "newRoot": in.RootID == nil, "rootSlug": newSlug, "created": res.Created, "updated": res.Updated,
			"groupsCreated": res.GroupsCreated, "traitDefsAdded": added,
		})
	})
	if err != nil {
		return ImportResult{}, err
	}
	return res, nil
}

// checkImportRows runs the checks that need no database: the code (present, short enough,
// once in the request), the group name and the point. It keeps only non-empty trait values
// (strings are trimmed).
func checkImportRows(units []ImportUnit) ([]importRow, *ImportError) {
	errs := &ImportError{}
	rows := make([]importRow, len(units))
	seen := make(map[string]int, len(units))
	for i, u := range units {
		r := &rows[i]
		code, err := cleanCode(u.Code)
		switch {
		case err != nil:
			errs.add(i, strings.TrimSpace(u.Code), "code", err.Error())
			r.bad = true
		case code == "":
			errs.add(i, "", "code", "Enter a code for this unit.")
			r.bad = true
		default:
			if first, dup := seen[code]; dup {
				errs.add(i, code, "code", fmt.Sprintf("Code %s is on more than one unit in the file (also unit %d).", code, first+1))
				r.bad = true
			} else {
				seen[code] = i
			}
		}
		if g := strings.TrimSpace(u.Group); g != "" {
			if g, err = cleanName("group", g); err != nil {
				errs.add(i, code, "group", "Group: "+err.Error())
				r.bad = true
			}
			r.group = g
		}
		if u.Point != nil {
			if r.geom, err = pointGeoJSON(u.Point); err != nil {
				errs.add(i, code, "point", err.Error())
				r.bad = true
			}
		}
		r.traits = map[string]any{}
		for k, v := range u.Traits {
			if s, ok := v.(string); ok {
				v = strings.TrimSpace(s)
			}
			if v == nil || v == "" {
				continue
			}
			r.traits[k] = v
		}
		if !r.bad {
			r.code = code
		}
	}
	return rows, errs
}

// pointGeoJSON checks a [lng, lat] point and writes it as a GeoJSON Point. A point with finite
// coordinates inside the map is always a valid, non-empty shape, so this is the same check
// that normalizeGeom (CheckGeoJSON) makes for a point, without a database round trip for each
// of up to 5000 units.
func pointGeoJSON(p []float64) (string, error) {
	if len(p) != 2 {
		return "", invalid("point", "Give the point as [longitude, latitude].")
	}
	lng, lat := p[0], p[1]
	if math.IsNaN(lng) || math.IsNaN(lat) || math.IsInf(lng, 0) || math.IsInf(lat, 0) ||
		lng < -180 || lng > 180 || lat < -90 || lat > 90 {
		return "", invalid("point", "The point is outside the map (longitude -180 to 180, latitude -90 to 90).")
	}
	return `{"type":"Point","coordinates":[` + strconv.FormatFloat(lng, 'f', -1, 64) + "," +
		strconv.FormatFloat(lat, 'f', -1, 64) + "]}", nil
}

// importRoot locks the existing root and returns its name (the slug is "" then), or creates
// the new root last among the roots (under the root-order lock) and returns its name and slug.
func importRoot(ctx context.Context, q *gen.Queries, tid uuid.UUID, rootID *uuid.UUID, name, slugIn string) (uuid.UUID, string, string, error) {
	if rootID != nil {
		if err := lockRoots(ctx, q, *rootID); errors.Is(err, ErrNotFound) {
			return uuid.Nil, "", "", invalid("rootId", "That location does not exist.")
		} else if err != nil {
			return uuid.Nil, "", "", err
		}
		root, err := getNode(ctx, q, *rootID)
		return *rootID, root.Name, "", err
	}
	if err := q.LockInventoryRootOrder(ctx, tid); err != nil {
		return uuid.Nil, "", "", err
	}
	sl, err := rootSlug(ctx, q, "rootSlug", slugIn, name)
	if err != nil {
		return uuid.Nil, "", "", err
	}
	pos, err := q.MaxInventoryChildPosition(ctx, pgtype.UUID{})
	if err != nil {
		return uuid.Nil, "", "", err
	}
	id := uuid.New()
	err = q.InsertInventoryNode(ctx, gen.InsertInventoryNodeParams{
		ID: id, TenantID: tid, RootID: id, Path: []uuid.UUID{id}, Kind: KindGroup,
		Name: name, Slug: sl, Position: pos + 1, Active: true, Traits: []byte("{}"), Capacity: one(),
	})
	return id, name, sl, mapSlugViolation(err, "rootSlug", sl)
}

// mergeTraitDefs merges the import's trait definitions into the root's schema and saves it
// when it changed. A new key is added at the end; an existing key keeps its label and type
// (a different type refuses), and a select gets the new choices appended. It returns the
// merged schema and the keys it added.
func mergeTraitDefs(ctx context.Context, q *gen.Queries, tid, rootID uuid.UUID, in []TraitDefInput) ([]TraitDef, []string, error) {
	defs, err := loadTraitDefs(ctx, q, &rootID)
	if err != nil {
		return nil, nil, err
	}
	at := make(map[string]int, len(defs))
	for i, d := range defs {
		at[d.Key] = i
	}
	changed := false
	added := []string{}
	for _, d := range in {
		d.Options = cleanOptions(d.Options)
		i, ok := at[d.Key]
		if !ok {
			if d.FieldType == "select" && len(d.Options) == 0 {
				return nil, nil, invalid("traitDefs", fmt.Sprintf("Add at least one choice for the trait %q.", d.Label))
			}
			at[d.Key] = len(defs)
			defs = append(defs, TraitDef{RootID: rootID, Key: d.Key, Label: d.Label, FieldType: d.FieldType, Options: nonNil(d.Options)})
			added = append(added, d.Key)
			changed = true
			continue
		}
		cur := &defs[i]
		if cur.FieldType != d.FieldType {
			return nil, nil, invalid("traitDefs", fmt.Sprintf("The trait %q is %s here, but the file gives it as %s. Use the same type.",
				cur.Label, cur.FieldType, d.FieldType))
		}
		for _, o := range d.Options {
			if !slices.Contains(cur.Options, o) {
				cur.Options = append(cur.Options, o)
				changed = true
			}
		}
	}
	if changed {
		if err := writeTraitDefs(ctx, q, tid, rootID, defs); err != nil {
			return nil, nil, err
		}
	}
	return defs, added, nil
}

// cleanOptions trims select choices and drops empty and repeated ones, in order.
func cleanOptions(opts []string) []string {
	out := make([]string, 0, len(opts))
	for _, o := range opts {
		o = strings.TrimSpace(o)
		if o != "" && !slices.Contains(out, o) {
			out = append(out, o)
		}
	}
	return out
}
