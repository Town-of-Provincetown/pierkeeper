package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tracker"
)

// The tracker, part 4 (#305): the API keys, and the agent API under /api/v1/tracker/. The
// agent API reads only the key in the Authorization header, never the session, so it needs no
// CSRF token (auth.CSRF exempts the path). A key lists items, reads an item, adds a comment,
// changes the status, and exports and imports a file (#333). It gives no other access.

type trackerKeyCtx struct{}

// requireAgentKey lets a request through only with an API key that works and holds the
// required scope, at the platform root. It puts the actor of the key in the context.
func (s *Server) requireAgentKey(scope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, inTown := tenancy.FromContext(r.Context()); inTown || s.tracker == nil {
				writeAPIError(w, http.StatusNotFound, "The agent API is only at the platform root, for example https://pierkeeper.com/api/v1/tracker/items.")
				return
			}
			token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			var a tracker.Actor
			if ok {
				var err error
				a, ok, err = s.tracker.Authenticate(r.Context(), strings.TrimSpace(token), scope)
				var mismatch *tracker.KeyScopeMismatchError
				if errors.As(err, &mismatch) {
					writeAPIError(w, http.StatusForbidden, mismatch.Error())
					return
				}
				if err != nil {
					slog.ErrorContext(r.Context(), "tracker: authenticate api key", "err", err)
					writeAPIError(w, http.StatusInternalServerError, "Something went wrong on our end. The harbormaster's team has been notified.")
					return
				}
			}
			if !ok {
				w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="%s"`, scope))
				writeAPIError(w, http.StatusUnauthorized, "Send an agent API key that works, in the header Authorization: Bearer pkt_…. A super user creates a key on the tracker page.")
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), trackerKeyCtx{}, a)))
		})
	}
}

// trackerKeyActor is the actor of the key of the request. false outside requireAgentKey.
func (s *Server) trackerKeyActor(ctx context.Context) (tracker.Actor, bool) {
	a, ok := ctx.Value(trackerKeyCtx{}).(tracker.Actor)
	return a, ok && a.KeyID != uuid.Nil && s.tracker != nil
}

var errNoTrackerKey = errors.New("tracker: agent route without a key")

// ---------- the keys (super users) ----------

func trackerAPIKeyOut(k gen.TrackerApiKey) TrackerApiKey {
	return TrackerApiKey{
		Id: k.ID, Name: k.Name, Scope: TrackerApiKeyScope(k.Scope), Hint: k.Hint,
		CreatedByName: k.CreatedByName, CreatedAt: k.CreatedAt.Time,
		LastUsedAt: tsPtr(k.LastUsedAt), RevokedAt: tsPtr(k.RevokedAt), RevokedByName: k.RevokedByName,
	}
}

func (s *Server) ListTrackerApiKeys(ctx context.Context, _ ListTrackerApiKeysRequestObject) (ListTrackerApiKeysResponseObject, error) {
	if _, ok := s.trackerActor(ctx); !ok {
		return ListTrackerApiKeys403Response{}, nil
	}
	keys, err := s.tracker.ListAPIKeys(ctx)
	if err != nil {
		return nil, err
	}
	out := make(ListTrackerApiKeys200JSONResponse, 0, len(keys))
	for _, k := range keys {
		out = append(out, trackerAPIKeyOut(k))
	}
	return out, nil
}

func (s *Server) CreateTrackerApiKey(ctx context.Context, req CreateTrackerApiKeyRequestObject) (CreateTrackerApiKeyResponseObject, error) {
	actor, ok := s.trackerActor(ctx)
	if !ok {
		return CreateTrackerApiKey403Response{}, nil
	}
	if req.Body == nil {
		return CreateTrackerApiKey400JSONResponse{Message: "Send the name of the key."}, nil
	}
	scope := tracker.KeyScopeTracker
	if req.Body.Scope != nil {
		scope = string(*req.Body.Scope)
	}
	k, token, err := s.tracker.CreateAPIKey(ctx, actor, req.Body.Name, scope)
	if e, ok := trackerRefusal(err); ok {
		return CreateTrackerApiKey400JSONResponse(e), nil
	} else if err != nil {
		return nil, err
	}
	return CreateTrackerApiKey201JSONResponse{Key: trackerAPIKeyOut(k), Token: token}, nil
}

func (s *Server) RevokeTrackerApiKey(ctx context.Context, req RevokeTrackerApiKeyRequestObject) (RevokeTrackerApiKeyResponseObject, error) {
	actor, ok := s.trackerActor(ctx)
	if !ok {
		return RevokeTrackerApiKey403Response{}, nil
	}
	k, err := s.tracker.RevokeAPIKey(ctx, actor, uuid.UUID(req.Id))
	if errors.Is(err, tracker.ErrNotFound) {
		return RevokeTrackerApiKey404Response{}, nil
	} else if err != nil {
		return nil, err
	}
	return RevokeTrackerApiKey200JSONResponse(trackerAPIKeyOut(k)), nil
}

// ---------- the agent API (a key) ----------

func (s *Server) AgentListTrackerItems(ctx context.Context, req AgentListTrackerItemsRequestObject) (AgentListTrackerItemsResponseObject, error) {
	if _, ok := s.trackerKeyActor(ctx); !ok {
		return nil, errNoTrackerKey
	}
	f := tracker.Filter{Q: req.Params.Q}
	open := "open"
	f.Status = &open
	if v := req.Params.Status; v != nil {
		st := string(*v)
		f.Status = &st
		if st == "all" {
			f.Status = nil
		}
	}
	if v := req.Params.Kind; v != nil {
		k := string(*v)
		f.Kind = &k
	}
	if v := req.Params.Priority; v != nil {
		p := string(*v)
		f.Priority = &p
	}
	if v := req.Params.Area; v != nil {
		a := string(*v)
		f.Area = &a
	}
	if v := req.Params.Source; v != nil {
		src := string(*v)
		f.Source = &src
	}
	rows, err := s.tracker.AgentList(ctx, f)
	if e, ok := trackerRefusal(err); ok {
		return AgentListTrackerItems400JSONResponse(e), nil
	} else if err != nil {
		return nil, err
	}
	out := make(AgentListTrackerItems200JSONResponse, 0, len(rows))
	for _, r := range rows {
		out = append(out, trackerSummary(r))
	}
	return out, nil
}

func (s *Server) AgentGetTrackerItem(ctx context.Context, req AgentGetTrackerItemRequestObject) (AgentGetTrackerItemResponseObject, error) {
	if _, ok := s.trackerKeyActor(ctx); !ok {
		return nil, errNoTrackerKey
	}
	it, err := s.tracker.Get(ctx, req.Number)
	if errors.Is(err, tracker.ErrNotFound) {
		return AgentGetTrackerItem404Response{}, nil
	} else if err != nil {
		return nil, err
	}
	tl, err := s.tracker.Timeline(ctx, uuid.Nil, req.Number)
	if err != nil {
		return nil, err
	}
	return AgentGetTrackerItem200JSONResponse{Item: trackerItemForAgent(it), Timeline: trackerTimelineOut(tl)}, nil
}

func (s *Server) AgentAddTrackerComment(ctx context.Context, req AgentAddTrackerCommentRequestObject) (AgentAddTrackerCommentResponseObject, error) {
	actor, ok := s.trackerKeyActor(ctx)
	if !ok {
		return nil, errNoTrackerKey
	}
	if req.Body == nil {
		return AgentAddTrackerComment400JSONResponse{Message: "Send the comment."}, nil
	}
	tl, err := s.tracker.AddComment(ctx, actor, req.Number, req.Body.Body)
	if errors.Is(err, tracker.ErrNotFound) {
		return AgentAddTrackerComment404Response{}, nil
	} else if e, ok := trackerRefusal(err); ok {
		return AgentAddTrackerComment400JSONResponse(e), nil
	} else if err != nil {
		return nil, err
	}
	return AgentAddTrackerComment201JSONResponse(trackerTimelineOut(tl)), nil
}

func (s *Server) AgentSetTrackerStatus(ctx context.Context, req AgentSetTrackerStatusRequestObject) (AgentSetTrackerStatusResponseObject, error) {
	actor, ok := s.trackerKeyActor(ctx)
	if !ok {
		return nil, errNoTrackerKey
	}
	if req.Body == nil {
		return AgentSetTrackerStatus400JSONResponse{Message: "Send the status."}, nil
	}
	it, err := s.tracker.SetStatus(ctx, actor, req.Number, tracker.StatusChange{
		Status: string(req.Body.Status), DuplicateOf: req.Body.DuplicateOf, Verified: req.Body.Verified,
	})
	if errors.Is(err, tracker.ErrNotFound) {
		return AgentSetTrackerStatus404Response{}, nil
	} else if e, ok := trackerRefusal(err); ok {
		return AgentSetTrackerStatus400JSONResponse(e), nil
	} else if err != nil {
		return nil, err
	}
	return AgentSetTrackerStatus200JSONResponse(trackerItemForAgent(it)), nil
}

// trackerItemForAgent leaves out the sender card: only a signed-in super user sees it.
func trackerItemForAgent(it tracker.Item) TrackerItem {
	out := trackerItemOut(it)
	out.Sender = nil
	return out
}
