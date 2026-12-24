-- name: GetSchemaCounts :one
-- How many records of each kind one authority has, for the Schema page (GET /admin/schema/counts).
-- Runs inside WithTenantTx, so RLS scopes every table that carries tenant_id. Each number follows
-- the rule of the list page that shows those records. Change the two together.
SELECT
  (SELECT count(*) FROM users)::int AS people,
  (SELECT count(*) FROM users WHERE role = 'admin')::int AS admins,
  (SELECT count(*) FROM users WHERE role = 'user')::int AS customers,
  (SELECT count(*) FROM organization_town_records WHERE status = 'active')::int AS organizations,
  (SELECT count(*) FROM moorings WHERE removed_at IS NULL)::int AS moorings,
  ((SELECT count(*) FROM mooring_fields WHERE removed_at IS NULL)
    + (SELECT count(*) FROM restricted_areas WHERE removed_at IS NULL))::int AS areas,
  -- vessels has no tenant_id. The two link tables root each vessel in the authority (#181).
  (SELECT count(*) FROM vessels v WHERE v.id IN (
    SELECT tvu.vessel_id FROM tenant_vessel_usage tvu
    UNION
    SELECT pv.vessel_id FROM permit_vessels pv
  ))::int AS vessels,
  (SELECT count(*) FROM patons WHERE removed_at IS NULL)::int AS patons,
  (SELECT count(*) FROM vessel_types WHERE removed_at IS NULL)::int AS vessel_types,
  (SELECT count(*) FROM permit_types WHERE removed_at IS NULL)::int AS permit_types,
  (SELECT count(*) FROM products WHERE removed_at IS NULL)::int AS products,
  -- The "in review" stage of the Permits page: an application with no permit yet.
  (SELECT count(*) FROM permit_applications a
    WHERE a.status IN ('submitted', 'under_review', 'approved', 'awaiting_applicant', 'proposed')
      AND NOT EXISTS (SELECT 1 FROM permits p WHERE p.application_id = a.id))::int AS applications_in_review,
  (SELECT count(*) FROM permit_applications WHERE status IN ('waitlisted', 'offered'))::int AS waitlist_places,
  (SELECT count(*) FROM permits WHERE status = 'active')::int AS active_permits,
  (SELECT count(*) FROM sales)::int AS sales,
  (SELECT count(*) FROM charges WHERE status = 'owed')::int AS charges_owed,
  (SELECT count(*) FROM invoices WHERE status = 'open')::int AS open_invoices,
  (SELECT count(*) FROM payments WHERE status = 'succeeded')::int AS payments,
  (SELECT count(*) FROM mooring_inspections WHERE superseded_at IS NULL)::int AS inspections,
  (SELECT count(*) FROM log_entries WHERE superseded_at IS NULL)::int AS log_entries,
  ((SELECT count(*) FROM application_messages WHERE author_role <> 'system')
    + (SELECT count(*) FROM vessel_messages WHERE author_role <> 'system')
    + (SELECT count(*) FROM person_messages WHERE author_role <> 'system'))::int AS messages,
  (SELECT count(*) FROM broadcasts)::int AS notices;

-- name: GetPlatformSchemaCounts :one
-- The part of GET /admin/platform/schema/counts that no town scope limits: only tables without RLS.
-- A person, an organization or a vessel that two authorities use counts one time.
SELECT
  (SELECT count(*) FROM tenants)::int AS authorities,
  (SELECT count(*) FROM identities)::int AS people,
  (SELECT count(*) FROM identities WHERE is_platform_admin)::int AS superusers,
  (SELECT count(*) FROM organizations WHERE status = 'active')::int AS organizations,
  (SELECT count(*) FROM vessels)::int AS vessels,
  (SELECT count(*) FROM tracker_items)::int AS tracker_items,
  (SELECT count(*) FROM compliance_providers)::int AS compliance_providers,
  (SELECT count(*) FROM compliance_devices)::int AS compliance_devices,
  (SELECT count(*) FROM authority_sources)::int AS research_sources,
  (SELECT count(*) FROM authority_logos)::int AS research_logos;
