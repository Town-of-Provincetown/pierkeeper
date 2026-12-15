package auth

import (
	"context"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/google/uuid"
)

const TestLoginGrantKey = "test_login_grant"
const TestLoginUntilKey = "test_login_until"

// TestLoginSessionValid keeps marked sessions bound to the enabled deployment and expiry.
func TestLoginSessionValid(ctx context.Context, m *scs.SessionManager, grant string) bool {
	stored := m.GetString(ctx, TestLoginGrantKey)
	return stored == "" || (grant != "" && stored == grant && time.Now().Unix() < m.GetInt64(ctx, TestLoginUntilKey))
}

type TestUser struct {
	IdentityID  uuid.UUID
	Email       string
	DisplayName string
	Group       string
}

// TestLoginUsers returns claimed, active accounts within the current host's scope: the records of
// the town (or the platform admins at the root), and the people with no record in any town.
func (s *Service) TestLoginUsers(ctx context.Context) ([]TestUser, error) {
	out := []TestUser{}
	if tenant, ok := tenancy.FromContext(ctx); ok {
		err := s.store.WithTenantTx(ctx, tenant.ID, func(q *gen.Queries) error {
			rows, err := q.ListTestLoginTenantUsers(ctx, tenant.ID)
			if err != nil {
				return err
			}
			for _, row := range rows {
				group := "person"
				if row.Role == RoleAdmin {
					group = "admin"
				} else if row.Role != RoleUser {
					continue
				}
				// A super user with a record in the town is listed by his role there. The
				// "platformAdmin" group exists only at the root.
				out = append(out, TestUser{row.ID, row.Email, row.DisplayName, group})
			}
			// A person with no record in any town signs in too. Sign-up makes this state.
			only, err := q.ListTestLoginSignedUpOnlyInTenant(ctx)
			if err != nil {
				return err
			}
			for _, row := range only {
				out = append(out, TestUser{row.ID, row.Email, row.DisplayName, "person"})
			}
			return nil
		})
		return out, err
	}
	rows, err := s.store.Queries().ListTestLoginPlatformUsers(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out = append(out, TestUser{row.ID, row.Email, row.DisplayName, "platformAdmin"})
	}
	only, err := s.store.Queries().ListTestLoginSignedUpOnlyAtRoot(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range only {
		out = append(out, TestUser{row.ID, row.Email, row.DisplayName, "person"})
	}
	return out, nil
}
