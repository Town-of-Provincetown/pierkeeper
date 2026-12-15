package api

import (
	"context"
	"errors"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
	"github.com/google/uuid"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPhotoDraftAuthenticationBoundaries(t *testing.T) {
	server := &Server{}
	tenantCtx := tenancy.WithTenant(context.Background(), &tenancy.Tenant{ID: uuid.New()})
	for _, test := range []struct {
		name string
		ctx  context.Context
		want int
	}{{"no municipality", context.Background(), 404}, {"no identity", tenantCtx, 401}} {
		t.Run(test.name, func(t *testing.T) {
			response, err := server.GetVesselPhotoDraft(test.ctx, GetVesselPhotoDraftRequestObject{})
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			if err := response.VisitGetVesselPhotoDraftResponse(w); err != nil {
				t.Fatal(err)
			}
			if w.Code != test.want {
				t.Fatal(w.Code)
			}
			deleted, err := server.DiscardVesselPhotoDraft(test.ctx, DiscardVesselPhotoDraftRequestObject{})
			if err != nil {
				t.Fatal(err)
			}
			w = httptest.NewRecorder()
			if err := deleted.VisitDiscardVesselPhotoDraftResponse(w); err != nil {
				t.Fatal(err)
			}
			if w.Code != test.want {
				t.Fatal(w.Code)
			}
			request := httptest.NewRequest(http.MethodPut, "/", nil).WithContext(test.ctx)
			w = httptest.NewRecorder()
			server.handleVesselPhotoDraftUpload(w, request)
			if w.Code != test.want {
				t.Fatal(w.Code)
			}
		})
	}
	memberCtx := auth.WithIdentity(tenantCtx, &auth.Identity{IdentityID: uuid.New(), Role: "user"})
	nilTenantAdminCtx := auth.WithIdentity(tenantCtx, &auth.Identity{IdentityID: uuid.New(), Role: auth.RoleAdmin})
	foreignTenantAdminCtx := auth.WithIdentity(tenantCtx, &auth.Identity{IdentityID: uuid.New(), TenantID: uuid.New(), Role: auth.RoleAdmin})
	for _, test := range []struct {
		ctx  context.Context
		want int
	}{
		{context.Background(), 404},
		{tenantCtx, 401},
		{memberCtx, 403},
		{nilTenantAdminCtx, 403},
		{foreignTenantAdminCtx, 403},
	} {
		response, err := server.GetAdminVesselPhotoDraft(test.ctx, GetAdminVesselPhotoDraftRequestObject{})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		if err := response.VisitGetAdminVesselPhotoDraftResponse(w); err != nil {
			t.Fatal(err)
		}
		if w.Code != test.want {
			t.Fatal(w.Code)
		}
		deleted, err := server.DiscardAdminVesselPhotoDraft(test.ctx, DiscardAdminVesselPhotoDraftRequestObject{})
		if err != nil {
			t.Fatal(err)
		}
		w = httptest.NewRecorder()
		if err := deleted.VisitDiscardAdminVesselPhotoDraftResponse(w); err != nil {
			t.Fatal(err)
		}
		if w.Code != test.want {
			t.Fatal(w.Code)
		}
		request := httptest.NewRequest(http.MethodPut, "/", nil).WithContext(test.ctx)
		w = httptest.NewRecorder()
		server.handleAdminVesselPhotoDraftUpload(w, request)
		if w.Code != test.want {
			t.Fatal(w.Code)
		}
	}
}

func TestPhotoDraftRefusalContract(t *testing.T) {
	for _, test := range []struct {
		err    error
		status int
	}{{vessels.ErrPhotoDraftNotFound, 404}, {vessels.ErrPhotoDraftExpired, 410}, {vessels.ErrPhotoDraftConflict, 409}, {vessels.ErrPhotoDraftQuota, 429}, {vessels.ErrPhotoTooLarge, 413}, {vessels.ErrNotOwner, 403}, {errors.New("storage down"), 0}} {
		status, message := photoDraftRefusal(test.err)
		if status != test.status || (status != 0 && message == "") {
			t.Fatal(test.err, status, message)
		}
	}
	for _, err := range []error{vessels.ErrPhotoDraftExpired, vessels.ErrPhotoDraftNotFound, vessels.ErrPhotoDraftConflict, vessels.ErrTooManyPhotos} {
		status, _, field, ok := chatRefusal(err)
		if !ok || status != 400 || field != "photoDraftIds" {
			t.Fatal(err, status, field, ok)
		}
	}
	if status, msg, field, ok := chatRefusal(vessels.ErrTooManyMsgPhotos); !ok || status != 400 || field != "photoIds" || msg != "Send at most 50 photos in one message." {
		t.Fatal(status, msg, field, ok)
	}
}

func TestCommitAdminVesselPhotoDraftsAuthAndRefusals(t *testing.T) {
	server := &Server{}
	tid := uuid.New()
	tenantCtx := tenancy.WithTenant(context.Background(), &tenancy.Tenant{ID: tid})
	memberCtx := auth.WithIdentity(tenantCtx, &auth.Identity{IdentityID: uuid.New(), Role: "user"})
	nilTenantAdminCtx := auth.WithIdentity(tenantCtx, &auth.Identity{IdentityID: uuid.New(), Role: auth.RoleAdmin})
	foreignTenantAdminCtx := auth.WithIdentity(tenantCtx, &auth.Identity{IdentityID: uuid.New(), TenantID: uuid.New(), Role: auth.RoleAdmin})
	for _, tc := range []struct {
		ctx  context.Context
		want int
	}{
		{context.Background(), 404},
		{tenantCtx, 401},
		{memberCtx, 403},
		{nilTenantAdminCtx, 403},
		{foreignTenantAdminCtx, 403},
	} {
		resp, err := server.CommitAdminVesselPhotoDrafts(tc.ctx, CommitAdminVesselPhotoDraftsRequestObject{Id: uuid.New()})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		if err := resp.VisitCommitAdminVesselPhotoDraftsResponse(w); err != nil {
			t.Fatal(err)
		}
		if w.Code != tc.want {
			t.Fatalf("status=%d, want %d", w.Code, tc.want)
		}
	}
	adminCtx := auth.WithIdentity(tenantCtx, &auth.Identity{IdentityID: uuid.New(), TenantID: tid, Role: "admin"})
	resp, err := server.CommitAdminVesselPhotoDrafts(adminCtx, CommitAdminVesselPhotoDraftsRequestObject{Id: uuid.New(), Body: nil})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if err := resp.VisitCommitAdminVesselPhotoDraftsResponse(w); err != nil {
		t.Fatal(err)
	}
	if w.Code != 400 {
		t.Fatalf("nil body status=%d, want 400", w.Code)
	}
	for _, tc := range []struct {
		err    error
		status int
		field  string
	}{
		{vessels.ErrNoBatchPhotos, 400, "photoDraftIds"},
		{vessels.ErrTooManyDraftBatch, 400, "photoDraftIds"},
		{vessels.ErrPhotoDraftNotFound, 400, "photoDraftIds"},
		{vessels.ErrPhotoDraftExpired, 400, "photoDraftIds"},
		{vessels.ErrPhotoDraftConflict, 400, "photoDraftIds"},
		{vessels.ErrTooManyPhotos, 400, "photoDraftIds"},
		{vessels.ErrCaptionTooLong, 400, "caption"},
		{vessels.ErrOwnerUnknown, 400, "sharedWithOwner"},
		{vessels.ErrNotFound, 404, ""},
		{errors.New("boom"), 0, ""},
	} {
		st, msg, field, ok := commitPhotoDraftRefusal(tc.err)
		if tc.status == 0 {
			if ok {
				t.Fatalf("expected non-refusal for %v", tc.err)
			}
			continue
		}
		if !ok || st != tc.status || field != tc.field || msg == "" {
			t.Fatalf("%v: got (%d, %q, %q, %v)", tc.err, st, msg, field, ok)
		}
	}
}

func TestListVesselPhotosAuthAndAdminChatBoundaries(t *testing.T) {
	server := &Server{}
	tid := uuid.New()
	tenantCtx := tenancy.WithTenant(context.Background(), &tenancy.Tenant{ID: tid})
	memberCtx := auth.WithIdentity(tenantCtx, &auth.Identity{IdentityID: uuid.New(), Role: "user"})
	nilTenantAdminCtx := auth.WithIdentity(tenantCtx, &auth.Identity{IdentityID: uuid.New(), Role: auth.RoleAdmin})
	foreignTenantAdminCtx := auth.WithIdentity(tenantCtx, &auth.Identity{IdentityID: uuid.New(), TenantID: uuid.New(), Role: auth.RoleAdmin})

	for _, tc := range []struct {
		ctx  context.Context
		want int
	}{
		{context.Background(), 404},
		{tenantCtx, 401},
	} {
		resp, err := server.ListVesselPhotos(tc.ctx, ListVesselPhotosRequestObject{Id: uuid.New()})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		if err := resp.VisitListVesselPhotosResponse(w); err != nil {
			t.Fatal(err)
		}
		if w.Code != tc.want {
			t.Fatalf("ListVesselPhotos status=%d, want %d", w.Code, tc.want)
		}
	}

	for _, tc := range []struct {
		ctx  context.Context
		want int
	}{
		{context.Background(), 404},
		{tenantCtx, 401},
		{memberCtx, 403},
		{nilTenantAdminCtx, 403},
		{foreignTenantAdminCtx, 403},
	} {
		resp, err := server.ListAdminVesselPhotos(tc.ctx, ListAdminVesselPhotosRequestObject{Id: uuid.New()})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		if err := resp.VisitListAdminVesselPhotosResponse(w); err != nil {
			t.Fatal(err)
		}
		if w.Code != tc.want {
			t.Fatalf("ListAdminVesselPhotos status=%d, want %d", w.Code, tc.want)
		}
	}
}
