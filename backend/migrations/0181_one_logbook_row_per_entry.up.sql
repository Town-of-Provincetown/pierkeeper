-- 0181: One Logbook row for each staff log entry, the entry type 'customer', and a category
-- for incidents (#63).

-- 1. 'customer' is a type. 'other' is not: 'observation' is the stored value for "no type".
ALTER TABLE log_entries DROP CONSTRAINT log_entries_entry_type_check;
UPDATE log_entries SET entry_type = 'observation' WHERE entry_type = 'other';
ALTER TABLE log_entries ADD CONSTRAINT log_entries_entry_type_check
    CHECK (entry_type IN ('observation', 'patrol', 'assist', 'enforcement', 'maintenance', 'customer'));

-- 2. The feed row of a staff entry points to the current version of the entry.
ALTER TABLE activity_feed ADD COLUMN log_entry_id uuid;

-- 3. Each entry had one row for each edit. Keep the first row, and point it to the current
-- version. The audit log keeps every edit.
CREATE TEMP TABLE entry_rows AS
WITH RECURSIVE versions AS (
    SELECT id AS version_id, id AS current_id, superseded_by_id AS next_id FROM log_entries
    UNION ALL
    SELECT v.version_id, e.id, e.superseded_by_id
    FROM versions v JOIN log_entries e ON e.id = v.next_id
)
SELECT af.id AS activity_id, v.current_id,
       row_number() OVER (PARTITION BY v.current_id ORDER BY af.id) AS n
FROM activity_feed af
JOIN versions v ON v.version_id::text = af.detail->>'entryId' AND v.next_id IS NULL
JOIN log_entries le ON le.id = v.current_id AND le.tenant_id = af.tenant_id
WHERE af.kind IN ('log_entry.created', 'log_entry.updated', 'log_entry.corrected', 'log_entry.evidence_added');

DELETE FROM activity_feed af USING entry_rows r WHERE r.activity_id = af.id AND r.n > 1;

UPDATE activity_feed af
SET log_entry_id = le.id, kind = 'log_entry.created', occurred_at = le.occurred_at,
    detail = jsonb_set(af.detail, '{entryId}', to_jsonb(le.id::text))
FROM entry_rows r JOIN log_entries le ON le.id = r.current_id
WHERE r.activity_id = af.id AND r.n = 1;

DELETE FROM activity_subject_tags t USING entry_rows r WHERE t.activity_id = r.activity_id;
INSERT INTO activity_subject_tags (tenant_id, activity_id, subject_kind, subject_id)
SELECT s.tenant_id, r.activity_id, s.subject_kind, s.subject_id
FROM entry_rows r JOIN log_entry_subjects s ON s.log_entry_id = r.current_id
WHERE r.n = 1;
DROP TABLE entry_rows;

ALTER TABLE activity_feed ADD CONSTRAINT activity_feed_tenant_log_entry_fkey
    FOREIGN KEY (tenant_id, log_entry_id) REFERENCES log_entries (tenant_id, id) ON DELETE SET NULL (log_entry_id);
CREATE UNIQUE INDEX idx_activity_feed_log_entry ON activity_feed (tenant_id, log_entry_id) WHERE log_entry_id IS NOT NULL;

-- 4. Incidents have a category of their own, so the Logbook can show only the staff entries.
ALTER TABLE activity_feed DROP CONSTRAINT activity_feed_category_check;
ALTER TABLE activity_feed ADD CONSTRAINT activity_feed_category_check
    CHECK (category IN ('applications', 'permits', 'messages', 'payments', 'sales', 'vessels', 'people', 'email', 'setup', 'system', 'harbor', 'incidents'));
UPDATE activity_feed SET category = 'incidents' WHERE kind LIKE 'incident.%';
