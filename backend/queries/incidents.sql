-- queries/incidents.sql — tenant-scoped harbor log entries, incidents, filed reports,
-- custody transfers, and cross-municipality shares (FORCE RLS; run inside WithTenantTx).

-- name: CreateLogEntry :one
INSERT INTO log_entries (
    id, tenant_id, entry_type, occurred_at, note, location_text, location_geom,
    author_user_id, author_identity_id, author_name, corrects_entry_id
)
VALUES (
    sqlc.arg(id),
    sqlc.arg(tenant_id),
    sqlc.arg(entry_type),
    COALESCE(sqlc.narg(occurred_at)::timestamptz, now()),
    sqlc.arg(note),
    sqlc.arg(location_text),
    CASE
        WHEN sqlc.narg(location_lng)::double precision IS NOT NULL
         AND sqlc.narg(location_lat)::double precision IS NOT NULL
        THEN ST_SetSRID(ST_MakePoint(sqlc.narg(location_lng)::double precision, sqlc.narg(location_lat)::double precision), 4326)
        ELSE NULL
    END,
    sqlc.narg(author_user_id),
    sqlc.narg(author_identity_id),
    sqlc.arg(author_name),
    sqlc.narg(corrects_entry_id)
)
RETURNING id, tenant_id, entry_type, occurred_at, recorded_at, note, location_text,
    COALESCE(ST_AsGeoJSON(location_geom)::text, '')::text AS location_geom_json,
    author_user_id, author_identity_id, author_name, corrects_entry_id, superseded_at,
    superseded_by_id, created_at, updated_at;

-- name: GetLogEntry :one
SELECT id, tenant_id, entry_type, occurred_at, recorded_at, note, location_text,
    COALESCE(ST_AsGeoJSON(location_geom)::text, '')::text AS location_geom_json,
    author_user_id, author_identity_id, author_name, corrects_entry_id, superseded_at,
    superseded_by_id, created_at, updated_at
FROM log_entries
WHERE id = $1;

-- name: GetLogEntryForUpdate :one
SELECT id, tenant_id, entry_type, occurred_at, recorded_at, note, location_text,
    COALESCE(ST_AsGeoJSON(location_geom)::text, '')::text AS location_geom_json,
    author_user_id, author_identity_id, author_name, corrects_entry_id, superseded_at,
    superseded_by_id, created_at, updated_at
FROM log_entries
WHERE id = $1
FOR UPDATE;

-- name: ListLogEntries :many
SELECT id, tenant_id, entry_type, occurred_at, recorded_at, note, location_text,
    COALESCE(ST_AsGeoJSON(location_geom)::text, '')::text AS location_geom_json,
    author_user_id, author_identity_id, author_name, corrects_entry_id, superseded_at,
    superseded_by_id, created_at, updated_at
FROM log_entries le
WHERE (sqlc.narg(entry_type)::text IS NULL OR le.entry_type = sqlc.narg(entry_type)::text)
  AND (sqlc.narg(person)::uuid IS NULL OR EXISTS (
      SELECT 1 FROM log_entry_subjects s
      WHERE s.tenant_id = le.tenant_id AND s.log_entry_id = le.id
        AND s.subject_kind = 'person' AND s.subject_id = sqlc.narg(person)::uuid
  ))
  AND (sqlc.narg(vessel)::uuid IS NULL OR EXISTS (
      SELECT 1 FROM log_entry_subjects s
      WHERE s.tenant_id = le.tenant_id AND s.log_entry_id = le.id
        AND s.subject_kind = 'vessel' AND s.subject_id = sqlc.narg(vessel)::uuid
  ))
  AND (sqlc.narg(mooring)::uuid IS NULL OR EXISTS (
      SELECT 1 FROM log_entry_subjects s
      WHERE s.tenant_id = le.tenant_id AND s.log_entry_id = le.id
        AND s.subject_kind = 'mooring' AND s.subject_id = sqlc.narg(mooring)::uuid
  ))
  AND (sqlc.narg(permit)::uuid IS NULL OR EXISTS (
      SELECT 1 FROM log_entry_subjects s
      WHERE s.tenant_id = le.tenant_id AND s.log_entry_id = le.id
        AND s.subject_kind = 'permit' AND s.subject_id = sqlc.narg(permit)::uuid
  ))
  AND (sqlc.narg(incident_id)::uuid IS NULL OR EXISTS (
      SELECT 1 FROM incident_entries ie
      WHERE ie.tenant_id = le.tenant_id AND ie.log_entry_id = le.id
        AND ie.incident_id = sqlc.narg(incident_id)::uuid
  ))
  AND (sqlc.narg(from_at)::timestamptz IS NULL OR le.occurred_at >= sqlc.narg(from_at)::timestamptz)
  AND (sqlc.narg(to_at)::timestamptz IS NULL OR le.occurred_at <= sqlc.narg(to_at)::timestamptz)
  AND (sqlc.narg(q)::text IS NULL
       OR le.note ILIKE '%' || sqlc.narg(q)::text || '%' ESCAPE '\'
       OR le.location_text ILIKE '%' || sqlc.narg(q)::text || '%' ESCAPE '\'
       OR le.author_name ILIKE '%' || sqlc.narg(q)::text || '%' ESCAPE '\')
  AND (sqlc.arg(include_superseded)::boolean OR le.superseded_at IS NULL)
ORDER BY le.occurred_at DESC, le.recorded_at DESC, le.id DESC
LIMIT sqlc.arg(row_limit);

-- name: ListLogEntriesByIDs :many
SELECT id, tenant_id, entry_type, occurred_at, recorded_at, note, location_text,
    COALESCE(ST_AsGeoJSON(location_geom)::text, '')::text AS location_geom_json,
    author_user_id, author_identity_id, author_name, corrects_entry_id, superseded_at,
    superseded_by_id, created_at, updated_at
FROM log_entries
WHERE id = ANY(sqlc.arg(ids)::uuid[])
ORDER BY occurred_at ASC, recorded_at ASC, id ASC;

-- name: UpdateLogEntryMeta :one
UPDATE log_entries
SET occurred_at = COALESCE(sqlc.narg(occurred_at)::timestamptz, occurred_at),
    location_text = COALESCE(sqlc.narg(location_text)::text, location_text),
    location_geom = CASE
        WHEN sqlc.arg(clear_location_geom)::boolean THEN NULL
        WHEN sqlc.narg(location_lng)::double precision IS NOT NULL
         AND sqlc.narg(location_lat)::double precision IS NOT NULL
        THEN ST_SetSRID(ST_MakePoint(sqlc.narg(location_lng)::double precision, sqlc.narg(location_lat)::double precision), 4326)
        ELSE location_geom
    END,
    updated_at = now()
WHERE id = sqlc.arg(id)
RETURNING id, tenant_id, entry_type, occurred_at, recorded_at, note, location_text,
    COALESCE(ST_AsGeoJSON(location_geom)::text, '')::text AS location_geom_json,
    author_user_id, author_identity_id, author_name, corrects_entry_id, superseded_at,
    superseded_by_id, created_at, updated_at;

-- name: MarkLogEntrySuperseded :exec
UPDATE log_entries
SET superseded_at = now(),
    superseded_by_id = sqlc.arg(superseded_by_id),
    updated_at = now()
WHERE id = sqlc.arg(id) AND superseded_at IS NULL;

-- name: LockLogEntriesByIDs :many
SELECT id, superseded_by_id
FROM log_entries
WHERE id = ANY(sqlc.arg(ids)::uuid[])
ORDER BY id
FOR SHARE;

-- name: LockLogEntryPeople :exec
SELECT i.id FROM identities i
WHERE i.id IN (
    SELECT sqlc.arg(author_id)::uuid
    UNION ALL
    SELECT u.identity_id FROM users u WHERE u.id = ANY(sqlc.arg(person_ids)::uuid[])
    UNION ALL
    SELECT u.identity_id FROM log_entry_subjects s
    JOIN users u ON u.tenant_id = s.tenant_id AND u.id = s.subject_id
    WHERE s.log_entry_id = sqlc.arg(entry_id)::uuid AND s.subject_kind = 'person'
)
ORDER BY i.id
FOR KEY SHARE OF i;

-- name: InsertLogEntrySubject :exec
INSERT INTO log_entry_subjects (tenant_id, log_entry_id, subject_kind, subject_id, role_label)
VALUES (sqlc.arg(tenant_id), sqlc.arg(log_entry_id), sqlc.arg(subject_kind), sqlc.arg(subject_id), sqlc.arg(role_label))
ON CONFLICT (log_entry_id, subject_kind, subject_id) DO UPDATE
    SET role_label = EXCLUDED.role_label;

-- name: DeleteLogEntrySubjects :exec
DELETE FROM log_entry_subjects
WHERE log_entry_id = $1;

-- name: ListLogEntrySubjectsByEntryIDs :many
SELECT
    s.id, s.tenant_id, s.log_entry_id, s.subject_kind, s.subject_id, s.role_label, s.created_at,
    COALESCE(CASE s.subject_kind
        WHEN 'person' THEN (
            SELECT COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text
            FROM users u
            JOIN identities i ON i.id = u.identity_id
            LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
            WHERE u.id = s.subject_id
        )
        WHEN 'vessel' THEN (
            SELECT v.name
            FROM tenant_vessel_usage tvu
            JOIN vessels v ON v.id = tvu.vessel_id
            WHERE tvu.tenant_id = s.tenant_id AND tvu.vessel_id = s.subject_id
        )
        WHEN 'mooring' THEN (
            SELECT m.label
            FROM moorings m
            WHERE m.id = s.subject_id
        )
        WHEN 'application' THEN (
            SELECT '#' || a.application_number::text
            FROM permit_applications a
            WHERE a.id = s.subject_id
        )
        WHEN 'permit' THEN (
            SELECT COALESCE(NULLIF(p.permit_number, ''), 'Permit')
            FROM permits p
            WHERE p.id = s.subject_id
        )
        WHEN 'invoice' THEN (
            SELECT 'INV-' || inv.invoice_number::text
            FROM invoices inv
            WHERE inv.id = s.subject_id
        )
        ELSE ''
    END, '')::text AS subject_label
FROM log_entry_subjects s
WHERE s.log_entry_id = ANY(sqlc.arg(entry_ids)::uuid[])
  AND (s.subject_kind <> 'person' OR EXISTS (
      SELECT 1 FROM users u WHERE u.tenant_id = s.tenant_id AND u.id = s.subject_id
  ))
ORDER BY s.log_entry_id, s.created_at ASC, s.id ASC;

-- name: NextIncidentCounter :one
INSERT INTO incident_counters (tenant_id, year, last_seq)
VALUES ($1, $2, 1)
ON CONFLICT (tenant_id, year) DO UPDATE
    SET last_seq = incident_counters.last_seq + 1
RETURNING last_seq;

-- name: CreateIncident :one
INSERT INTO incidents (
    id, tenant_id, incident_number, title, incident_type, status, occurred_at,
    location_text, weather_text, responsible_user_id, responsible_identity_id, responsible_name,
    involved_people, selected_attachment_ids, narrative,
    created_by_user_id, created_by_identity_id, created_by_name
)
VALUES (
    $1, $2, $3, $4, $5, $6, $7,
    $8, $9, $10, $11, $12,
    $13, $14, $15,
    $16, $17, $18
)
RETURNING id, tenant_id, incident_number, title, incident_type, status, occurred_at,
    location_text, weather_text, responsible_user_id, responsible_identity_id, responsible_name,
    involved_people, selected_attachment_ids, narrative,
    created_by_user_id, created_by_identity_id, created_by_name, created_at, updated_at;

-- name: GetIncident :one
SELECT id, tenant_id, incident_number, title, incident_type, status, occurred_at,
    location_text, weather_text, responsible_user_id, responsible_identity_id, responsible_name,
    involved_people, selected_attachment_ids, narrative,
    created_by_user_id, created_by_identity_id, created_by_name, created_at, updated_at
FROM incidents
WHERE id = $1;

-- name: GetIncidentForUpdate :one
SELECT id, tenant_id, incident_number, title, incident_type, status, occurred_at,
    location_text, weather_text, responsible_user_id, responsible_identity_id, responsible_name,
    involved_people, selected_attachment_ids, narrative,
    created_by_user_id, created_by_identity_id, created_by_name, created_at, updated_at
FROM incidents
WHERE id = $1
FOR UPDATE;

-- name: ListIncidents :many
SELECT id, tenant_id, incident_number, title, incident_type, status, occurred_at,
    location_text, weather_text, responsible_user_id, responsible_identity_id, responsible_name,
    involved_people, selected_attachment_ids, narrative,
    created_by_user_id, created_by_identity_id, created_by_name, created_at, updated_at
FROM incidents
WHERE (sqlc.narg(status)::text IS NULL OR status = sqlc.narg(status)::text)
  AND (sqlc.narg(incident_type)::text IS NULL OR incident_type = sqlc.narg(incident_type)::text)
  AND (sqlc.narg(q)::text IS NULL
       OR incident_number ILIKE '%' || sqlc.narg(q)::text || '%' ESCAPE '\'
       OR title ILIKE '%' || sqlc.narg(q)::text || '%' ESCAPE '\'
       OR location_text ILIKE '%' || sqlc.narg(q)::text || '%' ESCAPE '\'
       OR responsible_name ILIKE '%' || sqlc.narg(q)::text || '%' ESCAPE '\')
ORDER BY occurred_at DESC, created_at DESC, id DESC
LIMIT sqlc.arg(row_limit);

-- name: UpdateIncident :one
UPDATE incidents
SET title = sqlc.arg(title),
    incident_type = sqlc.arg(incident_type),
    status = sqlc.arg(status),
    occurred_at = sqlc.arg(occurred_at),
    location_text = sqlc.arg(location_text),
    weather_text = sqlc.arg(weather_text),
    responsible_user_id = sqlc.narg(responsible_user_id),
    responsible_identity_id = sqlc.narg(responsible_identity_id),
    responsible_name = sqlc.arg(responsible_name),
    involved_people = sqlc.arg(involved_people),
    selected_attachment_ids = sqlc.arg(selected_attachment_ids)::uuid[],
    narrative = sqlc.arg(narrative),
    updated_at = now()
WHERE id = sqlc.arg(id)
RETURNING id, tenant_id, incident_number, title, incident_type, status, occurred_at,
    location_text, weather_text, responsible_user_id, responsible_identity_id, responsible_name,
    involved_people, selected_attachment_ids, narrative,
    created_by_user_id, created_by_identity_id, created_by_name, created_at, updated_at;

-- name: IncidentEditRunOpen :one
-- True while this person's run of edits to the incident continues: an edit by the same person in
-- the last 30 minutes, and no report filed since that edit. Call it before the audit insert.
SELECT EXISTS (
    SELECT 1 FROM admin_audit_log a
    WHERE a.tenant_id = sqlc.arg(tenant_id)
      AND a.action = 'incident.update'
      AND a.created_at > now() - interval '30 minutes'
      AND a.actor_identity_id IS NOT DISTINCT FROM sqlc.narg(actor_identity_id)::uuid
      AND a.actor_user_id IS NOT DISTINCT FROM sqlc.narg(actor_user_id)::uuid
      AND a.detail->>'incidentId' = sqlc.arg(incident_id)::text
      AND NOT EXISTS (
          SELECT 1 FROM incident_reports r
          WHERE r.tenant_id = a.tenant_id AND r.incident_id::text = a.detail->>'incidentId'
            AND r.filed_at >= a.created_at
      )
) AS open;

-- name: InsertIncidentEntry :exec
INSERT INTO incident_entries (tenant_id, incident_id, log_entry_id, added_by_user_id, added_by_identity_id)
VALUES (sqlc.arg(tenant_id), sqlc.arg(incident_id), sqlc.arg(log_entry_id), sqlc.narg(added_by_user_id), sqlc.narg(added_by_identity_id))
ON CONFLICT (incident_id, log_entry_id) DO NOTHING;

-- name: MoveIncidentEntryLinks :exec
-- A correction takes the place of the original entry in every incident.
UPDATE incident_entries
SET log_entry_id = sqlc.arg(to_entry_id)
WHERE log_entry_id = sqlc.arg(from_entry_id);

-- name: DeleteIncidentEntry :execrows
DELETE FROM incident_entries
WHERE incident_id = $1 AND log_entry_id = $2;

-- name: ListIncidentEntryIDs :many
SELECT log_entry_id FROM incident_entries WHERE incident_id = $1;

-- name: ListIncidentEntriesByIncidentID :many
SELECT le.id, le.tenant_id, le.entry_type, le.occurred_at, le.recorded_at, le.note, le.location_text,
    COALESCE(ST_AsGeoJSON(le.location_geom)::text, '')::text AS location_geom_json,
    le.author_user_id, le.author_identity_id, le.author_name, le.corrects_entry_id, le.superseded_at,
    le.superseded_by_id, le.created_at, le.updated_at
FROM incident_entries ie
JOIN log_entries le ON le.tenant_id = ie.tenant_id AND le.id = ie.log_entry_id
WHERE ie.incident_id = $1
ORDER BY le.occurred_at ASC, le.recorded_at ASC, le.id ASC;

-- name: ListIncidentSummariesByEntryIDs :many
SELECT ie.log_entry_id, i.id AS incident_id, i.incident_number, i.title, i.status
FROM incident_entries ie
JOIN incidents i ON i.tenant_id = ie.tenant_id AND i.id = ie.incident_id
WHERE ie.log_entry_id = ANY(sqlc.arg(entry_ids)::uuid[])
ORDER BY i.occurred_at DESC, i.incident_number DESC;

-- name: CountIncidentEntriesByIncidentIDs :many
SELECT incident_id, count(*)::int AS entry_count
FROM incident_entries
WHERE incident_id = ANY(sqlc.arg(incident_ids)::uuid[])
GROUP BY incident_id;

-- name: GetMaxIncidentReportVersion :one
SELECT COALESCE(MAX(version_number), 0)::int AS max_version
FROM incident_reports
WHERE incident_id = $1;

-- name: CreateIncidentReport :one
INSERT INTO incident_reports (
    id, tenant_id, incident_id, version_number, report_kind, title, incident_number,
    incident_type, status_at_filing, occurred_at, location_text, weather_text, responsible_name,
    involved_people, narrative,
    timeline_snapshot, evidence_snapshot, custody_snapshot,
    filed_by_user_id, filed_by_identity_id, filed_by_name
)
VALUES (
    $1, $2, $3, $4, $5, $6, $7,
    $8, $9, $10, $11, $12, $13,
    $14, $15,
    $16, $17, $18,
    $19, $20, $21
)
RETURNING id, tenant_id, incident_id, version_number, report_kind, title, incident_number,
    incident_type, status_at_filing, occurred_at, location_text, weather_text, responsible_name,
    involved_people, narrative,
    timeline_snapshot, evidence_snapshot, custody_snapshot,
    filed_by_user_id, filed_by_identity_id, filed_by_name, filed_at;

-- name: GetIncidentReport :one
SELECT id, tenant_id, incident_id, version_number, report_kind, title, incident_number,
    incident_type, status_at_filing, occurred_at, location_text, weather_text, responsible_name,
    involved_people, narrative,
    timeline_snapshot, evidence_snapshot, custody_snapshot,
    filed_by_user_id, filed_by_identity_id, filed_by_name, filed_at
FROM incident_reports
WHERE id = $1 AND incident_id = $2;

-- name: ListIncidentReportsByIncidentID :many
SELECT id, tenant_id, incident_id, version_number, report_kind, title, incident_number,
    incident_type, status_at_filing, occurred_at, location_text, weather_text, responsible_name,
    involved_people, narrative,
    timeline_snapshot, evidence_snapshot, custody_snapshot,
    filed_by_user_id, filed_by_identity_id, filed_by_name, filed_at
FROM incident_reports
WHERE incident_id = $1
ORDER BY version_number DESC;

-- name: CountIncidentReportsByIncidentIDs :many
SELECT incident_id, count(*)::int AS report_count
FROM incident_reports
WHERE incident_id = ANY(sqlc.arg(incident_ids)::uuid[])
GROUP BY incident_id;

-- name: CreateEvidenceCustodyTransfer :one
INSERT INTO evidence_custody_transfers (
    id, tenant_id, incident_id, attachment_id, item_label, evidence_tag,
    from_custodian, to_custodian, transferred_at, location_text, notes,
    recorded_by_user_id, recorded_by_identity_id, recorded_by_name
)
VALUES (
    $1, $2, $3, $4, $5, $6,
    $7, $8, $9, $10, $11,
    $12, $13, $14
)
RETURNING id, tenant_id, incident_id, attachment_id, item_label, evidence_tag,
    from_custodian, to_custodian, transferred_at, location_text, notes,
    recorded_by_user_id, recorded_by_identity_id, recorded_by_name, created_at;

-- name: ListEvidenceCustodyTransfersByIncidentID :many
SELECT id, tenant_id, incident_id, attachment_id, item_label, evidence_tag,
    from_custodian, to_custodian, transferred_at, location_text, notes,
    recorded_by_user_id, recorded_by_identity_id, recorded_by_name, created_at
FROM evidence_custody_transfers
WHERE incident_id = $1
ORDER BY transferred_at ASC, created_at ASC, id ASC;

-- name: CreateIncidentReportShare :one
INSERT INTO incident_report_shares (
    id, tenant_id, incident_id, report_id, recipient_tenant_id, selected_attachment_ids,
    note, approved_by_user_id, approved_by_identity_id, approved_by_name
)
VALUES (
    $1, $2, $3, $4, $5, $6,
    $7, $8, $9, $10
)
RETURNING id, tenant_id, incident_id, report_id, recipient_tenant_id, selected_attachment_ids,
    note, status, approved_by_user_id, approved_by_identity_id, approved_by_name, approved_at,
    revoked_by_user_id, revoked_by_identity_id, revoked_by_name, revoked_at, revoke_reason;

-- name: GetIncidentReportShare :one
SELECT id, tenant_id, incident_id, report_id, recipient_tenant_id, selected_attachment_ids,
    note, status, approved_by_user_id, approved_by_identity_id, approved_by_name, approved_at,
    revoked_by_user_id, revoked_by_identity_id, revoked_by_name, revoked_at, revoke_reason
FROM incident_report_shares
WHERE id = $1 AND incident_id = $2;

-- name: ListIncidentReportSharesByIncidentID :many
SELECT s.id, s.tenant_id, s.incident_id, s.report_id, s.recipient_tenant_id,
    t.slug AS recipient_tenant_slug, t.name AS recipient_tenant_name,
    r.version_number, r.report_kind,
    s.selected_attachment_ids, s.note, s.status,
    s.approved_by_user_id, s.approved_by_identity_id, s.approved_by_name, s.approved_at,
    s.revoked_by_user_id, s.revoked_by_identity_id, s.revoked_by_name, s.revoked_at, s.revoke_reason
FROM incident_report_shares s
JOIN tenants t ON t.id = s.recipient_tenant_id
JOIN incident_reports r ON r.tenant_id = s.tenant_id AND r.id = s.report_id
WHERE s.incident_id = $1
ORDER BY s.approved_at DESC, s.id DESC;

-- name: RevokeIncidentReportShare :one
UPDATE incident_report_shares
SET status = 'revoked',
    revoked_by_user_id = sqlc.narg(revoked_by_user_id),
    revoked_by_identity_id = sqlc.narg(revoked_by_identity_id),
    revoked_by_name = sqlc.arg(revoked_by_name),
    revoked_at = clock_timestamp(),
    revoke_reason = sqlc.arg(revoke_reason)
WHERE id = sqlc.arg(id) AND incident_id = sqlc.arg(incident_id) AND status = 'active'
RETURNING id, tenant_id, incident_id, report_id, recipient_tenant_id, selected_attachment_ids,
    note, status, approved_by_user_id, approved_by_identity_id, approved_by_name, approved_at,
    revoked_by_user_id, revoked_by_identity_id, revoked_by_name, revoked_at, revoke_reason;

-- name: CountActiveSharesByIncidentIDs :many
SELECT incident_id, count(*)::int AS active_share_count
FROM incident_report_shares
WHERE incident_id = ANY(sqlc.arg(incident_ids)::uuid[])
  AND status = 'active'
GROUP BY incident_id;

-- name: ListOtherTenantsForSharing :many
SELECT id, slug, name
FROM tenants
WHERE id <> $1
ORDER BY name, slug;

-- name: GetTenantBasicByID :one
SELECT id, slug, name
FROM tenants
WHERE id = $1;
