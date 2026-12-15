-- Granted permit instances (tenant-scoped; run inside WithTenantTx so RLS applies).
-- A permit is the granted outcome of a permit application: it records the holder,
-- the permit type, the permit number, an active/expired/revoked lifecycle status,
-- an optional validity period, and the spatial target it occupies (a mooring for the
-- built-in 'mooring' spatial_mode, or an inventory unit for 'inventory'). Written by
-- internal/applications when an application is granted; read for holder/admin views.

-- name: CreatePermit :one
INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id,
                     permit_number, status, period_start, period_end, field_values,
                     mooring_id, inventory_unit_id, conditional,
                     standard_conditions, special_conditions)
VALUES ($1, $2, sqlc.narg(application_id), $3, $4, $5,
        sqlc.narg(period_start), sqlc.narg(period_end), $6,
        sqlc.narg(mooring_id), sqlc.narg(inventory_unit_id), sqlc.arg(conditional),
        sqlc.arg(standard_conditions), sqlc.arg(special_conditions))
RETURNING id;

-- name: ListPermitsByHolder :many
SELECT pm.id, pm.tenant_id, pm.permit_type_id, pm.application_id, pm.holder_user_id,
       pm.permit_number, pm.status, pm.period_start, pm.period_end, pm.field_values,
       pm.mooring_id, pm.inventory_unit_id, pm.conditional,
       pm.standard_conditions, pm.special_conditions, pm.created_at,
       pt.name AS permit_type_name,
       COALESCE(ul.label, '')::text AS unit_label
FROM permits pm
JOIN permit_types pt ON pt.id = pm.permit_type_id
LEFT JOIN LATERAL (
  SELECT string_agg(CASE WHEN a2.kind = 'unit' AND a2.code <> '' THEN a2.code ELSE a2.name END, ' › ' ORDER BY array_position(u2.path, a2.id)) AS label
  FROM inventory_nodes u2 JOIN inventory_nodes a2 ON a2.id = ANY(u2.path)
  WHERE u2.id = pm.inventory_unit_id
) ul ON true
WHERE pm.holder_user_id = $1
ORDER BY pm.created_at DESC;

-- name: GetPermitForHolder :one
-- One granted permit, holder-scoped (RLS to the tenant + holder_user_id = me). Mirrors
-- ListPermitsByHolder's columns and adds the permit type's price/billing_period plus the
-- source application's vessel snapshot for the boater-facing permit detail page. Returns
-- pgx.ErrNoRows when the id isn't the caller's permit (→ 404 in the service).
SELECT pm.id, pm.tenant_id, pm.permit_type_id, pm.application_id, pm.holder_user_id,
       pm.permit_number, pm.status, pm.period_start, pm.period_end, pm.field_values,
       pm.mooring_id, pm.inventory_unit_id, pm.conditional,
       pm.standard_conditions, pm.special_conditions, pm.created_at,
       pt.name AS permit_type_name, pt.price_cents, pt.billing_period,
       pt.renewable, pt.renewal_grace_days,
       COALESCE(ul.label, '')::text AS unit_label,
       a.vessel_name, a.vessel_type, a.vessel_loa_ft
FROM permits pm
JOIN permit_types pt ON pt.id = pm.permit_type_id
LEFT JOIN LATERAL (
  SELECT string_agg(CASE WHEN a2.kind = 'unit' AND a2.code <> '' THEN a2.code ELSE a2.name END, ' › ' ORDER BY array_position(u2.path, a2.id)) AS label
  FROM inventory_nodes u2 JOIN inventory_nodes a2 ON a2.id = ANY(u2.path)
  WHERE u2.id = pm.inventory_unit_id
) ul ON true
LEFT JOIN permit_applications a ON a.id = pm.application_id
WHERE pm.id = $1 AND pm.holder_user_id = $2;

-- name: ListPermitsForTenant :many
SELECT pm.id, pm.tenant_id, pm.permit_type_id, pm.application_id, pm.holder_user_id,
       pm.permit_number, pm.status, pm.period_start, pm.period_end, pm.field_values,
       pm.mooring_id, pm.inventory_unit_id, pm.conditional,
       pm.standard_conditions, pm.special_conditions, pm.created_at,
       pt.name AS permit_type_name,
       COALESCE(ul.label, '')::text AS unit_label,
       ie.email AS holder_email, COALESCE(NULLIF(i.display_name, ''), i.phone) AS holder_name
FROM permits pm
JOIN permit_types pt ON pt.id = pm.permit_type_id
LEFT JOIN LATERAL (
  SELECT string_agg(CASE WHEN a2.kind = 'unit' AND a2.code <> '' THEN a2.code ELSE a2.name END, ' › ' ORDER BY array_position(u2.path, a2.id)) AS label
  FROM inventory_nodes u2 JOIN inventory_nodes a2 ON a2.id = ANY(u2.path)
  WHERE u2.id = pm.inventory_unit_id
) ul ON true
LEFT JOIN users u ON u.id = pm.holder_user_id
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
-- Optional: one customer's permits (the admin person page). NULL = every permit.
WHERE (sqlc.narg(holder_user_id)::uuid IS NULL OR pm.holder_user_id = sqlc.narg(holder_user_id))
ORDER BY pm.created_at DESC;

-- name: GetPermitForRenewal :one
-- One permit, holder-scoped (RLS to the tenant + holder_user_id = me), with everything the
-- boater self-renewal flow needs: the current period_end (the chain anchor), the type's
-- expiration/renewal policy (expiration_mode/interval/billing_period drive the next term;
-- renewable/renewal_grace_days gate the window), the type price/GL (snapshotted onto the
-- renewal charge), the holder's display name + the source application (for the HM-notify +
-- audit event). Returns pgx.ErrNoRows when the id isn't the caller's permit (→ 404).
-- Per-foot renewal re-reads the CURRENT vessel length (v.length_ft) rather than the
-- length frozen at grant, so swapping to a bigger boat reprices the next term. vessels is
-- global/non-RLS (0053), reached via the source application's vessel_id. When that vessel
-- is gone (ON DELETE SET NULL) we fall back to the application's snapshotted
-- vessel_loa_ft, so a deleted boat degrades to the grant-time price instead of $0.
SELECT pm.id, pm.application_id, pm.status, pm.period_end, pm.mooring_id,
       pt.name AS permit_type_name, pt.price_cents, g.code AS gl_code, pt.billing_period,
       pt.expiration_mode, pt.expiration_interval_months, pt.renewable, pt.renewal_grace_days,
       pt.pricing_mode, pt.minimum_charge_cents,
       -- The trailing 0 matters: a backfilled permit has no application and no vessel, so
       -- both sides are NULL. sqlc infers COALESCE as NOT NULL, and scanning NULL into
       -- float64 would fail and break renewal outright. 0 = "length unknown", which
       -- billing.PermitFeeCents treats as the minimum rather than a guess.
       COALESCE(
         (SELECT MAX(v2.length_ft)
          FROM permit_vessels pv
          JOIN vessels v2 ON v2.id = pv.vessel_id
          WHERE pv.permit_id = pm.id AND pv.status = 'approved'),
         v.length_ft, a.vessel_loa_ft, 0
       )::float8 AS charge_loa_ft,
       COALESCE(NULLIF(i.display_name, ''), i.phone) AS holder_name
FROM permits pm
JOIN permit_types pt ON pt.id = pm.permit_type_id
JOIN gl_codes g ON g.id = pt.gl_code_id
LEFT JOIN permit_applications a ON a.id = pm.application_id
LEFT JOIN vessels v ON v.id = a.vessel_id
LEFT JOIN users u ON u.id = pm.holder_user_id
LEFT JOIN identities i ON i.id = u.identity_id
WHERE pm.id = $1 AND pm.holder_user_id = $2;

-- name: RenewPermit :one
-- Extend a permit by one term: set it active, advance the period (start = old period_end,
-- end = the computed next-term end), and CLEAR the permit number (→ pending; the HM assigns a
-- new one via assign-number). Holder-scoped (id + holder_user_id). Returns the type + mooring
-- so the caller can route the renewal charge/notify.
-- Only an ACTIVE permit renews. A revoked or expired permit stays as it is (0 rows →
-- pgx.ErrNoRows → ErrNotRenewable). Without this guard, a revoked permit came back to life,
-- and on an inventory unit that was sold again it broke permits_active_unit_key.
UPDATE permits
SET status = 'active', period_start = $3, period_end = $4, permit_number = ''
WHERE id = $1 AND holder_user_id = $2 AND status = 'active'
RETURNING permit_type_id, mooring_id;

-- name: GetPermitForRevoke :one
-- Fetch the fields the revoke flow needs: the permit's id, its type (for waitlist
-- auto-offer routing), tenant, current status (only an 'active' permit is revocable),
-- and the source application (for the revoke audit event; null for backfilled permits).
SELECT id, tenant_id, permit_type_id, application_id, status FROM permits WHERE id = $1;

-- name: RevokePermit :exec
-- Flip an ACTIVE permit to 'revoked', freeing its slot/spot. Guarded to status='active'
-- so re-revoking a revoked/expired permit is a no-op (0 rows affected).
UPDATE permits SET status = 'revoked' WHERE id = $1 AND status = 'active';

-- name: AssignPermitNumber :one
-- Fill an EMPTY permit number on an active permit (the "pending the HM's number" signal),
-- finalizing a boater-driven grant. Guarded to permit_number='' so it only ever fills a
-- pending permit (re-assigning an already-numbered permit affects 0 rows → 404/409 by the
-- service). Returns mooring_id (to mirror the number onto the mooring's label) +
-- application_id (for the audit event; null for backfilled permits).
UPDATE permits SET permit_number = $2 WHERE id = $1 AND permit_number = '' RETURNING mooring_id, application_id;

-- name: SetMooringPermitNumber :exec
-- Mirror an assigned mooring's permit number + map label to the HM-assigned number (the
-- permit number IS the mooring's name on the map).
UPDATE moorings SET permit_number = $2, label = $2 WHERE id = $1 AND removed_at IS NULL;

-- name: CountPendingPermitNumber :one
-- Active permits awaiting an HM permit number (an empty permit_number = pending). Drives the
-- admin "Permits" nav badge.
SELECT COUNT(*) FROM permits WHERE status = 'active' AND permit_number = '';

-- name: GetPermitTypeWaitlistAutoOffer :one
-- Whether a permit type auto-offers the freed slot to the next waitlisted applicant
-- (used by the revoke flow). False → the HM offers manually.
SELECT waitlist_auto_offer FROM permit_types WHERE id = $1;

-- name: CountActivePermitsForType :one
-- "Sold" count for capacity_mode='fixed': active permits of this type. (Active-only,
-- matching UnitHasActivePermit semantics.)
SELECT COUNT(*) FROM permits WHERE permit_type_id = $1 AND status = 'active';

-- name: CountPermitsForType :one
-- ALL permits (any status) of this type — the deletion guard (permits.permit_type_id is a
-- RESTRICT FK, so even a revoked permit blocks DELETE).
SELECT COUNT(*) FROM permits WHERE permit_type_id = $1;

-- name: CountApplicationsForType :one
-- ALL applications of this type — the other RESTRICT FK that blocks deleting the type.
SELECT COUNT(*) FROM permit_applications WHERE permit_type_id = $1;

-- name: CountWaitlistedForType :one
-- Number of applications for a permit type currently "in line" (waitlisted OR offered) —
-- the HM admin "waiting" count for the permit-types catalog read.
SELECT COUNT(*) FROM permit_applications
WHERE permit_type_id = $1 AND status IN ('waitlisted','offered');

-- name: GetPermitViewByID :one
-- The full granted-permit record for the read-only permit show page (PermitView). No holder
-- filter — authorization (holder OR tenant admin) is enforced in the service; tenant RLS is the
-- boundary. LEFT JOINs the mooring (label + GeoJSON point) and the source application's vessel
-- snapshot so the page renders location + boat without extra round-trips.
SELECT pm.id, pm.application_id, pm.holder_user_id, pm.permit_number, pm.status,
       pm.period_start, pm.period_end, pm.field_values, pm.mooring_id, pm.inventory_unit_id,
       pm.conditional, pm.standard_conditions, pm.special_conditions, pm.created_at,
       pt.name AS permit_type_name, pt.price_cents, pt.billing_period,
       pt.pricing_mode, pt.minimum_charge_cents,
       pt.renewable, pt.renewal_grace_days,
       ie.email AS holder_email, COALESCE(NULLIF(i.display_name, ''), i.phone) AS holder_name,
       COALESCE(ul.label, '')::text AS unit_label,
       COALESCE(m.label, '') AS mooring_label,
       COALESCE(ST_AsGeoJSON(m.geom)::text, '')::text AS mooring_point_json,
       COALESCE(up.point, '')::text AS unit_point_json,
       a.vessel_name, a.vessel_type, a.vessel_loa_ft, a.created_at AS applied_at,
       ins.insured_name AS insurance_insured_name, ins.provider AS insurance_provider,
       ins.policy_number AS insurance_policy_number,
       ins.effective_date AS insurance_effective_date, ins.expiry_date AS insurance_expiry_date,
       ins.document_id AS insurance_document_id, ins.liability_limit_cents AS insurance_liability_limit_cents,
       ins.vessel_name AS insurance_vessel_name, ins.hull_id AS insurance_hull_id
FROM permits pm
JOIN permit_types pt ON pt.id = pm.permit_type_id
LEFT JOIN users u ON u.id = pm.holder_user_id
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
LEFT JOIN LATERAL (
  SELECT string_agg(CASE WHEN a2.kind = 'unit' AND a2.code <> '' THEN a2.code ELSE a2.name END, ' › ' ORDER BY array_position(u2.path, a2.id)) AS label
  FROM inventory_nodes u2 JOIN inventory_nodes a2 ON a2.id = ANY(u2.path)
  WHERE u2.id = pm.inventory_unit_id
) ul ON true
-- unit_point_json: where the spot is on the map — a point on the unit's own shape, else on the
-- nearest group above it that has one (path runs root → unit, so DESC walks unit → root).
LEFT JOIN LATERAL (
  SELECT ST_AsGeoJSON(ST_PointOnSurface(ST_MakeValid(a3.geom)))::text AS point
  FROM inventory_nodes u3 JOIN inventory_nodes a3 ON a3.id = ANY(u3.path)
  WHERE u3.id = pm.inventory_unit_id AND a3.geom IS NOT NULL
  ORDER BY array_position(u3.path, a3.id) DESC
  LIMIT 1
) up ON true
LEFT JOIN moorings m ON m.id = pm.mooring_id
LEFT JOIN permit_applications a ON a.id = pm.application_id
LEFT JOIN vessels av ON av.id = a.vessel_id
LEFT JOIN insurance_policies ins ON ins.id = av.insurance_policy_id
WHERE pm.id = $1;

-- name: GetPermitViewByNumber :one
-- Same as GetPermitViewByID but resolves a non-blank permit number (the pretty /permits/{number}
-- key). The partial unique index (migration 0058) guarantees at most one match per tenant.
SELECT pm.id, pm.application_id, pm.holder_user_id, pm.permit_number, pm.status,
       pm.period_start, pm.period_end, pm.field_values, pm.mooring_id, pm.inventory_unit_id,
       pm.conditional, pm.standard_conditions, pm.special_conditions, pm.created_at,
       pt.name AS permit_type_name, pt.price_cents, pt.billing_period,
       pt.pricing_mode, pt.minimum_charge_cents,
       pt.renewable, pt.renewal_grace_days,
       ie.email AS holder_email, COALESCE(NULLIF(i.display_name, ''), i.phone) AS holder_name,
       COALESCE(ul.label, '')::text AS unit_label,
       COALESCE(m.label, '') AS mooring_label,
       COALESCE(ST_AsGeoJSON(m.geom)::text, '')::text AS mooring_point_json,
       COALESCE(up.point, '')::text AS unit_point_json,
       a.vessel_name, a.vessel_type, a.vessel_loa_ft, a.created_at AS applied_at,
       ins.insured_name AS insurance_insured_name, ins.provider AS insurance_provider,
       ins.policy_number AS insurance_policy_number,
       ins.effective_date AS insurance_effective_date, ins.expiry_date AS insurance_expiry_date,
       ins.document_id AS insurance_document_id, ins.liability_limit_cents AS insurance_liability_limit_cents,
       ins.vessel_name AS insurance_vessel_name, ins.hull_id AS insurance_hull_id
FROM permits pm
JOIN permit_types pt ON pt.id = pm.permit_type_id
LEFT JOIN users u ON u.id = pm.holder_user_id
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
LEFT JOIN LATERAL (
  SELECT string_agg(CASE WHEN a2.kind = 'unit' AND a2.code <> '' THEN a2.code ELSE a2.name END, ' › ' ORDER BY array_position(u2.path, a2.id)) AS label
  FROM inventory_nodes u2 JOIN inventory_nodes a2 ON a2.id = ANY(u2.path)
  WHERE u2.id = pm.inventory_unit_id
) ul ON true
-- unit_point_json: where the spot is on the map — a point on the unit's own shape, else on the
-- nearest group above it that has one (path runs root → unit, so DESC walks unit → root).
LEFT JOIN LATERAL (
  SELECT ST_AsGeoJSON(ST_PointOnSurface(ST_MakeValid(a3.geom)))::text AS point
  FROM inventory_nodes u3 JOIN inventory_nodes a3 ON a3.id = ANY(u3.path)
  WHERE u3.id = pm.inventory_unit_id AND a3.geom IS NOT NULL
  ORDER BY array_position(u3.path, a3.id) DESC
  LIMIT 1
) up ON true
LEFT JOIN moorings m ON m.id = pm.mooring_id
LEFT JOIN permit_applications a ON a.id = pm.application_id
LEFT JOIN vessels av ON av.id = a.vessel_id
LEFT JOIN insurance_policies ins ON ins.id = av.insurance_policy_id
WHERE pm.permit_number = $1 AND pm.permit_number <> '';

-- name: GetPermitViewByApplicationID :one
-- Resolve a granted permit from its source application id (so a /permits/{application-uuid} URL
-- for an already-granted application shows the GRANTED permit, not the application phase). One
-- permit per application today; newest wins defensively.
SELECT pm.id, pm.application_id, pm.holder_user_id, pm.permit_number, pm.status,
       pm.period_start, pm.period_end, pm.field_values, pm.mooring_id, pm.inventory_unit_id,
       pm.conditional, pm.standard_conditions, pm.special_conditions, pm.created_at,
       pt.name AS permit_type_name, pt.price_cents, pt.billing_period,
       pt.pricing_mode, pt.minimum_charge_cents,
       pt.renewable, pt.renewal_grace_days,
       ie.email AS holder_email, COALESCE(NULLIF(i.display_name, ''), i.phone) AS holder_name,
       COALESCE(ul.label, '')::text AS unit_label,
       COALESCE(m.label, '') AS mooring_label,
       COALESCE(ST_AsGeoJSON(m.geom)::text, '')::text AS mooring_point_json,
       COALESCE(up.point, '')::text AS unit_point_json,
       a.vessel_name, a.vessel_type, a.vessel_loa_ft, a.created_at AS applied_at,
       ins.insured_name AS insurance_insured_name, ins.provider AS insurance_provider,
       ins.policy_number AS insurance_policy_number,
       ins.effective_date AS insurance_effective_date, ins.expiry_date AS insurance_expiry_date,
       ins.document_id AS insurance_document_id, ins.liability_limit_cents AS insurance_liability_limit_cents,
       ins.vessel_name AS insurance_vessel_name, ins.hull_id AS insurance_hull_id
FROM permits pm
JOIN permit_types pt ON pt.id = pm.permit_type_id
LEFT JOIN users u ON u.id = pm.holder_user_id
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
LEFT JOIN LATERAL (
  SELECT string_agg(CASE WHEN a2.kind = 'unit' AND a2.code <> '' THEN a2.code ELSE a2.name END, ' › ' ORDER BY array_position(u2.path, a2.id)) AS label
  FROM inventory_nodes u2 JOIN inventory_nodes a2 ON a2.id = ANY(u2.path)
  WHERE u2.id = pm.inventory_unit_id
) ul ON true
-- unit_point_json: where the spot is on the map — a point on the unit's own shape, else on the
-- nearest group above it that has one (path runs root → unit, so DESC walks unit → root).
LEFT JOIN LATERAL (
  SELECT ST_AsGeoJSON(ST_PointOnSurface(ST_MakeValid(a3.geom)))::text AS point
  FROM inventory_nodes u3 JOIN inventory_nodes a3 ON a3.id = ANY(u3.path)
  WHERE u3.id = pm.inventory_unit_id AND a3.geom IS NOT NULL
  ORDER BY array_position(u3.path, a3.id) DESC
  LIMIT 1
) up ON true
LEFT JOIN moorings m ON m.id = pm.mooring_id
LEFT JOIN permit_applications a ON a.id = pm.application_id
LEFT JOIN vessels av ON av.id = a.vessel_id
LEFT JOIN insurance_policies ins ON ins.id = av.insurance_policy_id
WHERE pm.application_id = $1
ORDER BY pm.created_at DESC
LIMIT 1;

-- name: GetGrantApprover :one
-- Best-effort "approved by": the admin actor on the application's grant event. NULL display_name
-- / pgx.ErrNoRows when there's no admin grant event (system/boater-driven grant). Used by the
-- permit show page only for granted permits.
SELECT i.display_name AS approver_name
FROM permit_application_events e
LEFT JOIN users u ON u.id = e.actor_user_id
LEFT JOIN identities i ON i.id = COALESCE(e.actor_identity_id, u.identity_id)
WHERE e.application_id = $1 AND e.to_status = 'granted' AND e.actor_kind = 'admin'
ORDER BY e.created_at DESC
LIMIT 1;

-- name: LastPermitNumberForType :one
-- The newest numbered permit of a type: the issue form suggests the next number from it.
SELECT permit_number FROM permits
WHERE permit_type_id = $1 AND permit_number <> ''
ORDER BY created_at DESC
LIMIT 1;
