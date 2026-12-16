-- Tenant-scoped dated relationships (#188, GH151-P02).
-- Every query in this file MUST run inside WithTenantTx so forced RLS scopes
-- relationships, users, organization_town_records, tenant_vessel_usage, permit_vessels,
-- and moorings to the current municipality.

-- ---------- endpoint authorization checks ----------

-- name: RelationshipPersonExistsInTenant :one
SELECT EXISTS (
    SELECT 1
    FROM users
    WHERE id = sqlc.arg(id)
)::boolean AS exists;

-- name: RelationshipOrganizationExistsInTenant :one
SELECT EXISTS (
    SELECT 1
    FROM organization_town_records
    WHERE id = sqlc.arg(id)
)::boolean AS exists;

-- name: RelationshipVesselExistsInTenant :one
SELECT EXISTS (
    SELECT 1
    FROM vessels v
    WHERE v.id = sqlc.arg(id)
      AND (
        EXISTS (SELECT 1 FROM tenant_vessel_usage tvu WHERE tvu.vessel_id = v.id)
        OR EXISTS (SELECT 1 FROM permit_vessels pv WHERE pv.vessel_id = v.id)
      )
)::boolean AS exists;

-- name: RelationshipMooringExistsInTenant :one
SELECT EXISTS (
    SELECT 1
    FROM moorings
    WHERE id = sqlc.arg(id)
)::boolean AS exists;

-- ---------- overlap check ----------

-- name: HasOverlappingRelationship :one
SELECT EXISTS (
    SELECT 1
    FROM relationships r
    WHERE r.subject_kind = sqlc.arg(subject_kind)
      AND r.subject_id = sqlc.arg(subject_id)
      AND r.object_kind = sqlc.arg(object_kind)
      AND r.object_id = sqlc.arg(object_id)
      AND r.role = sqlc.arg(role)
      AND (sqlc.narg(exclude_id)::uuid IS NULL OR r.id <> sqlc.narg(exclude_id)::uuid)
      AND (sqlc.narg(end_at)::timestamptz IS NULL OR r.start_at < sqlc.narg(end_at)::timestamptz)
      AND (r.end_at IS NULL OR sqlc.arg(start_at)::timestamptz < r.end_at)
)::boolean AS exists;

-- ---------- mutations (never delete ended history) ----------

-- name: CreateRelationship :one
INSERT INTO relationships (
    tenant_id,
    subject_kind,
    subject_id,
    object_kind,
    object_id,
    role,
    context_kind,
    notes,
    start_at,
    end_at,
    source_kind,
    source_ref,
    recorded_by_identity_id,
    recorded_by_user_id
)
VALUES (
    sqlc.arg(tenant_id),
    sqlc.arg(subject_kind),
    sqlc.arg(subject_id),
    sqlc.arg(object_kind),
    sqlc.arg(object_id),
    sqlc.arg(role),
    sqlc.arg(context_kind),
    sqlc.arg(notes),
    COALESCE(sqlc.narg(start_at)::timestamptz, now()),
    sqlc.narg(end_at)::timestamptz,
    sqlc.arg(source_kind),
    sqlc.narg(source_ref),
    sqlc.narg(recorded_by_identity_id),
    sqlc.narg(recorded_by_user_id)
)
RETURNING id, tenant_id, subject_kind, subject_id, object_kind, object_id,
          role, context_kind, notes, start_at, end_at,
          source_kind, source_ref, recorded_by_identity_id, recorded_by_user_id, recorded_at,
          ended_by_identity_id, ended_by_user_id, ended_recorded_at, updated_at;

-- name: GetRelationshipByID :one
SELECT id, tenant_id, subject_kind, subject_id, object_kind, object_id,
       role, context_kind, notes, start_at, end_at,
       source_kind, source_ref, recorded_by_identity_id, recorded_by_user_id, recorded_at,
       ended_by_identity_id, ended_by_user_id, ended_recorded_at, updated_at
FROM relationships
WHERE id = sqlc.arg(id);

-- name: LockRelationshipByID :one
SELECT id, tenant_id, subject_kind, subject_id, object_kind, object_id,
       role, context_kind, notes, start_at, end_at,
       source_kind, source_ref, recorded_by_identity_id, recorded_by_user_id, recorded_at,
       ended_by_identity_id, ended_by_user_id, ended_recorded_at, updated_at
FROM relationships
WHERE id = sqlc.arg(id)
FOR UPDATE;

-- name: EndRelationship :one
UPDATE relationships
SET end_at = sqlc.arg(end_at),
    ended_by_identity_id = sqlc.narg(ended_by_identity_id),
    ended_by_user_id = sqlc.narg(ended_by_user_id),
    ended_recorded_at = COALESCE(sqlc.narg(ended_recorded_at)::timestamptz, now()),
    updated_at = now()
WHERE id = sqlc.arg(id)
  AND end_at IS NULL
RETURNING id, tenant_id, subject_kind, subject_id, object_kind, object_id,
          role, context_kind, notes, start_at, end_at,
          source_kind, source_ref, recorded_by_identity_id, recorded_by_user_id, recorded_at,
          ended_by_identity_id, ended_by_user_id, ended_recorded_at, updated_at;

-- ---------- temporal reads (half-open [start_at, end_at) semantics) ----------

-- name: ListRelationshipsBySubject :many
SELECT id, tenant_id, subject_kind, subject_id, object_kind, object_id,
       role, context_kind, notes, start_at, end_at,
       source_kind, source_ref, recorded_by_identity_id, recorded_by_user_id, recorded_at,
       ended_by_identity_id, ended_by_user_id, ended_recorded_at, updated_at
FROM relationships
WHERE subject_kind = sqlc.arg(subject_kind)
  AND subject_id = sqlc.arg(subject_id)
  AND (
    sqlc.arg(status)::text = 'all'
    OR (
      sqlc.arg(status)::text = 'active'
      AND start_at <= COALESCE(sqlc.narg(as_of)::timestamptz, now())
      AND (end_at IS NULL OR end_at > COALESCE(sqlc.narg(as_of)::timestamptz, now()))
    )
    OR (
      sqlc.arg(status)::text = 'historical'
      AND end_at IS NOT NULL
      AND end_at <= COALESCE(sqlc.narg(as_of)::timestamptz, now())
    )
  )
ORDER BY end_at IS NULL DESC, start_at DESC, recorded_at DESC, id ASC;

-- name: ListRelationshipsByObject :many
SELECT id, tenant_id, subject_kind, subject_id, object_kind, object_id,
       role, context_kind, notes, start_at, end_at,
       source_kind, source_ref, recorded_by_identity_id, recorded_by_user_id, recorded_at,
       ended_by_identity_id, ended_by_user_id, ended_recorded_at, updated_at
FROM relationships
WHERE object_kind = sqlc.arg(object_kind)
  AND object_id = sqlc.arg(object_id)
  AND (
    sqlc.arg(status)::text = 'all'
    OR (
      sqlc.arg(status)::text = 'active'
      AND start_at <= COALESCE(sqlc.narg(as_of)::timestamptz, now())
      AND (end_at IS NULL OR end_at > COALESCE(sqlc.narg(as_of)::timestamptz, now()))
    )
    OR (
      sqlc.arg(status)::text = 'historical'
      AND end_at IS NOT NULL
      AND end_at <= COALESCE(sqlc.narg(as_of)::timestamptz, now())
    )
  )
ORDER BY end_at IS NULL DESC, start_at DESC, recorded_at DESC, id ASC;

-- name: ListRelationshipsForEndpoint :many
SELECT id, tenant_id, subject_kind, subject_id, object_kind, object_id,
       role, context_kind, notes, start_at, end_at,
       source_kind, source_ref, recorded_by_identity_id, recorded_by_user_id, recorded_at,
       ended_by_identity_id, ended_by_user_id, ended_recorded_at, updated_at
FROM relationships
WHERE (
    (subject_kind = sqlc.arg(endpoint_kind) AND subject_id = sqlc.arg(endpoint_id))
    OR (object_kind = sqlc.arg(endpoint_kind) AND object_id = sqlc.arg(endpoint_id))
  )
  AND (
    sqlc.arg(status)::text = 'all'
    OR (
      sqlc.arg(status)::text = 'active'
      AND start_at <= COALESCE(sqlc.narg(as_of)::timestamptz, now())
      AND (end_at IS NULL OR end_at > COALESCE(sqlc.narg(as_of)::timestamptz, now()))
    )
    OR (
      sqlc.arg(status)::text = 'historical'
      AND end_at IS NOT NULL
      AND end_at <= COALESCE(sqlc.narg(as_of)::timestamptz, now())
    )
  )
ORDER BY end_at IS NULL DESC, start_at DESC, recorded_at DESC, id ASC;

-- name: ListActiveRelationshipsForObjects :many
SELECT id, tenant_id, subject_kind, subject_id, object_kind, object_id,
       role, context_kind, notes, start_at, end_at,
       source_kind, source_ref, recorded_by_identity_id, recorded_by_user_id, recorded_at,
       ended_by_identity_id, ended_by_user_id, ended_recorded_at, updated_at
FROM relationships
WHERE object_kind = sqlc.arg(object_kind)
  AND object_id = ANY(sqlc.arg(object_ids)::uuid[])
  AND start_at <= COALESCE(sqlc.narg(as_of)::timestamptz, now())
  AND (end_at IS NULL OR end_at > COALESCE(sqlc.narg(as_of)::timestamptz, now()))
ORDER BY object_id ASC, role ASC, start_at DESC, id ASC;
