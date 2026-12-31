-- The live activity feed (activity_feed, tenant-scoped, RLS — run via WithTenantTx).
-- feed.Record writes rows; the harbormaster's "Live activity" page reads them.

-- name: InsertActivity :one
INSERT INTO activity_feed (tenant_id, occurred_at, kind, category, prominence, actor_kind,
    actor_user_id, actor_identity_id, actor_name, subject_user_id, subject_name, vessel_id, vessel_name,
    mooring_id, application_id, permit_id, invoice_id, log_entry_id, summary, link, detail)
VALUES (sqlc.arg(tenant_id), COALESCE(sqlc.narg(occurred_at)::timestamptz, now()), sqlc.arg(kind),
    sqlc.arg(category), sqlc.arg(prominence), sqlc.arg(actor_kind), sqlc.narg(actor_user_id),
    sqlc.narg(actor_identity_id), sqlc.arg(actor_name), sqlc.narg(subject_user_id), sqlc.arg(subject_name), sqlc.narg(vessel_id),
    sqlc.arg(vessel_name), sqlc.narg(mooring_id), sqlc.narg(application_id), sqlc.narg(permit_id), sqlc.narg(invoice_id), sqlc.narg(log_entry_id),
    sqlc.arg(summary), sqlc.arg(link), sqlc.arg(detail))
RETURNING id;

-- name: ListPendingLogEntryUpdates :many
WITH RECURSIVE versions AS (
    SELECT le.tenant_id, le.id AS entry_id
    FROM log_entries le
    JOIN activity_feed af ON af.tenant_id = le.tenant_id AND af.log_entry_id = le.corrects_entry_id
    WHERE le.corrects_entry_id IS NOT NULL
    UNION
    SELECT le.tenant_id, le.id
    FROM versions v
    JOIN log_entries le ON le.tenant_id = v.tenant_id AND le.corrects_entry_id = v.entry_id
), pending AS (
    SELECT tenant_id, entry_id FROM versions
    UNION
    SELECT af.tenant_id, af.log_entry_id
    FROM activity_feed af
    JOIN activity_subject_tags tag ON tag.tenant_id = af.tenant_id AND tag.activity_id = af.id
    WHERE af.log_entry_id IS NOT NULL AND tag.subject_kind = 'person'
      AND NOT EXISTS (
          SELECT 1 FROM users u WHERE u.tenant_id = tag.tenant_id AND u.id = tag.subject_id
      )
)
SELECT le.tenant_id, le.id, le.entry_type, le.note, le.occurred_at,
       (SELECT count(*) FROM attachments a
        WHERE a.tenant_id = le.tenant_id AND a.entity_type = 'log_entry'
          AND a.entity_id = le.id AND a.removed_at IS NULL)::int AS evidence_count
FROM pending v
JOIN log_entries le ON le.tenant_id = v.tenant_id AND le.id = v.entry_id
WHERE le.superseded_by_id IS NULL
ORDER BY le.id
FOR SHARE OF le;

-- name: UpdateLogEntryActivity :one
-- Points the one feed row of a staff log entry to the current version of the entry. The new
-- recorded_at brings the row into the live window of every open Logbook. The row keeps the
-- person who wrote the entry first.
WITH RECURSIVE versions AS (
    SELECT sqlc.arg(to_entry_id)::uuid AS entry_id
    UNION
    SELECT le.corrects_entry_id
    FROM versions v JOIN log_entries le ON le.id = v.entry_id
    WHERE le.corrects_entry_id IS NOT NULL
)
UPDATE activity_feed
SET log_entry_id = sqlc.arg(to_entry_id)::uuid,
    occurred_at = sqlc.arg(occurred_at),
    recorded_at = clock_timestamp(),
    summary = actor_name || ' ' || sqlc.arg(summary_tail)::text,
    detail = detail || sqlc.arg(detail)::jsonb
WHERE log_entry_id IN (SELECT entry_id FROM versions)
RETURNING id;

-- name: DeleteActivitySubjectTags :exec
DELETE FROM activity_subject_tags WHERE activity_id = $1;

-- name: TouchLogEntryActivity :exec
-- Brings the rows of these entries into the live window again, after their incidents change.
UPDATE activity_feed SET recorded_at = clock_timestamp()
WHERE log_entry_id = ANY(sqlc.arg(entry_ids)::uuid[]);

-- name: FeedMemberName :one
-- A member's name now: the identity's display name, else the email, else the phone.
SELECT COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS name
FROM users u
JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE u.id = $1;

-- name: ListActivityNewest :many
-- One page, newest first. A NULL filter is not applied. person matches the actor, the
-- subject, or a person tag; vessel and permit match direct columns or tags; mooring
-- matches direct rows, explicit mooring tags, and tenure-bounded inherited holder rows.
-- before_id pages to older rows. q also
-- matches the full note and the place of a staff entry. The caller escapes % and _ in q.
SELECT * FROM activity_feed
WHERE (sqlc.narg(from_at)::timestamptz IS NULL OR occurred_at >= sqlc.narg(from_at)::timestamptz)
  AND (sqlc.narg(to_at)::timestamptz IS NULL OR occurred_at <= sqlc.narg(to_at)::timestamptz)
  AND (sqlc.narg(person)::uuid IS NULL
       OR actor_user_id = sqlc.narg(person)::uuid
       OR subject_user_id = sqlc.narg(person)::uuid
       OR EXISTS (
           SELECT 1 FROM activity_subject_tags ast
           WHERE ast.tenant_id = activity_feed.tenant_id
             AND ast.activity_id = activity_feed.id
             AND ast.subject_kind = 'person'
             AND ast.subject_id = sqlc.narg(person)::uuid
       ))
  AND (sqlc.narg(vessel)::uuid IS NULL
       OR vessel_id = sqlc.narg(vessel)::uuid
       OR EXISTS (
           SELECT 1 FROM activity_subject_tags ast
           WHERE ast.tenant_id = activity_feed.tenant_id
             AND ast.activity_id = activity_feed.id
             AND ast.subject_kind = 'vessel'
             AND ast.subject_id = sqlc.narg(vessel)::uuid
       ))
  AND (sqlc.narg(mooring)::uuid IS NULL
       OR activity_feed.mooring_id = sqlc.narg(mooring)::uuid
       OR EXISTS (
           SELECT 1 FROM activity_subject_tags ast
           WHERE ast.tenant_id = activity_feed.tenant_id
             AND ast.activity_id = activity_feed.id
             AND ast.subject_kind = 'mooring'
             AND ast.subject_id = sqlc.narg(mooring)::uuid
       )
       OR (
           activity_feed.mooring_id IS NULL
           AND activity_feed.category NOT IN ('messages', 'setup', 'system')
           AND activity_feed.kind NOT IN (
               'person.navigation_updated',
               'person.table_preferences_updated',
               'person.table_preferences_reset'
           )
           AND NOT (
               activity_feed.category = 'email'
               AND COALESCE(activity_feed.detail->>'emailKind', '') IN (
                   'person_message',
                   'vessel_message',
                   'hm_message',
                   'info_requested',
                   'mooring_message'
               )
           )
           AND NOT EXISTS (
               SELECT 1 FROM activity_subject_tags ast_m
               WHERE ast_m.tenant_id = activity_feed.tenant_id
                 AND ast_m.activity_id = activity_feed.id
                 AND ast_m.subject_kind = 'mooring'
           )
           AND EXISTS (
               SELECT 1 FROM mooring_tenure_history mth
               WHERE mth.tenant_id = activity_feed.tenant_id
                 AND mth.mooring_id = sqlc.narg(mooring)::uuid
                 AND activity_feed.occurred_at >= COALESCE(mth.started_at, mth.recorded_at)
                 AND (
                     mth.ended_recorded_at IS NULL
                     OR activity_feed.occurred_at <= COALESCE(mth.ended_at, mth.ended_recorded_at)
                 )
                 AND (
                     activity_feed.subject_user_id = mth.holder_user_id
                     OR (
                         activity_feed.actor_kind = 'resident'
                         AND activity_feed.actor_user_id = mth.holder_user_id
                         AND activity_feed.subject_user_id IS NULL
                     )
                     OR EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_p
                         WHERE ast_p.tenant_id = activity_feed.tenant_id
                           AND ast_p.activity_id = activity_feed.id
                           AND ast_p.subject_kind = 'person'
                           AND ast_p.subject_id = mth.holder_user_id
                     )
                     OR (mth.permit_id IS NOT NULL AND (
                         activity_feed.permit_id = mth.permit_id
                         OR EXISTS (
                             SELECT 1 FROM activity_subject_tags ast_pm_hit
                             WHERE ast_pm_hit.tenant_id = activity_feed.tenant_id
                               AND ast_pm_hit.activity_id = activity_feed.id
                               AND ast_pm_hit.subject_kind = 'permit'
                               AND ast_pm_hit.subject_id = mth.permit_id
                         )
                     ))
                     OR (mth.application_id IS NOT NULL AND (
                         activity_feed.application_id = mth.application_id
                         OR EXISTS (
                             SELECT 1 FROM activity_subject_tags ast_app_hit
                             WHERE ast_app_hit.tenant_id = activity_feed.tenant_id
                               AND ast_app_hit.activity_id = activity_feed.id
                               AND ast_app_hit.subject_kind = 'application'
                               AND ast_app_hit.subject_id = mth.application_id
                         )
                     ))
                     OR (mth.vessel_id IS NOT NULL AND (
                         activity_feed.vessel_id = mth.vessel_id
                         OR EXISTS (
                             SELECT 1 FROM activity_subject_tags ast_v_hit
                             WHERE ast_v_hit.tenant_id = activity_feed.tenant_id
                               AND ast_v_hit.activity_id = activity_feed.id
                               AND ast_v_hit.subject_kind = 'vessel'
                               AND ast_v_hit.subject_id = mth.vessel_id
                         )
                     ))
                 )
                 AND (
                     activity_feed.permit_id IS NULL
                     OR activity_feed.permit_id = mth.permit_id
                 )
                 AND (
                     NOT EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_pm
                         WHERE ast_pm.tenant_id = activity_feed.tenant_id
                           AND ast_pm.activity_id = activity_feed.id
                           AND ast_pm.subject_kind = 'permit'
                     )
                     OR EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_pm
                         WHERE ast_pm.tenant_id = activity_feed.tenant_id
                           AND ast_pm.activity_id = activity_feed.id
                           AND ast_pm.subject_kind = 'permit'
                           AND ast_pm.subject_id = mth.permit_id
                     )
                 )
                 AND (
                     activity_feed.application_id IS NULL
                     OR activity_feed.application_id = mth.application_id
                 )
                 AND (
                     NOT EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_app
                         WHERE ast_app.tenant_id = activity_feed.tenant_id
                           AND ast_app.activity_id = activity_feed.id
                           AND ast_app.subject_kind = 'application'
                     )
                     OR EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_app
                         WHERE ast_app.tenant_id = activity_feed.tenant_id
                           AND ast_app.activity_id = activity_feed.id
                           AND ast_app.subject_kind = 'application'
                           AND ast_app.subject_id = mth.application_id
                     )
                 )
                 AND (
                     mth.vessel_id IS NULL
                     OR (
                         (activity_feed.vessel_id IS NULL OR activity_feed.vessel_id = mth.vessel_id)
                         AND (
                             NOT EXISTS (
                                 SELECT 1 FROM activity_subject_tags ast_v
                                 WHERE ast_v.tenant_id = activity_feed.tenant_id
                                   AND ast_v.activity_id = activity_feed.id
                                   AND ast_v.subject_kind = 'vessel'
                             )
                             OR EXISTS (
                                 SELECT 1 FROM activity_subject_tags ast_v
                                 WHERE ast_v.tenant_id = activity_feed.tenant_id
                                   AND ast_v.activity_id = activity_feed.id
                                   AND ast_v.subject_kind = 'vessel'
                                   AND ast_v.subject_id = mth.vessel_id
                             )
                         )
                     )
                 )
           )
       ))
  AND (sqlc.narg(permit)::uuid IS NULL
       OR permit_id = sqlc.narg(permit)::uuid
       OR EXISTS (
           SELECT 1 FROM activity_subject_tags ast
           WHERE ast.tenant_id = activity_feed.tenant_id
             AND ast.activity_id = activity_feed.id
             AND ast.subject_kind = 'permit'
             AND ast.subject_id = sqlc.narg(permit)::uuid
       ))
  AND (sqlc.narg(categories)::text[] IS NULL OR category = ANY(sqlc.narg(categories)::text[]))
  AND (sqlc.narg(q)::text IS NULL OR summary ILIKE '%' || sqlc.narg(q)::text || '%'
       OR actor_name ILIKE '%' || sqlc.narg(q)::text || '%'
       OR subject_name ILIKE '%' || sqlc.narg(q)::text || '%'
       OR vessel_name ILIKE '%' || sqlc.narg(q)::text || '%'
       OR EXISTS (
           SELECT 1 FROM log_entries le
           WHERE le.tenant_id = activity_feed.tenant_id
             AND le.id = activity_feed.log_entry_id
             AND (le.note ILIKE '%' || sqlc.narg(q)::text || '%'
                  OR le.location_text ILIKE '%' || sqlc.narg(q)::text || '%')
       ))
  AND (sqlc.arg(include_minor)::boolean OR prominence = 'major')
  AND (sqlc.narg(before_id)::bigint IS NULL OR id < sqlc.narg(before_id)::bigint)
ORDER BY id DESC
LIMIT sqlc.arg(row_limit);

-- name: ListActivityOldest :many
-- One page, oldest first. The same filters; after_id pages to newer rows.
SELECT * FROM activity_feed
WHERE (sqlc.narg(from_at)::timestamptz IS NULL OR occurred_at >= sqlc.narg(from_at)::timestamptz)
  AND (sqlc.narg(to_at)::timestamptz IS NULL OR occurred_at <= sqlc.narg(to_at)::timestamptz)
  AND (sqlc.narg(person)::uuid IS NULL
       OR actor_user_id = sqlc.narg(person)::uuid
       OR subject_user_id = sqlc.narg(person)::uuid
       OR EXISTS (
           SELECT 1 FROM activity_subject_tags ast
           WHERE ast.tenant_id = activity_feed.tenant_id
             AND ast.activity_id = activity_feed.id
             AND ast.subject_kind = 'person'
             AND ast.subject_id = sqlc.narg(person)::uuid
       ))
  AND (sqlc.narg(vessel)::uuid IS NULL
       OR vessel_id = sqlc.narg(vessel)::uuid
       OR EXISTS (
           SELECT 1 FROM activity_subject_tags ast
           WHERE ast.tenant_id = activity_feed.tenant_id
             AND ast.activity_id = activity_feed.id
             AND ast.subject_kind = 'vessel'
             AND ast.subject_id = sqlc.narg(vessel)::uuid
       ))
  AND (sqlc.narg(mooring)::uuid IS NULL
       OR activity_feed.mooring_id = sqlc.narg(mooring)::uuid
       OR EXISTS (
           SELECT 1 FROM activity_subject_tags ast
           WHERE ast.tenant_id = activity_feed.tenant_id
             AND ast.activity_id = activity_feed.id
             AND ast.subject_kind = 'mooring'
             AND ast.subject_id = sqlc.narg(mooring)::uuid
       )
       OR (
           activity_feed.mooring_id IS NULL
           AND activity_feed.category NOT IN ('messages', 'setup', 'system')
           AND activity_feed.kind NOT IN (
               'person.navigation_updated',
               'person.table_preferences_updated',
               'person.table_preferences_reset'
           )
           AND NOT (
               activity_feed.category = 'email'
               AND COALESCE(activity_feed.detail->>'emailKind', '') IN (
                   'person_message',
                   'vessel_message',
                   'hm_message',
                   'info_requested',
                   'mooring_message'
               )
           )
           AND NOT EXISTS (
               SELECT 1 FROM activity_subject_tags ast_m
               WHERE ast_m.tenant_id = activity_feed.tenant_id
                 AND ast_m.activity_id = activity_feed.id
                 AND ast_m.subject_kind = 'mooring'
           )
           AND EXISTS (
               SELECT 1 FROM mooring_tenure_history mth
               WHERE mth.tenant_id = activity_feed.tenant_id
                 AND mth.mooring_id = sqlc.narg(mooring)::uuid
                 AND activity_feed.occurred_at >= COALESCE(mth.started_at, mth.recorded_at)
                 AND (
                     mth.ended_recorded_at IS NULL
                     OR activity_feed.occurred_at <= COALESCE(mth.ended_at, mth.ended_recorded_at)
                 )
                 AND (
                     activity_feed.subject_user_id = mth.holder_user_id
                     OR (
                         activity_feed.actor_kind = 'resident'
                         AND activity_feed.actor_user_id = mth.holder_user_id
                         AND activity_feed.subject_user_id IS NULL
                     )
                     OR EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_p
                         WHERE ast_p.tenant_id = activity_feed.tenant_id
                           AND ast_p.activity_id = activity_feed.id
                           AND ast_p.subject_kind = 'person'
                           AND ast_p.subject_id = mth.holder_user_id
                     )
                     OR (mth.permit_id IS NOT NULL AND (
                         activity_feed.permit_id = mth.permit_id
                         OR EXISTS (
                             SELECT 1 FROM activity_subject_tags ast_pm_hit
                             WHERE ast_pm_hit.tenant_id = activity_feed.tenant_id
                               AND ast_pm_hit.activity_id = activity_feed.id
                               AND ast_pm_hit.subject_kind = 'permit'
                               AND ast_pm_hit.subject_id = mth.permit_id
                         )
                     ))
                     OR (mth.application_id IS NOT NULL AND (
                         activity_feed.application_id = mth.application_id
                         OR EXISTS (
                             SELECT 1 FROM activity_subject_tags ast_app_hit
                             WHERE ast_app_hit.tenant_id = activity_feed.tenant_id
                               AND ast_app_hit.activity_id = activity_feed.id
                               AND ast_app_hit.subject_kind = 'application'
                               AND ast_app_hit.subject_id = mth.application_id
                         )
                     ))
                     OR (mth.vessel_id IS NOT NULL AND (
                         activity_feed.vessel_id = mth.vessel_id
                         OR EXISTS (
                             SELECT 1 FROM activity_subject_tags ast_v_hit
                             WHERE ast_v_hit.tenant_id = activity_feed.tenant_id
                               AND ast_v_hit.activity_id = activity_feed.id
                               AND ast_v_hit.subject_kind = 'vessel'
                               AND ast_v_hit.subject_id = mth.vessel_id
                         )
                     ))
                 )
                 AND (
                     activity_feed.permit_id IS NULL
                     OR activity_feed.permit_id = mth.permit_id
                 )
                 AND (
                     NOT EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_pm
                         WHERE ast_pm.tenant_id = activity_feed.tenant_id
                           AND ast_pm.activity_id = activity_feed.id
                           AND ast_pm.subject_kind = 'permit'
                     )
                     OR EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_pm
                         WHERE ast_pm.tenant_id = activity_feed.tenant_id
                           AND ast_pm.activity_id = activity_feed.id
                           AND ast_pm.subject_kind = 'permit'
                           AND ast_pm.subject_id = mth.permit_id
                     )
                 )
                 AND (
                     activity_feed.application_id IS NULL
                     OR activity_feed.application_id = mth.application_id
                 )
                 AND (
                     NOT EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_app
                         WHERE ast_app.tenant_id = activity_feed.tenant_id
                           AND ast_app.activity_id = activity_feed.id
                           AND ast_app.subject_kind = 'application'
                     )
                     OR EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_app
                         WHERE ast_app.tenant_id = activity_feed.tenant_id
                           AND ast_app.activity_id = activity_feed.id
                           AND ast_app.subject_kind = 'application'
                           AND ast_app.subject_id = mth.application_id
                     )
                 )
                 AND (
                     mth.vessel_id IS NULL
                     OR (
                         (activity_feed.vessel_id IS NULL OR activity_feed.vessel_id = mth.vessel_id)
                         AND (
                             NOT EXISTS (
                                 SELECT 1 FROM activity_subject_tags ast_v
                                 WHERE ast_v.tenant_id = activity_feed.tenant_id
                                   AND ast_v.activity_id = activity_feed.id
                                   AND ast_v.subject_kind = 'vessel'
                             )
                             OR EXISTS (
                                 SELECT 1 FROM activity_subject_tags ast_v
                                 WHERE ast_v.tenant_id = activity_feed.tenant_id
                                   AND ast_v.activity_id = activity_feed.id
                                   AND ast_v.subject_kind = 'vessel'
                                   AND ast_v.subject_id = mth.vessel_id
                             )
                         )
                     )
                 )
           )
       ))
  AND (sqlc.narg(permit)::uuid IS NULL
       OR permit_id = sqlc.narg(permit)::uuid
       OR EXISTS (
           SELECT 1 FROM activity_subject_tags ast
           WHERE ast.tenant_id = activity_feed.tenant_id
             AND ast.activity_id = activity_feed.id
             AND ast.subject_kind = 'permit'
             AND ast.subject_id = sqlc.narg(permit)::uuid
       ))
  AND (sqlc.narg(categories)::text[] IS NULL OR category = ANY(sqlc.narg(categories)::text[]))
  AND (sqlc.narg(q)::text IS NULL OR summary ILIKE '%' || sqlc.narg(q)::text || '%'
       OR actor_name ILIKE '%' || sqlc.narg(q)::text || '%'
       OR subject_name ILIKE '%' || sqlc.narg(q)::text || '%'
       OR vessel_name ILIKE '%' || sqlc.narg(q)::text || '%'
       OR EXISTS (
           SELECT 1 FROM log_entries le
           WHERE le.tenant_id = activity_feed.tenant_id
             AND le.id = activity_feed.log_entry_id
             AND (le.note ILIKE '%' || sqlc.narg(q)::text || '%'
                  OR le.location_text ILIKE '%' || sqlc.narg(q)::text || '%')
       ))
  AND (sqlc.arg(include_minor)::boolean OR prominence = 'major')
  AND (sqlc.narg(after_id)::bigint IS NULL OR id > sqlc.narg(after_id)::bigint)
ORDER BY id ASC
LIMIT sqlc.arg(row_limit);

-- name: ListActivitySince :many
-- The live window: every row RECORDED at or after since, in (recorded_at, id) order. Rows
-- commit out of id order, so the page asks again with an overlap and drops the ids it has.
-- key_at + key_id continue a full page: only rows after that key.
SELECT * FROM activity_feed
WHERE recorded_at >= sqlc.arg(since)::timestamptz
  AND (sqlc.narg(key_at)::timestamptz IS NULL
       OR (recorded_at, id) > (sqlc.narg(key_at)::timestamptz, sqlc.narg(key_id)::bigint))
  AND (sqlc.narg(from_at)::timestamptz IS NULL OR occurred_at >= sqlc.narg(from_at)::timestamptz)
  AND (sqlc.narg(to_at)::timestamptz IS NULL OR occurred_at <= sqlc.narg(to_at)::timestamptz)
  AND (sqlc.narg(person)::uuid IS NULL
       OR actor_user_id = sqlc.narg(person)::uuid
       OR subject_user_id = sqlc.narg(person)::uuid
       OR EXISTS (
           SELECT 1 FROM activity_subject_tags ast
           WHERE ast.tenant_id = activity_feed.tenant_id
             AND ast.activity_id = activity_feed.id
             AND ast.subject_kind = 'person'
             AND ast.subject_id = sqlc.narg(person)::uuid
       ))
  AND (sqlc.narg(vessel)::uuid IS NULL
       OR vessel_id = sqlc.narg(vessel)::uuid
       OR EXISTS (
           SELECT 1 FROM activity_subject_tags ast
           WHERE ast.tenant_id = activity_feed.tenant_id
             AND ast.activity_id = activity_feed.id
             AND ast.subject_kind = 'vessel'
             AND ast.subject_id = sqlc.narg(vessel)::uuid
       ))
  AND (sqlc.narg(mooring)::uuid IS NULL
       OR activity_feed.mooring_id = sqlc.narg(mooring)::uuid
       OR EXISTS (
           SELECT 1 FROM activity_subject_tags ast
           WHERE ast.tenant_id = activity_feed.tenant_id
             AND ast.activity_id = activity_feed.id
             AND ast.subject_kind = 'mooring'
             AND ast.subject_id = sqlc.narg(mooring)::uuid
       )
       OR (
           activity_feed.mooring_id IS NULL
           AND activity_feed.category NOT IN ('messages', 'setup', 'system')
           AND activity_feed.kind NOT IN (
               'person.navigation_updated',
               'person.table_preferences_updated',
               'person.table_preferences_reset'
           )
           AND NOT (
               activity_feed.category = 'email'
               AND COALESCE(activity_feed.detail->>'emailKind', '') IN (
                   'person_message',
                   'vessel_message',
                   'hm_message',
                   'info_requested',
                   'mooring_message'
               )
           )
           AND NOT EXISTS (
               SELECT 1 FROM activity_subject_tags ast_m
               WHERE ast_m.tenant_id = activity_feed.tenant_id
                 AND ast_m.activity_id = activity_feed.id
                 AND ast_m.subject_kind = 'mooring'
           )
           AND EXISTS (
               SELECT 1 FROM mooring_tenure_history mth
               WHERE mth.tenant_id = activity_feed.tenant_id
                 AND mth.mooring_id = sqlc.narg(mooring)::uuid
                 AND activity_feed.occurred_at >= COALESCE(mth.started_at, mth.recorded_at)
                 AND (
                     mth.ended_recorded_at IS NULL
                     OR activity_feed.occurred_at <= COALESCE(mth.ended_at, mth.ended_recorded_at)
                 )
                 AND (
                     activity_feed.subject_user_id = mth.holder_user_id
                     OR (
                         activity_feed.actor_kind = 'resident'
                         AND activity_feed.actor_user_id = mth.holder_user_id
                         AND activity_feed.subject_user_id IS NULL
                     )
                     OR EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_p
                         WHERE ast_p.tenant_id = activity_feed.tenant_id
                           AND ast_p.activity_id = activity_feed.id
                           AND ast_p.subject_kind = 'person'
                           AND ast_p.subject_id = mth.holder_user_id
                     )
                     OR (mth.permit_id IS NOT NULL AND (
                         activity_feed.permit_id = mth.permit_id
                         OR EXISTS (
                             SELECT 1 FROM activity_subject_tags ast_pm_hit
                             WHERE ast_pm_hit.tenant_id = activity_feed.tenant_id
                               AND ast_pm_hit.activity_id = activity_feed.id
                               AND ast_pm_hit.subject_kind = 'permit'
                               AND ast_pm_hit.subject_id = mth.permit_id
                         )
                     ))
                     OR (mth.application_id IS NOT NULL AND (
                         activity_feed.application_id = mth.application_id
                         OR EXISTS (
                             SELECT 1 FROM activity_subject_tags ast_app_hit
                             WHERE ast_app_hit.tenant_id = activity_feed.tenant_id
                               AND ast_app_hit.activity_id = activity_feed.id
                               AND ast_app_hit.subject_kind = 'application'
                               AND ast_app_hit.subject_id = mth.application_id
                         )
                     ))
                     OR (mth.vessel_id IS NOT NULL AND (
                         activity_feed.vessel_id = mth.vessel_id
                         OR EXISTS (
                             SELECT 1 FROM activity_subject_tags ast_v_hit
                             WHERE ast_v_hit.tenant_id = activity_feed.tenant_id
                               AND ast_v_hit.activity_id = activity_feed.id
                               AND ast_v_hit.subject_kind = 'vessel'
                               AND ast_v_hit.subject_id = mth.vessel_id
                         )
                     ))
                 )
                 AND (
                     activity_feed.permit_id IS NULL
                     OR activity_feed.permit_id = mth.permit_id
                 )
                 AND (
                     NOT EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_pm
                         WHERE ast_pm.tenant_id = activity_feed.tenant_id
                           AND ast_pm.activity_id = activity_feed.id
                           AND ast_pm.subject_kind = 'permit'
                     )
                     OR EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_pm
                         WHERE ast_pm.tenant_id = activity_feed.tenant_id
                           AND ast_pm.activity_id = activity_feed.id
                           AND ast_pm.subject_kind = 'permit'
                           AND ast_pm.subject_id = mth.permit_id
                     )
                 )
                 AND (
                     activity_feed.application_id IS NULL
                     OR activity_feed.application_id = mth.application_id
                 )
                 AND (
                     NOT EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_app
                         WHERE ast_app.tenant_id = activity_feed.tenant_id
                           AND ast_app.activity_id = activity_feed.id
                           AND ast_app.subject_kind = 'application'
                     )
                     OR EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_app
                         WHERE ast_app.tenant_id = activity_feed.tenant_id
                           AND ast_app.activity_id = activity_feed.id
                           AND ast_app.subject_kind = 'application'
                           AND ast_app.subject_id = mth.application_id
                     )
                 )
                 AND (
                     mth.vessel_id IS NULL
                     OR (
                         (activity_feed.vessel_id IS NULL OR activity_feed.vessel_id = mth.vessel_id)
                         AND (
                             NOT EXISTS (
                                 SELECT 1 FROM activity_subject_tags ast_v
                                 WHERE ast_v.tenant_id = activity_feed.tenant_id
                                   AND ast_v.activity_id = activity_feed.id
                                   AND ast_v.subject_kind = 'vessel'
                             )
                             OR EXISTS (
                                 SELECT 1 FROM activity_subject_tags ast_v
                                 WHERE ast_v.tenant_id = activity_feed.tenant_id
                                   AND ast_v.activity_id = activity_feed.id
                                   AND ast_v.subject_kind = 'vessel'
                                   AND ast_v.subject_id = mth.vessel_id
                             )
                         )
                     )
                 )
           )
       ))
  AND (sqlc.narg(permit)::uuid IS NULL
       OR permit_id = sqlc.narg(permit)::uuid
       OR EXISTS (
           SELECT 1 FROM activity_subject_tags ast
           WHERE ast.tenant_id = activity_feed.tenant_id
             AND ast.activity_id = activity_feed.id
             AND ast.subject_kind = 'permit'
             AND ast.subject_id = sqlc.narg(permit)::uuid
       ))
  AND (sqlc.narg(categories)::text[] IS NULL OR category = ANY(sqlc.narg(categories)::text[]))
  AND (sqlc.narg(q)::text IS NULL OR summary ILIKE '%' || sqlc.narg(q)::text || '%'
       OR actor_name ILIKE '%' || sqlc.narg(q)::text || '%'
       OR subject_name ILIKE '%' || sqlc.narg(q)::text || '%'
       OR vessel_name ILIKE '%' || sqlc.narg(q)::text || '%'
       OR EXISTS (
           SELECT 1 FROM log_entries le
           WHERE le.tenant_id = activity_feed.tenant_id
             AND le.id = activity_feed.log_entry_id
             AND (le.note ILIKE '%' || sqlc.narg(q)::text || '%'
                  OR le.location_text ILIKE '%' || sqlc.narg(q)::text || '%')
       ))
  AND (sqlc.arg(include_minor)::boolean OR prominence = 'major')
ORDER BY recorded_at, id
LIMIT sqlc.arg(row_limit);

-- name: CountActivityByCategory :many
-- The number of rows per category under the same filters (no paging), for the chips.
SELECT category, count(*)::bigint AS n FROM activity_feed
WHERE (sqlc.narg(from_at)::timestamptz IS NULL OR occurred_at >= sqlc.narg(from_at)::timestamptz)
  AND (sqlc.narg(to_at)::timestamptz IS NULL OR occurred_at <= sqlc.narg(to_at)::timestamptz)
  AND (sqlc.narg(person)::uuid IS NULL
       OR actor_user_id = sqlc.narg(person)::uuid
       OR subject_user_id = sqlc.narg(person)::uuid
       OR EXISTS (
           SELECT 1 FROM activity_subject_tags ast
           WHERE ast.tenant_id = activity_feed.tenant_id
             AND ast.activity_id = activity_feed.id
             AND ast.subject_kind = 'person'
             AND ast.subject_id = sqlc.narg(person)::uuid
       ))
  AND (sqlc.narg(vessel)::uuid IS NULL
       OR vessel_id = sqlc.narg(vessel)::uuid
       OR EXISTS (
           SELECT 1 FROM activity_subject_tags ast
           WHERE ast.tenant_id = activity_feed.tenant_id
             AND ast.activity_id = activity_feed.id
             AND ast.subject_kind = 'vessel'
             AND ast.subject_id = sqlc.narg(vessel)::uuid
       ))
  AND (sqlc.narg(mooring)::uuid IS NULL
       OR activity_feed.mooring_id = sqlc.narg(mooring)::uuid
       OR EXISTS (
           SELECT 1 FROM activity_subject_tags ast
           WHERE ast.tenant_id = activity_feed.tenant_id
             AND ast.activity_id = activity_feed.id
             AND ast.subject_kind = 'mooring'
             AND ast.subject_id = sqlc.narg(mooring)::uuid
       )
       OR (
           activity_feed.mooring_id IS NULL
           AND activity_feed.category NOT IN ('messages', 'setup', 'system')
           AND activity_feed.kind NOT IN (
               'person.navigation_updated',
               'person.table_preferences_updated',
               'person.table_preferences_reset'
           )
           AND NOT (
               activity_feed.category = 'email'
               AND COALESCE(activity_feed.detail->>'emailKind', '') IN (
                   'person_message',
                   'vessel_message',
                   'hm_message',
                   'info_requested',
                   'mooring_message'
               )
           )
           AND NOT EXISTS (
               SELECT 1 FROM activity_subject_tags ast_m
               WHERE ast_m.tenant_id = activity_feed.tenant_id
                 AND ast_m.activity_id = activity_feed.id
                 AND ast_m.subject_kind = 'mooring'
           )
           AND EXISTS (
               SELECT 1 FROM mooring_tenure_history mth
               WHERE mth.tenant_id = activity_feed.tenant_id
                 AND mth.mooring_id = sqlc.narg(mooring)::uuid
                 AND activity_feed.occurred_at >= COALESCE(mth.started_at, mth.recorded_at)
                 AND (
                     mth.ended_recorded_at IS NULL
                     OR activity_feed.occurred_at <= COALESCE(mth.ended_at, mth.ended_recorded_at)
                 )
                 AND (
                     activity_feed.subject_user_id = mth.holder_user_id
                     OR (
                         activity_feed.actor_kind = 'resident'
                         AND activity_feed.actor_user_id = mth.holder_user_id
                         AND activity_feed.subject_user_id IS NULL
                     )
                     OR EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_p
                         WHERE ast_p.tenant_id = activity_feed.tenant_id
                           AND ast_p.activity_id = activity_feed.id
                           AND ast_p.subject_kind = 'person'
                           AND ast_p.subject_id = mth.holder_user_id
                     )
                     OR (mth.permit_id IS NOT NULL AND (
                         activity_feed.permit_id = mth.permit_id
                         OR EXISTS (
                             SELECT 1 FROM activity_subject_tags ast_pm_hit
                             WHERE ast_pm_hit.tenant_id = activity_feed.tenant_id
                               AND ast_pm_hit.activity_id = activity_feed.id
                               AND ast_pm_hit.subject_kind = 'permit'
                               AND ast_pm_hit.subject_id = mth.permit_id
                         )
                     ))
                     OR (mth.application_id IS NOT NULL AND (
                         activity_feed.application_id = mth.application_id
                         OR EXISTS (
                             SELECT 1 FROM activity_subject_tags ast_app_hit
                             WHERE ast_app_hit.tenant_id = activity_feed.tenant_id
                               AND ast_app_hit.activity_id = activity_feed.id
                               AND ast_app_hit.subject_kind = 'application'
                               AND ast_app_hit.subject_id = mth.application_id
                         )
                     ))
                     OR (mth.vessel_id IS NOT NULL AND (
                         activity_feed.vessel_id = mth.vessel_id
                         OR EXISTS (
                             SELECT 1 FROM activity_subject_tags ast_v_hit
                             WHERE ast_v_hit.tenant_id = activity_feed.tenant_id
                               AND ast_v_hit.activity_id = activity_feed.id
                               AND ast_v_hit.subject_kind = 'vessel'
                               AND ast_v_hit.subject_id = mth.vessel_id
                         )
                     ))
                 )
                 AND (
                     activity_feed.permit_id IS NULL
                     OR activity_feed.permit_id = mth.permit_id
                 )
                 AND (
                     NOT EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_pm
                         WHERE ast_pm.tenant_id = activity_feed.tenant_id
                           AND ast_pm.activity_id = activity_feed.id
                           AND ast_pm.subject_kind = 'permit'
                     )
                     OR EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_pm
                         WHERE ast_pm.tenant_id = activity_feed.tenant_id
                           AND ast_pm.activity_id = activity_feed.id
                           AND ast_pm.subject_kind = 'permit'
                           AND ast_pm.subject_id = mth.permit_id
                     )
                 )
                 AND (
                     activity_feed.application_id IS NULL
                     OR activity_feed.application_id = mth.application_id
                 )
                 AND (
                     NOT EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_app
                         WHERE ast_app.tenant_id = activity_feed.tenant_id
                           AND ast_app.activity_id = activity_feed.id
                           AND ast_app.subject_kind = 'application'
                     )
                     OR EXISTS (
                         SELECT 1 FROM activity_subject_tags ast_app
                         WHERE ast_app.tenant_id = activity_feed.tenant_id
                           AND ast_app.activity_id = activity_feed.id
                           AND ast_app.subject_kind = 'application'
                           AND ast_app.subject_id = mth.application_id
                     )
                 )
                 AND (
                     mth.vessel_id IS NULL
                     OR (
                         (activity_feed.vessel_id IS NULL OR activity_feed.vessel_id = mth.vessel_id)
                         AND (
                             NOT EXISTS (
                                 SELECT 1 FROM activity_subject_tags ast_v
                                 WHERE ast_v.tenant_id = activity_feed.tenant_id
                                   AND ast_v.activity_id = activity_feed.id
                                   AND ast_v.subject_kind = 'vessel'
                             )
                             OR EXISTS (
                                 SELECT 1 FROM activity_subject_tags ast_v
                                 WHERE ast_v.tenant_id = activity_feed.tenant_id
                                   AND ast_v.activity_id = activity_feed.id
                                   AND ast_v.subject_kind = 'vessel'
                                   AND ast_v.subject_id = mth.vessel_id
                             )
                         )
                     )
                 )
           )
       ))
  AND (sqlc.narg(permit)::uuid IS NULL
       OR permit_id = sqlc.narg(permit)::uuid
       OR EXISTS (
           SELECT 1 FROM activity_subject_tags ast
           WHERE ast.tenant_id = activity_feed.tenant_id
             AND ast.activity_id = activity_feed.id
             AND ast.subject_kind = 'permit'
             AND ast.subject_id = sqlc.narg(permit)::uuid
       ))
  AND (sqlc.narg(q)::text IS NULL OR summary ILIKE '%' || sqlc.narg(q)::text || '%'
       OR actor_name ILIKE '%' || sqlc.narg(q)::text || '%'
       OR subject_name ILIKE '%' || sqlc.narg(q)::text || '%'
       OR vessel_name ILIKE '%' || sqlc.narg(q)::text || '%'
       OR EXISTS (
           SELECT 1 FROM log_entries le
           WHERE le.tenant_id = activity_feed.tenant_id
             AND le.id = activity_feed.log_entry_id
             AND (le.note ILIKE '%' || sqlc.narg(q)::text || '%'
                  OR le.location_text ILIKE '%' || sqlc.narg(q)::text || '%')
       ))
  AND (sqlc.arg(include_minor)::boolean OR prominence = 'major')
GROUP BY category;

-- name: ListActivityVesselsForPerson :many
-- The vessel choices for one person's Logbook (#826): the person's own vessels used at this
-- municipality, and each vessel in a story that the person filter returns. One row for each
-- vessel. A vessel outside tenant_vessel_usage keeps the name in its newest story; its global
-- record is not read.
WITH stories AS (
  SELECT af.tenant_id, af.id, af.vessel_id, af.vessel_name
  FROM activity_feed af
  WHERE af.actor_user_id = sqlc.arg(person)::uuid
     OR af.subject_user_id = sqlc.arg(person)::uuid
     OR EXISTS (
         SELECT 1 FROM activity_subject_tags ast
         WHERE ast.tenant_id = af.tenant_id
           AND ast.activity_id = af.id
           AND ast.subject_kind = 'person'
           AND ast.subject_id = sqlc.arg(person)::uuid
     )
),
linked AS (
  SELECT s.vessel_id, s.vessel_name, s.id AS activity_id FROM stories s WHERE s.vessel_id IS NOT NULL
  UNION ALL
  SELECT ast.subject_id, '', s.id
  FROM stories s
  JOIN activity_subject_tags ast ON ast.tenant_id = s.tenant_id AND ast.activity_id = s.id
  WHERE ast.subject_kind = 'vessel'
),
story_vessels AS (
  SELECT DISTINCT ON (l.vessel_id) l.vessel_id, l.vessel_name
  FROM linked l
  ORDER BY l.vessel_id, (l.vessel_name = ''), l.activity_id DESC
),
choices AS (
  SELECT sv.vessel_id FROM story_vessels sv
  UNION
  SELECT own.id
  FROM users u
  JOIN vessels own ON own.identity_id = u.identity_id
  WHERE u.id = sqlc.arg(person)::uuid
    AND own.id IN (SELECT tvu.vessel_id FROM tenant_vessel_usage tvu)
)
SELECT c.vessel_id::uuid AS id,
       COALESCE(v.name, sv.vessel_name, '')::text AS name,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS owner_name
FROM choices c
LEFT JOIN story_vessels sv ON sv.vessel_id = c.vessel_id
LEFT JOIN vessels v ON v.id = c.vessel_id
  AND v.id IN (SELECT tvu.vessel_id FROM tenant_vessel_usage tvu)
LEFT JOIN identities i ON i.id = v.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
ORDER BY lower(COALESCE(v.name, sv.vessel_name, '')), c.vessel_id;

-- name: ActivityClock :one
-- The database time now, for the feed's latestRecordedAt (the start of the next live window).
SELECT clock_timestamp()::timestamptz AS now;

-- name: FeedApplication :one
-- What a feed row about an application names: the applicant, the permit type, the vessel
-- snapshot, the mooring (if any), and the newest permit granted from it (if any).
SELECT a.id, a.user_id, a.vessel_id, a.vessel_name,
       COALESCE(a.mooring_id, a.offered_mooring_id) AS mooring_id,
       pt.name AS type_name,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS subject_name,
       COALESCE(pm.id::text, '')::text AS permit_id,
       COALESCE(pm.permit_number, '')::text AS permit_number
FROM permit_applications a
JOIN permit_types pt ON pt.id = a.permit_type_id
LEFT JOIN users u ON u.id = a.user_id
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
LEFT JOIN LATERAL (SELECT p.id, p.permit_number FROM permits p
                   WHERE p.application_id = a.id ORDER BY p.created_at DESC LIMIT 1) pm ON true
WHERE a.id = $1;

-- name: FeedPermit :one
-- What a feed row about a permit names: the holder, the permit type, the number, the mooring
-- (if any), and the vessel of its source application (if any).
SELECT p.id, p.holder_user_id, p.permit_number, p.application_id, p.mooring_id, pt.name AS type_name,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS holder_name,
       a.vessel_id, COALESCE(a.vessel_name, '')::text AS vessel_name
FROM permits p
JOIN permit_types pt ON pt.id = p.permit_type_id
LEFT JOIN users u ON u.id = p.holder_user_id
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
LEFT JOIN permit_applications a ON a.id = p.application_id
WHERE p.id = $1;

-- name: FeedMooring :one
-- What a feed row about a mooring names: its label and its current holder (if any).
SELECT m.id, m.label, m.owner_user_id,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS owner_name
FROM moorings m
LEFT JOIN users u ON u.id = m.owner_user_id
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE m.id = $1;

-- name: FeedInvoice :one
-- What a feed row about an invoice names: the holder, the reference parts, and the total of
-- the lines that are not void.
SELECT inv.id, inv.holder_user_id, inv.invoice_number, inv.issued_at,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS holder_name,
       COALESCE((SELECT sum(c.amount_cents) FROM charges c
                 WHERE c.invoice_id = inv.id AND c.status <> 'void'), 0)::int AS total_cents
FROM invoices inv
LEFT JOIN users u ON u.id = inv.holder_user_id
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE inv.id = $1;

-- name: FeedPayment :one
-- What a feed row about a payment names: the holder, the amount, how it was paid, and its
-- invoice (the checkout's invoice, else the invoice of a line it paid).
SELECT p.id, p.holder_user_id, p.amount_cents, p.applied_cents, p.method, p.channel,
       COALESCE(p.card_brand, '')::text AS card_brand, COALESCE(p.card_last4, '')::text AS card_last4,
       COALESCE(p.checkout_invoice_id,
                (SELECT c.invoice_id FROM charges c WHERE c.payment_id = p.id AND c.invoice_id IS NOT NULL
                 ORDER BY c.created_at LIMIT 1)) AS invoice_id,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS holder_name
FROM payments p
LEFT JOIN users u ON u.id = p.holder_user_id
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE p.id = $1;

-- name: FeedEmailMessage :one
-- What a feed row about a sent email names: the subject, the recipient and what it was about.
-- The recipient is the stored member, else the member here with that email (users is RLS
-- scoped, so only this municipality's).
SELECT m.id, m.kind, m.subject, m.recipient_email, u.id AS recipient_user_id, m.application_id,
       m.permit_id, m.invoice_id,
       COALESCE(NULLIF(i.display_name, ''), ie.email, m.recipient_email)::text AS recipient_name
FROM email_messages m
LEFT JOIN users u ON u.id = COALESCE(m.recipient_user_id,
    (SELECT x.id FROM users x JOIN identity_emails xie ON xie.identity_id = x.identity_id
     WHERE xie.email = lower(m.recipient_email) ORDER BY x.created_at LIMIT 1))
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE m.id = $1;

-- name: FeedPermitTypeName :one
-- A permit type's name, for a setup feed row.
SELECT name FROM permit_types WHERE id = $1;

-- name: FeedPermitTypeSlug :one
SELECT slug FROM permit_types WHERE id = $1;

-- name: SetFeedTenant :exec
-- Sets the tenant of THIS transaction (transaction-local), so a platform transaction (no RLS
-- tenant) can write the feed row of the municipality it changed. Same setting WithTenantTx uses.
SELECT set_config('app.current_tenant_id', sqlc.arg(tenant_id)::text, true);

-- A feed write runs inside a savepoint (feed.Guard): a failed row rolls back to it, and the
-- action that the row records still commits.

-- name: FeedSavepoint :exec
SAVEPOINT feed_row;

-- name: FeedRollbackToSavepoint :exec
ROLLBACK TO SAVEPOINT feed_row;

-- name: FeedReleaseSavepoint :exec
RELEASE SAVEPOINT feed_row;

-- name: InsertActivitySubjectTag :exec
INSERT INTO activity_subject_tags (tenant_id, activity_id, subject_kind, subject_id)
VALUES (sqlc.arg(tenant_id), sqlc.arg(activity_id), sqlc.arg(subject_kind), sqlc.arg(subject_id))
ON CONFLICT (activity_id, subject_kind, subject_id) DO NOTHING;

-- name: ListActivitySubjectTags :many
SELECT subject_kind, subject_id
FROM activity_subject_tags
WHERE activity_id = sqlc.arg(activity_id)
ORDER BY CASE subject_kind
    WHEN 'person' THEN 1
    WHEN 'vessel' THEN 2
    WHEN 'mooring' THEN 3
    WHEN 'application' THEN 4
    WHEN 'permit' THEN 5
    WHEN 'invoice' THEN 6
    ELSE 7
END, subject_id;

-- name: ListActivitySubjectTagsByIDs :many
SELECT activity_id, subject_kind, subject_id
FROM activity_subject_tags
WHERE activity_id = ANY(sqlc.arg(activity_ids)::bigint[])
ORDER BY activity_id, CASE subject_kind
    WHEN 'person' THEN 1
    WHEN 'vessel' THEN 2
    WHEN 'mooring' THEN 3
    WHEN 'application' THEN 4
    WHEN 'permit' THEN 5
    WHEN 'invoice' THEN 6
    ELSE 7
END, subject_id;

-- name: FeedSubjectExists :one
-- Checks that a subject belongs to or is authorized in tid (explicit tenant_id match plus
-- forced RLS inside WithTenantTx).
SELECT CASE sqlc.arg(subject_kind)::text
    WHEN 'person' THEN EXISTS (
        SELECT 1 FROM users u WHERE u.tenant_id = sqlc.arg(tenant_id) AND u.id = sqlc.arg(subject_id)
    )
    WHEN 'vessel' THEN EXISTS (
        SELECT 1 FROM tenant_vessel_usage tvu WHERE tvu.tenant_id = sqlc.arg(tenant_id) AND tvu.vessel_id = sqlc.arg(subject_id)
    )
    WHEN 'mooring' THEN EXISTS (
        SELECT 1 FROM moorings m WHERE m.tenant_id = sqlc.arg(tenant_id) AND m.id = sqlc.arg(subject_id)
    )
    WHEN 'application' THEN EXISTS (
        SELECT 1 FROM permit_applications a WHERE a.tenant_id = sqlc.arg(tenant_id) AND a.id = sqlc.arg(subject_id)
    )
    WHEN 'permit' THEN EXISTS (
        SELECT 1 FROM permits p WHERE p.tenant_id = sqlc.arg(tenant_id) AND p.id = sqlc.arg(subject_id)
    )
    WHEN 'invoice' THEN EXISTS (
        SELECT 1 FROM invoices i WHERE i.tenant_id = sqlc.arg(tenant_id) AND i.id = sqlc.arg(subject_id)
    )
    ELSE false
END AS ok;

-- name: BackfillActivitySubjectTags :execrows
-- Inserts provable subject tags from existing activity_feed foreign-key columns for the
-- current tenant (or one activity_id when given) without modifying activity_feed rows.
WITH candidates AS (
    SELECT af.tenant_id, af.id AS activity_id, 'person'::text AS subject_kind, af.subject_user_id AS subject_id
    FROM activity_feed af
    JOIN users u ON u.tenant_id = af.tenant_id AND u.id = af.subject_user_id
    WHERE af.subject_user_id IS NOT NULL
      AND (sqlc.narg(activity_id)::bigint IS NULL OR af.id = sqlc.narg(activity_id)::bigint)
    UNION ALL
    SELECT af.tenant_id, af.id, 'vessel'::text, af.vessel_id
    FROM activity_feed af
    JOIN tenant_vessel_usage tvu ON tvu.tenant_id = af.tenant_id AND tvu.vessel_id = af.vessel_id
    WHERE af.vessel_id IS NOT NULL
      AND (sqlc.narg(activity_id)::bigint IS NULL OR af.id = sqlc.narg(activity_id)::bigint)
    UNION ALL
    SELECT af.tenant_id, af.id, 'mooring'::text, af.mooring_id
    FROM activity_feed af
    JOIN moorings m ON m.tenant_id = af.tenant_id AND m.id = af.mooring_id
    WHERE af.mooring_id IS NOT NULL
      AND (sqlc.narg(activity_id)::bigint IS NULL OR af.id = sqlc.narg(activity_id)::bigint)
    UNION ALL
    SELECT af.tenant_id, af.id, 'application'::text, af.application_id
    FROM activity_feed af
    JOIN permit_applications a ON a.tenant_id = af.tenant_id AND a.id = af.application_id
    WHERE af.application_id IS NOT NULL
      AND (sqlc.narg(activity_id)::bigint IS NULL OR af.id = sqlc.narg(activity_id)::bigint)
    UNION ALL
    SELECT af.tenant_id, af.id, 'permit'::text, af.permit_id
    FROM activity_feed af
    JOIN permits p ON p.tenant_id = af.tenant_id AND p.id = af.permit_id
    WHERE af.permit_id IS NOT NULL
      AND (sqlc.narg(activity_id)::bigint IS NULL OR af.id = sqlc.narg(activity_id)::bigint)
    UNION ALL
    SELECT af.tenant_id, af.id, 'invoice'::text, af.invoice_id
    FROM activity_feed af
    JOIN invoices i ON i.tenant_id = af.tenant_id AND i.id = af.invoice_id
    WHERE af.invoice_id IS NOT NULL
      AND (sqlc.narg(activity_id)::bigint IS NULL OR af.id = sqlc.narg(activity_id)::bigint)
)
INSERT INTO activity_subject_tags (tenant_id, activity_id, subject_kind, subject_id)
SELECT tenant_id, activity_id, subject_kind, subject_id
FROM candidates
ON CONFLICT (activity_id, subject_kind, subject_id) DO NOTHING;
