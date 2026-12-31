-- name: LockMentionedPerson :exec
-- A mention has no foreign key to the person. Hold the person until the name and link are saved.
SELECT id FROM users WHERE id = $1 FOR KEY SHARE;

-- name: SaveRecordMention :exec
INSERT INTO record_mentions (tenant_id, name, subject_kind, subject_id)
VALUES (sqlc.arg(tenant_id), sqlc.arg(name), sqlc.arg(subject_kind), sqlc.arg(subject_id))
ON CONFLICT DO NOTHING;

-- name: FindRecordMentions :many
-- The linked names that one of these texts starts with. Each text is what comes after an "@". A
-- record that the municipality does not know now is left out.
SELECT m.name, m.subject_kind, m.subject_id
FROM record_mentions m
WHERE EXISTS (SELECT 1 FROM unnest(sqlc.arg(texts)::text[]) AS t(text) WHERE starts_with(t.text, m.name))
  AND CASE m.subject_kind
        WHEN 'vessel' THEN m.subject_id IN (SELECT vessel_id FROM tenant_vessel_usage)
        ELSE EXISTS (SELECT 1 FROM users u WHERE u.id = m.subject_id)
      END
ORDER BY m.name, m.subject_id;
