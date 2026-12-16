-- name: InsertDocument :one
INSERT INTO documents (identity_id, tenant_id, storage_key, original_filename, content_type, size_bytes, expiry_date)
VALUES ($1, sqlc.narg(tenant_id), $2, $3, $4, $5, sqlc.narg(expiry_date))
RETURNING *;

-- name: GetDocument :one
SELECT * FROM documents WHERE id = $1;

-- name: GetDocumentForUpdate :one
SELECT * FROM documents WHERE id = $1 FOR UPDATE;

-- name: DeleteDocumentOwned :execrows
-- Owner-scoped soft delete, refused once finalized (part of an approved permit's record) or already removed.
-- The rows affected disambiguate for the caller: 0 = not found / not the owner / already finalized / already removed.
UPDATE documents SET removed_at = now()
WHERE id = $1 AND identity_id = $2 AND finalized_at IS NULL AND removed_at IS NULL;

-- name: HardDeleteDocumentOwned :execrows
-- Internal rollback helper when a staff upload fails before its audit row commits.
DELETE FROM documents
WHERE id = $1 AND identity_id = $2 AND finalized_at IS NULL AND removed_at IS NULL;

-- name: RestoreDocumentOwned :one
-- Owner-scoped restore of an archived document.
UPDATE documents SET removed_at = NULL
WHERE id = $1 AND identity_id = $2 AND removed_at IS NOT NULL
RETURNING *;

-- name: FinalizeDocuments :exec
-- Lock the given documents (now part of an approved permit's record) so the owner can't delete
-- them. Idempotent; already-finalized rows are left untouched.
UPDATE documents SET finalized_at = now() WHERE id = ANY($1::uuid[]) AND finalized_at IS NULL;

-- name: ListDocumentsByOwner :many
SELECT * FROM documents WHERE identity_id = $1 AND removed_at IS NULL ORDER BY created_at DESC;

-- name: DocumentReferencedInTenant :one
-- Usage-link authorization for the HM document-review download: true iff the document id is a value
-- in any of THIS tenant's applications' or permits' field_values (a single doc-id string, or one of
-- a multi-file array), OR it is the certificate of an insurance policy linked to a vessel used at
-- this tenant, OR it is in a vessel's field_values used here, OR it is in a town member's
-- identities.profile_values (joined via RLS-forced users so non-members cannot be accessed), OR it
-- is referenced by an authorized evidence_records, mooring_inspections, or mooring tackle row
-- in this tenant.
SELECT EXISTS (
  SELECT 1 FROM permit_applications pa
  JOIN users u ON u.id = pa.user_id
  JOIN documents d ON d.id = $1::uuid
  CROSS JOIN LATERAL jsonb_each(pa.field_values) kv
  JOIN permit_type_fields ptf ON ptf.permit_type_id = pa.permit_type_id AND ptf.id::text = kv.key
  WHERE (d.identity_id = u.identity_id OR d.tenant_id = pa.tenant_id)
    AND ptf.field_type = 'document'
    AND (kv.value = to_jsonb($1::text) OR (jsonb_typeof(kv.value) = 'array' AND kv.value @> to_jsonb($1::text)))
  UNION ALL
  SELECT 1 FROM permits pm
  CROSS JOIN LATERAL jsonb_each(pm.field_values) kv
  LEFT JOIN permit_type_fields ptf ON ptf.permit_type_id = pm.permit_type_id AND ptf.id::text = kv.key
  WHERE (ptf.field_type IS NULL OR ptf.field_type = 'document')
    AND (kv.value = to_jsonb($1::text) OR (jsonb_typeof(kv.value) = 'array' AND kv.value @> to_jsonb($1::text)))
  UNION ALL
  SELECT 1 FROM insurance_policies ip
  JOIN vessels v ON v.insurance_policy_id = ip.id
  JOIN documents d ON d.id = ip.document_id AND d.identity_id = ip.identity_id
  WHERE ip.document_id = $1::uuid AND v.id IN (
    SELECT vessel_id FROM tenant_vessel_usage
  )
  UNION ALL
  SELECT 1 FROM vessels v
  JOIN documents d ON d.identity_id = v.identity_id AND d.id = $1::uuid
  CROSS JOIN LATERAL jsonb_each(v.field_values) kv
  JOIN vessel_type_fields vtf ON vtf.vessel_type_id = v.vessel_type_id AND vtf.field_key = kv.key
  WHERE v.id IN (SELECT vessel_id FROM tenant_vessel_usage)
    AND vtf.field_type = 'document'
    AND (kv.value = to_jsonb($1::text) OR (jsonb_typeof(kv.value) = 'array' AND kv.value @> to_jsonb($1::text)))
  UNION ALL
  SELECT 1 FROM users u
  JOIN identities i ON i.id = u.identity_id
  JOIN documents d ON d.identity_id = i.id AND d.id = $1::uuid
  CROSS JOIN LATERAL jsonb_each(i.profile_values) kv
  JOIN profile_fields pf ON pf.field_key = kv.key
  WHERE pf.field_type = 'document'
    AND (kv.value = to_jsonb($1::text) OR (jsonb_typeof(kv.value) = 'array' AND kv.value @> to_jsonb($1::text)))
  UNION ALL
  SELECT 1 FROM evidence_records er
  JOIN documents d ON d.id = er.document_id
  WHERE er.document_id = $1::uuid
    AND d.removed_at IS NULL
    AND (d.tenant_id IS NULL OR d.tenant_id = er.tenant_id)
    AND (
      d.identity_id = er.submitted_by_identity_id
      OR d.identity_id = er.checked_by_identity_id
      OR (er.subject_kind = 'person' AND EXISTS (
        SELECT 1 FROM users u WHERE u.id = er.subject_id AND u.identity_id = d.identity_id
      ))
      OR (er.subject_kind = 'vessel' AND EXISTS (
        SELECT 1 FROM vessels v WHERE v.id = er.subject_id AND v.id IN (SELECT vessel_id FROM tenant_vessel_usage) AND v.identity_id = d.identity_id
      ))
      OR (er.subject_kind = 'application' AND EXISTS (
        SELECT 1 FROM permit_applications pa JOIN users u ON u.id = pa.user_id WHERE pa.id = er.subject_id AND u.identity_id = d.identity_id
      ))
      OR (er.subject_kind = 'permit' AND EXISTS (
        SELECT 1 FROM permits pm JOIN users u ON u.id = pm.holder_user_id WHERE pm.id = er.subject_id AND u.identity_id = d.identity_id
      ))
      OR (er.subject_kind = 'mooring' AND EXISTS (
        SELECT 1 FROM moorings m JOIN users u ON u.id = m.owner_user_id WHERE m.id = er.subject_id AND u.identity_id = d.identity_id
      ))
    )
  UNION ALL
  SELECT 1 FROM evidence_records er
  JOIN insurance_policies ip ON ip.id = er.insurance_policy_id
  JOIN documents d ON d.id = ip.document_id AND d.identity_id = ip.identity_id
  WHERE er.document_id IS NULL
    AND er.insurance_policy_id IS NOT NULL
    AND er.superseded_at IS NULL
    AND er.verification_state <> 'checked'
    AND ip.document_id = $1::uuid
    AND d.removed_at IS NULL
    AND (d.tenant_id IS NULL OR d.tenant_id = er.tenant_id)
    AND (
      d.identity_id = er.submitted_by_identity_id
      OR d.identity_id = er.checked_by_identity_id
      OR (er.subject_kind = 'person' AND EXISTS (
        SELECT 1 FROM users u WHERE u.id = er.subject_id AND u.identity_id = ip.identity_id
      ))
      OR (er.subject_kind = 'vessel' AND EXISTS (
        SELECT 1 FROM vessels v WHERE v.id = er.subject_id AND v.id IN (SELECT vessel_id FROM tenant_vessel_usage) AND v.identity_id = ip.identity_id
      ))
      OR (er.subject_kind = 'application' AND EXISTS (
        SELECT 1 FROM permit_applications pa JOIN users u ON u.id = pa.user_id WHERE pa.id = er.subject_id AND u.identity_id = ip.identity_id
      ))
      OR (er.subject_kind = 'permit' AND EXISTS (
        SELECT 1 FROM permits pm JOIN users u ON u.id = pm.holder_user_id WHERE pm.id = er.subject_id AND u.identity_id = ip.identity_id
      ))
      OR (er.subject_kind = 'mooring' AND EXISTS (
        SELECT 1 FROM moorings m JOIN users u ON u.id = m.owner_user_id WHERE m.id = er.subject_id AND u.identity_id = ip.identity_id
      ))
    )
  UNION ALL
  SELECT 1 FROM mooring_inspections mi
  JOIN moorings m ON m.id = mi.mooring_id
  JOIN documents d ON d.id = mi.report_document_id
  WHERE mi.report_document_id = $1::uuid
    AND d.removed_at IS NULL
    AND (d.tenant_id IS NULL OR d.tenant_id = mi.tenant_id)
    AND (
      d.identity_id = mi.recorded_by_identity_id
      OR (m.owner_user_id IS NOT NULL AND EXISTS (
        SELECT 1 FROM users u WHERE u.id = m.owner_user_id AND u.identity_id = d.identity_id
      ))
      OR EXISTS (
        SELECT 1 FROM permits pm
        JOIN users u ON u.id = pm.holder_user_id
        WHERE pm.mooring_id = m.id AND u.identity_id = d.identity_id
      )
    )
  UNION ALL
  SELECT 1 FROM (
    SELECT mti.tenant_id, mti.id AS tackle_item_id, mti.recorded_by_identity_id AS actor_identity_id, NULL::uuid AS ended_actor_identity_id
    FROM mooring_tackle_items mti
    WHERE mti.report_document_id = $1::uuid
    UNION ALL
    SELECT mtr.tenant_id, mtr.tackle_item_id, mtr.recorded_by_identity_id, NULL::uuid
    FROM mooring_tackle_revisions mtr
    WHERE mtr.report_document_id = $1::uuid
    UNION ALL
    SELECT mtp.tenant_id, mtp.tackle_item_id, mtp.recorded_by_identity_id, mtp.ended_by_identity_id
    FROM mooring_tackle_placements mtp
    WHERE mtp.report_document_id = $1::uuid
    UNION ALL
    SELECT mto.tenant_id, mto.tackle_item_id, mto.recorded_by_identity_id, mto.ended_by_identity_id
    FROM mooring_tackle_ownerships mto
    WHERE mto.report_document_id = $1::uuid
  ) tr
  JOIN documents d ON d.id = $1::uuid
  WHERE d.removed_at IS NULL
    AND (d.tenant_id IS NULL OR d.tenant_id = tr.tenant_id)
    AND (
      d.identity_id = tr.actor_identity_id
      OR d.identity_id = tr.ended_actor_identity_id
      OR EXISTS (
        SELECT 1 FROM mooring_tackle_ownerships mto
        JOIN users u ON u.tenant_id = mto.tenant_id AND u.id = mto.owner_user_id
        WHERE mto.tenant_id = tr.tenant_id
          AND mto.tackle_item_id = tr.tackle_item_id
          AND u.identity_id = d.identity_id
      )
      OR EXISTS (
        SELECT 1 FROM mooring_tackle_placements mtp
        JOIN moorings m ON m.tenant_id = mtp.tenant_id AND m.id = mtp.mooring_id
        WHERE mtp.tenant_id = tr.tenant_id
          AND mtp.tackle_item_id = tr.tackle_item_id
          AND (
            (m.owner_user_id IS NOT NULL AND EXISTS (
              SELECT 1 FROM users u WHERE u.tenant_id = m.tenant_id AND u.id = m.owner_user_id AND u.identity_id = d.identity_id
            ))
            OR EXISTS (
              SELECT 1 FROM permits pm
              JOIN users u ON u.tenant_id = pm.tenant_id AND u.id = pm.holder_user_id
              WHERE pm.tenant_id = m.tenant_id AND pm.mooring_id = m.id AND u.identity_id = d.identity_id
            )
            OR EXISTS (
              SELECT 1 FROM mooring_tenure_history mth
              JOIN users u ON u.tenant_id = mth.tenant_id AND u.id = mth.holder_user_id
              WHERE mth.tenant_id = m.tenant_id AND mth.mooring_id = m.id AND u.identity_id = d.identity_id
            )
          )
      )
    )
) AS referenced;

-- name: ListMyDocumentEvidence :many
-- Caller-scoped evidence projection: documents owned by identity_id plus authorized source labels
-- from profile_values, owned non-removed vessels, insurance_policies, and current-town
-- applications/permits. Runs inside WithTenantTx so field catalogs and applications/permits are
-- RLS-scoped to the current town.
WITH refs AS (
  SELECT d.id AS doc_id, 99 AS source_order, 'upload'::text AS source_kind,
         'Uploaded document'::text AS source_label, NULL::uuid AS source_record_id, NULL::uuid AS policy_id
  FROM documents d
  WHERE d.identity_id = sqlc.arg(identity_id)
    AND d.removed_at IS NULL

  UNION ALL

  SELECT d.id AS doc_id, 1 AS source_order, 'profile'::text AS source_kind,
         ('Profile: ' || COALESCE(NULLIF(pf.label, ''), kv.key))::text AS source_label,
         NULL::uuid AS source_record_id, NULL::uuid AS policy_id
  FROM identities i
  CROSS JOIN LATERAL jsonb_each(i.profile_values) kv
  JOIN profile_fields pf ON pf.field_key = kv.key
  CROSS JOIN LATERAL (
    SELECT kv.value #>> '{}' AS raw_id WHERE jsonb_typeof(kv.value) = 'string'
    UNION ALL
    SELECT elem AS raw_id FROM jsonb_array_elements_text(
      CASE WHEN jsonb_typeof(kv.value) = 'array' THEN kv.value ELSE '[]'::jsonb END
    ) elem
  ) ref
  JOIN documents d ON d.id = (CASE WHEN ref.raw_id ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN ref.raw_id::uuid END)
    AND d.identity_id = i.id
    AND d.removed_at IS NULL
  WHERE i.id = sqlc.arg(identity_id)
    AND pf.field_type = 'document'

  UNION ALL

  SELECT d.id AS doc_id, 2 AS source_order, 'vessel'::text AS source_kind,
         CASE WHEN NULLIF(v.name, '') IS NOT NULL THEN 'Vessel: ' || v.name ELSE 'Vessel' END::text AS source_label,
         v.id AS source_record_id, NULL::uuid AS policy_id
  FROM vessels v
  CROSS JOIN LATERAL jsonb_each(v.field_values) kv
  JOIN vessel_type_fields vtf ON vtf.vessel_type_id = v.vessel_type_id AND vtf.field_key = kv.key
  CROSS JOIN LATERAL (
    SELECT kv.value #>> '{}' AS raw_id WHERE jsonb_typeof(kv.value) = 'string'
    UNION ALL
    SELECT elem AS raw_id FROM jsonb_array_elements_text(
      CASE WHEN jsonb_typeof(kv.value) = 'array' THEN kv.value ELSE '[]'::jsonb END
    ) elem
  ) ref
  JOIN documents d ON d.id = (CASE WHEN ref.raw_id ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN ref.raw_id::uuid END)
    AND d.identity_id = v.identity_id
    AND d.removed_at IS NULL
  WHERE v.identity_id = sqlc.arg(identity_id)
    AND v.removed_at IS NULL
    AND vtf.field_type = 'document'

  UNION ALL

  SELECT d.id AS doc_id, 3 AS source_order, 'insurance'::text AS source_kind,
         ('Insurance: ' || COALESCE(NULLIF(ip.provider, ''), ip.insured_name))::text AS source_label,
         ip.id AS source_record_id, ip.id AS policy_id
  FROM insurance_policies ip
  JOIN documents d ON d.id = ip.document_id AND d.identity_id = ip.identity_id AND d.removed_at IS NULL
  WHERE ip.identity_id = sqlc.arg(identity_id)
    AND ip.document_id IS NOT NULL

  UNION ALL

  SELECT d.id AS doc_id, 4 AS source_order, 'application'::text AS source_kind,
         ('Application #' || pa.application_number::text)::text AS source_label,
         pa.id AS source_record_id, NULL::uuid AS policy_id
  FROM permit_applications pa
  JOIN users u ON u.id = pa.user_id
  CROSS JOIN LATERAL jsonb_each(pa.field_values) kv
  JOIN permit_type_fields ptf ON ptf.permit_type_id = pa.permit_type_id AND ptf.id::text = kv.key
  CROSS JOIN LATERAL (
    SELECT kv.value #>> '{}' AS raw_id WHERE jsonb_typeof(kv.value) = 'string'
    UNION ALL
    SELECT elem AS raw_id FROM jsonb_array_elements_text(
      CASE WHEN jsonb_typeof(kv.value) = 'array' THEN kv.value ELSE '[]'::jsonb END
    ) elem
  ) ref
  JOIN documents d ON d.id = (CASE WHEN ref.raw_id ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN ref.raw_id::uuid END)
  WHERE u.identity_id = sqlc.arg(identity_id)
    AND d.identity_id = sqlc.arg(identity_id)
    AND d.removed_at IS NULL
    AND ptf.field_type = 'document'

  UNION ALL

  SELECT d.id AS doc_id, 5 AS source_order, 'permit'::text AS source_kind,
         CASE WHEN NULLIF(pm.permit_number, '') IS NOT NULL THEN 'Permit ' || pm.permit_number ELSE 'Permit: ' || pt.name END::text AS source_label,
         pm.id AS source_record_id, NULL::uuid AS policy_id
  FROM permits pm
  JOIN users u ON u.id = pm.holder_user_id
  JOIN permit_types pt ON pt.id = pm.permit_type_id
  CROSS JOIN LATERAL jsonb_each(pm.field_values) kv
  JOIN permit_type_fields ptf ON ptf.permit_type_id = pm.permit_type_id AND ptf.id::text = kv.key
  CROSS JOIN LATERAL (
    SELECT kv.value #>> '{}' AS raw_id WHERE jsonb_typeof(kv.value) = 'string'
    UNION ALL
    SELECT elem AS raw_id FROM jsonb_array_elements_text(
      CASE WHEN jsonb_typeof(kv.value) = 'array' THEN kv.value ELSE '[]'::jsonb END
    ) elem
  ) ref
  JOIN documents d ON d.id = (CASE WHEN ref.raw_id ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN ref.raw_id::uuid END)
  WHERE u.identity_id = sqlc.arg(identity_id)
    AND d.identity_id = sqlc.arg(identity_id)
    AND d.removed_at IS NULL
    AND ptf.field_type = 'document'

  UNION ALL

  SELECT d.id AS doc_id, 6 AS source_order, 'evidence'::text AS source_kind,
         CASE er.evidence_kind
           WHEN 'insurance' THEN 'Insurance evidence'
           WHEN 'registration' THEN 'Registration evidence'
           WHEN 'residency' THEN 'Residency evidence'
           WHEN 'inspection_report' THEN 'Inspection report'
           ELSE 'Evidence'
         END::text AS source_label,
         er.id AS source_record_id, er.insurance_policy_id AS policy_id
  FROM evidence_records er
  JOIN documents d ON d.id = er.document_id
  WHERE er.document_id IS NOT NULL
    AND er.superseded_at IS NULL
    AND d.identity_id = sqlc.arg(identity_id)
    AND d.removed_at IS NULL
    AND (d.tenant_id IS NULL OR d.tenant_id = er.tenant_id)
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

  UNION ALL

  SELECT d.id AS doc_id, 6 AS source_order, 'evidence'::text AS source_kind,
         CASE er.evidence_kind
           WHEN 'insurance' THEN 'Insurance evidence'
           WHEN 'registration' THEN 'Registration evidence'
           WHEN 'residency' THEN 'Residency evidence'
           WHEN 'inspection_report' THEN 'Inspection report'
           ELSE 'Evidence'
         END::text AS source_label,
         er.id AS source_record_id, ip.id AS policy_id
  FROM evidence_records er
  JOIN insurance_policies ip ON ip.id = er.insurance_policy_id AND ip.identity_id = sqlc.arg(identity_id)
  JOIN documents d ON d.id = ip.document_id AND d.identity_id = ip.identity_id
  WHERE er.document_id IS NULL
    AND er.insurance_policy_id IS NOT NULL
    AND er.superseded_at IS NULL
    AND er.verification_state <> 'checked'
    AND ip.document_id IS NOT NULL
    AND d.removed_at IS NULL
    AND (d.tenant_id IS NULL OR d.tenant_id = er.tenant_id)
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
)
SELECT
  d.id, d.original_filename, d.content_type, d.size_bytes, d.expiry_date, d.finalized_at, d.created_at, d.removed_at,
  r.source_kind, r.source_label, r.source_record_id,
  ip.id AS policy_id, ip.insured_name AS policy_insured_name, ip.provider AS policy_provider,
  ip.policy_number AS policy_number, ip.effective_date AS policy_effective_date, ip.expiry_date AS policy_expiry_date,
  ip.liability_limit_cents AS policy_liability_limit_cents, ip.vessel_name AS policy_vessel_name,
  ip.hull_id AS policy_hull_id, ip.agent_name AS policy_agent_name, ip.agent_phone AS policy_agent_phone,
  ip.agent_email AS policy_agent_email
FROM refs r
JOIN documents d ON d.id = r.doc_id
LEFT JOIN insurance_policies ip ON ip.id = r.policy_id
WHERE d.removed_at IS NULL
ORDER BY d.created_at DESC, d.id ASC, r.source_order ASC, r.source_label ASC;

-- name: ListMyArchivedDocumentEvidence :many
-- Caller-scoped archive projection: soft-deleted documents owned by identity_id with authorized
-- source labels. Runs inside WithTenantTx so field catalogs and applications/permits are RLS-scoped.
WITH refs AS (
  SELECT d.id AS doc_id, 99 AS source_order, 'upload'::text AS source_kind,
         'Uploaded document'::text AS source_label, NULL::uuid AS source_record_id, NULL::uuid AS policy_id
  FROM documents d
  WHERE d.identity_id = sqlc.arg(identity_id)
    AND d.removed_at IS NOT NULL

  UNION ALL

  SELECT d.id AS doc_id, 1 AS source_order, 'profile'::text AS source_kind,
         ('Profile: ' || COALESCE(NULLIF(pf.label, ''), kv.key))::text AS source_label,
         NULL::uuid AS source_record_id, NULL::uuid AS policy_id
  FROM identities i
  CROSS JOIN LATERAL jsonb_each(i.profile_values) kv
  JOIN profile_fields pf ON pf.field_key = kv.key
  CROSS JOIN LATERAL (
    SELECT kv.value #>> '{}' AS raw_id WHERE jsonb_typeof(kv.value) = 'string'
    UNION ALL
    SELECT elem AS raw_id FROM jsonb_array_elements_text(
      CASE WHEN jsonb_typeof(kv.value) = 'array' THEN kv.value ELSE '[]'::jsonb END
    ) elem
  ) ref
  JOIN documents d ON d.id = (CASE WHEN ref.raw_id ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN ref.raw_id::uuid END)
    AND d.identity_id = i.id
    AND d.removed_at IS NOT NULL
  WHERE i.id = sqlc.arg(identity_id)
    AND pf.field_type = 'document'

  UNION ALL

  SELECT d.id AS doc_id, 2 AS source_order, 'vessel'::text AS source_kind,
         CASE WHEN NULLIF(v.name, '') IS NOT NULL THEN 'Vessel: ' || v.name ELSE 'Vessel' END::text AS source_label,
         v.id AS source_record_id, NULL::uuid AS policy_id
  FROM vessels v
  CROSS JOIN LATERAL jsonb_each(v.field_values) kv
  JOIN vessel_type_fields vtf ON vtf.vessel_type_id = v.vessel_type_id AND vtf.field_key = kv.key
  CROSS JOIN LATERAL (
    SELECT kv.value #>> '{}' AS raw_id WHERE jsonb_typeof(kv.value) = 'string'
    UNION ALL
    SELECT elem AS raw_id FROM jsonb_array_elements_text(
      CASE WHEN jsonb_typeof(kv.value) = 'array' THEN kv.value ELSE '[]'::jsonb END
    ) elem
  ) ref
  JOIN documents d ON d.id = (CASE WHEN ref.raw_id ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN ref.raw_id::uuid END)
    AND d.identity_id = v.identity_id
    AND d.removed_at IS NOT NULL
  WHERE v.identity_id = sqlc.arg(identity_id)
    AND v.removed_at IS NULL
    AND vtf.field_type = 'document'

  UNION ALL

  SELECT d.id AS doc_id, 3 AS source_order, 'insurance'::text AS source_kind,
         ('Insurance: ' || COALESCE(NULLIF(ip.provider, ''), ip.insured_name))::text AS source_label,
         ip.id AS source_record_id, ip.id AS policy_id
  FROM insurance_policies ip
  JOIN documents d ON d.id = ip.document_id AND d.identity_id = ip.identity_id AND d.removed_at IS NOT NULL
  WHERE ip.identity_id = sqlc.arg(identity_id)
    AND ip.document_id IS NOT NULL

  UNION ALL

  SELECT d.id AS doc_id, 4 AS source_order, 'application'::text AS source_kind,
         ('Application #' || pa.application_number::text)::text AS source_label,
         pa.id AS source_record_id, NULL::uuid AS policy_id
  FROM permit_applications pa
  JOIN users u ON u.id = pa.user_id
  CROSS JOIN LATERAL jsonb_each(pa.field_values) kv
  JOIN permit_type_fields ptf ON ptf.permit_type_id = pa.permit_type_id AND ptf.id::text = kv.key
  CROSS JOIN LATERAL (
    SELECT kv.value #>> '{}' AS raw_id WHERE jsonb_typeof(kv.value) = 'string'
    UNION ALL
    SELECT elem AS raw_id FROM jsonb_array_elements_text(
      CASE WHEN jsonb_typeof(kv.value) = 'array' THEN kv.value ELSE '[]'::jsonb END
    ) elem
  ) ref
  JOIN documents d ON d.id = (CASE WHEN ref.raw_id ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN ref.raw_id::uuid END)
  WHERE u.identity_id = sqlc.arg(identity_id)
    AND d.identity_id = sqlc.arg(identity_id)
    AND d.removed_at IS NOT NULL
    AND ptf.field_type = 'document'

  UNION ALL

  SELECT d.id AS doc_id, 5 AS source_order, 'permit'::text AS source_kind,
         CASE WHEN NULLIF(pm.permit_number, '') IS NOT NULL THEN 'Permit ' || pm.permit_number ELSE 'Permit: ' || pt.name END::text AS source_label,
         pm.id AS source_record_id, NULL::uuid AS policy_id
  FROM permits pm
  JOIN users u ON u.id = pm.holder_user_id
  JOIN permit_types pt ON pt.id = pm.permit_type_id
  CROSS JOIN LATERAL jsonb_each(pm.field_values) kv
  JOIN permit_type_fields ptf ON ptf.permit_type_id = pm.permit_type_id AND ptf.id::text = kv.key
  CROSS JOIN LATERAL (
    SELECT kv.value #>> '{}' AS raw_id WHERE jsonb_typeof(kv.value) = 'string'
    UNION ALL
    SELECT elem AS raw_id FROM jsonb_array_elements_text(
      CASE WHEN jsonb_typeof(kv.value) = 'array' THEN kv.value ELSE '[]'::jsonb END
    ) elem
  ) ref
  JOIN documents d ON d.id = (CASE WHEN ref.raw_id ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN ref.raw_id::uuid END)
  WHERE u.identity_id = sqlc.arg(identity_id)
    AND d.identity_id = sqlc.arg(identity_id)
    AND d.removed_at IS NOT NULL
    AND ptf.field_type = 'document'
)
SELECT
  d.id, d.original_filename, d.content_type, d.size_bytes, d.expiry_date, d.finalized_at, d.created_at, d.removed_at,
  r.source_kind, r.source_label, r.source_record_id,
  ip.id AS policy_id, ip.insured_name AS policy_insured_name, ip.provider AS policy_provider,
  ip.policy_number AS policy_number, ip.effective_date AS policy_effective_date, ip.expiry_date AS policy_expiry_date,
  ip.liability_limit_cents AS policy_liability_limit_cents, ip.vessel_name AS policy_vessel_name,
  ip.hull_id AS policy_hull_id, ip.agent_name AS policy_agent_name, ip.agent_phone AS policy_agent_phone,
  ip.agent_email AS policy_agent_email
FROM refs r
JOIN documents d ON d.id = r.doc_id
LEFT JOIN insurance_policies ip ON ip.id = r.policy_id
WHERE d.removed_at IS NOT NULL
ORDER BY d.removed_at DESC, d.created_at DESC, d.id ASC, r.source_order ASC, r.source_label ASC;

-- name: ListAdminUserDocumentEvidence :many
-- Admin projection for one town member (users.id = member_id). Runs inside WithTenantTx:
-- RLS scopes users, profile_fields, permit_applications, permits, and tenant_vessel_usage
-- to the current town. Never returns unreferenced uploads or documents from other towns.
WITH refs AS (
  SELECT d.id AS doc_id, 1 AS source_order, 'profile'::text AS source_kind,
         ('Profile: ' || COALESCE(NULLIF(pf.label, ''), kv.key))::text AS source_label,
         NULL::uuid AS source_record_id, NULL::uuid AS policy_id
  FROM users u
  JOIN identities i ON i.id = u.identity_id
  CROSS JOIN LATERAL jsonb_each(i.profile_values) kv
  JOIN profile_fields pf ON pf.field_key = kv.key
  CROSS JOIN LATERAL (
    SELECT kv.value #>> '{}' AS raw_id WHERE jsonb_typeof(kv.value) = 'string'
    UNION ALL
    SELECT elem AS raw_id FROM jsonb_array_elements_text(
      CASE WHEN jsonb_typeof(kv.value) = 'array' THEN kv.value ELSE '[]'::jsonb END
    ) elem
  ) ref
  JOIN documents d ON d.id = (CASE WHEN ref.raw_id ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN ref.raw_id::uuid END)
    AND d.identity_id = i.id
  WHERE u.id = sqlc.arg(member_id)
    AND pf.field_type = 'document'

  UNION ALL

  SELECT d.id AS doc_id, 2 AS source_order, 'vessel'::text AS source_kind,
         CASE WHEN NULLIF(v.name, '') IS NOT NULL THEN 'Vessel: ' || v.name ELSE 'Vessel' END::text AS source_label,
         v.id AS source_record_id, NULL::uuid AS policy_id
  FROM vessels v
  CROSS JOIN LATERAL jsonb_each(v.field_values) kv
  JOIN vessel_type_fields vtf ON vtf.vessel_type_id = v.vessel_type_id AND vtf.field_key = kv.key
  CROSS JOIN LATERAL (
    SELECT kv.value #>> '{}' AS raw_id WHERE jsonb_typeof(kv.value) = 'string'
    UNION ALL
    SELECT elem AS raw_id FROM jsonb_array_elements_text(
      CASE WHEN jsonb_typeof(kv.value) = 'array' THEN kv.value ELSE '[]'::jsonb END
    ) elem
  ) ref
  JOIN documents d ON d.id = (CASE WHEN ref.raw_id ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN ref.raw_id::uuid END)
    AND d.identity_id = v.identity_id
  WHERE v.identity_id = sqlc.arg(identity_id)
    AND v.id IN (SELECT vessel_id FROM tenant_vessel_usage)
    AND vtf.field_type = 'document'

  UNION ALL

  SELECT d.id AS doc_id, 3 AS source_order, 'insurance'::text AS source_kind,
         ('Insurance: ' || COALESCE(NULLIF(ip.provider, ''), ip.insured_name))::text AS source_label,
         ip.id AS source_record_id, ip.id AS policy_id
  FROM vessels v
  JOIN insurance_policies ip ON ip.id = v.insurance_policy_id
  JOIN documents d ON d.id = ip.document_id AND d.identity_id = ip.identity_id
  WHERE v.identity_id = sqlc.arg(identity_id)
    AND v.id IN (SELECT vessel_id FROM tenant_vessel_usage)
    AND ip.document_id IS NOT NULL

  UNION ALL

  SELECT d.id AS doc_id, 4 AS source_order, 'application'::text AS source_kind,
         ('Application #' || pa.application_number::text)::text AS source_label,
         pa.id AS source_record_id, NULL::uuid AS policy_id
  FROM permit_applications pa
  JOIN users u ON u.id = pa.user_id
  CROSS JOIN LATERAL jsonb_each(pa.field_values) kv
  JOIN permit_type_fields ptf ON ptf.permit_type_id = pa.permit_type_id AND ptf.id::text = kv.key
  CROSS JOIN LATERAL (
    SELECT kv.value #>> '{}' AS raw_id WHERE jsonb_typeof(kv.value) = 'string'
    UNION ALL
    SELECT elem AS raw_id FROM jsonb_array_elements_text(
      CASE WHEN jsonb_typeof(kv.value) = 'array' THEN kv.value ELSE '[]'::jsonb END
    ) elem
  ) ref
  JOIN documents d ON d.id = (CASE WHEN ref.raw_id ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN ref.raw_id::uuid END)
    AND d.identity_id = u.identity_id
  WHERE pa.user_id = sqlc.arg(member_id)
    AND ptf.field_type = 'document'

  UNION ALL

  SELECT d.id AS doc_id, 5 AS source_order, 'permit'::text AS source_kind,
         CASE WHEN NULLIF(pm.permit_number, '') IS NOT NULL THEN 'Permit ' || pm.permit_number ELSE 'Permit: ' || pt.name END::text AS source_label,
         pm.id AS source_record_id, NULL::uuid AS policy_id
  FROM permits pm
  JOIN users u ON u.id = pm.holder_user_id
  JOIN permit_types pt ON pt.id = pm.permit_type_id
  CROSS JOIN LATERAL jsonb_each(pm.field_values) kv
  JOIN permit_type_fields ptf ON ptf.permit_type_id = pm.permit_type_id AND ptf.id::text = kv.key
  CROSS JOIN LATERAL (
    SELECT kv.value #>> '{}' AS raw_id WHERE jsonb_typeof(kv.value) = 'string'
    UNION ALL
    SELECT elem AS raw_id FROM jsonb_array_elements_text(
      CASE WHEN jsonb_typeof(kv.value) = 'array' THEN kv.value ELSE '[]'::jsonb END
    ) elem
  ) ref
  JOIN documents d ON d.id = (CASE WHEN ref.raw_id ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN ref.raw_id::uuid END)
    AND d.identity_id = u.identity_id
  WHERE pm.holder_user_id = sqlc.arg(member_id)
    AND ptf.field_type = 'document'

  UNION ALL

  SELECT d.id AS doc_id, 6 AS source_order, 'evidence'::text AS source_kind,
         CASE er.evidence_kind
           WHEN 'insurance' THEN 'Insurance evidence'
           WHEN 'registration' THEN 'Registration evidence'
           WHEN 'residency' THEN 'Residency evidence'
           WHEN 'inspection_report' THEN 'Inspection report'
           ELSE 'Evidence'
         END::text AS source_label,
         er.id AS source_record_id, er.insurance_policy_id AS policy_id
  FROM evidence_records er
  JOIN documents d ON d.id = er.document_id
  WHERE er.document_id IS NOT NULL
    AND er.superseded_at IS NULL
    AND d.removed_at IS NULL
    AND (d.tenant_id IS NULL OR d.tenant_id = er.tenant_id)
    AND (
      d.identity_id = sqlc.arg(identity_id)
      OR d.identity_id = er.submitted_by_identity_id
      OR d.identity_id = er.checked_by_identity_id
    )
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

  UNION ALL

  SELECT d.id AS doc_id, 6 AS source_order, 'evidence'::text AS source_kind,
         CASE er.evidence_kind
           WHEN 'insurance' THEN 'Insurance evidence'
           WHEN 'registration' THEN 'Registration evidence'
           WHEN 'residency' THEN 'Residency evidence'
           WHEN 'inspection_report' THEN 'Inspection report'
           ELSE 'Evidence'
         END::text AS source_label,
         er.id AS source_record_id, ip.id AS policy_id
  FROM evidence_records er
  JOIN insurance_policies ip ON ip.id = er.insurance_policy_id
  JOIN documents d ON d.id = ip.document_id AND d.identity_id = ip.identity_id
  WHERE er.document_id IS NULL
    AND er.insurance_policy_id IS NOT NULL
    AND er.superseded_at IS NULL
    AND er.verification_state <> 'checked'
    AND ip.document_id IS NOT NULL
    AND d.removed_at IS NULL
    AND (d.tenant_id IS NULL OR d.tenant_id = er.tenant_id)
    AND (
      ip.identity_id = sqlc.arg(identity_id)
      OR d.identity_id = er.submitted_by_identity_id
      OR d.identity_id = er.checked_by_identity_id
    )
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
)
SELECT
  d.id, d.original_filename, d.content_type, d.size_bytes, d.expiry_date, d.finalized_at, d.created_at, d.removed_at,
  r.source_kind, r.source_label, r.source_record_id,
  ip.id AS policy_id, ip.insured_name AS policy_insured_name, ip.provider AS policy_provider,
  ip.policy_number AS policy_number, ip.effective_date AS policy_effective_date, ip.expiry_date AS policy_expiry_date,
  ip.liability_limit_cents AS policy_liability_limit_cents, ip.vessel_name AS policy_vessel_name,
  ip.hull_id AS policy_hull_id, ip.agent_name AS policy_agent_name, ip.agent_phone AS policy_agent_phone,
  ip.agent_email AS policy_agent_email
FROM refs r
JOIN documents d ON d.id = r.doc_id
LEFT JOIN insurance_policies ip ON ip.id = r.policy_id
ORDER BY d.created_at DESC, d.id ASC, r.source_order ASC, r.source_label ASC;

-- name: ListAdminVesselDocumentEvidence :many
-- Admin projection for one vessel used at the current town (tenant_vessel_usage). Runs inside
-- WithTenantTx so RLS scopes permit_applications, permits, and tenant_vessel_usage.
WITH refs AS (
  SELECT d.id AS doc_id, 1 AS source_order, 'vessel'::text AS source_kind,
         CASE WHEN NULLIF(v.name, '') IS NOT NULL THEN 'Vessel: ' || v.name ELSE 'Vessel' END::text AS source_label,
         v.id AS source_record_id, NULL::uuid AS policy_id
  FROM vessels v
  CROSS JOIN LATERAL jsonb_each(v.field_values) kv
  JOIN vessel_type_fields vtf ON vtf.vessel_type_id = v.vessel_type_id AND vtf.field_key = kv.key
  CROSS JOIN LATERAL (
    SELECT kv.value #>> '{}' AS raw_id WHERE jsonb_typeof(kv.value) = 'string'
    UNION ALL
    SELECT elem AS raw_id FROM jsonb_array_elements_text(
      CASE WHEN jsonb_typeof(kv.value) = 'array' THEN kv.value ELSE '[]'::jsonb END
    ) elem
  ) ref
  JOIN documents d ON d.id = (CASE WHEN ref.raw_id ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN ref.raw_id::uuid END)
    AND d.identity_id = v.identity_id
  WHERE v.id = sqlc.arg(vessel_id)
    AND v.id IN (SELECT vessel_id FROM tenant_vessel_usage)
    AND vtf.field_type = 'document'

  UNION ALL

  SELECT d.id AS doc_id, 2 AS source_order, 'insurance'::text AS source_kind,
         ('Insurance: ' || COALESCE(NULLIF(ip.provider, ''), ip.insured_name))::text AS source_label,
         ip.id AS source_record_id, ip.id AS policy_id
  FROM vessels v
  JOIN insurance_policies ip ON ip.id = v.insurance_policy_id
  JOIN documents d ON d.id = ip.document_id AND d.identity_id = ip.identity_id
  WHERE v.id = sqlc.arg(vessel_id)
    AND v.id IN (SELECT vessel_id FROM tenant_vessel_usage)
    AND ip.document_id IS NOT NULL

  UNION ALL

  SELECT d.id AS doc_id, 3 AS source_order, 'application'::text AS source_kind,
         ('Application #' || pa.application_number::text)::text AS source_label,
         pa.id AS source_record_id, NULL::uuid AS policy_id
  FROM permit_applications pa
  JOIN vessels v ON v.id = pa.vessel_id
  JOIN users u ON u.id = pa.user_id
  CROSS JOIN LATERAL jsonb_each(pa.field_values) kv
  JOIN permit_type_fields ptf ON ptf.permit_type_id = pa.permit_type_id AND ptf.id::text = kv.key
  CROSS JOIN LATERAL (
    SELECT kv.value #>> '{}' AS raw_id WHERE jsonb_typeof(kv.value) = 'string'
    UNION ALL
    SELECT elem AS raw_id FROM jsonb_array_elements_text(
      CASE WHEN jsonb_typeof(kv.value) = 'array' THEN kv.value ELSE '[]'::jsonb END
    ) elem
  ) ref
  JOIN documents d ON d.id = (CASE WHEN ref.raw_id ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN ref.raw_id::uuid END)
    AND d.identity_id = u.identity_id
    AND (v.identity_id IS NULL OR d.identity_id = v.identity_id)
  WHERE pa.vessel_id = sqlc.arg(vessel_id)
    AND ptf.field_type = 'document'

  UNION ALL

  SELECT d.id AS doc_id, 4 AS source_order, 'permit'::text AS source_kind,
         CASE WHEN NULLIF(pm.permit_number, '') IS NOT NULL THEN 'Permit ' || pm.permit_number ELSE 'Permit: ' || pt.name END::text AS source_label,
         pm.id AS source_record_id, NULL::uuid AS policy_id
  FROM permits pm
  JOIN permit_applications pa ON pa.id = pm.application_id
  JOIN vessels v ON v.id = pa.vessel_id
  JOIN users u ON u.id = pm.holder_user_id
  JOIN permit_types pt ON pt.id = pm.permit_type_id
  CROSS JOIN LATERAL jsonb_each(pm.field_values) kv
  JOIN permit_type_fields ptf ON ptf.permit_type_id = pm.permit_type_id AND ptf.id::text = kv.key
  CROSS JOIN LATERAL (
    SELECT kv.value #>> '{}' AS raw_id WHERE jsonb_typeof(kv.value) = 'string'
    UNION ALL
    SELECT elem AS raw_id FROM jsonb_array_elements_text(
      CASE WHEN jsonb_typeof(kv.value) = 'array' THEN kv.value ELSE '[]'::jsonb END
    ) elem
  ) ref
  JOIN documents d ON d.id = (CASE WHEN ref.raw_id ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN ref.raw_id::uuid END)
    AND d.identity_id = u.identity_id
    AND (v.identity_id IS NULL OR d.identity_id = v.identity_id)
  WHERE pa.vessel_id = sqlc.arg(vessel_id)
    AND ptf.field_type = 'document'

  UNION ALL

  SELECT d.id AS doc_id, 6 AS source_order, 'evidence'::text AS source_kind,
         CASE er.evidence_kind
           WHEN 'insurance' THEN 'Insurance evidence'
           WHEN 'registration' THEN 'Registration evidence'
           WHEN 'residency' THEN 'Residency evidence'
           WHEN 'inspection_report' THEN 'Inspection report'
           ELSE 'Evidence'
         END::text AS source_label,
         er.id AS source_record_id, er.insurance_policy_id AS policy_id
  FROM evidence_records er
  JOIN documents d ON d.id = er.document_id
  WHERE er.document_id IS NOT NULL
    AND er.superseded_at IS NULL
    AND d.removed_at IS NULL
    AND (d.tenant_id IS NULL OR d.tenant_id = er.tenant_id)
    AND (
      (er.subject_kind = 'vessel' AND er.subject_id = sqlc.arg(vessel_id) AND EXISTS (
        SELECT 1 FROM vessels v
        WHERE v.id = sqlc.arg(vessel_id)
          AND v.id IN (SELECT vessel_id FROM tenant_vessel_usage)
          AND (
            d.identity_id = v.identity_id
            OR d.identity_id = er.submitted_by_identity_id
            OR d.identity_id = er.checked_by_identity_id
          )
      ))
      OR (er.subject_kind = 'application' AND EXISTS (
        SELECT 1 FROM permit_applications pa
        JOIN users u ON u.id = pa.user_id
        WHERE pa.id = er.subject_id
          AND pa.vessel_id = sqlc.arg(vessel_id)
          AND (
            d.identity_id = u.identity_id
            OR d.identity_id = er.submitted_by_identity_id
            OR d.identity_id = er.checked_by_identity_id
          )
      ))
      OR (er.subject_kind = 'permit' AND EXISTS (
        SELECT 1 FROM permits pm
        JOIN permit_applications pa ON pa.id = pm.application_id
        JOIN users u ON u.id = pm.holder_user_id
        WHERE pm.id = er.subject_id
          AND pa.vessel_id = sqlc.arg(vessel_id)
          AND (
            d.identity_id = u.identity_id
            OR d.identity_id = er.submitted_by_identity_id
            OR d.identity_id = er.checked_by_identity_id
          )
      ))
    )

  UNION ALL

  SELECT d.id AS doc_id, 6 AS source_order, 'evidence'::text AS source_kind,
         CASE er.evidence_kind
           WHEN 'insurance' THEN 'Insurance evidence'
           WHEN 'registration' THEN 'Registration evidence'
           WHEN 'residency' THEN 'Residency evidence'
           WHEN 'inspection_report' THEN 'Inspection report'
           ELSE 'Evidence'
         END::text AS source_label,
         er.id AS source_record_id, ip.id AS policy_id
  FROM evidence_records er
  JOIN insurance_policies ip ON ip.id = er.insurance_policy_id
  JOIN documents d ON d.id = ip.document_id AND d.identity_id = ip.identity_id
  WHERE er.document_id IS NULL
    AND er.insurance_policy_id IS NOT NULL
    AND er.superseded_at IS NULL
    AND er.verification_state <> 'checked'
    AND ip.document_id IS NOT NULL
    AND d.removed_at IS NULL
    AND (d.tenant_id IS NULL OR d.tenant_id = er.tenant_id)
    AND (
      (er.subject_kind = 'vessel' AND er.subject_id = sqlc.arg(vessel_id) AND EXISTS (
        SELECT 1 FROM vessels v
        WHERE v.id = sqlc.arg(vessel_id)
          AND v.id IN (SELECT vessel_id FROM tenant_vessel_usage)
          AND (
            ip.identity_id = v.identity_id
            OR d.identity_id = er.submitted_by_identity_id
            OR d.identity_id = er.checked_by_identity_id
          )
      ))
      OR (er.subject_kind = 'application' AND EXISTS (
        SELECT 1 FROM permit_applications pa
        JOIN users u ON u.id = pa.user_id
        WHERE pa.id = er.subject_id
          AND pa.vessel_id = sqlc.arg(vessel_id)
          AND (
            ip.identity_id = u.identity_id
            OR d.identity_id = er.submitted_by_identity_id
            OR d.identity_id = er.checked_by_identity_id
          )
      ))
      OR (er.subject_kind = 'permit' AND EXISTS (
        SELECT 1 FROM permits pm
        JOIN permit_applications pa ON pa.id = pm.application_id
        JOIN users u ON u.id = pm.holder_user_id
        WHERE pm.id = er.subject_id
          AND pa.vessel_id = sqlc.arg(vessel_id)
          AND (
            ip.identity_id = u.identity_id
            OR d.identity_id = er.submitted_by_identity_id
            OR d.identity_id = er.checked_by_identity_id
          )
      ))
    )
)
SELECT
  d.id, d.original_filename, d.content_type, d.size_bytes, d.expiry_date, d.finalized_at, d.created_at, d.removed_at,
  r.source_kind, r.source_label, r.source_record_id,
  ip.id AS policy_id, ip.insured_name AS policy_insured_name, ip.provider AS policy_provider,
  ip.policy_number AS policy_number, ip.effective_date AS policy_effective_date, ip.expiry_date AS policy_expiry_date,
  ip.liability_limit_cents AS policy_liability_limit_cents, ip.vessel_name AS policy_vessel_name,
  ip.hull_id AS policy_hull_id, ip.agent_name AS policy_agent_name, ip.agent_phone AS policy_agent_phone,
  ip.agent_email AS policy_agent_email
FROM refs r
JOIN documents d ON d.id = r.doc_id
LEFT JOIN insurance_policies ip ON ip.id = r.policy_id
ORDER BY d.created_at DESC, d.id ASC, r.source_order ASC, r.source_label ASC;
