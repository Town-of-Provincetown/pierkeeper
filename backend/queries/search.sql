-- Universal search queries (issue #69).
-- Tenant-scoped queries run inside WithTenantTx so Postgres RLS is always active.
-- Person email reads come from identity_emails via users.identity_id (never users.email).

-- name: ListEmergencyProfileFieldKeys :many
SELECT field_key
FROM profile_fields
WHERE lower(field_key) LIKE '%emergency%'
   OR lower(label) LIKE '%emergency%'
ORDER BY position, created_at;

-- name: SearchPeopleAdmin :many
SELECT u.id AS user_id,
       i.id AS identity_id,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS name,
       COALESCE(ie.email, '')::text AS email,
       COALESCE(i.phone, '')::text AS phone,
       u.role,
       u.status,
       i.profile_values,
       COALESCE((
         SELECT jsonb_agg(
           jsonb_build_object(
             'name', ip.agent_name,
             'phone', ip.agent_phone,
             'email', ip.agent_email,
             'role', 'Insurance agent'
           ) ORDER BY ip.created_at DESC
         )
         FROM insurance_policies ip
         WHERE ip.identity_id = i.id
           AND ip.removed_at IS NULL
           AND (ip.agent_name <> '' OR ip.agent_phone <> '' OR ip.agent_email <> '')
       ), '[]'::jsonb)::text AS agent_contacts_json
FROM users u
JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE (
  COALESCE(i.display_name, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
  OR COALESCE(i.phone, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
  OR EXISTS (
    SELECT 1 FROM identity_emails ie_any
    WHERE ie_any.identity_id = i.id
      AND ie_any.email ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
  )
  OR i.profile_values::text ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
  OR EXISTS (
    SELECT 1 FROM insurance_policies ip
    WHERE ip.identity_id = i.id
      AND ip.removed_at IS NULL
      AND (
        ip.agent_name ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
        OR ip.agent_phone ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
        OR ip.agent_email ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
      )
  )
  OR (
    sqlc.arg(digits)::text <> '' AND (
      regexp_replace(COALESCE(i.phone, ''), '\D', '', 'g') LIKE '%' || sqlc.arg(digits)::text || '%' ESCAPE '\'
      OR regexp_replace(i.profile_values::text, '\D', '', 'g') LIKE '%' || sqlc.arg(digits)::text || '%' ESCAPE '\'
      OR EXISTS (
        SELECT 1 FROM insurance_policies ip
        WHERE ip.identity_id = i.id
          AND ip.removed_at IS NULL
          AND regexp_replace(ip.agent_phone, '\D', '', 'g') LIKE '%' || sqlc.arg(digits)::text || '%' ESCAPE '\'
      )
    )
  )
)
ORDER BY lower(COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')), u.id
LIMIT sqlc.arg(max_rows);

-- name: SearchOwnPerson :many
SELECT u.id AS user_id,
       i.id AS identity_id,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS name,
       COALESCE(ie.email, '')::text AS email,
       COALESCE(i.phone, '')::text AS phone,
       u.role,
       u.status,
       i.profile_values,
       COALESCE((
         SELECT jsonb_agg(
           jsonb_build_object(
             'name', ip.agent_name,
             'phone', ip.agent_phone,
             'email', ip.agent_email,
             'role', 'Insurance agent'
           ) ORDER BY ip.created_at DESC
         )
         FROM insurance_policies ip
         WHERE ip.identity_id = i.id
           AND ip.removed_at IS NULL
           AND (ip.agent_name <> '' OR ip.agent_phone <> '' OR ip.agent_email <> '')
       ), '[]'::jsonb)::text AS agent_contacts_json
FROM users u
JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE u.identity_id = sqlc.arg(identity_id)
  AND (
    COALESCE(i.display_name, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR COALESCE(i.phone, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR EXISTS (
      SELECT 1 FROM identity_emails ie_any
      WHERE ie_any.identity_id = i.id
        AND ie_any.email ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    )
    OR i.profile_values::text ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR EXISTS (
      SELECT 1 FROM insurance_policies ip
      WHERE ip.identity_id = i.id
        AND ip.removed_at IS NULL
        AND (
          ip.agent_name ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
          OR ip.agent_phone ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
          OR ip.agent_email ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
        )
    )
    OR (
      sqlc.arg(digits)::text <> '' AND (
        regexp_replace(COALESCE(i.phone, ''), '\D', '', 'g') LIKE '%' || sqlc.arg(digits)::text || '%' ESCAPE '\'
        OR regexp_replace(i.profile_values::text, '\D', '', 'g') LIKE '%' || sqlc.arg(digits)::text || '%' ESCAPE '\'
        OR EXISTS (
          SELECT 1 FROM insurance_policies ip
          WHERE ip.identity_id = i.id
            AND ip.removed_at IS NULL
            AND regexp_replace(ip.agent_phone, '\D', '', 'g') LIKE '%' || sqlc.arg(digits)::text || '%' ESCAPE '\'
        )
      )
    )
  )
LIMIT 1;

-- name: SearchOwnIdentity :one
SELECT i.id AS identity_id,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS name,
       COALESCE(ie.email, '')::text AS email,
       COALESCE(i.phone, '')::text AS phone,
       i.profile_values,
       COALESCE((
         SELECT jsonb_agg(
           jsonb_build_object(
             'name', ip.agent_name,
             'phone', ip.agent_phone,
             'email', ip.agent_email,
             'role', 'Insurance agent'
           ) ORDER BY ip.created_at DESC
         )
         FROM insurance_policies ip
         WHERE ip.identity_id = i.id
           AND ip.removed_at IS NULL
           AND (ip.agent_name <> '' OR ip.agent_phone <> '' OR ip.agent_email <> '')
       ), '[]'::jsonb)::text AS agent_contacts_json
FROM identities i
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE i.id = sqlc.arg(identity_id)
  AND (
    COALESCE(i.display_name, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR COALESCE(i.phone, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR EXISTS (
      SELECT 1 FROM identity_emails ie_any
      WHERE ie_any.identity_id = i.id
        AND ie_any.email ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    )
    OR i.profile_values::text ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR EXISTS (
      SELECT 1 FROM insurance_policies ip
      WHERE ip.identity_id = i.id
        AND ip.removed_at IS NULL
        AND (
          ip.agent_name ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
          OR ip.agent_phone ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
          OR ip.agent_email ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
        )
    )
    OR (
      sqlc.arg(digits)::text <> '' AND (
        regexp_replace(COALESCE(i.phone, ''), '\D', '', 'g') LIKE '%' || sqlc.arg(digits)::text || '%' ESCAPE '\'
        OR regexp_replace(i.profile_values::text, '\D', '', 'g') LIKE '%' || sqlc.arg(digits)::text || '%' ESCAPE '\'
        OR EXISTS (
          SELECT 1 FROM insurance_policies ip
          WHERE ip.identity_id = i.id
            AND ip.removed_at IS NULL
            AND regexp_replace(ip.agent_phone, '\D', '', 'g') LIKE '%' || sqlc.arg(digits)::text || '%' ESCAPE '\'
        )
      )
    )
  );

-- name: SearchVesselsAdmin :many
-- Enforces tenant_vessel_usage so staff only search vessels used at the current tenant.
SELECT v.id,
       v.name,
       v.vessel_type_name AS type_name,
       v.length_ft,
       v.removed_at,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS owner_name,
       COALESCE(i.phone, '')::text AS owner_phone,
       u.id AS owner_member_id
FROM vessels v
LEFT JOIN identities i ON i.id = v.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
LEFT JOIN users u ON u.identity_id = v.identity_id
WHERE v.id IN (SELECT vessel_id FROM tenant_vessel_usage)
  AND (
    v.name ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    -- "Sea Breeze MS1234": the name and the number together, as ListVesselNames gives them.
    OR EXISTS (
      SELECT 1 FROM unnest(ARRAY['registration_number', 'documentation_number', 'hull_id', 'serial_number']) AS k(key)
      WHERE concat_ws(' ', btrim(v.name), NULLIF(btrim(v.field_values->>k.key), '')) ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    )
    OR v.vessel_type_name ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR v.field_values::text ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR COALESCE(i.display_name, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR COALESCE(ie.email, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR (
      sqlc.arg(digits)::text <> '' AND
      regexp_replace(COALESCE(i.phone, ''), '\D', '', 'g') LIKE '%' || sqlc.arg(digits)::text || '%' ESCAPE '\'
    )
  )
ORDER BY (v.removed_at IS NOT NULL), lower(v.name), v.id
LIMIT sqlc.arg(max_rows);

-- name: SearchOwnVessels :many
SELECT v.id,
       v.name,
       v.vessel_type_name AS type_name,
       v.length_ft,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS owner_name,
       COALESCE(i.phone, '')::text AS owner_phone
FROM vessels v
LEFT JOIN identities i ON i.id = v.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE v.identity_id = sqlc.arg(identity_id)
  AND v.removed_at IS NULL
  AND (
    v.name ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR v.vessel_type_name ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR v.field_values::text ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
  )
ORDER BY lower(v.name), v.id
LIMIT sqlc.arg(max_rows);

-- name: SearchMooringsAdmin :many
SELECT m.id,
       m.label,
       m.status,
       m.permit_number,
       COALESCE(NULLIF(m.holder_name, ''), NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS holder_name,
       m.vessel_name,
       m.owner_user_id
FROM moorings m
LEFT JOIN users u ON u.id = m.owner_user_id
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE m.removed_at IS NULL
  AND (
    m.label ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR m.permit_number ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR m.holder_name ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR m.vessel_name ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR COALESCE(i.display_name, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR (
      sqlc.arg(digits)::text <> '' AND
      regexp_replace(COALESCE(i.phone, ''), '\D', '', 'g') LIKE '%' || sqlc.arg(digits)::text || '%' ESCAPE '\'
    )
  )
ORDER BY lower(m.label), m.id
LIMIT sqlc.arg(max_rows);

-- name: SearchOwnMoorings :many
SELECT m.id,
       m.label,
       m.status,
       m.permit_number,
       COALESCE(NULLIF(m.holder_name, ''), NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS holder_name,
       m.vessel_name
FROM moorings m
LEFT JOIN users u ON u.id = m.owner_user_id
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE m.removed_at IS NULL
  AND (
    m.owner_user_id = sqlc.arg(user_id)
    OR EXISTS (
      SELECT 1 FROM permits pm
      WHERE pm.mooring_id = m.id AND pm.holder_user_id = sqlc.arg(user_id)
    )
  )
  AND (
    m.label ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR m.permit_number ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR m.vessel_name ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
  )
ORDER BY lower(m.label), m.id
LIMIT sqlc.arg(max_rows);

-- name: SearchSlipsAdmin :many
SELECT n.id,
       n.root_id,
       r.slug AS root_slug,
       n.name,
       n.code,
       COALESCE(ul.label, n.name)::text AS path_label,
       n.active,
       n.capacity,
       EXISTS (
         SELECT 1 FROM inventory_nodes a
         WHERE a.id = ANY(n.path) AND (NOT a.active OR a.removed_at IS NOT NULL)
       )::boolean AS is_retired,
       (SELECT count(*) FROM permits h WHERE h.inventory_unit_id = n.id AND h.status = 'active')::int AS held,
       pm.id AS permit_id,
       COALESCE(pm.permit_number, '')::text AS permit_number,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS holder_name
FROM inventory_nodes n
JOIN inventory_nodes r ON r.id = n.root_id
LEFT JOIN LATERAL (
  SELECT string_agg(
    CASE WHEN a2.kind = 'unit' AND a2.code <> '' THEN a2.code ELSE a2.name END,
    ' › ' ORDER BY array_position(n.path, a2.id)
  ) AS label
  FROM inventory_nodes a2
  WHERE a2.id = ANY(n.path)
) ul ON true
LEFT JOIN permits pm ON pm.id = (
  SELECT p.id FROM permits p
  WHERE p.inventory_unit_id = n.id AND p.status = 'active'
  ORDER BY p.created_at, p.id LIMIT 1
)
LEFT JOIN users u ON u.id = pm.holder_user_id
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE n.kind = 'unit'
  AND n.removed_at IS NULL
  AND (
    n.name ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR n.code ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR COALESCE(ul.label, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR COALESCE(pm.permit_number, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR COALESCE(i.display_name, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR (
      sqlc.arg(digits)::text <> '' AND
      regexp_replace(COALESCE(i.phone, ''), '\D', '', 'g') LIKE '%' || sqlc.arg(digits)::text || '%' ESCAPE '\'
    )
  )
ORDER BY lower(COALESCE(NULLIF(n.code, ''), n.name)), n.id
LIMIT sqlc.arg(max_rows);

-- name: SearchOwnSlips :many
SELECT n.id,
       n.root_id,
       r.slug AS root_slug,
       n.name,
       n.code,
       COALESCE(ul.label, n.name)::text AS path_label,
       n.active,
       pm.id AS permit_id,
       COALESCE(pm.permit_number, '')::text AS permit_number,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS holder_name
FROM inventory_nodes n
JOIN inventory_nodes r ON r.id = n.root_id
JOIN permits pm ON pm.inventory_unit_id = n.id AND pm.holder_user_id = sqlc.arg(user_id) AND pm.status = 'active'
LEFT JOIN users u ON u.id = pm.holder_user_id
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
LEFT JOIN LATERAL (
  SELECT string_agg(
    CASE WHEN a2.kind = 'unit' AND a2.code <> '' THEN a2.code ELSE a2.name END,
    ' › ' ORDER BY array_position(n.path, a2.id)
  ) AS label
  FROM inventory_nodes a2
  WHERE a2.id = ANY(n.path)
) ul ON true
WHERE n.kind = 'unit'
  AND n.removed_at IS NULL
  AND (
    n.name ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR n.code ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR COALESCE(ul.label, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR COALESCE(pm.permit_number, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
  )
ORDER BY lower(COALESCE(NULLIF(n.code, ''), n.name)), n.id
LIMIT sqlc.arg(max_rows);

-- name: SearchPermitsAdmin :many
SELECT pm.id,
       pm.permit_number,
       pm.status,
       pm.holder_user_id,
       pt.name AS permit_type_name,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS holder_name,
       COALESCE(a.vessel_name, '')::text AS vessel_name,
       COALESCE(NULLIF(m.label, ''), ul.label, '')::text AS location_label
FROM permits pm
JOIN permit_types pt ON pt.id = pm.permit_type_id
LEFT JOIN users u ON u.id = pm.holder_user_id
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
LEFT JOIN moorings m ON m.id = pm.mooring_id
LEFT JOIN permit_applications a ON a.id = pm.application_id
LEFT JOIN LATERAL (
  SELECT string_agg(
    CASE WHEN a2.kind = 'unit' AND a2.code <> '' THEN a2.code ELSE a2.name END,
    ' › ' ORDER BY array_position(u2.path, a2.id)
  ) AS label
  FROM inventory_nodes u2
  JOIN inventory_nodes a2 ON a2.id = ANY(u2.path)
  WHERE u2.id = pm.inventory_unit_id
) ul ON true
WHERE (
  pm.permit_number ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
  OR pt.name ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
  OR COALESCE(i.display_name, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
  OR COALESCE(ie.email, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
  OR COALESCE(a.vessel_name, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
  OR COALESCE(m.label, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
  OR COALESCE(ul.label, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
  OR (
    sqlc.arg(digits)::text <> '' AND
    regexp_replace(COALESCE(i.phone, ''), '\D', '', 'g') LIKE '%' || sqlc.arg(digits)::text || '%' ESCAPE '\'
  )
)
ORDER BY (pm.status <> 'active'), lower(COALESCE(NULLIF(pm.permit_number, ''), pt.name)), pm.id
LIMIT sqlc.arg(max_rows);

-- name: SearchOwnPermits :many
SELECT pm.id,
       pm.permit_number,
       pm.status,
       pt.name AS permit_type_name,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS holder_name,
       COALESCE(a.vessel_name, '')::text AS vessel_name,
       COALESCE(NULLIF(m.label, ''), ul.label, '')::text AS location_label
FROM permits pm
JOIN permit_types pt ON pt.id = pm.permit_type_id
LEFT JOIN users u ON u.id = pm.holder_user_id
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
LEFT JOIN moorings m ON m.id = pm.mooring_id
LEFT JOIN permit_applications a ON a.id = pm.application_id
LEFT JOIN LATERAL (
  SELECT string_agg(
    CASE WHEN a2.kind = 'unit' AND a2.code <> '' THEN a2.code ELSE a2.name END,
    ' › ' ORDER BY array_position(u2.path, a2.id)
  ) AS label
  FROM inventory_nodes u2
  JOIN inventory_nodes a2 ON a2.id = ANY(u2.path)
  WHERE u2.id = pm.inventory_unit_id
) ul ON true
WHERE pm.holder_user_id = sqlc.arg(user_id)
  AND (
    pm.permit_number ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR pt.name ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR COALESCE(a.vessel_name, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR COALESCE(m.label, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
    OR COALESCE(ul.label, '') ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
  )
ORDER BY (pm.status <> 'active'), lower(COALESCE(NULLIF(pm.permit_number, ''), pt.name)), pm.id
LIMIT sqlc.arg(max_rows);

-- name: ListVesselNames :many
-- What tells one vessel of this municipality from another: the name, the first number that
-- is known (state registration, USCG documentation, hull ID, serial), the owner, and whether another vessel here has the same name.
SELECT v.id,
       btrim(v.name)::text AS name,
       COALESCE(NULLIF(btrim(v.field_values->>'registration_number'), ''),
                NULLIF(btrim(v.field_values->>'documentation_number'), ''),
                NULLIF(btrim(v.field_values->>'hull_id'), ''),
                NULLIF(btrim(v.field_values->>'serial_number'), ''), '')::text AS number,
       COALESCE(NULLIF(i.display_name, ''), o.legal_name, '')::text AS owner,
       EXISTS (
         SELECT 1 FROM tenant_vessel_usage tvu
         JOIN vessels other ON other.id = tvu.vessel_id
         WHERE other.id <> v.id AND lower(btrim(other.name)) = lower(btrim(v.name))
       )::boolean AS name_shared
FROM vessels v
LEFT JOIN identities i ON i.id = v.identity_id
LEFT JOIN organizations o ON o.id = v.owner_organization_id
WHERE v.id = ANY(sqlc.arg(ids)::uuid[])
  AND v.id IN (SELECT vessel_id FROM tenant_vessel_usage);

-- name: ListPersonNames :many
-- The same for the people of this municipality. The email, or the phone, tells two people apart.
SELECT u.id,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS name,
       COALESCE(ie.email, i.phone, '')::text AS contact,
       EXISTS (
         SELECT 1 FROM users ou
         JOIN identities oi ON oi.id = ou.identity_id
         WHERE ou.id <> u.id AND i.display_name <> '' AND lower(btrim(oi.display_name)) = lower(btrim(i.display_name))
       )::boolean AS name_shared
FROM users u
JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE u.id = ANY(sqlc.arg(ids)::uuid[]);

-- name: ListLinkableVessels :many
-- Every vessel of this municipality that has a name or a number, for the "@" list. The names
-- come out as in ListVesselNames. One pass: the window counts the vessels with the same name.
SELECT v.id,
       btrim(v.name)::text AS name,
       ARRAY(
         SELECT btrim(v.field_values->>k.key)
         FROM unnest(ARRAY['registration_number', 'documentation_number', 'hull_id', 'serial_number']) WITH ORDINALITY AS k(key, n)
         WHERE btrim(v.field_values->>k.key) <> '' ORDER BY k.n
       )::text[] AS numbers,
       COALESCE(NULLIF(i.display_name, ''), o.legal_name, '')::text AS owner,
       (v.removed_at IS NOT NULL)::boolean AS removed,
       (count(*) OVER (PARTITION BY lower(btrim(v.name))) > 1)::boolean AS name_shared
FROM vessels v
LEFT JOIN identities i ON i.id = v.identity_id
LEFT JOIN organizations o ON o.id = v.owner_organization_id
WHERE v.id IN (SELECT vessel_id FROM tenant_vessel_usage)
ORDER BY lower(btrim(v.name)), v.id;

-- name: ListLinkablePeople :many
-- Every person of this municipality, for the "@" list. The names come out as in ListPersonNames.
SELECT u.id,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS name,
       COALESCE(ie.email, '')::text AS email,
       COALESCE(i.phone, '')::text AS phone,
       (i.display_name <> '' AND count(*) OVER (PARTITION BY lower(btrim(i.display_name))) > 1)::boolean AS name_shared
FROM users u
JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
ORDER BY lower(COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')), u.id;
