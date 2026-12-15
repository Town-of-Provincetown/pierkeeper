// Package inventory owns the inventory tree: the places a permit type can sell. A tree has
// groups and units, of any depth. Only a unit holds a permit. Each root defines the typed
// traits its units carry. This package imports only db, gen and fields, so that permits and
// applications can import it without a cycle.
package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

var (
	// ErrNotFound: no node (or no root) with that id in this municipality.
	ErrNotFound = errors.New("inventory node not found")
	// ErrInvalid is wrapped by *FieldError for a 400.
	ErrInvalid = errors.New("invalid inventory input")
	// ErrInUse: a permit, an application or a permit type uses the subtree. Retire it instead.
	ErrInUse = errors.New("inventory node in use")
	// ErrTraitInUse: units still carry a value for a trait that the save removes.
	ErrTraitInUse = errors.New("inventory trait in use")
)

// FieldError names the input that was wrong and says why (convention #9).
type FieldError struct {
	Field   string
	Message string
	Err     error // ErrInvalid or ErrTraitInUse
}

func (e *FieldError) Error() string { return e.Message }
func (e *FieldError) Unwrap() error { return e.Err }

func invalid(field, msg string) *FieldError {
	return &FieldError{Field: field, Message: msg, Err: ErrInvalid}
}

// TraitDef is one typed trait that the units under a root carry.
type TraitDef struct {
	RootID    uuid.UUID
	Key       string
	Label     string
	FieldType string // text | number | select | boolean
	Options   []string
	Position  int
}

// TypeRef is a permit type linked to a node.
type TypeRef struct {
	NodeID         uuid.UUID
	PermitTypeID   uuid.UUID
	PermitTypeName string
}

// Tree is one root with every node under it (the root included), its trait schema and the
// permit types that sell from it.
type Tree struct {
	Root        Node
	TraitDefs   []TraitDef
	Nodes       []Node
	LinkedTypes []TypeRef
}

// AvailableTree is the part of the inventory one permit type sells, as a resident sees it:
// active nodes only, counts over the type's own units, never a holder.
type AvailableTree struct {
	TraitDefs []TraitDef
	Nodes     []Node
}

// TypeTree is the AvailableTree of one permit type, with the type's name and slug.
type TypeTree struct {
	PermitTypeID   uuid.UUID
	PermitTypeName string
	Slug           string
	AvailableTree
}

// Actor is the admin who makes a change, for the audit log. UserID is the membership id;
// it is nil for a platform super-admin with no membership here.
type Actor struct {
	UserID     *uuid.UUID
	IdentityID *uuid.UUID
	Email      string
}

// Service reads and changes the inventory tree. Every method runs in one WithTenantTx.
type Service struct{ store *db.Store }

// NewService builds the inventory service.
func NewService(store *db.Store) *Service { return &Service{store: store} }

// --- reads ---------------------------------------------------------------------------

// ListRoots returns every root with its roll-up counts, in position order.
func (s *Service) ListRoots(ctx context.Context, tid uuid.UUID) ([]Node, error) {
	out := []Node{}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		nodes, err := loadNodes(ctx, q, nil, true)
		if err != nil {
			return err
		}
		RollUp(nodes)
		for _, n := range nodes {
			if n.ParentID == nil {
				out = append(out, n)
			}
		}
		slices.SortStableFunc(out, func(a, b Node) int {
			if a.Position != b.Position {
				return a.Position - b.Position
			}
			return strings.Compare(a.Name, b.Name)
		})
		return nil
	})
	return out, err
}

// ListArchivedNodes returns all soft-deleted nodes of the municipality, newest first.
func (s *Service) ListArchivedNodes(ctx context.Context, tid uuid.UUID) ([]ArchivedNode, error) {
	out := []ArchivedNode{}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, err := q.ListArchivedInventoryNodes(ctx)
		if err != nil {
			return err
		}
		out = make([]ArchivedNode, 0, len(rows))
		for _, r := range rows {
			var removedAt time.Time
			if r.RemovedAt.Valid {
				removedAt = r.RemovedAt.Time
			}
			out = append(out, ArchivedNode{
				ID:             r.ID,
				ParentID:       uuidPtr(r.ParentID),
				RootID:         r.RootID,
				Kind:           r.Kind,
				Name:           r.Name,
				Code:           r.Code,
				Slug:           r.Slug,
				Active:         r.Active,
				ParentLabel:    r.ParentLabel,
				ParentArchived: r.ParentArchived,
				RemovedAt:      removedAt,
			})
		}
		return nil
	})
	return out, err
}

// Tree returns one root's tree. forAdmin keeps the holder on taken units.
func (s *Service) Tree(ctx context.Context, tid, rootID uuid.UUID, forAdmin bool) (Tree, error) {
	var t Tree
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		t, e = treeTx(ctx, q, rootID, forAdmin)
		return e
	})
	return t, err
}

// TreeBySlug returns the tree whose root has the slug (ErrNotFound when none here).
// forAdmin keeps the holder on taken units.
func (s *Service) TreeBySlug(ctx context.Context, tid uuid.UUID, slug string, forAdmin bool) (Tree, error) {
	var t Tree
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		root, err := q.GetInventoryRootBySlug(ctx, strings.ToLower(strings.TrimSpace(slug)))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		t, err = treeTx(ctx, q, root.ID, forAdmin)
		return err
	})
	return t, err
}

// PublicType is an active permit type that sells from a public tree, with the nodes of that
// tree it links to.
type PublicType struct {
	ID      uuid.UUID
	Name    string
	Slug    string
	NodeIDs []uuid.UUID
}

// PublicTree is one tree's public page: the parts that active permit types sell (active
// nodes only, counts over those units, never a holder) and those types.
type PublicTree struct {
	Root        Node
	TraitDefs   []TraitDef
	Nodes       []Node
	PermitTypes []PublicType
}

// PublicBySlug returns the public page of the tree whose root has the slug. It gives
// ErrNotFound when no root has the slug, the root is retired, or no active permit type sells
// an active node of the tree.
func (s *Service) PublicBySlug(ctx context.Context, tid uuid.UUID, slug string) (PublicTree, error) {
	var out PublicTree
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		root, err := q.GetInventoryRootBySlug(ctx, strings.ToLower(strings.TrimSpace(slug)))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !root.Active {
			return ErrNotFound
		}
		types, err := q.ListInventoryPermitTypes(ctx, pgtype.UUID{})
		if err != nil {
			return err
		}
		snap, err := LoadSnapshot(ctx, q)
		if err != nil {
			return err
		}
		tree, ok := snap.forRoot(root.ID, types)
		if !ok {
			return ErrNotFound
		}
		out = tree
		return nil
	})
	return out, err
}

// forRoot cuts one tree's public page from the snapshot: the union of the given types' links
// into the root, active nodes only. ok=false when no type sells an active node of the root.
func (s *Snapshot) forRoot(rootID uuid.UUID, types []gen.ListInventoryPermitTypesRow) (PublicTree, bool) {
	inRoot := map[uuid.UUID]*Node{}
	for i := range s.nodes {
		if s.nodes[i].RootID == rootID {
			inRoot[s.nodes[i].ID] = &s.nodes[i]
		}
	}
	// A linked node counts only when it and every ancestor are active.
	var union []uuid.UUID
	seen := map[uuid.UUID]bool{}
	pts := []PublicType{}
	for _, ty := range types {
		ids := []uuid.UUID{}
		for _, id := range s.links[ty.ID] {
			if n, ok := inRoot[id]; ok && effectivelyActive(inRoot, n) {
				ids = append(ids, id)
				if !seen[id] {
					seen[id] = true
					union = append(union, id)
				}
			}
		}
		if len(ids) > 0 {
			pts = append(pts, PublicType{ID: ty.ID, Name: ty.Name, Slug: ty.Slug, NodeIDs: ids})
		}
	}
	if len(pts) == 0 {
		return PublicTree{}, false
	}
	nodes := Prune(s.nodes, union, true) // copies, so RollUp does not touch the snapshot
	RollUp(nodes)
	tree := PublicTree{Nodes: nodes, PermitTypes: pts, TraitDefs: []TraitDef{}}
	for _, n := range nodes {
		if n.ID == rootID {
			tree.Root = n
		}
	}
	for _, d := range s.defs {
		if d.RootID == rootID {
			tree.TraitDefs = append(tree.TraitDefs, d)
		}
	}
	return tree, true
}

func treeTx(ctx context.Context, q *gen.Queries, rootID uuid.UUID, forAdmin bool) (Tree, error) {
	nodes, err := loadNodes(ctx, q, &rootID, forAdmin)
	if err != nil {
		return Tree{}, err
	}
	if len(nodes) == 0 || nodes[0].ID != rootID {
		return Tree{}, ErrNotFound // not a root (or not here)
	}
	RollUp(nodes)
	defs, err := loadTraitDefs(ctx, q, &rootID)
	if err != nil {
		return Tree{}, err
	}
	links, err := q.ListInventoryLinksForRoot(ctx, rootID)
	if err != nil {
		return Tree{}, err
	}
	refs := make([]TypeRef, 0, len(links))
	for _, l := range links {
		refs = append(refs, TypeRef{NodeID: l.NodeID, PermitTypeID: l.PermitTypeID, PermitTypeName: l.PermitTypeName})
	}
	return Tree{Root: nodes[0], TraitDefs: defs, Nodes: nodes, LinkedTypes: refs}, nil
}

// Available returns, for each active inventory permit type (or only the one asked for),
// the part of the tree it sells. A resident reads it; it never carries a holder. The nodes,
// trait defs and links are read once for the whole request.
func (s *Service) Available(ctx context.Context, tid uuid.UUID, permitTypeID *uuid.UUID) ([]TypeTree, error) {
	out := []TypeTree{}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		types, err := q.ListInventoryPermitTypes(ctx, uuidArg(permitTypeID))
		if err != nil || len(types) == 0 {
			return err
		}
		snap, err := LoadSnapshot(ctx, q)
		if err != nil {
			return err
		}
		for _, ty := range types {
			out = append(out, TypeTree{PermitTypeID: ty.ID, PermitTypeName: ty.Name, Slug: ty.Slug, AvailableTree: snap.ForType(ty.ID)})
		}
		return nil
	})
	return out, err
}

// Snapshot is the whole inventory of a municipality read once (nodes without holders, every
// trait def, every permit-type link). ForType cuts one type's AvailableTree from it in Go, so
// a read that covers many types runs the queries once.
type Snapshot struct {
	nodes []Node
	defs  []TraitDef
	links map[uuid.UUID][]uuid.UUID // permit type → linked node ids
}

// LoadSnapshot reads the snapshot with the caller's queries, inside the caller's tenant tx.
func LoadSnapshot(ctx context.Context, q *gen.Queries) (*Snapshot, error) {
	nodes, err := loadNodes(ctx, q, nil, false)
	if err != nil {
		return nil, err
	}
	defs, err := loadTraitDefs(ctx, q, nil)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListPermitTypeInventoryLinks(ctx)
	if err != nil {
		return nil, err
	}
	links := map[uuid.UUID][]uuid.UUID{}
	for _, r := range rows {
		links[r.PermitTypeID] = append(links[r.PermitTypeID], r.NodeID)
	}
	return &Snapshot{nodes: nodes, defs: defs, links: links}, nil
}

// ForType is the part of the snapshot one permit type sells: its linked subtrees (active
// only) with counts over its own units, and the trait defs of the roots present.
func (s *Snapshot) ForType(typeID uuid.UUID) AvailableTree {
	tree := AvailableTree{TraitDefs: []TraitDef{}, Nodes: []Node{}}
	linked := s.links[typeID]
	if len(linked) == 0 {
		return tree
	}
	tree.Nodes = Prune(s.nodes, linked, true) // copies, so RollUp does not touch the snapshot
	RollUp(tree.Nodes)
	roots := map[uuid.UUID]bool{}
	for _, n := range tree.Nodes {
		roots[n.RootID] = true
	}
	for _, d := range s.defs {
		if roots[d.RootID] {
			tree.TraitDefs = append(tree.TraitDefs, d)
		}
	}
	return tree
}

// loadNodes reads every node (of one root, when given). withHolder keeps the holder detail.
func loadNodes(ctx context.Context, q *gen.Queries, rootID *uuid.UUID, withHolder bool) ([]Node, error) {
	rows, err := q.ListInventoryNodes(ctx, uuidArg(rootID))
	if err != nil {
		return nil, err
	}
	out := make([]Node, 0, len(rows))
	for _, r := range rows {
		n := Node{
			ID: r.ID, RootID: r.RootID, ParentID: uuidPtr(r.ParentID), Path: r.Path, Kind: r.Kind,
			Name: r.Name, Code: r.Code, Slug: r.Slug, Position: int(r.Position), Active: r.Active, SharesLocation: r.SharesLocation, GeomJSON: r.GeomJson,
			Traits: decodeTraits(r.Traits), MarkerPoint: pointOf(r.MarkerJson),
		}
		if n.IsUnit() {
			n.Held = int(r.Held)
			if r.Capacity == nil {
				n.Unlimited = true
			} else {
				n.Capacity = int(*r.Capacity)
				n.Taken = n.Held >= n.Capacity
			}
		}
		// A shared place has many holders; the permits list names them, not the tree.
		if withHolder && r.PermitID.Valid && n.Capacity == 1 {
			h := &Holder{PermitID: r.PermitID.Bytes, PermitNumber: r.PermitNumber, Name: r.HolderName}
			if r.PeriodEnd.Valid {
				d := r.PeriodEnd.Time.Format("2006-01-02")
				h.PeriodEnd = &d
			}
			n.Holder = h
		}
		out = append(out, n)
	}
	return out, nil
}

func loadTraitDefs(ctx context.Context, q *gen.Queries, rootID *uuid.UUID) ([]TraitDef, error) {
	rows, err := q.ListInventoryTraitDefs(ctx, uuidArg(rootID))
	if err != nil {
		return nil, err
	}
	out := make([]TraitDef, 0, len(rows))
	for _, r := range rows {
		var opts []string
		_ = json.Unmarshal(r.Options, &opts)
		if opts == nil {
			opts = []string{}
		}
		out = append(out, TraitDef{RootID: r.RootID, Key: r.Key, Label: r.Label, FieldType: r.FieldType, Options: opts, Position: int(r.Position)})
	}
	return out, nil
}

// nodeWithCounts reads one node with its roll-up counts and admin holder.
func nodeWithCounts(ctx context.Context, q *gen.Queries, id uuid.UUID) (Node, error) {
	row, err := q.GetInventoryNode(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Node{}, ErrNotFound
	}
	if err != nil {
		return Node{}, err
	}
	nodes, err := loadNodes(ctx, q, &row.RootID, true)
	if err != nil {
		return Node{}, err
	}
	RollUp(nodes)
	for _, n := range nodes {
		if n.ID == id {
			return n, nil
		}
	}
	return Node{}, ErrNotFound
}

// --- small conversions ---------------------------------------------------------------

func uuidArg(id *uuid.UUID) pgtype.UUID {
	if id == nil || *id == uuid.Nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *id, Valid: true}
}

func uuidPtr(u pgtype.UUID) *uuid.UUID {
	if !u.Valid {
		return nil
	}
	id := uuid.UUID(u.Bytes)
	return &id
}

func decodeTraits(b []byte) map[string]any {
	m := map[string]any{}
	if len(b) > 0 {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// pointOf reads a GeoJSON Point into [lng, lat]; anything else gives nil.
func pointOf(geojson string) *[2]float64 {
	if geojson == "" {
		return nil
	}
	var g struct {
		Type        string    `json:"type"`
		Coordinates []float64 `json:"coordinates"`
	}
	if err := json.Unmarshal([]byte(geojson), &g); err != nil || g.Type != "Point" || len(g.Coordinates) < 2 {
		return nil
	}
	return &[2]float64{g.Coordinates[0], g.Coordinates[1]}
}

func fmtTraitError(err error) string {
	return fmt.Sprintf("A trait value is not valid: %v.", err)
}
