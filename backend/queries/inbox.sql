-- The inbox (a read model, no table): every conversation a member has with the municipality,
-- or, for an admin, every resident conversation here. ONE query per side, a UNION ALL of the
-- per-kind selects, each with its last message (a LATERAL). Sorted unread first, then the
-- newest, then the id; the cursor is (unread, last_at, id). Every query runs inside
-- WithTenantTx (RLS). The vessels and identities tables are global (no RLS): they are only
-- joined from rows RLS already scoped.

-- name: ListInboxForMember :many
-- The member's application threads (an application with at least one message), vessel threads
-- (not of a removed vessel), and in-app announcements. Unread: the other side wrote after the
-- member's read. needs_reply: the harbormaster asked for information / for a reply.
SELECT x.kind, x.id, x.type_name, x.application_number, x.started_at, x.permit_number,
       x.vessel_id, x.vessel_name, x.subject, x.last_at, x.last_body, x.last_role, x.last_name,
       x.last_photos, x.unread, x.needs_reply
FROM (
  SELECT 'application'::text AS kind, a.id, pt.name AS type_name, a.application_number,
         a.created_at AS started_at, COALESCE(pm.permit_number, '')::text AS permit_number,
         a.vessel_id, COALESCE(a.vessel_name, '')::text AS vessel_name, ''::text AS subject,
         lm.created_at AS last_at, lm.body AS last_body, lm.author_role AS last_role, lm.author_name AS last_name,
         0::int AS last_photos,
         EXISTS (SELECT 1 FROM application_messages m2 WHERE m2.application_id = a.id AND m2.author_role = 'hm'
                 AND (r.read_at IS NULL OR m2.created_at > r.read_at)) AS unread,
         (a.status = 'awaiting_applicant') AS needs_reply,
         concat_ws(' ', pt.name, to_char(a.created_at, 'YYYY') || '-' || lpad(a.application_number::text, 4, '0'),
                   pm.permit_number, a.vessel_name, lm.body)::text AS search
  FROM permit_applications a
  JOIN permit_types pt ON pt.id = a.permit_type_id
  JOIN LATERAL (
      SELECT m.created_at, m.body, m.author_role,
             COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS author_name
      FROM application_messages m
      LEFT JOIN users u ON u.id = m.author_user_id
      LEFT JOIN identities i ON i.id = COALESCE(m.author_identity_id, u.identity_id)
      LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
      WHERE m.application_id = a.id
      ORDER BY m.created_at DESC, m.id DESC LIMIT 1
  ) lm ON true
  LEFT JOIN application_message_reads r ON r.application_id = a.id AND r.user_id = sqlc.arg(user_id)
  LEFT JOIN LATERAL (
      SELECT p.permit_number FROM permits p WHERE p.application_id = a.id ORDER BY p.created_at DESC LIMIT 1
  ) pm ON true
  WHERE a.user_id = sqlc.arg(user_id)

  UNION ALL

  SELECT 'vessel'::text, v.id, ''::text, 0::int, th.created_at, ''::text,
         v.id, v.name, ''::text,
         lm.created_at, lm.body, lm.author_role, lm.author_name, lm.photos,
         EXISTS (SELECT 1 FROM vessel_messages m2 WHERE m2.thread_id = th.id AND m2.author_role IN ('staff', 'system')
                 AND (r.read_at IS NULL OR m2.created_at > r.read_at)),
         th.awaiting_owner,
         concat_ws(' ', v.name, lm.body)::text
  FROM vessel_threads th
  JOIN vessels v ON v.id = th.vessel_id
  JOIN LATERAL (
      SELECT m.created_at, m.body, m.author_role, m.author_name,
             (SELECT count(*) FROM vessel_message_photos mp JOIN vessel_photos p ON p.id = mp.photo_id
              WHERE mp.message_id = m.id AND p.removed_at IS NULL AND (p.source = 'owner' OR p.shared_with_owner))::int AS photos
      FROM vessel_messages m WHERE m.thread_id = th.id
      ORDER BY m.created_at DESC, m.id DESC LIMIT 1
  ) lm ON true
  LEFT JOIN vessel_message_reads r ON r.thread_id = th.id AND r.user_id = sqlc.arg(user_id)
  WHERE th.owner_user_id = sqlc.arg(user_id) AND v.removed_at IS NULL

  UNION ALL

  SELECT 'office'::text, th.user_id, ''::text, 0::int, th.created_at, ''::text,
         NULL::uuid, ''::text, ''::text,
         lm.created_at, lm.body, lm.author_role, lm.author_name, 0::int,
         EXISTS (SELECT 1 FROM person_messages m2 WHERE m2.thread_id = th.id AND m2.author_role IN ('staff', 'system')
                 AND (r.read_at IS NULL OR m2.created_at > r.read_at)),
         th.awaiting_person,
         concat_ws(' ', 'Harbormaster Office', lm.body)::text
  FROM person_threads th
  JOIN LATERAL (
      SELECT m.created_at, m.body, m.author_role, m.author_name
      FROM person_messages m WHERE m.thread_id = th.id
      ORDER BY m.created_at DESC, m.id DESC LIMIT 1
  ) lm ON true
  LEFT JOIN person_message_reads r ON r.thread_id = th.id AND r.user_id = sqlc.arg(user_id)
  WHERE th.user_id = sqlc.arg(user_id)

  UNION ALL

  SELECT 'announcement'::text, b.id, ''::text, 0::int, b.created_at, ''::text,
         NULL::uuid, ''::text, b.subject,
         b.created_at, b.body, 'staff'::text, COALESCE(NULLIF(i.display_name, ''), '')::text, 0::int,
         (br.read_at IS NULL), false,
         concat_ws(' ', b.subject, b.body)::text
  FROM broadcast_recipients br
  JOIN broadcasts b ON b.id = br.broadcast_id
  LEFT JOIN users u ON u.id = b.sender_user_id
  LEFT JOIN identities i ON i.id = COALESCE(b.sender_identity_id, u.identity_id)
  WHERE br.user_id = sqlc.arg(user_id)
    AND EXISTS (SELECT 1 FROM broadcast_deliveries d WHERE d.recipient_id = br.id AND d.channel = 'in_app' AND d.status = 'sent')
) x
WHERE (sqlc.narg(kind)::text IS NULL OR x.kind = sqlc.narg(kind)::text)
  AND (sqlc.narg(vessel_id)::uuid IS NULL OR x.vessel_id = sqlc.narg(vessel_id)::uuid)
  AND (sqlc.narg(application_id)::uuid IS NULL OR (x.kind = 'application' AND x.id = sqlc.narg(application_id)::uuid))
  AND (NOT sqlc.arg(unread_only)::bool OR x.unread)
  AND (sqlc.narg(q)::text IS NULL OR x.search ILIKE '%' || sqlc.narg(q)::text || '%')
  AND (sqlc.narg(before_at)::timestamptz IS NULL
       OR (x.unread, x.last_at, x.id) < (sqlc.narg(before_unread)::bool, sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY x.unread DESC, x.last_at DESC, x.id DESC
LIMIT sqlc.arg(row_limit);

-- name: ListInboxForAdmin :many
-- Every application thread and vessel thread here. Unread: the resident wrote after THIS
-- admin's read (admin_id null — a platform super-admin with no membership — → never unread).
-- needs_reply = unread (a resident message waits for the harbormaster).
SELECT x.kind, x.id, x.type_name, x.application_number, x.started_at, x.permit_number,
       x.vessel_id, x.vessel_name, x.counterpart_user_id, x.counterpart_name,
       x.last_at, x.last_body, x.last_role, x.last_name, x.last_photos, x.unread
FROM (
  SELECT 'application'::text AS kind, a.id, pt.name AS type_name, a.application_number,
         a.created_at AS started_at, COALESCE(pm.permit_number, '')::text AS permit_number,
         a.vessel_id, COALESCE(a.vessel_name, '')::text AS vessel_name,
         a.user_id AS counterpart_user_id,
         COALESCE(NULLIF(ai.display_name, ''), ai_e.email, ai.phone, '')::text AS counterpart_name,
         lm.created_at AS last_at, lm.body AS last_body, lm.author_role AS last_role, lm.author_name AS last_name,
         0::int AS last_photos,
         (sqlc.narg(admin_id)::uuid IS NOT NULL AND EXISTS (
             SELECT 1 FROM application_messages m2 WHERE m2.application_id = a.id AND m2.author_role = 'applicant'
               AND (r.read_at IS NULL OR m2.created_at > r.read_at))) AS unread,
         concat_ws(' ', pt.name, to_char(a.created_at, 'YYYY') || '-' || lpad(a.application_number::text, 4, '0'),
                   pm.permit_number, a.vessel_name, ai.display_name, COALESCE(ai_e.email, ''), lm.body)::text AS search
  FROM permit_applications a
  JOIN permit_types pt ON pt.id = a.permit_type_id
  JOIN users au ON au.id = a.user_id
  LEFT JOIN identities ai ON ai.id = au.identity_id
  LEFT JOIN identity_emails ai_e ON ai_e.identity_id = ai.id AND ai_e.is_primary
  JOIN LATERAL (
      SELECT m.created_at, m.body, m.author_role,
             COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS author_name
      FROM application_messages m
      LEFT JOIN users u ON u.id = m.author_user_id
      LEFT JOIN identities i ON i.id = COALESCE(m.author_identity_id, u.identity_id)
      LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
      WHERE m.application_id = a.id
      ORDER BY m.created_at DESC, m.id DESC LIMIT 1
  ) lm ON true
  LEFT JOIN application_message_reads r ON r.application_id = a.id AND r.user_id = sqlc.narg(admin_id)::uuid
  LEFT JOIN LATERAL (
      SELECT p.permit_number FROM permits p WHERE p.application_id = a.id ORDER BY p.created_at DESC LIMIT 1
  ) pm ON true

  UNION ALL

  SELECT 'vessel'::text, v.id, ''::text, 0::int, th.created_at, ''::text,
         v.id, v.name,
         th.owner_user_id,
         COALESCE(NULLIF(oi.display_name, ''), oi_e.email, oi.phone, '')::text,
         lm.created_at, lm.body, lm.author_role, lm.author_name, lm.photos,
         (sqlc.narg(admin_id)::uuid IS NOT NULL AND EXISTS (
             SELECT 1 FROM vessel_messages m2 WHERE m2.thread_id = th.id AND m2.author_role = 'owner'
               AND (r.read_at IS NULL OR m2.created_at > r.read_at))),
         concat_ws(' ', v.name, oi.display_name, COALESCE(oi_e.email, ''), lm.body)::text
  FROM vessel_threads th
  JOIN vessels v ON v.id = th.vessel_id
  JOIN users ou ON ou.id = th.owner_user_id
  LEFT JOIN identities oi ON oi.id = ou.identity_id
  LEFT JOIN identity_emails oi_e ON oi_e.identity_id = oi.id AND oi_e.is_primary
  JOIN LATERAL (
      SELECT m.created_at, m.body, m.author_role, m.author_name,
             (SELECT count(*) FROM vessel_message_photos mp JOIN vessel_photos p ON p.id = mp.photo_id
              WHERE mp.message_id = m.id AND p.removed_at IS NULL)::int AS photos
      FROM vessel_messages m WHERE m.thread_id = th.id
      ORDER BY m.created_at DESC, m.id DESC LIMIT 1
  ) lm ON true
  LEFT JOIN vessel_message_reads r ON r.thread_id = th.id AND r.user_id = sqlc.narg(admin_id)::uuid

  UNION ALL

  SELECT 'office'::text, th.user_id, ''::text, 0::int, th.created_at, ''::text,
         NULL::uuid, ''::text,
         th.user_id,
         COALESCE(NULLIF(pi.display_name, ''), pi_e.email, pi.phone, '')::text,
         lm.created_at, lm.body, lm.author_role, lm.author_name, 0::int,
         (sqlc.narg(admin_id)::uuid IS NOT NULL AND EXISTS (
             SELECT 1 FROM person_messages m2 WHERE m2.thread_id = th.id AND m2.author_role = 'person'
               AND (r.read_at IS NULL OR m2.created_at > r.read_at))),
         concat_ws(' ', 'Harbormaster Office', pi.display_name, COALESCE(pi_e.email, ''), lm.body)::text
  FROM person_threads th
  JOIN users pu ON pu.id = th.user_id
  LEFT JOIN identities pi ON pi.id = pu.identity_id
  LEFT JOIN identity_emails pi_e ON pi_e.identity_id = pi.id AND pi_e.is_primary
  JOIN LATERAL (
      SELECT m.created_at, m.body, m.author_role, m.author_name
      FROM person_messages m WHERE m.thread_id = th.id
      ORDER BY m.created_at DESC, m.id DESC LIMIT 1
  ) lm ON true
  LEFT JOIN person_message_reads r ON r.thread_id = th.id AND r.user_id = sqlc.narg(admin_id)::uuid
) x
WHERE (sqlc.narg(kind)::text IS NULL OR x.kind = sqlc.narg(kind)::text)
  AND (sqlc.narg(person_id)::uuid IS NULL OR x.counterpart_user_id = sqlc.narg(person_id)::uuid)
  AND (sqlc.narg(vessel_id)::uuid IS NULL OR x.vessel_id = sqlc.narg(vessel_id)::uuid)
  AND (NOT sqlc.arg(unread_only)::bool OR x.unread)
  AND (sqlc.narg(q)::text IS NULL OR x.search ILIKE '%' || sqlc.narg(q)::text || '%')
  AND (sqlc.narg(before_at)::timestamptz IS NULL
       OR (x.unread, x.last_at, x.id) < (sqlc.narg(before_unread)::bool, sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY x.unread DESC, x.last_at DESC, x.id DESC
LIMIT sqlc.arg(row_limit);

-- name: CountUnreadInboxForMember :one
-- The member's unread conversations: the same unread rules as ListInboxForMember, with no
-- body, search or sort. Counted up to 1001 rows in a subquery: the service reports at most
-- 1000 and says "capped" when there are more.
SELECT count(*)::int AS unread FROM (
  SELECT 1 FROM permit_applications a
  LEFT JOIN application_message_reads r ON r.application_id = a.id AND r.user_id = sqlc.arg(user_id)
  WHERE a.user_id = sqlc.arg(user_id)
    AND EXISTS (SELECT 1 FROM application_messages m2 WHERE m2.application_id = a.id AND m2.author_role = 'hm'
                AND (r.read_at IS NULL OR m2.created_at > r.read_at))
  UNION ALL
  SELECT 1 FROM vessel_threads th
  JOIN vessels v ON v.id = th.vessel_id
  LEFT JOIN vessel_message_reads r ON r.thread_id = th.id AND r.user_id = sqlc.arg(user_id)
  WHERE th.owner_user_id = sqlc.arg(user_id) AND v.removed_at IS NULL
    AND EXISTS (SELECT 1 FROM vessel_messages m2 WHERE m2.thread_id = th.id AND m2.author_role IN ('staff', 'system')
                AND (r.read_at IS NULL OR m2.created_at > r.read_at))
  UNION ALL
  SELECT 1 FROM person_threads th
  LEFT JOIN person_message_reads r ON r.thread_id = th.id AND r.user_id = sqlc.arg(user_id)
  WHERE th.user_id = sqlc.arg(user_id)
    AND EXISTS (SELECT 1 FROM person_messages m2 WHERE m2.thread_id = th.id AND m2.author_role IN ('staff', 'system')
                AND (r.read_at IS NULL OR m2.created_at > r.read_at))
  UNION ALL
  SELECT 1 FROM broadcast_recipients br
  WHERE br.user_id = sqlc.arg(user_id) AND br.read_at IS NULL
    AND EXISTS (SELECT 1 FROM broadcast_deliveries d WHERE d.recipient_id = br.id AND d.channel = 'in_app' AND d.status = 'sent')
  LIMIT 1001
) x;

-- name: CountUnreadInboxForAdmin :one
-- The conversations unread for this admin: the same unread rules as ListInboxForAdmin, with
-- no body, search or sort. Counted up to 1001 rows (see CountUnreadInboxForMember).
SELECT count(*)::int AS unread FROM (
  SELECT 1 FROM permit_applications a
  LEFT JOIN application_message_reads r ON r.application_id = a.id AND r.user_id = sqlc.arg(admin_id)
  WHERE EXISTS (SELECT 1 FROM application_messages m2 WHERE m2.application_id = a.id AND m2.author_role = 'applicant'
                AND (r.read_at IS NULL OR m2.created_at > r.read_at))
  UNION ALL
  SELECT 1 FROM vessel_threads th
  LEFT JOIN vessel_message_reads r ON r.thread_id = th.id AND r.user_id = sqlc.arg(admin_id)
  WHERE EXISTS (SELECT 1 FROM vessel_messages m2 WHERE m2.thread_id = th.id AND m2.author_role = 'owner'
                AND (r.read_at IS NULL OR m2.created_at > r.read_at))
  UNION ALL
  SELECT 1 FROM person_threads th
  LEFT JOIN person_message_reads r ON r.thread_id = th.id AND r.user_id = sqlc.arg(admin_id)
  WHERE EXISTS (SELECT 1 FROM person_messages m2 WHERE m2.thread_id = th.id AND m2.author_role = 'person'
                AND (r.read_at IS NULL OR m2.created_at > r.read_at))
  LIMIT 1001
) x;
