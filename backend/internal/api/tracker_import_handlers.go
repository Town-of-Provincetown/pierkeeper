package api

import (
	"context"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tracker"
)

// The tracker, export and import (#333): a file copies items from one instance to a different
// instance. The routes sit in the RequireSuperAdmin group; trackerActor checks again.

func exportFileOut(f tracker.ExportFile) TrackerExportFile {
	out := TrackerExportFile{
		Format: f.Format, Version: f.Version, ExportedAt: f.ExportedAt,
		Instance: TrackerExportInstance{Id: f.Instance.ID, Name: f.Instance.Name},
		Items:    make([]TrackerExportItem, 0, len(f.Items)),
	}
	for _, it := range f.Items {
		o := TrackerExportItem{
			Key: it.Key, Label: strPtrIfSet(it.Label), Number: it.Number, Kind: it.Kind, Title: it.Title,
			WhatItDoes: strPtrIfSet(it.WhatItDoes), HowItDoesIt: strPtrIfSet(it.HowItDoesIt), WhatHappened: strPtrIfSet(it.WhatHappened),
			WhatShouldHaveHappened: strPtrIfSet(it.WhatShouldHaveHappened), StepsToRecreate: strPtrIfSet(it.StepsToRecreate),
			Status: it.Status, DuplicateOf: strPtrIfSet(it.DuplicateOf), Priority: it.Priority, Areas: it.Areas,
			Verified: it.Verified, PartlyBuilt: it.PartlyBuilt, MunicipalitySlug: strPtrIfSet(it.MunicipalitySlug),
			PageUrl: strPtrIfSet(it.PageURL), ReporterName: it.ReporterName, GithubIssueNumber: it.GithubIssueNumber,
			CreatedAt: it.CreatedAt, Links: make([]TrackerExportLink, 0, len(it.Links)),
			Comments: make([]TrackerExportComment, 0, len(it.Comments)),
		}
		if o.Areas == nil {
			o.Areas = []string{}
		}
		for _, l := range it.Links {
			o.Links = append(o.Links, TrackerExportLink{Kind: l.Kind, Url: l.URL})
		}
		for _, c := range it.Comments {
			o.Comments = append(o.Comments, TrackerExportComment{Key: c.Key, AuthorName: c.AuthorName, Body: c.Body, CreatedAt: c.CreatedAt, EditedAt: c.EditedAt})
		}
		out.Items = append(out.Items, o)
	}
	return out
}

func exportFileIn(f TrackerExportFile) tracker.ExportFile {
	out := tracker.ExportFile{
		Format: f.Format, Version: f.Version, ExportedAt: f.ExportedAt,
		Instance: tracker.ExportInstance{ID: f.Instance.Id, Name: f.Instance.Name},
		Items:    make([]tracker.ExportItem, 0, len(f.Items)),
	}
	for _, it := range f.Items {
		o := tracker.ExportItem{
			Key: it.Key, Label: strOr(it.Label), Number: it.Number, Kind: it.Kind, Title: it.Title,
			WhatItDoes: strOr(it.WhatItDoes), HowItDoesIt: strOr(it.HowItDoesIt), WhatHappened: strOr(it.WhatHappened),
			WhatShouldHaveHappened: strOr(it.WhatShouldHaveHappened), StepsToRecreate: strOr(it.StepsToRecreate),
			Status: it.Status, DuplicateOf: strOr(it.DuplicateOf), Priority: it.Priority, Areas: it.Areas,
			Verified: it.Verified, PartlyBuilt: it.PartlyBuilt, MunicipalitySlug: strOr(it.MunicipalitySlug),
			PageURL: strOr(it.PageUrl), ReporterName: it.ReporterName, GithubIssueNumber: it.GithubIssueNumber,
			CreatedAt: it.CreatedAt,
		}
		for _, l := range it.Links {
			o.Links = append(o.Links, tracker.ExportLink{Kind: l.Kind, URL: l.Url})
		}
		for _, c := range it.Comments {
			o.Comments = append(o.Comments, tracker.ExportComment{Key: c.Key, AuthorName: c.AuthorName, Body: c.Body, CreatedAt: c.CreatedAt, EditedAt: c.EditedAt})
		}
		out.Items = append(out.Items, o)
	}
	return out
}

// exportFilter is the filter of an export, from the query of the admin or the agent route.
func exportFilter(kind *TrackerKind, status *string, priority *TrackerPriority, area *TrackerArea, q *string) tracker.Filter {
	f := tracker.Filter{Q: q}
	if kind != nil {
		k := string(*kind)
		f.Kind = &k
	}
	f.Status = status
	if priority != nil {
		p := string(*priority)
		f.Priority = &p
	}
	if area != nil {
		a := string(*area)
		f.Area = &a
	}
	return f
}

// exportFor exports for the actor. ok false: the filter is not correct (e).
func (s *Server) exportFor(ctx context.Context, actor tracker.Actor, f tracker.Filter) (TrackerExportFile, ErrorResponse, bool, error) {
	file, err := s.tracker.Export(ctx, actor, f)
	if e, ok := trackerRefusal(err); ok {
		return TrackerExportFile{}, e, false, nil
	} else if err != nil {
		return TrackerExportFile{}, ErrorResponse{}, false, err
	}
	return exportFileOut(file), ErrorResponse{}, true, nil
}

// importFor imports the file for the actor. ok false: the file is not correct (e).
func (s *Server) importFor(ctx context.Context, actor tracker.Actor, body *TrackerExportFile) (TrackerImportResult, ErrorResponse, bool, error) {
	if body == nil {
		return TrackerImportResult{}, ErrorResponse{Message: "Choose the file to import."}, false, nil
	}
	res, err := s.tracker.Import(ctx, actor, exportFileIn(*body))
	if e, ok := trackerRefusal(err); ok {
		return TrackerImportResult{}, e, false, nil
	} else if err != nil {
		return TrackerImportResult{}, ErrorResponse{}, false, err
	}
	return TrackerImportResult{Added: res.Added, Updated: res.Updated, Unchanged: res.Unchanged}, ErrorResponse{}, true, nil
}

func statusParam[T ~string](v *T) *string {
	if v == nil {
		return nil
	}
	st := string(*v)
	return &st
}

func (s *Server) ExportTrackerItems(ctx context.Context, req ExportTrackerItemsRequestObject) (ExportTrackerItemsResponseObject, error) {
	actor, ok := s.trackerActor(ctx)
	if !ok {
		return ExportTrackerItems403Response{}, nil
	}
	p := req.Params
	file, e, ok, err := s.exportFor(ctx, actor, exportFilter(p.Kind, statusParam(p.Status), p.Priority, p.Area, p.Q))
	if err != nil {
		return nil, err
	} else if !ok {
		return ExportTrackerItems400JSONResponse(e), nil
	}
	return ExportTrackerItems200JSONResponse(file), nil
}

func (s *Server) ImportTrackerItems(ctx context.Context, req ImportTrackerItemsRequestObject) (ImportTrackerItemsResponseObject, error) {
	actor, ok := s.trackerActor(ctx)
	if !ok {
		return ImportTrackerItems403Response{}, nil
	}
	res, e, ok, err := s.importFor(ctx, actor, (*TrackerExportFile)(req.Body))
	if err != nil {
		return nil, err
	} else if !ok {
		return ImportTrackerItems400JSONResponse(e), nil
	}
	return ImportTrackerItems200JSONResponse(res), nil
}

// The agent routes (a tracker API key): the same export and import. The history and the audit
// log name the key.

func (s *Server) AgentExportTrackerItems(ctx context.Context, req AgentExportTrackerItemsRequestObject) (AgentExportTrackerItemsResponseObject, error) {
	actor, ok := s.trackerKeyActor(ctx)
	if !ok {
		return nil, errNoTrackerKey
	}
	p := req.Params
	file, e, ok, err := s.exportFor(ctx, actor, exportFilter(p.Kind, statusParam(p.Status), p.Priority, p.Area, p.Q))
	if err != nil {
		return nil, err
	} else if !ok {
		return AgentExportTrackerItems400JSONResponse(e), nil
	}
	return AgentExportTrackerItems200JSONResponse(file), nil
}

func (s *Server) AgentImportTrackerItems(ctx context.Context, req AgentImportTrackerItemsRequestObject) (AgentImportTrackerItemsResponseObject, error) {
	actor, ok := s.trackerKeyActor(ctx)
	if !ok {
		return nil, errNoTrackerKey
	}
	res, e, ok, err := s.importFor(ctx, actor, (*TrackerExportFile)(req.Body))
	if err != nil {
		return nil, err
	} else if !ok {
		return AgentImportTrackerItems400JSONResponse(e), nil
	}
	return AgentImportTrackerItems200JSONResponse(res), nil
}
