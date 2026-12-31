package previewdb

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/jackc/pgx/v5"
)

// The demo people of a pull request preview. The sign-in page of the preview signs in as one
// of them with no password (POST /auth/preview-sign-in). Seed makes them in a preview only.
const (
	CustomerEmail  = "preview-customer@example.com"
	AdminEmail     = "preview-admin@example.com"
	SuperuserEmail = "preview-superuser@example.com"
)

// adminTown is the one municipality where the demo Admin works.
const adminTown = "provincetown-ma"

// OpenSignIn reports whether the sign-in with no password is on. It needs the name of a
// preview and a host that Railway generated for it. Dev, staging and production fail both.
func OpenSignIn(envName, platformHost string) bool {
	return IsPreview(envName) && strings.HasSuffix(strings.ToLower(platformHost), ".up.railway.app")
}

// ensureDemoPeople makes the demo people that are missing. It runs on every deploy and does not
// change a person that is there, so the changes of a reviewer stay.
func ensureDemoPeople(ctx context.Context, conn *pgx.Conn) error {
	for _, p := range []struct {
		email, name string
		superuser   bool
		records     string // adds the town records and the vessel; $1 identity, $2 email
	}{
		{CustomerEmail, "Casey Customer", false, `
			WITH member AS (
			  INSERT INTO users (tenant_id, identity_id, email, role)
			  SELECT id, $1::uuid, $2::text, 'user' FROM tenants WHERE slug = '` + adminTown + `'
			  RETURNING tenant_id
			)
			INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, vessel_type_name, name, length_ft)
			SELECT m.tenant_id, $1::uuid, vt.id, vt.name, 'Demo Tide', 24
			FROM member m
			JOIN LATERAL (SELECT id, name FROM vessel_types WHERE tenant_id = m.tenant_id ORDER BY position, id LIMIT 1) vt ON true`},
		{AdminEmail, "Avery Admin", false, `
			INSERT INTO users (tenant_id, identity_id, email, role, permissions)
			SELECT id, $1::uuid, $2::text, 'admin', ARRAY['messages.send', 'sales.record']
			FROM tenants WHERE slug = '` + adminTown + `'`},
		{SuperuserEmail, "Sam Superuser", true, ""},
	} {
		if err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			var id string
			err := tx.QueryRow(ctx, `SELECT identity_id::text FROM identity_emails WHERE email = $1`, p.email).Scan(&id)
			if err == nil || !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if err := tx.QueryRow(ctx,
				`INSERT INTO identities (display_name, is_platform_admin, status) VALUES ($1, $2, 'active') RETURNING id::text`,
				p.name, p.superuser).Scan(&id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx,
				`INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) VALUES ($1, $2, true, now())`,
				id, p.email); err != nil {
				return err
			}
			if p.records == "" {
				return nil
			}
			_, err = tx.Exec(ctx, p.records, id, p.email)
			return err
		}); err != nil {
			return fmt.Errorf("add the demo person %s: %w", p.email, err)
		}
	}
	// Three vessels with one name show how the pages tell them apart by the number.
	if _, err := conn.Exec(ctx, `
		INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft, field_values)
		SELECT u.tenant_id, u.identity_id, vt.id, vt.name, vt.slug, 'Sea Breeze', d.length_ft, jsonb_build_object(d.key, d.number)
		FROM users u
		JOIN identity_emails e ON e.identity_id = u.identity_id AND e.email = $1
		JOIN vessel_types vt ON vt.tenant_id = u.tenant_id AND vt.slug = 'powerboat'
		CROSS JOIN (VALUES ('registration_number', 'MS1234AB', 22), ('registration_number', 'MS5678CD', 28),
		  ('documentation_number', '1234567', 45)) AS d(key, number, length_ft)
		WHERE NOT EXISTS (
		  SELECT 1 FROM vessels v WHERE v.identity_id = u.identity_id AND d.number IN (v.field_values->>'registration_number', v.field_values->>'documentation_number')
		)`, CustomerEmail); err != nil {
		return fmt.Errorf("add the demo vessels with one name: %w", err)
	}
	// The harbormaster sees only the vessels that are registered in the municipality. This runs on
	// each deploy, so an older preview gets the registration too.
	if _, err := conn.Exec(ctx, `
		INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id)
		SELECT v.origin_tenant_id, v.id FROM vessels v
		JOIN identity_emails e ON e.identity_id = v.identity_id AND e.email = $1
		WHERE v.origin_tenant_id IS NOT NULL
		ON CONFLICT DO NOTHING`, CustomerEmail); err != nil {
		return fmt.Errorf("register the demo vessels: %w", err)
	}
	log.Print("preview seed: the demo people for the sign-in page are ready")
	return nil
}
