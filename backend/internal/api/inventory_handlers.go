package api

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/inventory"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// The inventory tree: the admin builder (/admin/inventory/...) and the public "What's
// available" read (/inventory/available). The public read never carries a holder.
//
// With no municipality (the apex), every admin inventory handler answers 404, like the
// depth-survey, sonar and broadcast reads.

const msgInventoryInUse = "It has permits or applications, or a permit sells it. Retire it instead."

// msgNoBody answers a request without a JSON body (the generated wrapper normally refuses it first).
var msgNoBody = ErrorResponse{Message: "Send the details as JSON."}

// inventoryActor is the admin who makes a change, for the audit log.
func inventoryActor(ctx context.Context) inventory.Actor {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return inventory.Actor{}
	}
	a := inventory.Actor{Email: id.RealEmail()}
	if rid := id.RealIdentityID(); rid != uuid.Nil {
		a.IdentityID = &rid
	}
	if uid := id.RealUserID(); uid != uuid.Nil {
		a.UserID = &uid
	}
	return a
}

// inventoryRefusal turns a FieldError into the ErrorResponse body. ok=false for any other error.
func inventoryRefusal(err error) (ErrorResponse, bool) {
	if fe, ok := errors.AsType[*inventory.FieldError](err); ok {
		return ErrorResponse{Message: fe.Message, Field: fieldPtr(fe.Field)}, true
	}
	return ErrorResponse{}, false
}

// codeConflict reports whether a refusal is a code that another unit already uses, or a slug
// that another tree already uses (409).
func codeConflict(err error) bool {
	// ErrInUse on a field: a new quantity below the permits the place holds now.
	return errors.Is(err, inventory.ErrCodeTaken) || errors.Is(err, inventory.ErrSlugTaken) || errors.Is(err, inventory.ErrInUse)
}

func strOr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func intOr(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// --- mappers -------------------------------------------------------------------------

func inventoryNodeToAPI(n inventory.Node) InventoryNode {
	out := InventoryNode{
		Id: n.ID, ParentId: n.ParentID, RootId: n.RootID, Kind: InventoryNodeKind(n.Kind), Name: n.Name, Code: n.Code, Slug: n.Slug,
		Position: n.Position, Active: n.Active, SharesLocation: n.SharesLocation, Traits: n.Traits,
		OpenCount: n.OpenCount, TotalCount: n.TotalCount,
		Capacity: n.Capacity, Unlimited: n.Unlimited, HeldCount: n.Held,
	}
	if out.Traits == nil {
		out.Traits = map[string]any{}
	}
	if n.GeomJSON != "" {
		g := geomToMap(n.GeomJSON)
		out.Geom = &g
	}
	if n.MarkerPoint != nil {
		mp := []float64{n.MarkerPoint[0], n.MarkerPoint[1]}
		out.MarkerPoint = &mp
	}
	if n.IsUnit() {
		st := InventoryNodeStatusOpen
		if n.Taken {
			st = InventoryNodeStatusTaken
		}
		out.Status = &st
	}
	if n.Holder != nil {
		h := InventoryHolder{PermitId: n.Holder.PermitID, PermitNumber: n.Holder.PermitNumber, Name: n.Holder.Name}
		if n.Holder.PeriodEnd != nil {
			if t, err := time.Parse("2006-01-02", *n.Holder.PeriodEnd); err == nil {
				h.PeriodEnd = &openapi_types.Date{Time: t}
			}
		}
		out.Holder = &h
	}
	return out
}

func inventoryNodesToAPI(nodes []inventory.Node) []InventoryNode {
	out := make([]InventoryNode, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, inventoryNodeToAPI(n))
	}
	return out
}

func traitDefsToAPI(defs []inventory.TraitDef) []InventoryTraitDef {
	out := make([]InventoryTraitDef, 0, len(defs))
	for _, d := range defs {
		opts := d.Options
		if opts == nil {
			opts = []string{}
		}
		out = append(out, InventoryTraitDef{RootId: d.RootID, Key: d.Key, Label: d.Label,
			FieldType: InventoryTraitDefFieldType(d.FieldType), Options: opts, Position: d.Position})
	}
	return out
}

func inventoryRootToAPI(n inventory.Node) InventoryRoot {
	return InventoryRoot{Id: n.ID, Name: n.Name, Slug: n.Slug, Active: n.Active, OpenCount: n.OpenCount, TotalCount: n.TotalCount,
		Unlimited: n.Unlimited, HeldCount: n.Held}
}

func inventoryTreeToAPI(t inventory.Tree) InventoryTree {
	out := InventoryTree{
		Root: inventoryNodeToAPI(t.Root), TraitDefs: traitDefsToAPI(t.TraitDefs),
		Nodes: inventoryNodesToAPI(t.Nodes), LinkedTypes: make([]InventoryLinkedType, 0, len(t.LinkedTypes)),
	}
	for _, l := range t.LinkedTypes {
		out.LinkedTypes = append(out.LinkedTypes, InventoryLinkedType{NodeId: l.NodeID, PermitTypeId: l.PermitTypeID, PermitTypeName: l.PermitTypeName})
	}
	return out
}

func traitsArg(p *map[string]any) map[string]any {
	if p == nil {
		return nil
	}
	return *p
}

// --- admin ---------------------------------------------------------------------------

func (s *Server) ListInventoryRoots(ctx context.Context, _ ListInventoryRootsRequestObject) (ListInventoryRootsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return ListInventoryRoots404Response{}, nil
	}
	roots, err := s.inventory.ListRoots(ctx, tid)
	if err != nil {
		return nil, err
	}
	out := ListInventoryRoots200JSONResponse{}
	for _, r := range roots {
		out = append(out, inventoryRootToAPI(r))
	}
	return out, nil
}

func (s *Server) ListArchivedInventoryNodes(ctx context.Context, _ ListArchivedInventoryNodesRequestObject) (ListArchivedInventoryNodesResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return ListArchivedInventoryNodes404Response{}, nil
	}
	nodes, err := s.inventory.ListArchivedNodes(ctx, tid)
	if err != nil {
		return nil, err
	}
	out := make(ListArchivedInventoryNodes200JSONResponse, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, ArchivedInventoryNode{
			Id:             n.ID,
			ParentId:       n.ParentID,
			RootId:         n.RootID,
			Kind:           ArchivedInventoryNodeKind(n.Kind),
			Name:           n.Name,
			Code:           n.Code,
			Slug:           n.Slug,
			Active:         n.Active,
			ParentLabel:    n.ParentLabel,
			ParentArchived: n.ParentArchived,
			RemovedAt:      n.RemovedAt,
		})
	}
	return out, nil
}

func (s *Server) CreateInventoryRoot(ctx context.Context, req CreateInventoryRootRequestObject) (CreateInventoryRootResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return CreateInventoryRoot404Response{}, nil
	}
	if req.Body == nil {
		return CreateInventoryRoot400JSONResponse(msgNoBody), nil
	}
	n, err := s.inventory.CreateRoot(ctx, tid, inventoryActor(ctx), req.Body.Name, strOr(req.Body.Slug))
	if r, ok := inventoryRefusal(err); ok {
		if codeConflict(err) {
			return CreateInventoryRoot409JSONResponse(r), nil
		}
		return CreateInventoryRoot400JSONResponse(r), nil
	}
	if err != nil {
		return nil, err
	}
	return CreateInventoryRoot200JSONResponse(inventoryRootToAPI(n)), nil
}

func (s *Server) GetInventoryTree(ctx context.Context, req GetInventoryTreeRequestObject) (GetInventoryTreeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return GetInventoryTree404Response{}, nil
	}
	t, err := s.inventory.Tree(ctx, tid, req.RootId, true)
	if errors.Is(err, inventory.ErrNotFound) {
		return GetInventoryTree404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := inventoryTreeToAPI(t)
	s.hydrateInventoryTree(ctx, tid, &out)
	return GetInventoryTree200JSONResponse(out), nil
}

func (s *Server) GetInventoryTreeBySlug(ctx context.Context, req GetInventoryTreeBySlugRequestObject) (GetInventoryTreeBySlugResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return GetInventoryTreeBySlug404Response{}, nil
	}
	t, err := s.inventory.TreeBySlug(ctx, tid, req.Slug, true)
	if errors.Is(err, inventory.ErrNotFound) {
		return GetInventoryTreeBySlug404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := inventoryTreeToAPI(t)
	s.hydrateInventoryTree(ctx, tid, &out)
	return GetInventoryTreeBySlug200JSONResponse(out), nil
}

func (s *Server) SaveInventoryTraits(ctx context.Context, req SaveInventoryTraitsRequestObject) (SaveInventoryTraitsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return SaveInventoryTraits404Response{}, nil
	}
	if req.Body == nil {
		return SaveInventoryTraits400JSONResponse(msgNoBody), nil
	}
	defs := make([]inventory.TraitDefInput, 0, len(req.Body.TraitDefs))
	for _, d := range req.Body.TraitDefs {
		in := inventory.TraitDefInput{Key: d.Key, Label: d.Label, FieldType: string(d.FieldType)}
		if d.Options != nil {
			in.Options = *d.Options
		}
		defs = append(defs, in)
	}
	t, err := s.inventory.SaveTraitDefs(ctx, tid, inventoryActor(ctx), req.RootId, defs)
	if errors.Is(err, inventory.ErrNotFound) {
		return SaveInventoryTraits404Response{}, nil
	}
	if r, ok := inventoryRefusal(err); ok {
		if errors.Is(err, inventory.ErrTraitInUse) {
			return SaveInventoryTraits409JSONResponse(r), nil
		}
		return SaveInventoryTraits400JSONResponse(r), nil
	}
	if err != nil {
		return nil, err
	}
	return SaveInventoryTraits200JSONResponse(inventoryTreeToAPI(t)), nil
}

func (s *Server) CreateInventoryNode(ctx context.Context, req CreateInventoryNodeRequestObject) (CreateInventoryNodeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return CreateInventoryNode404Response{}, nil
	}
	if req.Body == nil {
		return CreateInventoryNode400JSONResponse(msgNoBody), nil
	}
	in := inventory.NodeInput{ParentID: req.Body.ParentId, Kind: string(req.Body.Kind), Name: req.Body.Name,
		Code: strOr(req.Body.Code), Traits: traitsArg(req.Body.Traits), Capacity: req.Body.Capacity, Unlimited: req.Body.Unlimited}
	if req.Body.Geom != nil {
		in.GeomJSON = marshalGeom(*req.Body.Geom)
	}
	n, err := s.inventory.CreateNode(ctx, tid, inventoryActor(ctx), in)
	if r, ok := inventoryRefusal(err); ok {
		if codeConflict(err) {
			return CreateInventoryNode409JSONResponse(r), nil
		}
		return CreateInventoryNode400JSONResponse(r), nil
	}
	if err != nil {
		return nil, err
	}
	return CreateInventoryNode200JSONResponse(inventoryNodeToAPI(n)), nil
}

func (s *Server) BulkCreateInventoryUnits(ctx context.Context, req BulkCreateInventoryUnitsRequestObject) (BulkCreateInventoryUnitsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return BulkCreateInventoryUnits404Response{}, nil
	}
	if req.Body == nil {
		return BulkCreateInventoryUnits400JSONResponse(msgNoBody), nil
	}
	b := req.Body
	in := inventory.BulkInput{
		ParentID: b.ParentId, Prefix: strOr(b.Prefix), Start: intOr(b.Start), Count: intOr(b.Count),
		CodeStart: strOr(b.CodeStart), Traits: traitsArg(b.Traits),
	}
	if b.Rows != nil {
		in.Rows = make([]inventory.BulkRow, 0, len(*b.Rows)) // present but empty is refused
		for _, r := range *b.Rows {
			in.Rows = append(in.Rows, inventory.BulkRow{Prefix: strOr(r.Prefix), Start: intOr(r.Start), Count: r.Count,
				CodeStart: strOr(r.CodeStart), Traits: traitsArg(r.Traits), Capacity: r.Capacity, Unlimited: r.Unlimited})
		}
	}
	nodes, err := s.inventory.BulkCreateUnits(ctx, tid, inventoryActor(ctx), in)
	if r, ok := inventoryRefusal(err); ok {
		if codeConflict(err) {
			return BulkCreateInventoryUnits409JSONResponse(r), nil
		}
		return BulkCreateInventoryUnits400JSONResponse(r), nil
	}
	if err != nil {
		return nil, err
	}
	return BulkCreateInventoryUnits200JSONResponse(inventoryNodesToAPI(nodes)), nil
}

func (s *Server) DuplicateInventoryNode(ctx context.Context, req DuplicateInventoryNodeRequestObject) (DuplicateInventoryNodeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return DuplicateInventoryNode404Response{}, nil
	}
	if req.Body == nil {
		return DuplicateInventoryNode400JSONResponse(msgNoBody), nil
	}
	n, err := s.inventory.Duplicate(ctx, tid, inventoryActor(ctx), req.Id, req.Body.Name, strOr(req.Body.Slug))
	if errors.Is(err, inventory.ErrNotFound) {
		return DuplicateInventoryNode404Response{}, nil
	}
	if r, ok := inventoryRefusal(err); ok {
		if codeConflict(err) {
			return DuplicateInventoryNode409JSONResponse(r), nil
		}
		return DuplicateInventoryNode400JSONResponse(r), nil
	}
	if err != nil {
		return nil, err
	}
	return DuplicateInventoryNode200JSONResponse(inventoryNodeToAPI(n)), nil
}

func (s *Server) UpdateInventoryNode(ctx context.Context, req UpdateInventoryNodeRequestObject) (UpdateInventoryNodeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return UpdateInventoryNode404Response{}, nil
	}
	if req.Body == nil {
		return UpdateInventoryNode400JSONResponse(msgNoBody), nil
	}
	b := req.Body
	in := inventory.UpdateInput{Name: b.Name, Code: b.Code, Slug: b.Slug, Position: b.Position, Traits: b.Traits, Active: b.Active, SharesLocation: b.SharesLocation, ParentID: b.ParentId,
		Capacity: b.Capacity, Unlimited: b.Unlimited}
	if b.ClearGeom != nil {
		in.ClearGeom = *b.ClearGeom
	}
	in.GeomJSON = marshalGeomPtr(b.Geom)
	n, err := s.inventory.UpdateNode(ctx, tid, inventoryActor(ctx), req.Id, in)
	if errors.Is(err, inventory.ErrNotFound) {
		return UpdateInventoryNode404Response{}, nil
	}
	if r, ok := inventoryRefusal(err); ok {
		if codeConflict(err) {
			return UpdateInventoryNode409JSONResponse(r), nil
		}
		return UpdateInventoryNode400JSONResponse(r), nil
	}
	if err != nil {
		return nil, err
	}
	return UpdateInventoryNode200JSONResponse(inventoryNodeToAPI(n)), nil
}

func (s *Server) LinkInventoryPermitType(ctx context.Context, req LinkInventoryPermitTypeRequestObject) (LinkInventoryPermitTypeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return LinkInventoryPermitType404Response{}, nil
	}
	if req.Body == nil {
		return LinkInventoryPermitType400JSONResponse(msgNoBody), nil
	}
	t, err := s.inventory.LinkPermitType(ctx, tid, inventoryActor(ctx), req.Id, req.Body.PermitTypeId)
	if errors.Is(err, inventory.ErrNotFound) {
		return LinkInventoryPermitType404Response{}, nil
	}
	if r, ok := inventoryRefusal(err); ok {
		return LinkInventoryPermitType400JSONResponse(r), nil
	}
	if err != nil {
		return nil, err
	}
	return LinkInventoryPermitType200JSONResponse(inventoryTreeToAPI(t)), nil
}

func (s *Server) UnlinkInventoryPermitType(ctx context.Context, req UnlinkInventoryPermitTypeRequestObject) (UnlinkInventoryPermitTypeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return UnlinkInventoryPermitType404Response{}, nil
	}
	t, err := s.inventory.UnlinkPermitType(ctx, tid, inventoryActor(ctx), req.Id, req.PermitTypeId)
	if errors.Is(err, inventory.ErrNotFound) {
		return UnlinkInventoryPermitType404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return UnlinkInventoryPermitType200JSONResponse(inventoryTreeToAPI(t)), nil
}

func (s *Server) DeleteInventoryNode(ctx context.Context, req DeleteInventoryNodeRequestObject) (DeleteInventoryNodeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return DeleteInventoryNode404Response{}, nil
	}
	err := s.inventory.DeleteNode(ctx, tid, inventoryActor(ctx), req.Id)
	switch {
	case errors.Is(err, inventory.ErrNotFound):
		return DeleteInventoryNode404Response{}, nil
	case errors.Is(err, inventory.ErrInUse):
		return DeleteInventoryNode409JSONResponse{Message: msgInventoryInUse}, nil
	case err != nil:
		return nil, err
	}
	return DeleteInventoryNode204Response{}, nil
}

func (s *Server) RestoreInventoryNode(ctx context.Context, req RestoreInventoryNodeRequestObject) (RestoreInventoryNodeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return RestoreInventoryNode404JSONResponse{Message: "Not found."}, nil
	}
	var newName, newCode, newSlug *string
	if req.Body != nil {
		newName = req.Body.Name
		newCode = req.Body.Code
		newSlug = req.Body.Slug
	}
	n, err := s.inventory.RestoreNode(ctx, tid, inventoryActor(ctx), req.Id, newName, newCode, newSlug)
	if errors.Is(err, inventory.ErrNotFound) {
		return RestoreInventoryNode404JSONResponse{Message: "This archived location or spot does not exist. Reload the page."}, nil
	}
	if r, ok := inventoryRefusal(err); ok {
		return RestoreInventoryNode400JSONResponse(r), nil
	}
	if err != nil {
		return nil, err
	}
	return RestoreInventoryNode200JSONResponse(inventoryNodeToAPI(n)), nil
}

func (s *Server) ImportInventory(ctx context.Context, req ImportInventoryRequestObject) (ImportInventoryResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return ImportInventory404Response{}, nil
	}
	if req.Body == nil {
		return ImportInventory400JSONResponse{Message: msgNoBody.Message}, nil
	}
	b := req.Body
	in := inventory.ImportInput{RootID: b.RootId, RootName: strOr(b.RootName), RootSlug: strOr(b.RootSlug),
		TraitDefs: make([]inventory.TraitDefInput, 0, len(b.TraitDefs)), Units: make([]inventory.ImportUnit, 0, len(b.Units))}
	for _, d := range b.TraitDefs {
		td := inventory.TraitDefInput{Key: d.Key, Label: d.Label, FieldType: string(d.FieldType)}
		if d.Options != nil {
			td.Options = *d.Options
		}
		in.TraitDefs = append(in.TraitDefs, td)
	}
	for _, u := range b.Units {
		iu := inventory.ImportUnit{Code: u.Code, Group: strOr(u.Group), Traits: traitsArg(u.Traits)}
		if u.Point != nil {
			iu.Point = *u.Point
		}
		in.Units = append(in.Units, iu)
	}
	res, err := s.inventory.Import(ctx, tid, inventoryActor(ctx), in)
	if ie, ok := errors.AsType[*inventory.ImportError](err); ok {
		rows := make([]InventoryImportRowError, 0, len(ie.Rows))
		for _, r := range ie.Rows {
			rows = append(rows, InventoryImportRowError{Index: r.Index, Code: r.Code, Field: r.Field, Message: r.Message})
		}
		return ImportInventory400JSONResponse{Message: ie.Error(), RowErrors: &rows}, nil
	}
	if r, ok := inventoryRefusal(err); ok {
		if errors.Is(err, inventory.ErrSlugTaken) {
			return ImportInventory409JSONResponse{Message: r.Message, Field: r.Field}, nil
		}
		return ImportInventory400JSONResponse{Message: r.Message, Field: r.Field}, nil
	}
	if err != nil {
		return nil, err
	}
	return ImportInventory200JSONResponse{RootId: res.RootID, Created: res.Created, Updated: res.Updated,
		GroupsCreated: res.GroupsCreated}, nil
}

// --- public --------------------------------------------------------------------------

func (s *Server) ListAvailableInventory(ctx context.Context, req ListAvailableInventoryRequestObject) (ListAvailableInventoryResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return ListAvailableInventory404Response{}, nil
	}
	trees, err := s.inventory.Available(ctx, t.ID, req.Params.PermitTypeId)
	if err != nil {
		return nil, err
	}
	out := ListAvailableInventory200JSONResponse{}
	for _, tr := range trees {
		nodes := inventoryNodesToAPI(tr.Nodes)
		s.hydrateInventoryNodes(ctx, t.ID, nodes)
		out = append(out, AvailableInventory{
			PermitTypeId: tr.PermitTypeID, PermitTypeName: tr.PermitTypeName, Slug: tr.Slug,
			TraitDefs: traitDefsToAPI(tr.TraitDefs), Nodes: nodes,
		})
	}
	return out, nil
}

func (s *Server) GetPublicInventory(ctx context.Context, req GetPublicInventoryRequestObject) (GetPublicInventoryResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return GetPublicInventory404Response{}, nil
	}
	tree, err := s.inventory.PublicBySlug(ctx, t.ID, req.Slug)
	if errors.Is(err, inventory.ErrNotFound) {
		return GetPublicInventory404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	nodes := inventoryNodesToAPI(tree.Nodes)
	s.hydrateInventoryNodes(ctx, t.ID, nodes)
	out := GetPublicInventory200JSONResponse{
		Root:        PublicInventoryRoot{Id: tree.Root.ID, Name: tree.Root.Name, Slug: tree.Root.Slug},
		TraitDefs:   traitDefsToAPI(tree.TraitDefs),
		Nodes:       nodes,
		PermitTypes: make([]PublicInventoryPermitType, 0, len(tree.PermitTypes)),
	}
	for _, pt := range tree.PermitTypes {
		out.PermitTypes = append(out.PermitTypes, PublicInventoryPermitType{Id: pt.ID, Name: pt.Name, Slug: pt.Slug, NodeIds: pt.NodeIDs})
	}
	return out, nil
}
