package api

import (
	"context"
	"errors"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/recordname"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

const (
	maxMentionTexts = 200
	maxMentionRunes = 300
)

// ListLinkableRecords gives the page every name that "@" can find, so that it matches a name at
// each key without a request.
func (s *Server) ListLinkableRecords(ctx context.Context, _ ListLinkableRecordsRequestObject) (ListLinkableRecordsResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return ListLinkableRecords404JSONResponse{Message: "Not found."}, nil
	}
	var all []recordname.Linkable
	if err := s.store.WithTenantTx(ctx, t.ID, func(q *gen.Queries) (err error) {
		all, err = recordname.AllLinkable(ctx, q)
		return err
	}); err != nil {
		return nil, err
	}
	out := make(ListLinkableRecords200JSONResponse, 0, len(all))
	for _, r := range all {
		out = append(out, LinkableRecord{Kind: LinkableRecordKind(r.Kind), Id: r.ID, Label: r.Label, Details: r.Details, Removed: r.Removed})
	}
	return out, nil
}

// SaveRecordMention keeps which person or vessel an "@" name in a staff text means.
func (s *Server) SaveRecordMention(ctx context.Context, req SaveRecordMentionRequestObject) (SaveRecordMentionResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return SaveRecordMention404JSONResponse{Message: "Not found."}, nil
	}
	if req.Body == nil {
		return SaveRecordMention400JSONResponse(msgNoBody), nil
	}
	b := req.Body
	if b.Kind != RecordMentionKindPerson && b.Kind != RecordMentionKindVessel {
		return SaveRecordMention400JSONResponse{Message: "Link a person or a vessel.", Field: fieldPtr("kind")}, nil
	}
	err := s.store.WithTenantTx(ctx, t.ID, func(q *gen.Queries) error {
		return recordname.SaveMention(ctx, q, t.ID, recordname.Mention{Name: b.Name, Kind: string(b.Kind), ID: b.Id})
	})
	if errors.Is(err, recordname.ErrNotFound) {
		return SaveRecordMention404JSONResponse{Message: "We did not find that record.", Field: fieldPtr("id")}, nil
	}
	if errors.Is(err, recordname.ErrOtherName) {
		return SaveRecordMention400JSONResponse{Message: "The record has another name now. Choose it from the list again.", Field: fieldPtr("name")}, nil
	}
	if err != nil {
		return nil, err
	}
	return SaveRecordMention204Response{}, nil
}

// FindRecordMentions gives the people and vessels that the "@" names in a staff text mean.
func (s *Server) FindRecordMentions(ctx context.Context, req FindRecordMentionsRequestObject) (FindRecordMentionsResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return FindRecordMentions404JSONResponse{Message: "Not found."}, nil
	}
	if req.Body == nil {
		return FindRecordMentions400JSONResponse(msgNoBody), nil
	}
	if len(req.Body.Texts) > maxMentionTexts {
		return FindRecordMentions400JSONResponse{Message: "Send at most 200 texts.", Field: fieldPtr("texts")}, nil
	}
	for _, text := range req.Body.Texts {
		if len([]rune(text)) > maxMentionRunes {
			return FindRecordMentions400JSONResponse{Message: "Keep each text under 300 characters.", Field: fieldPtr("texts")}, nil
		}
	}
	var found []recordname.Mention
	if err := s.store.WithTenantTx(ctx, t.ID, func(q *gen.Queries) (err error) {
		found, err = recordname.FindMentions(ctx, q, req.Body.Texts)
		return err
	}); err != nil {
		return nil, err
	}
	out := make(FindRecordMentions200JSONResponse, 0, len(found))
	for _, m := range found {
		out = append(out, RecordMention{Name: m.Name, Kind: RecordMentionKind(m.Kind), Id: m.ID})
	}
	return out, nil
}
