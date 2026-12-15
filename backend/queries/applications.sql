-- Mooring application + lifecycle queries. Run inside WithTenantTx (RLS scopes them).
-- Geometry crosses sqlc only as GeoJSON text. The Submit flow composes several of
-- these (plus ValidateMooringPoint / GetUserByEmail / CreateUserAccount / CreateMooring)
-- in ONE transaction for atomicity.

-- name: GetMooringPermitTypeID :one
-- The tenant's built-in Mooring permit type (RLS-scoped). Mooring applications reference it
-- so permit_applications.permit_type_id (NOT NULL since migration 0025) is always populated.
-- Carries the capacity-driven waitlist policy so the fallback (back-compat) path can decide
-- sell vs waitlist vs sold-out without a second lookup.
SELECT id, name, waitlist_mode, capacity_mode, capacity, requires_vessel
FROM permit_types WHERE spatial_mode = 'mooring' AND removed_at IS NULL LIMIT 1;

-- name: GetActivePermitType :one
-- An explicitly-requested permit type (RLS-scoped to the tenant). Must be active.
-- Carries the capacity-driven waitlist policy (waitlist_mode/capacity_mode/capacity)
-- that Submit reads to decide sell vs waitlist vs sold-out.
SELECT id, name, spatial_mode, active, waitlist_mode, capacity_mode, capacity,
       requires_vessel
FROM permit_types WHERE id = $1 AND removed_at IS NULL;

-- name: GetPermitTypeGrantInfo :one
-- The spatial/billing/expiration facts needed when granting an application of this type
-- (RLS-scoped). billing_period drives pricing; expiration_mode/expiration_interval_months
-- drive the granted permit's period_end (expiry) via permitExpiry.
SELECT pt.spatial_mode, pt.billing_period, pt.price_cents, g.code AS gl_code, pt.name,
       pt.expiration_mode, pt.expiration_interval_months,
       pt.pricing_mode, pt.minimum_charge_cents, pt.standard_conditions
FROM permit_types pt JOIN gl_codes g ON g.id = pt.gl_code_id
WHERE pt.id = $1;

-- name: ListFieldsForPermitType :many
SELECT id, label, field_type, requirement, options, config, hm_assigned FROM permit_type_fields
WHERE permit_type_id = $1 ORDER BY position;


-- name: NextApplicationNumber :one
-- The next per-tenant monotonic application number (RLS-scoped inside WithTenantTx — counts
-- only the current tenant's rows). MAX+1; the UNIQUE(tenant_id, application_number) constraint
-- is the backstop against a low-volume submit race (a documented accepted limitation).
SELECT COALESCE(MAX(application_number), 0) + 1 FROM permit_applications;

-- name: CreateApplication :one
INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, kind, requested_point, mooring_field_id, mooring_id, note,
                                  applicant_phone, vessel_name, vessel_type, vessel_loa_ft, vessel_draft_ft, vessel_id,
                                  field_values, inventory_unit_id, status, waitlisted_at, application_number)
VALUES ($1, $2, $3, $4,
        CASE WHEN sqlc.narg(point)::text IS NULL THEN NULL
             ELSE ST_SetSRID(ST_GeomFromGeoJSON(sqlc.narg(point)), 4326) END,
        sqlc.narg(mooring_field_id), sqlc.narg(mooring_id), $5,
        $6, $7, $8, sqlc.narg(vessel_loa_ft), sqlc.narg(vessel_draft_ft), sqlc.narg(vessel_id),
        sqlc.arg(field_values), sqlc.narg(inventory_unit_id), sqlc.arg(status), sqlc.narg(waitlisted_at), sqlc.arg(application_number))
RETURNING id, status;

-- name: GetApplication :one
SELECT id, user_id, kind, status, mooring_id, mooring_field_id, created_at, application_number,
       COALESCE(ST_AsGeoJSON(requested_point)::text, '')::text AS point_json
FROM permit_applications WHERE id = $1;

-- name: SetApplicationStatus :exec
UPDATE permit_applications SET status = $2, updated_at = now() WHERE id = $1;

-- name: SetApplicationMooring :exec
UPDATE permit_applications SET mooring_id = $2, updated_at = now() WHERE id = $1;

-- name: InsertApplicationEvent :exec
INSERT INTO permit_application_events (tenant_id, application_id, from_status, to_status, actor_user_id, actor_identity_id, actor_kind, note)
VALUES ($1, $2, $3, $4, $5, sqlc.narg(actor_identity_id), $6, $7);

-- name: CountOpenApplications :one
SELECT count(*)::int FROM permit_applications
WHERE status IN ('submitted', 'under_review', 'proposed');

-- name: ListApplicationsForQueue :many
-- Each application with what the console card shows at a glance: the granted permit (its
-- number and status, NULL before a grant) and the record's charges. The charges match by
-- application id OR the permit's id, like ListChargesForPermitRecord. The caller turns
-- charge_statuses into one payment state with billing.StatusForLines.
SELECT a.id, a.kind, a.status, a.note, a.created_at, a.application_number, a.waitlisted_at,
       COALESCE(ST_AsGeoJSON(a.requested_point)::text, '')::text AS point_json, a.mooring_id,
       a.applicant_phone, a.vessel_name, a.vessel_type, a.vessel_loa_ft,
       a.field_values, pt.name AS permit_type_name,
       COALESCE(ie.email, '')::text AS applicant_email, i.display_name AS applicant_name,
       -- '' when there is no permit: sqlc infers these LATERAL columns as NOT NULL, and a
       -- NULL would fail to scan. permit_status '' is the "no permit yet" signal.
       COALESCE(pm.permit_number, '')::text AS permit_number,
       COALESCE(pm.status, '')::text AS permit_status,
       ch.charge_statuses::text[] AS charge_statuses, ch.balance_cents::int AS balance_cents,
       ch.paid_cents::int AS paid_cents, ch.billed_cents::int AS billed_cents,
       ch.payment_failed::bool AS payment_failed,
       pt.price_cents, pt.pricing_mode, pt.minimum_charge_cents
FROM permit_applications a
  JOIN users u ON u.id = a.user_id
  JOIN identities i ON i.id = u.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
  JOIN permit_types pt ON pt.id = a.permit_type_id
  LEFT JOIN LATERAL (
    SELECT p.id, p.permit_number, p.status FROM permits p
    WHERE p.application_id = a.id
    ORDER BY p.created_at DESC LIMIT 1
  ) pm ON true
  LEFT JOIN LATERAL (
    SELECT COALESCE(array_agg(c.status ORDER BY c.created_at), '{}') AS charge_statuses,
           COALESCE(sum(c.amount_cents) FILTER (WHERE c.status = 'owed'), 0) AS balance_cents,
           COALESCE(sum(c.amount_cents) FILTER (WHERE c.status = 'paid' AND c.kind = 'permit_fee'), 0) AS paid_cents,
           COALESCE(sum(c.amount_cents) FILTER (WHERE c.status IN ('owed','paid') AND c.kind = 'permit_fee'), 0) AS billed_cents,
           -- A failed bank payment re-owes its lines and keeps the link to it (payment_id).
           -- A later payment overwrites payment_id, which clears this flag.
           COALESCE(bool_or(c.status = 'owed' AND fp.ach_failed_at IS NOT NULL), false) AS payment_failed
    FROM charges c
      LEFT JOIN payments fp ON fp.id = c.payment_id
    WHERE c.application_id = a.id OR (pm.id IS NOT NULL AND c.permit_id = pm.id)
  ) ch ON true
-- Optional: one customer's applications (the admin person page). NULL = every application.
WHERE (sqlc.narg(user_id)::uuid IS NULL OR a.user_id = sqlc.narg(user_id))
ORDER BY a.created_at DESC;

-- name: ListMyApplications :many
SELECT a.id, a.kind, a.status, a.note, a.created_at, a.application_number, a.waitlisted_at,
       COALESCE(ST_AsGeoJSON(a.requested_point)::text, '')::text AS point_json,
       COALESCE(ST_AsGeoJSON(a.proposed_point)::text, '')::text AS proposed_point_json, a.mooring_id,
       a.field_values, pt.name AS permit_type_name
FROM permit_applications a JOIN permit_types pt ON pt.id = a.permit_type_id
WHERE a.user_id = $1 ORDER BY a.created_at DESC;

-- name: ClaimMooringIfAvailable :one
UPDATE moorings SET status = 'applied_for'
WHERE moorings.id = $1
  AND moorings.status = 'available'
  AND moorings.removed_at IS NULL
  AND NOT EXISTS (
    SELECT 1 FROM mooring_tenure_history mth
    WHERE mth.mooring_id = moorings.id
      AND mth.ended_recorded_at IS NULL
  )
RETURNING moorings.id;

-- name: ReleaseMooring :exec
UPDATE moorings SET status = 'available'
WHERE moorings.id = $1
  AND moorings.status = 'applied_for'
  AND moorings.removed_at IS NULL
  AND NOT EXISTS (
    SELECT 1 FROM mooring_tenure_history mth
    WHERE mth.mooring_id = moorings.id
      AND mth.ended_recorded_at IS NULL
  );

-- name: GetApplicationForAdmin :one
SELECT a.id, a.user_id, a.kind, a.status, a.mooring_id, a.mooring_field_id, a.note,
       a.created_at, a.application_number, a.vessel_id, a.offered_mooring_id,
       a.waitlisted_at, COALESCE(a.rejected_mooring_offers, 0)::int AS rejected_offers,
       a.public_waitlist_details,
       COALESCE(NULLIF(BTRIM(om.label), ''), '')::text AS offered_mooring_label,
       COALESCE(ST_AsGeoJSON(om.geom)::text, '')::text AS offered_mooring_point_json,
       a.permit_type_id, a.field_values, a.inventory_unit_id, pt.name AS permit_type_name,
       COALESCE(ST_AsGeoJSON(a.requested_point)::text, '')::text AS point_json,
       COALESCE(ST_AsGeoJSON(a.proposed_point)::text, '')::text AS proposed_point_json,
       a.proposed_permit_number,
       a.applicant_phone, a.vessel_name, a.vessel_type, a.vessel_loa_ft, a.vessel_draft_ft,
       COALESCE(ie.email, '')::text AS applicant_email, i.display_name AS applicant_name,
       u.status AS applicant_account_status, ie.verified_at AS applicant_email_verified_at,
       u.created_at AS applicant_created_at
FROM permit_applications a
  JOIN users u ON u.id = a.user_id
  JOIN identities i ON i.id = u.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
  JOIN permit_types pt ON pt.id = a.permit_type_id
  LEFT JOIN moorings om ON om.id = a.offered_mooring_id AND om.tenant_id = a.tenant_id
WHERE a.id = $1;

-- name: ListApplicationEvents :many
-- The status/audit history for an application (tenant-scoped via RLS). actor_email/name are
-- NULL for system events (actor_user_id and actor_identity_id both NULL).
SELECT e.from_status, e.to_status, e.actor_kind, e.note, e.created_at,
       ie.email AS actor_email, i.display_name AS actor_name
FROM permit_application_events e
LEFT JOIN users u ON u.id = e.actor_user_id
LEFT JOIN identities i ON i.id = COALESCE(e.actor_identity_id, u.identity_id)
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE e.application_id = $1
ORDER BY e.created_at;

-- name: InsertApplicationMessage :one
-- A thread message on an application (tenant-scoped via RLS). author_user_id is NULL for a
-- system message or a Superuser reply; author_role is 'hm' | 'applicant' | 'system'.
INSERT INTO application_messages (tenant_id, application_id, author_user_id, author_identity_id, author_role, body)
VALUES ($1, $2, sqlc.narg(author_user_id), sqlc.narg(author_identity_id), $3, $4)
RETURNING id, created_at;

-- name: ListApplicationMessages :many
-- The HM↔applicant thread for an application, oldest first (tenant-scoped via RLS).
-- author_name/email are NULL for a system message (author_user_id and author_identity_id both NULL).
SELECT m.id, m.author_role, m.body, m.created_at,
       i.display_name AS author_name, ie.email AS author_email,
       (m.author_user_id IS NULL AND m.author_identity_id IS NOT NULL)::bool AS is_platform_actor
FROM application_messages m
LEFT JOIN users u ON u.id = m.author_user_id
LEFT JOIN identities i ON i.id = COALESCE(m.author_identity_id, u.identity_id)
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE m.application_id = $1
ORDER BY m.created_at;

-- name: SetApplicationProposal :exec
UPDATE permit_applications
SET proposed_point = ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(point)), 4326),
    proposed_permit_number = $2, updated_at = now()
WHERE id = $1;

-- name: CreateAssignedMooring :one
-- reserved_radius_m: the swing radius sized from the vessel LOA at grant; NULL when the
-- application carries no LOA (preserves the legacy NULL-radius behavior).
INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label,
                      permit_number, holder_name, vessel_name, vessel_type, vessel_loa_ft,
                      reserved_radius_m)
VALUES ($1, ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(geom)), 4326), 'assigned', $2, sqlc.arg(label),
        $3, $4, $5, $6, sqlc.narg(vessel_loa_ft),
        sqlc.narg(reserved_radius_m))
RETURNING id;

-- name: AssignExistingMooring :execrows
-- reserved_radius_m partial-update: COALESCE leaves the existing value when the grant carries
-- no sized radius (nil), else stamps the swing radius sized from the vessel LOA.
-- label: the permit number is the mooring's name on the map — set it from $3 when one was
-- assigned (non-empty), else keep the existing label.
-- Guarded against double-assignment when an active tenure interval already exists.
UPDATE moorings SET status = 'assigned', owner_user_id = $2,
       permit_number = $3, holder_name = $4, vessel_name = $5, vessel_type = $6,
       vessel_loa_ft = sqlc.narg(vessel_loa_ft),
       reserved_radius_m = COALESCE(sqlc.narg(reserved_radius_m), reserved_radius_m),
       label = CASE WHEN $3 <> '' THEN $3 ELSE moorings.label END
WHERE moorings.id = $1
  AND moorings.removed_at IS NULL
  AND NOT EXISTS (
    SELECT 1 FROM mooring_tenure_history mth
    WHERE mth.mooring_id = moorings.id
      AND mth.ended_recorded_at IS NULL
  );

-- name: CreateAppliedForMooring :one
-- A point application reserves a placeholder mooring at the requested point AT SUBMIT (status
-- 'applied_for'), sized by the vessel's swing radius, so the pending spot is visible on the
-- public map and the placement validator blocks conflicting applications nearby. Grant later
-- flips this same mooring to 'assigned' (AssignPointMooring); reject/withdraw soft-deletes it
-- (DeleteAppliedForMooring). reserved_radius_m is NULL when the application carries no LOA.
INSERT INTO moorings (tenant_id, geom, status, label, reserved_radius_m)
VALUES ($1, ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(geom)), 4326), 'applied_for', sqlc.arg(label),
        sqlc.narg(reserved_radius_m))
RETURNING id;

-- name: AssignPointMooring :execrows
-- Flip a point application's applied_for placeholder mooring to 'assigned' AND move its geom to
-- the final point (the HM may have dragged the pin at grant). reserved_radius_m COALESCEs:
-- leaves the existing value when the grant carries no sized radius (nil), else stamps the swing
-- radius sized from the vessel LOA.
-- Guarded against double-assignment when an active tenure interval already exists.
UPDATE moorings SET status = 'assigned',
       geom = ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(geom)), 4326),
       owner_user_id = $2, permit_number = $3, holder_name = $4,
       vessel_name = $5, vessel_type = $6, vessel_loa_ft = sqlc.narg(vessel_loa_ft),
       reserved_radius_m = COALESCE(sqlc.narg(reserved_radius_m), reserved_radius_m),
       label = CASE WHEN $3 <> '' THEN $3 ELSE moorings.label END
WHERE moorings.id = $1
  AND moorings.removed_at IS NULL
  AND NOT EXISTS (
    SELECT 1 FROM mooring_tenure_history mth
    WHERE mth.mooring_id = moorings.id
      AND mth.ended_recorded_at IS NULL
  );

-- name: DeleteAppliedForMooring :exec
-- Soft-delete a point application's placeholder mooring on reject/withdraw. Guarded to
-- active status 'applied_for' and no active tenure so an already-granted mooring is never removed.
UPDATE moorings SET removed_at = now()
WHERE moorings.id = $1
  AND moorings.status = 'applied_for'
  AND moorings.removed_at IS NULL
  AND NOT EXISTS (
    SELECT 1 FROM mooring_tenure_history mth
    WHERE mth.mooring_id = moorings.id
      AND mth.ended_recorded_at IS NULL
  );

-- ---------- expiration engine (slice 3a) ----------

-- name: ListExpiringPermits :many
-- Every active permit that has an expiry date (period_end), joined to its type's renewal +
-- spatial facts and holder contact info so the daily sweep can send tracked renewal notices
-- and warnings, drive grace → expired transitions, and free the spot.
-- RLS scopes permits/permit_types/users to the tenant. Permits without an expiry (period_end NULL)
-- never lapse and are excluded.
SELECT p.id, p.permit_type_id, p.application_id, p.holder_user_id, p.permit_number,
       p.period_end, p.mooring_id, p.inventory_unit_id,
       pt.name AS permit_type_name, pt.renewable, pt.renewal_grace_days, pt.spatial_mode,
       COALESCE(ie.email, '')::text AS holder_email,
       COALESCE(NULLIF(i.display_name, ''), i.phone, '')::text AS holder_name
FROM permits p
JOIN permit_types pt ON pt.id = p.permit_type_id
LEFT JOIN users u ON u.id = p.holder_user_id
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE p.status = 'active' AND p.period_end IS NOT NULL;

-- name: ExpirePermit :execrows
-- Flip an ACTIVE permit to 'expired'. Guarded to status='active' so a re-run of the sweep
-- (idempotent) never double-expires; 0 rows affected when already expired/revoked.
UPDATE permits SET status = 'expired' WHERE id = $1 AND status = 'active';

-- name: SetMooringStatus :exec
-- Set a mooring's lifecycle status (used by the expiration sweep to drive assigned →
-- expired_reserved → expired/applied_for, and back to assigned on renewal). RLS-scoped.
UPDATE moorings SET status = $2 WHERE id = $1 AND removed_at IS NULL;

-- name: GetMooringStatus :one
SELECT status FROM moorings WHERE id = $1 AND removed_at IS NULL;

-- name: OfferFreedMooring :exec
-- Offer the exact freed mooring to a waitlisted application: stamp the specific mooring id
-- and flip the application to 'offered'. The mooring itself is set to 'applied_for' (reserved
-- for this offer) separately. RLS-scoped.
UPDATE permit_applications
SET offered_mooring_id = $2, status = 'offered', updated_at = now()
WHERE id = $1;

-- name: ClearOfferedMooring :exec
-- Clear the freed-mooring offer pointer once the offer is granted (accepted) or re-offered to
-- the next in line (declined). RLS-scoped.
UPDATE permit_applications SET offered_mooring_id = NULL, updated_at = now() WHERE id = $1;

-- name: GetApplicationAdminNotice :one
-- Enriched context for harbormaster notification emails (new application, applicant reply,
-- proactive message). Runs inside WithTenantTx so RLS scopes permit_applications, users,
-- permit_types, moorings, inventory_nodes, and permits to the current tenant. Email reads
-- identity_emails (never users.email).
SELECT a.id, a.permit_type_id, a.kind, a.status, a.note, a.created_at, a.application_number,
       pt.name AS permit_type_name,
       a.field_values,
       COALESCE(NULLIF(i.phone, ''), NULLIF(a.applicant_phone, ''), i.profile_values->>'phone', '')::text AS applicant_phone,
       COALESCE(ie.email, '')::text AS applicant_email,
       COALESCE(i.display_name, '')::text AS applicant_name,
       i.profile_values AS applicant_profile_values,
       COALESCE(NULLIF(v.name, ''), a.vessel_name)::text AS vessel_name,
       COALESCE(NULLIF(v.vessel_type_name, ''), a.vessel_type)::text AS vessel_type,
       COALESCE(v.length_ft, a.vessel_loa_ft, 0)::float8 AS vessel_loa_ft,
       v.field_values AS vessel_field_values,
       COALESCE(ip.hull_id, '')::text AS insurance_hull_id,
       COALESCE(m.label, '')::text AS mooring_label,
       COALESCE(ul.label, '')::text AS unit_label,
       COALESCE(pm.permit_number, '')::text AS permit_number,
       COALESCE(pm.status, '')::text AS permit_status
FROM permit_applications a
  JOIN users u ON u.id = a.user_id
  JOIN identities i ON i.id = u.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
  JOIN permit_types pt ON pt.id = a.permit_type_id
  LEFT JOIN vessels v ON v.id = a.vessel_id
  LEFT JOIN insurance_policies ip ON ip.id = v.insurance_policy_id
  LEFT JOIN moorings m ON m.id = a.mooring_id
  LEFT JOIN LATERAL (
    SELECT string_agg(CASE WHEN a2.kind = 'unit' AND a2.code <> '' THEN a2.code ELSE a2.name END, ' › ' ORDER BY array_position(u2.path, a2.id)) AS label
    FROM inventory_nodes u2 JOIN inventory_nodes a2 ON a2.id = ANY(u2.path)
    WHERE u2.id = a.inventory_unit_id
  ) ul ON true
  LEFT JOIN LATERAL (
    SELECT p.permit_number, p.status
    FROM permits p
    WHERE p.application_id = a.id
    ORDER BY p.created_at DESC LIMIT 1
  ) pm ON true
WHERE a.id = $1;
