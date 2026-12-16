-- Typed evidence records (tenant-scoped; run inside WithTenantTx so forced RLS applies).

-- name: InsertEvidenceRecord :one
INSERT INTO evidence_records (
  tenant_id, evidence_kind, subject_kind, subject_id,
  document_id, insurance_policy_id, issuer, effective_on, expires_on, notes,
  verification_state, checked_by_user_id, checked_by_identity_id, checked_at,
  submitted_by_user_id, submitted_by_identity_id
)
VALUES (
  sqlc.arg(tenant_id), sqlc.arg(evidence_kind), sqlc.arg(subject_kind), sqlc.arg(subject_id),
  sqlc.narg(document_id), sqlc.narg(insurance_policy_id), sqlc.arg(issuer),
  sqlc.narg(effective_on), sqlc.narg(expires_on), sqlc.arg(notes),
  sqlc.arg(verification_state), sqlc.narg(checked_by_user_id), sqlc.narg(checked_by_identity_id), sqlc.narg(checked_at),
  sqlc.narg(submitted_by_user_id), sqlc.narg(submitted_by_identity_id)
)
RETURNING *;

-- name: GetEvidenceRecord :one
SELECT
  er.*,
  COALESCE(NULLIF(ci.display_name, ''), COALESCE(cie.email, ''), '')::text AS checked_by_name,
  COALESCE(NULLIF(si.display_name, ''), COALESCE(sie.email, ''), '')::text AS submitted_by_name,
  ip.document_id AS policy_document_id
FROM evidence_records er
LEFT JOIN identities ci ON ci.id = er.checked_by_identity_id
LEFT JOIN identity_emails cie ON cie.identity_id = ci.id AND cie.is_primary = true
LEFT JOIN identities si ON si.id = er.submitted_by_identity_id
LEFT JOIN identity_emails sie ON sie.identity_id = si.id AND sie.is_primary = true
LEFT JOIN insurance_policies ip ON ip.id = er.insurance_policy_id
WHERE er.id = $1;

-- name: GetEvidenceRecordForUpdate :one
SELECT * FROM evidence_records WHERE id = $1 FOR UPDATE;

-- name: MarkEvidenceChecked :one
UPDATE evidence_records
SET verification_state = 'checked',
    document_id = COALESCE(document_id, sqlc.narg(document_id)),
    checked_by_user_id = sqlc.narg(checked_by_user_id),
    checked_by_identity_id = sqlc.narg(checked_by_identity_id),
    checked_at = sqlc.arg(checked_at),
    updated_at = now()
WHERE id = sqlc.arg(id) AND superseded_at IS NULL
RETURNING *;

-- name: UpdateEvidenceMetadata :one
UPDATE evidence_records
SET issuer = sqlc.arg(issuer),
    effective_on = sqlc.narg(effective_on),
    expires_on = sqlc.narg(expires_on),
    notes = sqlc.arg(notes),
    updated_at = now()
WHERE id = sqlc.arg(id) AND superseded_at IS NULL
RETURNING *;

-- name: SupersedeEvidenceRecord :one
UPDATE evidence_records
SET superseded_at = sqlc.arg(superseded_at),
    superseded_by_id = sqlc.arg(superseded_by_id),
    updated_at = now()
WHERE id = sqlc.arg(id) AND superseded_at IS NULL
RETURNING *;

-- name: ListEvidenceBySubject :many
SELECT
  er.*,
  COALESCE(NULLIF(ci.display_name, ''), COALESCE(cie.email, ''), '')::text AS checked_by_name,
  COALESCE(NULLIF(si.display_name, ''), COALESCE(sie.email, ''), '')::text AS submitted_by_name,
  ip.document_id AS policy_document_id
FROM evidence_records er
LEFT JOIN identities ci ON ci.id = er.checked_by_identity_id
LEFT JOIN identity_emails cie ON cie.identity_id = ci.id AND cie.is_primary = true
LEFT JOIN identities si ON si.id = er.submitted_by_identity_id
LEFT JOIN identity_emails sie ON sie.identity_id = si.id AND sie.is_primary = true
LEFT JOIN insurance_policies ip ON ip.id = er.insurance_policy_id
WHERE er.subject_kind = sqlc.arg(subject_kind)
  AND er.subject_id = sqlc.arg(subject_id)
  AND (sqlc.narg(evidence_kind)::text IS NULL OR er.evidence_kind = sqlc.narg(evidence_kind))
  AND (sqlc.arg(include_superseded)::boolean OR er.superseded_at IS NULL)
ORDER BY er.created_at DESC, er.id DESC;

-- name: ListEvidenceForAdminUser :many
SELECT
  er.*,
  COALESCE(NULLIF(ci.display_name, ''), COALESCE(cie.email, ''), '')::text AS checked_by_name,
  COALESCE(NULLIF(si.display_name, ''), COALESCE(sie.email, ''), '')::text AS submitted_by_name,
  ip.document_id AS policy_document_id
FROM evidence_records er
LEFT JOIN identities ci ON ci.id = er.checked_by_identity_id
LEFT JOIN identity_emails cie ON cie.identity_id = ci.id AND cie.is_primary = true
LEFT JOIN identities si ON si.id = er.submitted_by_identity_id
LEFT JOIN identity_emails sie ON sie.identity_id = si.id AND sie.is_primary = true
LEFT JOIN insurance_policies ip ON ip.id = er.insurance_policy_id
WHERE (sqlc.arg(include_superseded)::boolean OR er.superseded_at IS NULL)
  AND (
    (er.subject_kind = 'person' AND er.subject_id = sqlc.arg(member_id))
    OR (er.subject_kind = 'vessel' AND EXISTS (
      SELECT 1 FROM vessels v
      WHERE v.id = er.subject_id
        AND v.identity_id = sqlc.arg(identity_id)
        AND v.id IN (SELECT vessel_id FROM tenant_vessel_usage)
    ))
    OR (er.subject_kind = 'application' AND EXISTS (
      SELECT 1 FROM permit_applications pa
      WHERE pa.id = er.subject_id AND pa.user_id = sqlc.arg(member_id)
    ))
    OR (er.subject_kind = 'permit' AND EXISTS (
      SELECT 1 FROM permits pm
      WHERE pm.id = er.subject_id AND pm.holder_user_id = sqlc.arg(member_id)
    ))
    OR (er.subject_kind = 'mooring' AND EXISTS (
      SELECT 1 FROM moorings m
      WHERE m.id = er.subject_id AND m.owner_user_id = sqlc.arg(member_id)
    ))
  )
ORDER BY er.created_at DESC, er.id DESC;

-- name: ListEvidenceForAdminVessel :many
SELECT
  er.*,
  COALESCE(NULLIF(ci.display_name, ''), COALESCE(cie.email, ''), '')::text AS checked_by_name,
  COALESCE(NULLIF(si.display_name, ''), COALESCE(sie.email, ''), '')::text AS submitted_by_name,
  ip.document_id AS policy_document_id
FROM evidence_records er
LEFT JOIN identities ci ON ci.id = er.checked_by_identity_id
LEFT JOIN identity_emails cie ON cie.identity_id = ci.id AND cie.is_primary = true
LEFT JOIN identities si ON si.id = er.submitted_by_identity_id
LEFT JOIN identity_emails sie ON sie.identity_id = si.id AND sie.is_primary = true
LEFT JOIN insurance_policies ip ON ip.id = er.insurance_policy_id
WHERE (sqlc.arg(include_superseded)::boolean OR er.superseded_at IS NULL)
  AND (
    (er.subject_kind = 'vessel' AND er.subject_id = sqlc.arg(vessel_id) AND EXISTS (
      SELECT 1 FROM vessels v
      WHERE v.id = sqlc.arg(vessel_id)
        AND v.id IN (SELECT vessel_id FROM tenant_vessel_usage)
    ))
    OR (er.subject_kind = 'application' AND EXISTS (
      SELECT 1 FROM permit_applications pa
      WHERE pa.id = er.subject_id AND pa.vessel_id = sqlc.arg(vessel_id)
    ))
    OR (er.subject_kind = 'permit' AND EXISTS (
      SELECT 1 FROM permits pm
      JOIN permit_applications pa ON pa.id = pm.application_id
      WHERE pm.id = er.subject_id AND pa.vessel_id = sqlc.arg(vessel_id)
    ))
  )
ORDER BY er.created_at DESC, er.id DESC;

-- name: ListMyEvidenceRecords :many
SELECT
  er.*,
  COALESCE(NULLIF(ci.display_name, ''), COALESCE(cie.email, ''), '')::text AS checked_by_name,
  COALESCE(NULLIF(si.display_name, ''), COALESCE(sie.email, ''), '')::text AS submitted_by_name,
  ip.document_id AS policy_document_id
FROM evidence_records er
LEFT JOIN identities ci ON ci.id = er.checked_by_identity_id
LEFT JOIN identity_emails cie ON cie.identity_id = ci.id AND cie.is_primary = true
LEFT JOIN identities si ON si.id = er.submitted_by_identity_id
LEFT JOIN identity_emails sie ON sie.identity_id = si.id AND sie.is_primary = true
LEFT JOIN insurance_policies ip ON ip.id = er.insurance_policy_id
WHERE (sqlc.arg(include_superseded)::boolean OR er.superseded_at IS NULL)
  AND (
    (er.subject_kind = 'person' AND EXISTS (
      SELECT 1 FROM users u WHERE u.id = er.subject_id AND u.identity_id = sqlc.arg(identity_id)
    ))
    OR (er.subject_kind = 'vessel' AND EXISTS (
      SELECT 1 FROM vessels v WHERE v.id = er.subject_id AND v.identity_id = sqlc.arg(identity_id) AND v.removed_at IS NULL
    ))
    OR (er.subject_kind = 'application' AND EXISTS (
      SELECT 1 FROM permit_applications pa JOIN users u ON u.id = pa.user_id WHERE pa.id = er.subject_id AND u.identity_id = sqlc.arg(identity_id)
    ))
    OR (er.subject_kind = 'permit' AND EXISTS (
      SELECT 1 FROM permits pm JOIN users u ON u.id = pm.holder_user_id WHERE pm.id = er.subject_id AND u.identity_id = sqlc.arg(identity_id)
    ))
    OR (er.subject_kind = 'mooring' AND EXISTS (
      SELECT 1 FROM moorings m JOIN users u ON u.id = m.owner_user_id WHERE m.id = er.subject_id AND u.identity_id = sqlc.arg(identity_id)
    ))
  )
ORDER BY er.created_at DESC, er.id DESC;

-- name: GetPermitForEvidence :one
SELECT id, holder_user_id, application_id, mooring_id
FROM permits
WHERE id = $1;
