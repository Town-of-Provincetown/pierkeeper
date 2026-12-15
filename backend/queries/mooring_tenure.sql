-- Dated mooring-tenure intervals and provenance (tenant-scoped; run inside WithTenantTx so
-- forced RLS applies). Separate from moorings.physical_state.

-- name: CreateMooringTenure :one
INSERT INTO mooring_tenure_history (
    tenant_id,
    mooring_id,
    holder_user_id,
    permit_id,
    application_id,
    vessel_id,
    started_at,
    ended_at,
    recorded_at,
    ended_recorded_at,
    source_kind,
    source_ref,
    end_reason,
    notes,
    recorded_by_user_id,
    recorded_by_identity_id,
    ended_by_user_id,
    ended_by_identity_id
)
VALUES (
    sqlc.arg(tenant_id),
    sqlc.arg(mooring_id),
    sqlc.arg(holder_user_id),
    sqlc.narg(permit_id),
    sqlc.narg(application_id),
    sqlc.narg(vessel_id),
    sqlc.narg(started_at),
    sqlc.narg(ended_at),
    COALESCE(sqlc.narg(recorded_at)::timestamptz, now()),
    sqlc.narg(ended_recorded_at),
    sqlc.arg(source_kind),
    sqlc.narg(source_ref),
    sqlc.narg(end_reason),
    sqlc.arg(notes),
    sqlc.narg(recorded_by_user_id),
    sqlc.narg(recorded_by_identity_id),
    sqlc.narg(ended_by_user_id),
    sqlc.narg(ended_by_identity_id)
)
RETURNING *;

-- name: MooringExists :one
SELECT EXISTS (
    SELECT 1 FROM moorings
    WHERE id = sqlc.arg(id)
)::bool;

-- name: GetMooringTenureByID :one
SELECT mth.id, mth.tenant_id, mth.mooring_id, mth.holder_user_id,
       mth.permit_id, mth.application_id, mth.vessel_id,
       mth.started_at, mth.ended_at, mth.recorded_at, mth.ended_recorded_at,
       mth.source_kind, mth.source_ref, mth.end_reason, mth.notes,
       mth.recorded_by_user_id, mth.recorded_by_identity_id,
       mth.ended_by_user_id, mth.ended_by_identity_id,
       mth.created_at, mth.updated_at,
       COALESCE(NULLIF(i.display_name, ''), i.phone, '')::text AS holder_name,
       COALESCE(ie.email, '')::text AS holder_email,
       p.permit_number, p.status AS permit_status,
       p.period_start AS permit_period_start, p.period_end AS permit_period_end,
       v.name AS vessel_name, v.vessel_type_name AS vessel_type_name, v.length_ft AS vessel_length_ft
FROM mooring_tenure_history mth
JOIN users u ON u.tenant_id = mth.tenant_id AND u.id = mth.holder_user_id
JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
LEFT JOIN permits p ON p.tenant_id = mth.tenant_id AND p.id = mth.permit_id
LEFT JOIN vessels v
  ON v.id = mth.vessel_id
 AND (
   EXISTS (SELECT 1 FROM tenant_vessel_usage tvu WHERE tvu.tenant_id = mth.tenant_id AND tvu.vessel_id = v.id)
   OR EXISTS (SELECT 1 FROM permit_vessels pv WHERE pv.tenant_id = mth.tenant_id AND pv.vessel_id = v.id)
   OR EXISTS (SELECT 1 FROM permit_applications pa WHERE pa.tenant_id = mth.tenant_id AND pa.vessel_id = v.id)
 )
WHERE mth.id = sqlc.arg(id);

-- name: GetActiveMooringTenure :one
SELECT mth.id, mth.tenant_id, mth.mooring_id, mth.holder_user_id,
       mth.permit_id, mth.application_id, mth.vessel_id,
       mth.started_at, mth.ended_at, mth.recorded_at, mth.ended_recorded_at,
       mth.source_kind, mth.source_ref, mth.end_reason, mth.notes,
       mth.recorded_by_user_id, mth.recorded_by_identity_id,
       mth.ended_by_user_id, mth.ended_by_identity_id,
       mth.created_at, mth.updated_at,
       COALESCE(NULLIF(i.display_name, ''), i.phone, '')::text AS holder_name,
       COALESCE(ie.email, '')::text AS holder_email,
       p.permit_number, p.status AS permit_status,
       p.period_start AS permit_period_start, p.period_end AS permit_period_end,
       v.name AS vessel_name, v.vessel_type_name AS vessel_type_name, v.length_ft AS vessel_length_ft
FROM mooring_tenure_history mth
JOIN users u ON u.tenant_id = mth.tenant_id AND u.id = mth.holder_user_id
JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
LEFT JOIN permits p ON p.tenant_id = mth.tenant_id AND p.id = mth.permit_id
LEFT JOIN vessels v
  ON v.id = mth.vessel_id
 AND (
   EXISTS (SELECT 1 FROM tenant_vessel_usage tvu WHERE tvu.tenant_id = mth.tenant_id AND tvu.vessel_id = v.id)
   OR EXISTS (SELECT 1 FROM permit_vessels pv WHERE pv.tenant_id = mth.tenant_id AND pv.vessel_id = v.id)
   OR EXISTS (SELECT 1 FROM permit_applications pa WHERE pa.tenant_id = mth.tenant_id AND pa.vessel_id = v.id)
 )
WHERE mth.mooring_id = sqlc.arg(mooring_id)
  AND mth.ended_recorded_at IS NULL;

-- name: ListMooringTenureHistory :many
SELECT mth.id, mth.tenant_id, mth.mooring_id, mth.holder_user_id,
       mth.permit_id, mth.application_id, mth.vessel_id,
       mth.started_at, mth.ended_at, mth.recorded_at, mth.ended_recorded_at,
       mth.source_kind, mth.source_ref, mth.end_reason, mth.notes,
       mth.recorded_by_user_id, mth.recorded_by_identity_id,
       mth.ended_by_user_id, mth.ended_by_identity_id,
       mth.created_at, mth.updated_at,
       COALESCE(NULLIF(i.display_name, ''), i.phone, '')::text AS holder_name,
       COALESCE(ie.email, '')::text AS holder_email,
       p.permit_number, p.status AS permit_status,
       p.period_start AS permit_period_start, p.period_end AS permit_period_end,
       v.name AS vessel_name, v.vessel_type_name AS vessel_type_name, v.length_ft AS vessel_length_ft
FROM mooring_tenure_history mth
JOIN users u ON u.tenant_id = mth.tenant_id AND u.id = mth.holder_user_id
JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
LEFT JOIN permits p ON p.tenant_id = mth.tenant_id AND p.id = mth.permit_id
LEFT JOIN vessels v
  ON v.id = mth.vessel_id
 AND (
   EXISTS (SELECT 1 FROM tenant_vessel_usage tvu WHERE tvu.tenant_id = mth.tenant_id AND tvu.vessel_id = v.id)
   OR EXISTS (SELECT 1 FROM permit_vessels pv WHERE pv.tenant_id = mth.tenant_id AND pv.vessel_id = v.id)
   OR EXISTS (SELECT 1 FROM permit_applications pa WHERE pa.tenant_id = mth.tenant_id AND pa.vessel_id = v.id)
 )
WHERE mth.mooring_id = sqlc.arg(mooring_id)
ORDER BY mth.ended_recorded_at IS NULL DESC,
         COALESCE(mth.started_at, mth.recorded_at) DESC,
         mth.recorded_at DESC,
         mth.id DESC;

-- name: ListMooringTenuresByHolder :many
SELECT mth.id, mth.tenant_id, mth.mooring_id, mth.holder_user_id,
       mth.permit_id, mth.application_id, mth.vessel_id,
       mth.started_at, mth.ended_at, mth.recorded_at, mth.ended_recorded_at,
       mth.source_kind, mth.source_ref, mth.end_reason, mth.notes,
       mth.recorded_by_user_id, mth.recorded_by_identity_id,
       mth.ended_by_user_id, mth.ended_by_identity_id,
       mth.created_at, mth.updated_at,
       m.label AS mooring_label,
       m.physical_state AS mooring_physical_state,
       p.permit_number, p.status AS permit_status,
       p.period_start AS permit_period_start, p.period_end AS permit_period_end,
       v.name AS vessel_name, v.vessel_type_name AS vessel_type_name, v.length_ft AS vessel_length_ft
FROM mooring_tenure_history mth
JOIN moorings m ON m.tenant_id = mth.tenant_id AND m.id = mth.mooring_id
LEFT JOIN permits p ON p.tenant_id = mth.tenant_id AND p.id = mth.permit_id
LEFT JOIN vessels v ON v.id = mth.vessel_id
WHERE mth.holder_user_id = sqlc.arg(holder_user_id)
ORDER BY mth.ended_recorded_at IS NULL DESC,
         COALESCE(mth.started_at, mth.recorded_at) DESC,
         mth.recorded_at DESC,
         mth.id DESC;

-- name: CloseActiveMooringTenure :execrows
UPDATE mooring_tenure_history
SET ended_at             = CASE
        WHEN sqlc.narg(ended_at)::timestamptz IS NOT NULL
         AND started_at IS NOT NULL
         AND sqlc.narg(ended_at)::timestamptz < started_at THEN started_at
        ELSE sqlc.narg(ended_at)::timestamptz
    END,
    ended_recorded_at    = COALESCE(sqlc.narg(ended_recorded_at)::timestamptz, now()),
    end_reason           = sqlc.arg(end_reason),
    ended_by_user_id     = sqlc.narg(ended_by_user_id),
    ended_by_identity_id = sqlc.narg(ended_by_identity_id),
    notes                = CASE
        WHEN sqlc.arg(notes)::text <> '' THEN sqlc.arg(notes)
        ELSE notes
    END,
    updated_at           = now()
WHERE mooring_id = sqlc.arg(mooring_id)
  AND ended_recorded_at IS NULL;

-- name: CloseActiveMooringTenureForPermit :execrows
UPDATE mooring_tenure_history
SET ended_at             = CASE
        WHEN sqlc.narg(ended_at)::timestamptz IS NOT NULL
         AND started_at IS NOT NULL
         AND sqlc.narg(ended_at)::timestamptz < started_at THEN started_at
        ELSE sqlc.narg(ended_at)::timestamptz
    END,
    ended_recorded_at    = COALESCE(sqlc.narg(ended_recorded_at)::timestamptz, now()),
    end_reason           = sqlc.arg(end_reason),
    ended_by_user_id     = sqlc.narg(ended_by_user_id),
    ended_by_identity_id = sqlc.narg(ended_by_identity_id),
    notes                = CASE
        WHEN sqlc.arg(notes)::text <> '' THEN sqlc.arg(notes)
        ELSE notes
    END,
    updated_at           = now()
WHERE mooring_id = sqlc.arg(mooring_id)
  AND ended_recorded_at IS NULL
  AND (permit_id = sqlc.arg(permit_id) OR permit_id IS NULL);

-- name: CloseMooringTenureByID :execrows
UPDATE mooring_tenure_history
SET ended_at             = CASE
        WHEN sqlc.narg(ended_at)::timestamptz IS NOT NULL
         AND started_at IS NOT NULL
         AND sqlc.narg(ended_at)::timestamptz < started_at THEN started_at
        ELSE sqlc.narg(ended_at)::timestamptz
    END,
    ended_recorded_at    = COALESCE(sqlc.narg(ended_recorded_at)::timestamptz, now()),
    end_reason           = sqlc.arg(end_reason),
    ended_by_user_id     = sqlc.narg(ended_by_user_id),
    ended_by_identity_id = sqlc.narg(ended_by_identity_id),
    notes                = CASE
        WHEN sqlc.arg(notes)::text <> '' THEN sqlc.arg(notes)
        ELSE notes
    END,
    updated_at           = now()
WHERE id = sqlc.arg(id)
  AND ended_recorded_at IS NULL;

-- name: HasActiveMooringTenure :one
SELECT EXISTS (
    SELECT 1 FROM mooring_tenure_history
    WHERE mooring_id = sqlc.arg(mooring_id)
      AND ended_recorded_at IS NULL
)::bool;

-- name: GetPermitTenureContext :one
SELECT p.id, p.mooring_id, pa.vessel_id
FROM permits p
LEFT JOIN permit_applications pa ON pa.id = p.application_id
WHERE p.id = sqlc.arg(permit_id);
