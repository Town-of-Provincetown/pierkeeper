-- The tracker of the platform console (#301). Platform tables with no RLS: the service uses
-- store.Queries() and store.WithTx, never WithTenantTx.

-- name: ListTrackerItems :many
-- The filters are optional (NULL is any). open: true lists the open items, false the closed
-- ones. q matches the tracker number, the GitHub issue number (mirrored or linked), the title,
-- the item text, and the GitHub description (the caller escapes % and _).
SELECT i.id, i.number, i.kind, i.title, i.status, i.priority, i.areas, i.verified, i.partly_built,
  i.reporter_name, i.source, i.created_at, i.updated_at, i.closed_at, i.github_issue_number,
  i.github_state, i.github_assignees, i.github_url
FROM tracker_items i
WHERE (sqlc.narg('kind')::text IS NULL OR i.kind = sqlc.narg('kind')::text)
  AND (sqlc.narg('status')::text IS NULL OR i.status = sqlc.narg('status')::text)
  AND (sqlc.narg('open')::boolean IS NULL OR (i.closed_at IS NULL) = sqlc.narg('open')::boolean)
  AND (sqlc.narg('priority')::text IS NULL OR i.priority = sqlc.narg('priority')::text)
  AND (sqlc.narg('area')::text IS NULL OR sqlc.narg('area')::text = ANY (i.areas))
  AND (sqlc.narg('source_group')::text IS NULL
       OR (sqlc.narg('source_group')::text = 'github' AND i.source = 'github')
       OR (sqlc.narg('source_group')::text = 'other' AND i.source <> 'github'))
  AND (sqlc.narg('q')::text IS NULL
       OR i.number::text = sqlc.narg('q')::text
       OR i.github_issue_number::text = sqlc.narg('q')::text
       OR EXISTS (
            SELECT 1 FROM tracker_item_github_issues l
            WHERE l.item_id = i.id AND l.github_issue_number::text = sqlc.narg('q')::text
          )
       OR i.title ILIKE '%' || sqlc.narg('q')::text || '%' ESCAPE '\'
       OR concat_ws(' ', i.what_it_does, i.how_it_does_it, i.what_happened, i.what_should_have_happened,
            i.steps_to_recreate, i.github_body) ILIKE '%' || sqlc.narg('q')::text || '%' ESCAPE '\')
ORDER BY i.updated_at DESC, i.number DESC
LIMIT 1000;

-- name: GetTrackerItemByNumber :one
-- The sender_* columns describe the account that filed the item, as it is now. They are for the
-- super users only and never go to GitHub (FormatGitHubIssueBody). identity_memberships() is
-- SECURITY DEFINER; sqlc cannot see its columns, so the row is read as JSON.
SELECT i.*, t.slug AS municipality_slug, t.name AS municipality_name, d.number AS duplicate_of_number,
  d.origin_key AS duplicate_of_origin_key,
  (s.id IS NOT NULL)::boolean AS sender_known,
  COALESCE(s.display_name, '')::text AS sender_name,
  COALESCE(se.email, '')::text AS sender_email,
  COALESCE(s.is_platform_admin, false)::boolean AS sender_is_superuser,
  EXISTS (
    SELECT 1 FROM identity_memberships(i.reporter_identity_id) AS m
    WHERE to_jsonb(m) ->> 'tenant_id' = i.tenant_id::text AND to_jsonb(m) ->> 'role' = 'admin'
  )::boolean AS sender_is_town_admin
FROM tracker_items i
LEFT JOIN tenants t ON t.id = i.tenant_id
LEFT JOIN tracker_items d ON d.id = i.duplicate_of_id
LEFT JOIN identities s ON s.id = i.reporter_identity_id
LEFT JOIN identity_emails se ON se.identity_id = s.id AND se.is_primary
WHERE i.number = $1;

-- name: LockTrackerItemByNumber :one
SELECT * FROM tracker_items WHERE number = $1 FOR UPDATE;

-- name: GetTrackerItemIDByNumber :one
SELECT id FROM tracker_items WHERE number = $1;

-- name: InsertTrackerItem :one
INSERT INTO tracker_items (kind, title, what_it_does, how_it_does_it, what_happened, what_should_have_happened,
  steps_to_recreate, priority, areas, tenant_id, page_url, reporter_identity_id, reporter_name)
VALUES ($1, $2, $3, $4, $5, $6, $7, sqlc.narg('priority'), $8, sqlc.narg('tenant_id'), $9,
  sqlc.narg('reporter_identity_id'), $10)
RETURNING *;

-- name: UpdateTrackerItem :one
-- closed_at keeps the first time the item closed, and clears when it opens again.
UPDATE tracker_items SET kind = $2, title = $3, what_it_does = $4, how_it_does_it = $5, what_happened = $6,
  what_should_have_happened = $7, steps_to_recreate = $8, status = $9, duplicate_of_id = sqlc.narg('duplicate_of_id'),
  priority = sqlc.narg('priority'), areas = $10, verified = $11, partly_built = $12,
  tenant_id = sqlc.narg('tenant_id'), page_url = $13, updated_at = now(),
  closed_at = CASE WHEN $9 IN ('done', 'will_not_do', 'duplicate') THEN COALESCE(closed_at, now()) ELSE NULL END
WHERE id = $1
RETURNING *;

-- name: TouchTrackerItem :exec
UPDATE tracker_items SET updated_at = now() WHERE id = $1;

-- name: ListTrackerItemLinks :many
SELECT * FROM tracker_item_links WHERE item_id = $1 ORDER BY created_at, id;

-- name: InsertTrackerItemLink :one
INSERT INTO tracker_item_links (item_id, kind, url) VALUES ($1, $2, $3)
ON CONFLICT (item_id, url) DO NOTHING
RETURNING *;

-- name: DeleteTrackerItemLink :one
DELETE FROM tracker_item_links WHERE id = $1 AND item_id = $2 RETURNING *;

-- name: TrackerTenantExists :one
SELECT EXISTS (SELECT 1 FROM tenants WHERE id = $1);

-- ---------- comments, history and emails (#303) ----------

-- name: InsertTrackerComment :one
INSERT INTO tracker_comments (item_id, author_identity_id, author_name, body)
VALUES ($1, sqlc.narg('author_identity_id'), $2, $3)
RETURNING *;

-- name: LockTrackerComment :one
SELECT * FROM tracker_comments WHERE id = $1 AND item_id = $2 FOR UPDATE;

-- name: UpdateTrackerComment :one
UPDATE tracker_comments SET body = $2, edited_at = now() WHERE id = $1 RETURNING *;

-- name: ListTrackerComments :many
SELECT * FROM tracker_comments WHERE item_id = $1 ORDER BY created_at, id;

-- name: InsertTrackerItemEvent :exec
INSERT INTO tracker_item_events (item_id, actor_identity_id, actor_name, kind, changes)
VALUES ($1, sqlc.narg('actor_identity_id'), $2, $3, $4);

-- name: ListTrackerItemEvents :many
SELECT * FROM tracker_item_events WHERE item_id = $1 ORDER BY created_at, id;

-- name: GetTrackerItemNumberByID :one
SELECT number FROM tracker_items WHERE id = $1;

-- name: GetTrackerTenantName :one
SELECT name FROM tenants WHERE id = $1;

-- name: GetTrackerEmailSettings :one
-- The tracker emails are on unless the super user turned them off, kind by kind.
SELECT
  COALESCE((SELECT NOT o.new_items_off FROM tracker_email_opt_outs o WHERE o.identity_id = $1), true)::boolean AS new_items,
  COALESCE((SELECT NOT o.new_comments_off FROM tracker_email_opt_outs o WHERE o.identity_id = $1), true)::boolean AS new_comments;

-- name: SetTrackerEmailOptOut :exec
INSERT INTO tracker_email_opt_outs (identity_id, new_items_off, new_comments_off) VALUES ($1, $2, $3)
ON CONFLICT (identity_id) DO UPDATE SET new_items_off = EXCLUDED.new_items_off, new_comments_off = EXCLUDED.new_comments_off;

-- name: DeleteTrackerEmailOptOut :exec
-- Both kinds on: no row.
DELETE FROM tracker_email_opt_outs WHERE identity_id = $1;

-- name: ListTrackerEmailRecipients :many
-- The active super users with an email who did not turn off this kind of email, except the actor.
SELECT i.id, COALESCE(ie.email, '')::text AS email FROM identities i
JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE i.is_platform_admin AND i.status = 'active' AND COALESCE(ie.email, '') <> ''
  AND i.id <> sqlc.arg('actor_id')::uuid
  AND NOT EXISTS (SELECT 1 FROM tracker_email_opt_outs o WHERE o.identity_id = i.id
    AND CASE WHEN sqlc.arg('kind')::text = 'new_items' THEN o.new_items_off ELSE o.new_comments_off END)
ORDER BY ie.email;

-- name: InsertTrackerUnsubscribeToken :exec
INSERT INTO tracker_email_unsubscribe_tokens (token_hash, identity_id, kind) VALUES ($1, $2, $3);

-- name: DeleteOldTrackerUnsubscribeTokens :exec
-- A link in an email older than one year no longer works.
DELETE FROM tracker_email_unsubscribe_tokens WHERE created_at < now() - interval '1 year';

-- name: GetTrackerUnsubscribeToken :one
SELECT t.identity_id, t.kind, COALESCE(ie.email, '')::text AS email
FROM tracker_email_unsubscribe_tokens t
JOIN identities i ON i.id = t.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE t.token_hash = $1 AND t.created_at >= now() - interval '1 year';

-- ---------- the API keys of the agents (#305) ----------

-- name: InsertTrackerAPIKey :one
INSERT INTO tracker_api_keys (name, scope, token_hash, hint, created_by_identity_id, created_by_name)
VALUES ($1, $2, $3, $4, sqlc.narg('created_by_identity_id'), $5)
RETURNING *;

-- name: ListTrackerAPIKeys :many
-- The keys that work first, then the revoked keys; the newest first in each group.
SELECT * FROM tracker_api_keys ORDER BY (revoked_at IS NOT NULL), created_at DESC, id
LIMIT 500;

-- name: RevokeTrackerAPIKey :one
-- A key that is already revoked keeps its first revocation (no row).
UPDATE tracker_api_keys SET revoked_at = now(), revoked_by_name = $2
WHERE id = $1 AND revoked_at IS NULL
RETURNING *;

-- name: GetTrackerAPIKey :one
SELECT * FROM tracker_api_keys WHERE id = $1;

-- name: UseTrackerAPIKey :one
-- The key that works for this hash. It records the time of the use only when its scope matches
-- the required scope. A key works only while the super user who made it is an active super user.
UPDATE tracker_api_keys k
SET last_used_at = CASE WHEN k.scope = $2 THEN now() ELSE k.last_used_at END
FROM identities i
WHERE k.token_hash = $1 AND k.revoked_at IS NULL
  AND i.id = k.created_by_identity_id AND i.is_platform_admin AND i.status = 'active'
RETURNING k.id, k.name, k.scope;
-- ---------- attachments (#304) ----------

-- name: ListTrackerAttachments :many
SELECT * FROM tracker_attachments WHERE item_id = $1 ORDER BY created_at, id;

-- name: InsertTrackerAttachment :one
INSERT INTO tracker_attachments (item_id, comment_id, storage_key, filename, content_type, size_bytes,
  uploader_identity_id, uploader_name)
VALUES ($1, sqlc.narg('comment_id'), $2, $3, $4, $5, sqlc.narg('uploader_identity_id'), $6)
RETURNING *;

-- name: GetTrackerAttachment :one
SELECT * FROM tracker_attachments WHERE id = $1 AND item_id = $2;

-- name: DeleteTrackerAttachment :one
DELETE FROM tracker_attachments WHERE id = $1 AND item_id = $2 RETURNING *;

-- name: TrackerCommentOnItem :one
SELECT EXISTS (SELECT 1 FROM tracker_comments WHERE id = $1 AND item_id = $2);

-- ---------- export and import between instances (#333) ----------

-- name: GetTrackerInstanceID :one
SELECT id FROM tracker_instance;

-- name: LockTrackerItemByOriginKey :one
SELECT * FROM tracker_items WHERE origin_key = $1 FOR UPDATE;

-- name: LockTrackerItemByGithubIssue :one
SELECT * FROM tracker_items WHERE github_issue_number = $1 FOR UPDATE;

-- name: GetTrackerTenantIDBySlug :one
SELECT id FROM tenants WHERE slug = $1;

-- name: InsertImportedTrackerItem :one
-- An item from a file: it keeps its status, its labels, its reporter and the time it was filed.
INSERT INTO tracker_items (kind, title, what_it_does, how_it_does_it, what_happened, what_should_have_happened,
  steps_to_recreate, status, duplicate_of_id, priority, areas, verified, partly_built, tenant_id, page_url,
  reporter_name, source, github_issue_number, origin_key, created_at, updated_at, closed_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, sqlc.narg('duplicate_of_id'), sqlc.narg('priority'), $9, $10, $11,
  sqlc.narg('tenant_id'), $12, $13, 'import', sqlc.narg('github_issue_number'), sqlc.narg('origin_key'),
  sqlc.arg('created_at')::timestamptz, now(),
  CASE WHEN $8 IN ('done', 'will_not_do', 'duplicate') THEN now() END)
RETURNING *;

-- name: SetTrackerItemOrigin :exec
-- An updated item learns its origin key, and its GitHub issue when it has none.
UPDATE tracker_items SET origin_key = COALESCE(origin_key, sqlc.narg('origin_key')),
  github_issue_number = COALESCE(github_issue_number, sqlc.narg('github_issue_number'))
WHERE id = $1;

-- name: InsertImportedTrackerComment :one
-- A comment from a file. A comment that the item already has (the same key) is skipped.
INSERT INTO tracker_comments (item_id, author_name, body, created_at, edited_at, origin_key)
VALUES ($1, $2, $3, sqlc.arg('created_at')::timestamptz, sqlc.narg('edited_at'), $4)
ON CONFLICT (origin_key) DO NOTHING
RETURNING id;

-- name: TrackerCommentExists :one
SELECT EXISTS (SELECT 1 FROM tracker_comments WHERE id = $1);

-- name: InsertTrackerItemEventAt :exec
-- An event at a given time: the "imported" event of an item sits at the time that it was filed.
INSERT INTO tracker_item_events (item_id, actor_identity_id, actor_name, kind, changes, created_at)
VALUES ($1, sqlc.narg('actor_identity_id'), $2, $3, $4, sqlc.arg('at')::timestamptz);

-- ---------- GitHub mirror (#353) ----------

-- name: InsertGitHubTrackerItem :one
INSERT INTO tracker_items (
  kind, title, status, priority, areas, verified, partly_built,
  reporter_name, source, github_issue_number, origin_key,
  github_state, github_assignees, github_url, github_body,
  created_at, updated_at, closed_at
)
VALUES (
  $1, $2, $3, sqlc.narg('priority'), $4, $5, $6,
  $7, 'github', $8, $9,
  sqlc.narg('github_state'), $10, $11, $12,
  sqlc.arg('created_at')::timestamptz, sqlc.arg('updated_at')::timestamptz, sqlc.narg('closed_at')
)
ON CONFLICT DO NOTHING
RETURNING *;

-- name: UpdateGitHubTrackerItem :one
UPDATE tracker_items SET
  source = 'github',
  kind = $2,
  title = $3,
  status = $4,
  priority = sqlc.narg('priority'),
  areas = $5,
  verified = $6,
  partly_built = $7,
  reporter_name = $8,
  github_issue_number = COALESCE(github_issue_number, sqlc.narg('github_issue_number')),
  origin_key = COALESCE(origin_key, sqlc.narg('origin_key')),
  github_state = sqlc.narg('github_state'),
  github_assignees = $9,
  github_url = $10,
  github_body = $11,
  updated_at = sqlc.arg('updated_at')::timestamptz,
  closed_at = sqlc.narg('closed_at')
WHERE id = $1
RETURNING *;

-- name: CloseDeletedGitHubTrackerItem :one
UPDATE tracker_items SET
  github_state = 'closed',
  closed_at = COALESCE(closed_at, now()),
  updated_at = now()
WHERE github_issue_number = $1
RETURNING *;

-- name: UpdateTrackerItemColumn :one
UPDATE tracker_items SET
  status = $2,
  updated_at = now(),
  closed_at = CASE
    WHEN source = 'github' THEN closed_at
    WHEN $2 IN ('done', 'will_not_do', 'duplicate') THEN COALESCE(closed_at, now())
    ELSE NULL
  END
WHERE id = $1
RETURNING *;

-- name: UpsertTrackerGitHubPullRequest :one
INSERT INTO tracker_github_pull_requests (
  number, title, state, draft, head_ref, base_ref, author_login, url,
  linked_issue_numbers, created_at, updated_at, merged_at, closed_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, sqlc.narg('merged_at'), sqlc.narg('closed_at'))
ON CONFLICT (number) DO UPDATE SET
  title = EXCLUDED.title,
  state = EXCLUDED.state,
  draft = EXCLUDED.draft,
  head_ref = EXCLUDED.head_ref,
  base_ref = EXCLUDED.base_ref,
  author_login = EXCLUDED.author_login,
  url = EXCLUDED.url,
  linked_issue_numbers = EXCLUDED.linked_issue_numbers,
  updated_at = EXCLUDED.updated_at,
  merged_at = EXCLUDED.merged_at,
  closed_at = EXCLUDED.closed_at
RETURNING *;

-- name: ListTrackerGitHubPullRequests :many
SELECT * FROM tracker_github_pull_requests
WHERE (sqlc.narg('state')::text IS NULL OR state = sqlc.narg('state')::text)
  AND (sqlc.narg('base_ref')::text IS NULL OR base_ref = sqlc.narg('base_ref')::text)
ORDER BY CASE base_ref WHEN 'staging' THEN 0 WHEN 'master' THEN 1 ELSE 2 END, base_ref, number DESC
LIMIT 500;

-- name: ListTrackerGitHubPullRequestsForIssues :many
SELECT * FROM tracker_github_pull_requests
WHERE linked_issue_numbers && $1::integer[]
ORDER BY number DESC;

-- name: GetTrackerGitHubSyncState :one
SELECT * FROM tracker_github_sync_state WHERE one = true;

-- name: UpdateTrackerGitHubSyncState :one
UPDATE tracker_github_sync_state
SET repo = $1, last_synced_at = $2, issues_synced = $3, prs_synced = $4
WHERE one = true
RETURNING *;

-- ---------- create and link GitHub issues from an idea (#354) ----------

-- name: GetTrackerItemByGithubIssue :one
SELECT * FROM tracker_items WHERE github_issue_number = $1;

-- name: ListTrackerItemGitHubIssues :many
SELECT
  l.id, l.item_id, l.github_issue_number, l.created_at,
  m.number AS mirror_number, m.title AS mirror_title, m.status AS mirror_status,
  m.priority AS mirror_priority, m.github_state AS mirror_github_state,
  m.github_assignees AS mirror_github_assignees, m.github_url AS mirror_github_url,
  m.updated_at AS mirror_updated_at
FROM tracker_item_github_issues l
LEFT JOIN tracker_items m ON m.github_issue_number = l.github_issue_number
WHERE l.item_id = $1
ORDER BY l.created_at, l.id;

-- name: InsertTrackerItemGitHubIssue :one
INSERT INTO tracker_item_github_issues (item_id, github_issue_number)
VALUES ($1, $2)
ON CONFLICT (item_id, github_issue_number) DO NOTHING
RETURNING *;

-- name: DeleteTrackerItemGitHubIssue :one
DELETE FROM tracker_item_github_issues
WHERE item_id = $1 AND github_issue_number = $2
RETURNING *;

-- name: ListTrackerSourceItemsForGitHubIssue :many
SELECT
  i.number, i.kind, i.title, i.status, i.source, i.reporter_name, i.created_at
FROM tracker_item_github_issues l
JOIN tracker_items i ON i.id = l.item_id
WHERE l.github_issue_number = $1
  AND i.source <> 'github'
ORDER BY i.number ASC;

-- ---------- item transitions (#460) ----------

-- name: InsertTrackerItemTransition :exec
INSERT INTO tracker_item_transitions (item_id, at, status, priority, origin_key)
VALUES ($1, sqlc.arg('at')::timestamptz, $2, sqlc.narg('priority'), sqlc.narg('origin_key'))
ON CONFLICT (origin_key) DO NOTHING;

-- name: ListTrackerItemTransitions :many
SELECT * FROM tracker_item_transitions
WHERE item_id = $1
ORDER BY at ASC, seq ASC, id ASC;

-- name: GetLatestTrackerItemTransition :one
SELECT * FROM tracker_item_transitions
WHERE item_id = $1
ORDER BY at DESC, seq DESC, id DESC
LIMIT 1;

-- name: AdoptTrackerItemTransitionOriginKey :exec
UPDATE tracker_item_transitions
SET origin_key = sqlc.arg('origin_key')::text, at = sqlc.arg('at')::timestamptz
WHERE id = $1 AND origin_key IS NULL;

-- ---------- charts (#489) ----------

-- name: ListTrackerItemsForCharts :many
-- Load the filtered items for the charts engine. Go applies the priority filter after it builds effective priority.
SELECT i.id, i.number, i.kind, i.title, i.status, i.priority, i.areas, i.source,
  i.created_at, i.updated_at, i.closed_at, i.github_issue_number, i.github_state, i.github_url
FROM tracker_items i
WHERE (sqlc.narg('kind')::text IS NULL OR i.kind = sqlc.narg('kind')::text)
  AND (sqlc.narg('status')::text IS NULL OR i.status = sqlc.narg('status')::text)
  AND (sqlc.narg('open')::boolean IS NULL OR (i.closed_at IS NULL) = sqlc.narg('open')::boolean)
  AND (sqlc.narg('area')::text IS NULL OR sqlc.narg('area')::text = ANY (i.areas))
  AND (sqlc.narg('source_group')::text IS NULL
       OR (sqlc.narg('source_group')::text = 'github' AND i.source = 'github')
       OR (sqlc.narg('source_group')::text = 'other' AND i.source <> 'github'))
  AND (sqlc.narg('q')::text IS NULL
       OR i.number::text = sqlc.narg('q')::text
       OR i.github_issue_number::text = sqlc.narg('q')::text
       OR EXISTS (
            SELECT 1 FROM tracker_item_github_issues l
            WHERE l.item_id = i.id AND l.github_issue_number::text = sqlc.narg('q')::text
          )
       OR i.title ILIKE '%' || sqlc.narg('q')::text || '%' ESCAPE '\'
       OR concat_ws(' ', i.what_it_does, i.how_it_does_it, i.what_happened, i.what_should_have_happened,
            i.steps_to_recreate, i.github_body) ILIKE '%' || sqlc.narg('q')::text || '%' ESCAPE '\')
ORDER BY i.number ASC;

-- name: ListTrackerItemTransitionsForItems :many
-- Load chronological transitions for the chart items.
SELECT * FROM tracker_item_transitions
WHERE item_id = ANY(sqlc.arg('item_ids')::uuid[])
ORDER BY item_id ASC, at ASC, seq ASC, id ASC;

-- ---------- scheduled GitHub sync recovery (#409) ----------

-- name: TryTrackerGitHubSyncLock :one
SELECT pg_try_advisory_lock(hashtextextended('tracker_github_sync', 0))::boolean;

-- name: ReleaseTrackerGitHubSyncLock :exec
SELECT pg_advisory_unlock(hashtextextended('tracker_github_sync', 0));
