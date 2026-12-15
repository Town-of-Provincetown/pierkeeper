package api

import (
	"context"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/google/uuid"
)

func TestPasswordPolicyReturnsBadRequest(t *testing.T) {
	s := &Server{auth: auth.NewService(nil, nil, nil, nil)}
	ctx := tenancy.WithTenant(context.Background(), &tenancy.Tenant{ID: uuid.New()})
	registered, err := s.Register(ctx, RegisterRequestObject{Body: &RegisterJSONRequestBody{Password: "short"}})
	if err != nil {
		t.Fatal(err)
	}
	if response, ok := registered.(Register400JSONResponse); !ok || response.Field == nil || *response.Field != "password" || response.Message == "" {
		t.Fatalf("register response: %T", registered)
	}
	reset, err := s.SetPassword(ctx, SetPasswordRequestObject{Body: &SetPasswordJSONRequestBody{Token: "unconsumed-token", Password: "short"}})
	if err != nil {
		t.Fatal(err)
	}
	if response, ok := reset.(SetPassword400JSONResponse); !ok || response.Field == nil || *response.Field != "password" || response.Message == "" {
		t.Fatalf("set password response: %T", reset)
	}
}
