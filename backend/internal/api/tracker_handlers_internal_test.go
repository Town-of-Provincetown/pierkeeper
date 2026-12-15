package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tracker"
)

// The handlers of the tracker comments and emails (#303) check the super user again (defense
// in depth: the routes are already in the RequireSuperAdmin group), and refuse a request with
// no body with a 400 that says what is missing.
func TestTrackerCommentHandlersGuard(t *testing.T) {
	ctx := context.Background()
	s := &Server{}
	if r, _ := s.GetTrackerTimeline(ctx, GetTrackerTimelineRequestObject{Number: 1}); r != (GetTrackerTimeline403Response{}) {
		t.Fatalf("timeline with no super user: %T", r)
	}
	if r, _ := s.AddTrackerComment(ctx, AddTrackerCommentRequestObject{Number: 1}); r != (AddTrackerComment403Response{}) {
		t.Fatalf("comment with no super user: %T", r)
	}
	if r, _ := s.UpdateTrackerComment(ctx, UpdateTrackerCommentRequestObject{Number: 1}); r == nil {
		t.Fatal("edit with no super user: no answer")
	} else if _, ok := r.(UpdateTrackerComment403JSONResponse); !ok {
		t.Fatalf("edit with no super user: %T", r)
	}
	if r, _ := s.GetTrackerEmailSettings(ctx, GetTrackerEmailSettingsRequestObject{}); r != (GetTrackerEmailSettings403Response{}) {
		t.Fatalf("settings with no super user: %T", r)
	}
	if r, _ := s.UpdateTrackerEmailSettings(ctx, UpdateTrackerEmailSettingsRequestObject{}); r != (UpdateTrackerEmailSettings403Response{}) {
		t.Fatalf("settings change with no super user: %T", r)
	}

	if r, _ := s.RemoveTrackerAttachment(ctx, RemoveTrackerAttachmentRequestObject{Number: 1}); r != (RemoveTrackerAttachment403Response{}) {
		t.Fatalf("remove a file with no super user: %T", r)
	}
	// The generated stubs of the hand-mounted routes (#304) never serve a request.
	if r, _ := s.AddTrackerAttachment(ctx, AddTrackerAttachmentRequestObject{}); r != (AddTrackerAttachment403Response{}) {
		t.Fatalf("add stub: %T", r)
	}
	if r, _ := s.DownloadTrackerAttachment(ctx, DownloadTrackerAttachmentRequestObject{}); r != (DownloadTrackerAttachment404Response{}) {
		t.Fatalf("download stub: %T", r)
	}

	// A super user who sends no body.
	s.SetTracker(tracker.NewService(nil))
	sctx := auth.WithIdentity(ctx, &auth.Identity{IdentityID: uuid.New(), Email: "ops@harbor.app", IsPlatformAdmin: true})
	if r, _ := s.AddTrackerComment(sctx, AddTrackerCommentRequestObject{Number: 1}); r == nil {
		t.Fatal("comment with no body: no answer")
	} else if e, ok := r.(AddTrackerComment400JSONResponse); !ok || e.Message == "" {
		t.Fatalf("comment with no body: %#v", r)
	}
	if r, _ := s.UpdateTrackerComment(sctx, UpdateTrackerCommentRequestObject{Number: 1}); r == nil {
		t.Fatal("edit with no body: no answer")
	} else if e, ok := r.(UpdateTrackerComment400JSONResponse); !ok || e.Message == "" {
		t.Fatalf("edit with no body: %#v", r)
	}
	if r, _ := s.UpdateTrackerEmailSettings(sctx, UpdateTrackerEmailSettingsRequestObject{}); r == nil {
		t.Fatal("settings with no body: no answer")
	} else if e, ok := r.(UpdateTrackerEmailSettings400JSONResponse); !ok || e.Message == "" {
		t.Fatalf("settings with no body: %#v", r)
	}
	// An empty comment is refused before the database (the field is named).
	if r, _ := s.AddTrackerComment(sctx, AddTrackerCommentRequestObject{Number: 1, Body: &AddTrackerCommentJSONRequestBody{Body: " "}}); r == nil {
		t.Fatal("empty comment: no answer")
	} else if e, ok := r.(AddTrackerComment400JSONResponse); !ok || e.Field == nil || *e.Field != "body" {
		t.Fatalf("empty comment: %#v", r)
	}
	if r, _ := s.UpdateTrackerComment(sctx, UpdateTrackerCommentRequestObject{Number: 1, Body: &UpdateTrackerCommentJSONRequestBody{Body: ""}}); r == nil {
		t.Fatal("empty edit: no answer")
	} else if e, ok := r.(UpdateTrackerComment400JSONResponse); !ok || e.Field == nil || *e.Field != "body" {
		t.Fatalf("empty edit: %#v", r)
	}
	if r, _ := s.GetTrackerCharts(ctx, GetTrackerChartsRequestObject{}); r != (GetTrackerCharts403Response{}) {
		t.Fatalf("charts with no super user: %T", r)
	}
	badRange := TrackerChartRange("7d")
	if r, _ := s.GetTrackerCharts(sctx, GetTrackerChartsRequestObject{Params: GetTrackerChartsParams{Range: &badRange}}); r == nil {
		t.Fatal("charts with bad range: no answer")
	} else if e, ok := r.(GetTrackerCharts400JSONResponse); !ok || e.Field == nil || *e.Field != "range" {
		t.Fatalf("charts with bad range: %#v", r)
	}
}

// The hand-mounted file routes (#304) check the super user again, and refuse an item number
// that is not a number.
func TestTrackerAttachmentHandlersGuard(t *testing.T) {
	s := &Server{}
	w := httptest.NewRecorder()
	s.handleAddTrackerAttachment(w, httptest.NewRequest(http.MethodPost, "/x", nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("add with no super user: %d", w.Code)
	}
	w = httptest.NewRecorder()
	s.handleTrackerAttachmentFile(w, httptest.NewRequest(http.MethodGet, "/x", nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("open with no super user: %d", w.Code)
	}
	s.SetTracker(tracker.NewService(nil))
	ctx := auth.WithIdentity(context.Background(), &auth.Identity{IdentityID: uuid.New(), Email: "ops@harbor.app", IsPlatformAdmin: true})
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("number", "abc")
	req := httptest.NewRequest(http.MethodPost, "/x", nil).WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx))
	w = httptest.NewRecorder()
	s.handleAddTrackerAttachment(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("add to item abc: %d", w.Code)
	}
}
