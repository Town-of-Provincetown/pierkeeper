-- 0183: Every vessel type has four numbers: USCG documentation, state registration, hull ID (HIN)
-- and manufacturer serial (#63). None is required, because the person who adds the vessel may not
-- have them at hand. A municipality can still make one required in Vessel types.

-- 1. Make room: the four numbers go together, where the first of them was, or at the end.
WITH ordered AS (
    SELECT f.id,
           row_number() OVER (
               PARTITION BY f.vessel_type_id
               ORDER BY CASE WHEN n.rank IS NULL THEN f.position ELSE a.position END, n.rank NULLS FIRST, f.position, f.id
           ) AS place,
           a.position AS anchor
    FROM vessel_type_fields f
    LEFT JOIN (VALUES ('documentation_number', 1), ('registration_number', 2), ('hull_id', 3), ('serial_number', 4)) AS n(key, rank)
        ON n.key = f.field_key
    LEFT JOIN LATERAL (
        SELECT min(x.position) AS position FROM vessel_type_fields x
        WHERE x.vessel_type_id = f.vessel_type_id
          AND x.field_key IN ('documentation_number', 'registration_number', 'hull_id', 'serial_number')
    ) a ON true
)
UPDATE vessel_type_fields f SET position = o.place * 10 FROM ordered o WHERE o.id = f.id;

-- 2. Add the missing fields, and make the ones that are there optional.
INSERT INTO vessel_type_fields (tenant_id, vessel_type_id, field_key, label, field_type, show, requirement, required_commercial_only, position, built_in)
SELECT vt.tenant_id, vt.id, n.key, n.label, 'text', 'always', 'optional', false,
       COALESCE((SELECT min(x.position) FROM vessel_type_fields x
                 WHERE x.vessel_type_id = vt.id AND x.field_key IN ('documentation_number', 'registration_number', 'hull_id', 'serial_number')),
                (SELECT max(x.position) + 10 FROM vessel_type_fields x WHERE x.vessel_type_id = vt.id), 0) + n.rank - 1,
       true
FROM vessel_types vt
CROSS JOIN (VALUES ('documentation_number', 'USCG documentation #', 1), ('registration_number', 'State registration #', 2),
                   ('hull_id', 'Hull ID (HIN)', 3), ('serial_number', 'Manufacturer serial #', 4)) AS n(key, label, rank)
ON CONFLICT (tenant_id, vessel_type_id, field_key) DO UPDATE
SET label = EXCLUDED.label, field_type = 'text', options = '[]', requirement = 'optional',
    required_commercial_only = false, position = EXCLUDED.position, built_in = true;

-- 3. Number the fields 0, 1, 2 again.
UPDATE vessel_type_fields f SET position = o.place
FROM (SELECT id, row_number() OVER (PARTITION BY vessel_type_id ORDER BY position, id) - 1 AS place FROM vessel_type_fields) o
WHERE o.id = f.id;
