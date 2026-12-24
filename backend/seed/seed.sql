-- Dev seed. Run as the superuser/owner (DATABASE_URL), e.g. `make seed`.
--
-- seed_tenants is the list of municipalities that this run writes to. Each statement below
-- reads the municipalities from it, not from tenants.
--   * Default (`make seed`, `harbor start`, an empty PR database): every municipality. Each
--     statement adds only what is missing.
--   * With the setting seed.new_only = 'on' (internal/previewdb sets it on a PR database
--     that already has municipalities): only the demo municipalities that this run adds.
--     The run does not write to a municipality that was there before.
CREATE TEMP TABLE IF NOT EXISTS seed_tenants (id uuid PRIMARY KEY, slug text NOT NULL);
TRUNCATE seed_tenants;

WITH added AS (
  INSERT INTO tenants (slug, name, primary_color) VALUES
    ('provincetown-ma', 'Provincetown Harbor', '#0ea5e9'),
    ('gloucester-ma', 'Gloucester Harbor', '#16a34a'),
    ('truro-ma', 'Truro Harbor', '#d97706'),
    ('wellfleet-ma', 'Wellfleet Harbor', '#7c3aed')
  ON CONFLICT (slug) DO NOTHING
  RETURNING id, slug
)
INSERT INTO seed_tenants (id, slug) SELECT id, slug FROM added;

INSERT INTO seed_tenants (id, slug)
SELECT id, slug FROM tenants
WHERE COALESCE(current_setting('seed.new_only', true), '') <> 'on'
ON CONFLICT (id) DO NOTHING;

-- Link the demo municipalities to their Census towns (internal/towns). /migrate imports the
-- towns before the preview seed. A database without the towns (for example `make seed` on a
-- database where /migrate never ran) keeps the link empty: the foreign key needs the town.
-- The GEOIDs are those of new-england.geojson.gz in internal/towns.
-- The setting seed.link (a list of slugs with commas) also links a municipality that this run
-- does not write to (internal/previewdb sets it on staging). The link is the only change to it.
UPDATE tenants t SET town_geoid = v.geoid
FROM (VALUES
  ('provincetown-ma', '2500155500'),
  ('gloucester-ma', '2500926150'),
  ('truro-ma', '2500170605'),
  ('wellfleet-ma', '2500174385')
) AS v (slug, geoid)
WHERE t.slug = v.slug
  AND (t.id IN (SELECT id FROM seed_tenants)
       OR t.slug = ANY (string_to_array(COALESCE(current_setting('seed.link', true), ''), ',')))
  AND t.town_geoid IS NULL
  AND EXISTS (SELECT 1 FROM towns WHERE towns.geoid = v.geoid);

-- Built-in Mooring permit type per tenant (idempotent). New tenants created via the
-- platform console get this automatically; this covers the directly-seeded demo tenants
-- so the mooring apply flow (permit_applications.permit_type_id NOT NULL) works in dev.
-- The GL code is a registry entry first (migration 0061), referenced by id.
INSERT INTO gl_codes (tenant_id, code, description)
SELECT t.id, '4000-MOORING', 'Mooring fees' FROM seed_tenants t
ON CONFLICT (tenant_id, code) WHERE removed_at IS NULL DO NOTHING;

-- requires_vessel: a mooring application collects vessel name/type/LOA. Migration 0066
-- backfills existing rows, but this seed runs afterwards, so it sets the flag itself.
INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, spatial_mode, requires_vessel)
SELECT t.id, 'Mooring permit', 'mooring-permit', '', 0, g.id, true, 'seasonal', 'mooring', true
FROM seed_tenants t
JOIN gl_codes g ON g.tenant_id = t.id AND g.code = '4000-MOORING' AND g.removed_at IS NULL
WHERE NOT EXISTS (SELECT 1 FROM permit_types p WHERE p.tenant_id=t.id AND p.spatial_mode='mooring');

-- ---------------------------------------------------------------------------
-- Built-in vessel types + their field schemas per tenant (idempotent). Mirrors
-- internal/vessels SeedDefaults / catalog.go (same slugs/keys/show/requirement/
-- insurance settings); the app SeedDefaults path covers console-created tenants,
-- this covers the directly-seeded demo tenants. Runs as superuser (RLS bypassed),
-- so tenant_id is set explicitly on every row. Full 7 types × fields for parity.
-- ---------------------------------------------------------------------------
DO $vessels$
DECLARE
    t   record;
    ty  record;
    f   record;
    new_type_id uuid;
    -- Built-in field catalog: key -> (label, field_type, options jsonb).
    catalog jsonb := jsonb_build_object(
        'propulsion',          jsonb_build_object('label','Propulsion','type','select','options','["human","power","sail","sail+power"]'::jsonb),
        'beam_ft',             jsonb_build_object('label','Beam (ft)','type','number','options','[]'::jsonb),
        'draft_ft',            jsonb_build_object('label','Draft (ft)','type','number','options','[]'::jsonb),
        'documentation_number', jsonb_build_object('label','USCG documentation #','type','text','options','[]'::jsonb),
        'registration_number', jsonb_build_object('label','State registration #','type','text','options','[]'::jsonb),
        'hull_id',             jsonb_build_object('label','Hull ID (HIN)','type','text','options','[]'::jsonb),
        'serial_number',       jsonb_build_object('label','Manufacturer serial #','type','text','options','[]'::jsonb),
        'town_permit_number',  jsonb_build_object('label','Town permit #','type','text','options','[]'::jsonb),
        'commercial_use',      jsonb_build_object('label','Commercial use','type','select','options','["fishing","charter","passenger","rental","other"]'::jsonb),
        'year',                jsonb_build_object('label','Year','type','number','options','[]'::jsonb),
        'make',                jsonb_build_object('label','Make','type','text','options','[]'::jsonb),
        'model',               jsonb_build_object('label','Model','type','text','options','[]'::jsonb),
        'color',               jsonb_build_object('label','Color','type','text','options','[]'::jsonb)
    );
    -- The 7 default types: (name, slug, position, insurance_show, insurance_required,
    -- fields=[(field_key, show, requirement), ...]).
    types jsonb := jsonb_build_array(
        jsonb_build_object('name','Kayak / Canoe / Paddleboard','slug','kayak','pos',0,'ins_show','always','ins_req','required_if_commercial',
            'fields', jsonb_build_array(
                jsonb_build_array('documentation_number','always','optional'),
                jsonb_build_array('registration_number','always','optional'),
                jsonb_build_array('hull_id','always','optional'),
                jsonb_build_array('serial_number','always','optional'),
                jsonb_build_array('color','always','optional'),
                jsonb_build_array('commercial_use','commercial','required'),
                jsonb_build_array('town_permit_number','commercial','optional'))),
        jsonb_build_object('name','Dinghy / Tender','slug','dinghy','pos',1,'ins_show','always','ins_req','required_if_commercial',
            'fields', jsonb_build_array(
                jsonb_build_array('propulsion','always','optional'),
                jsonb_build_array('beam_ft','always','optional'),
                jsonb_build_array('documentation_number','always','optional'),
                jsonb_build_array('registration_number','always','optional'),
                jsonb_build_array('hull_id','always','optional'),
                jsonb_build_array('serial_number','always','optional'),
                jsonb_build_array('commercial_use','commercial','required'),
                jsonb_build_array('town_permit_number','commercial','optional'),
                jsonb_build_array('year','always','optional'),
                jsonb_build_array('make','always','optional'),
                jsonb_build_array('model','always','optional'),
                jsonb_build_array('color','always','optional'))),
        jsonb_build_object('name','Powerboat','slug','powerboat','pos',2,'ins_show','always','ins_req','required_if_commercial',
            'fields', jsonb_build_array(
                jsonb_build_array('propulsion','always','optional'),
                jsonb_build_array('beam_ft','always','optional'),
                jsonb_build_array('draft_ft','always','optional'),
                jsonb_build_array('documentation_number','always','optional'),
                jsonb_build_array('registration_number','always','optional'),
                jsonb_build_array('hull_id','always','optional'),
                jsonb_build_array('serial_number','always','optional'),
                jsonb_build_array('commercial_use','commercial','required'),
                jsonb_build_array('town_permit_number','commercial','optional'),
                jsonb_build_array('year','always','optional'),
                jsonb_build_array('make','always','optional'),
                jsonb_build_array('model','always','optional'),
                jsonb_build_array('color','always','optional'))),
        jsonb_build_object('name','Sailboat','slug','sailboat','pos',3,'ins_show','always','ins_req','required_if_commercial',
            'fields', jsonb_build_array(
                jsonb_build_array('propulsion','always','optional'),
                jsonb_build_array('beam_ft','always','optional'),
                jsonb_build_array('draft_ft','always','optional'),
                jsonb_build_array('documentation_number','always','optional'),
                jsonb_build_array('registration_number','always','optional'),
                jsonb_build_array('hull_id','always','optional'),
                jsonb_build_array('serial_number','always','optional'),
                jsonb_build_array('commercial_use','commercial','required'),
                jsonb_build_array('town_permit_number','commercial','optional'),
                jsonb_build_array('year','always','optional'),
                jsonb_build_array('make','always','optional'),
                jsonb_build_array('model','always','optional'),
                jsonb_build_array('color','always','optional'))),
        jsonb_build_object('name','Personal watercraft','slug','pwc','pos',4,'ins_show','always','ins_req','required_if_commercial',
            'fields', jsonb_build_array(
                jsonb_build_array('documentation_number','always','optional'),
                jsonb_build_array('registration_number','always','optional'),
                jsonb_build_array('hull_id','always','optional'),
                jsonb_build_array('serial_number','always','optional'),
                jsonb_build_array('commercial_use','commercial','required'),
                jsonb_build_array('town_permit_number','commercial','optional'),
                jsonb_build_array('year','always','optional'),
                jsonb_build_array('make','always','optional'),
                jsonb_build_array('model','always','optional'),
                jsonb_build_array('color','always','optional'))),
        jsonb_build_object('name','Commercial / working vessel','slug','commercial','pos',5,'ins_show','always','ins_req','required',
            'fields', jsonb_build_array(
                jsonb_build_array('propulsion','always','optional'),
                jsonb_build_array('beam_ft','always','optional'),
                jsonb_build_array('draft_ft','always','optional'),
                jsonb_build_array('documentation_number','always','optional'),
                jsonb_build_array('registration_number','always','optional'),
                jsonb_build_array('hull_id','always','optional'),
                jsonb_build_array('serial_number','always','optional'),
                jsonb_build_array('commercial_use','always','required'),
                jsonb_build_array('town_permit_number','always','optional'),
                jsonb_build_array('year','always','optional'),
                jsonb_build_array('make','always','optional'),
                jsonb_build_array('model','always','optional'),
                jsonb_build_array('color','always','optional'))),
        jsonb_build_object('name','Other','slug','other','pos',6,'ins_show','always','ins_req','required_if_commercial',
            'fields', jsonb_build_array(
                jsonb_build_array('propulsion','always','optional'),
                jsonb_build_array('beam_ft','always','optional'),
                jsonb_build_array('draft_ft','always','optional'),
                jsonb_build_array('documentation_number','always','optional'),
                jsonb_build_array('registration_number','always','optional'),
                jsonb_build_array('hull_id','always','optional'),
                jsonb_build_array('serial_number','always','optional'),
                jsonb_build_array('commercial_use','commercial','required'),
                jsonb_build_array('town_permit_number','commercial','optional'),
                jsonb_build_array('year','always','optional'),
                jsonb_build_array('make','always','optional'),
                jsonb_build_array('model','always','optional'),
                jsonb_build_array('color','always','optional')))
    );
    fi int;
BEGIN
    FOR t IN SELECT id FROM seed_tenants LOOP
        -- Idempotent: skip tenants that already have vessel types.
        IF EXISTS (SELECT 1 FROM vessel_types vt WHERE vt.tenant_id = t.id) THEN
            CONTINUE;
        END IF;
        FOR ty IN SELECT * FROM jsonb_array_elements(types) AS e(v) LOOP
            INSERT INTO vessel_types (tenant_id, name, slug, position, built_in, active, insurance_show, insurance_required)
            VALUES (t.id, ty.v->>'name', ty.v->>'slug', (ty.v->>'pos')::int, true, true, ty.v->>'ins_show', ty.v->>'ins_req')
            RETURNING id INTO new_type_id;
            fi := 0;
            FOR f IN SELECT * FROM jsonb_array_elements(ty.v->'fields') AS e(v) LOOP
                INSERT INTO vessel_type_fields (tenant_id, vessel_type_id, field_key, label, field_type, show, requirement, required_commercial_only, options, position, built_in)
                VALUES (
                    t.id, new_type_id, f.v->>0,
                    catalog->(f.v->>0)->>'label',
                    catalog->(f.v->>0)->>'type',
                    f.v->>1,
                    CASE WHEN f.v->>2 IN ('required','required_if_commercial') THEN 'required_to_submit' ELSE 'optional' END,
                    (f.v->>2 = 'required_if_commercial'),
                    catalog->(f.v->>0)->'options',
                    fi, true);
                fi := fi + 1;
            END LOOP;
        END LOOP;
    END LOOP;
END
$vessels$;

-- ---------------------------------------------------------------------------
-- Built-in applicant profile-field schema per tenant (idempotent). Mirrors
-- internal/profile SeedDefaults / catalog.go + migration 0038's backfill; this covers the
-- directly-seeded demo tenants (the app SeedDefaults path covers console-created tenants).
-- ---------------------------------------------------------------------------
INSERT INTO profile_fields (tenant_id, field_key, label, field_type, requirement, position, built_in)
SELECT t.id, v.field_key, v.label, v.field_type, v.requirement, v.position, true
FROM seed_tenants t
CROSS JOIN (VALUES
  ('full_name',        'Full name',        'text',    'required_to_submit', 0),
  ('mailing_address',  'Mailing address',  'address', 'required_to_submit', 1),
  ('phone',            'Phone',            'text',    'optional', 2),
  ('seasonal_address', 'Seasonal address', 'address', 'optional', 3)
) AS v(field_key, label, field_type, requirement, position)
WHERE NOT EXISTS (SELECT 1 FROM profile_fields pf WHERE pf.tenant_id = t.id);

-- ---------------------------------------------------------------------------
-- Demo harbor geometry (idempotent: each statement adds rows only when the municipality
-- has no row of that kind).
-- Runs as superuser, so RLS is bypassed and we can write any tenant's rows.
-- ---------------------------------------------------------------------------

-- Provincetown (~ -70.182, 42.049)
INSERT INTO harbor_settings (tenant_id, default_reserved_radius_m, ownership_visibility, center_lng, center_lat, default_zoom, description, season, vhf_channel)
SELECT id, 15, 'occupancy_only', -70.182, 42.049, 14,
       'Town moorings in Provincetown Harbor behind the breakwater.',
       'Apr 15 – Nov 15',
       '12'
FROM seed_tenants WHERE slug='provincetown-ma'
ON CONFLICT (tenant_id) DO NOTHING;

INSERT INTO harbors (tenant_id, name, geom)
SELECT t.id, 'Main Harbor', ST_Multi(ST_GeomFromText('POLYGON((-70.192 42.040,-70.172 42.040,-70.172 42.058,-70.192 42.058,-70.192 42.040))',4326))
FROM seed_tenants t WHERE t.slug='provincetown-ma'
  AND NOT EXISTS (SELECT 1 FROM harbors h WHERE h.tenant_id=t.id);

INSERT INTO restricted_areas (tenant_id, name, geom)
SELECT t.id, 'Navigation channel', ST_GeomFromText('POLYGON((-70.186 42.050,-70.183 42.050,-70.183 42.053,-70.186 42.053,-70.186 42.050))',4326)
FROM seed_tenants t WHERE t.slug='provincetown-ma'
  AND NOT EXISTS (SELECT 1 FROM restricted_areas r WHERE r.tenant_id=t.id);

INSERT INTO mooring_fields (tenant_id, name, geom)
SELECT t.id, 'Seasonal transient zone', ST_GeomFromText('POLYGON((-70.179 42.052,-70.176 42.052,-70.176 42.055,-70.179 42.055,-70.179 42.052))',4326)
FROM seed_tenants t WHERE t.slug='provincetown-ma'
  AND NOT EXISTS (SELECT 1 FROM mooring_fields c WHERE c.tenant_id=t.id);

INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
SELECT t.id, ST_GeomFromText('POINT(-70.1805 42.0485)',4326), 'assigned',
       (SELECT id FROM users u WHERE u.tenant_id=t.id ORDER BY u.created_at LIMIT 1), 'PT-1'
FROM seed_tenants t WHERE t.slug='provincetown-ma'
  AND NOT EXISTS (SELECT 1 FROM moorings m WHERE m.tenant_id=t.id);
INSERT INTO moorings (tenant_id, geom, status, label)
SELECT t.id, ST_GeomFromText('POINT(-70.1782 42.0500)',4326), 'available', 'PT-2'
FROM seed_tenants t WHERE t.slug='provincetown-ma'
  AND (SELECT count(*) FROM moorings m WHERE m.tenant_id=t.id) < 2;
INSERT INTO moorings (tenant_id, geom, status, label)
SELECT t.id, ST_GeomFromText('POINT(-70.1840 42.0470)',4326), 'available', 'PT-3'
FROM seed_tenants t WHERE t.slug='provincetown-ma'
  AND (SELECT count(*) FROM moorings m WHERE m.tenant_id=t.id) < 3;

-- Gloucester (~ -70.667, 42.607)
INSERT INTO harbor_settings (tenant_id, default_reserved_radius_m, ownership_visibility, center_lng, center_lat, default_zoom, description, season, vhf_channel)
SELECT id, 15, 'occupancy_only', -70.667, 42.607, 14,
       'Municipal moorings across Gloucester Harbor.',
       'May 1 – Oct 31',
       '16'
FROM seed_tenants WHERE slug='gloucester-ma'
ON CONFLICT (tenant_id) DO NOTHING;

INSERT INTO harbors (tenant_id, name, geom)
SELECT t.id, 'Main Harbor', ST_Multi(ST_GeomFromText('POLYGON((-70.677 42.598,-70.657 42.598,-70.657 42.616,-70.677 42.616,-70.677 42.598))',4326))
FROM seed_tenants t WHERE t.slug='gloucester-ma'
  AND NOT EXISTS (SELECT 1 FROM harbors h WHERE h.tenant_id=t.id);

INSERT INTO restricted_areas (tenant_id, name, geom)
SELECT t.id, 'Ferry approach', ST_GeomFromText('POLYGON((-70.670 42.606,-70.667 42.606,-70.667 42.609,-70.670 42.609,-70.670 42.606))',4326)
FROM seed_tenants t WHERE t.slug='gloucester-ma'
  AND NOT EXISTS (SELECT 1 FROM restricted_areas r WHERE r.tenant_id=t.id);

INSERT INTO mooring_fields (tenant_id, name, geom)
SELECT t.id, 'Inner harbor transient', ST_GeomFromText('POLYGON((-70.664 42.608,-70.661 42.608,-70.661 42.611,-70.664 42.611,-70.664 42.608))',4326)
FROM seed_tenants t WHERE t.slug='gloucester-ma'
  AND NOT EXISTS (SELECT 1 FROM mooring_fields c WHERE c.tenant_id=t.id);

INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
SELECT t.id, ST_GeomFromText('POINT(-70.6650 42.6050)',4326), 'assigned',
       (SELECT id FROM users u WHERE u.tenant_id=t.id ORDER BY u.created_at LIMIT 1), 'GL-1'
FROM seed_tenants t WHERE t.slug='gloucester-ma'
  AND NOT EXISTS (SELECT 1 FROM moorings m WHERE m.tenant_id=t.id);
INSERT INTO moorings (tenant_id, geom, status, label)
SELECT t.id, ST_GeomFromText('POINT(-70.6620 42.6070)',4326), 'available', 'GL-2'
FROM seed_tenants t WHERE t.slug='gloucester-ma'
  AND (SELECT count(*) FROM moorings m WHERE m.tenant_id=t.id) < 2;

-- Truro: Pamet Harbor (~ -70.0732, 41.9916). A narrow tidal basin: the map opens closer
-- (zoom 16), and the 5 moorings stand in one line along the basin.
INSERT INTO harbor_settings (tenant_id, default_reserved_radius_m, ownership_visibility, center_lng, center_lat, default_zoom, description, season, vhf_channel)
SELECT id, 15, 'occupancy_only', -70.0732, 41.9916, 16,
       'Tidal basin moorings in Pamet Harbor.',
       'May 15 – Oct 15',
       '9'
FROM seed_tenants WHERE slug='truro-ma'
ON CONFLICT (tenant_id) DO NOTHING;

INSERT INTO harbors (tenant_id, name, geom)
SELECT t.id, 'Pamet Harbor', ST_Multi(ST_GeomFromText('POLYGON((-70.0729 41.9902,-70.0724 41.9902,-70.0726 41.9910,-70.0728 41.9917,-70.0725 41.9922,-70.0712 41.99258,-70.0712 41.99272,-70.0739 41.99272,-70.0736 41.9920,-70.0737 41.9915,-70.0733 41.9910,-70.0729 41.9902))',4326))
FROM seed_tenants t WHERE t.slug='truro-ma'
  AND NOT EXISTS (SELECT 1 FROM harbors h WHERE h.tenant_id=t.id);

INSERT INTO restricted_areas (tenant_id, name, geom)
SELECT t.id, 'Boat ramp approach', ST_GeomFromText('POLYGON((-70.0732 41.9909,-70.0728 41.9909,-70.0728 41.9913,-70.0732 41.9913,-70.0732 41.9909))',4326)
FROM seed_tenants t WHERE t.slug='truro-ma'
  AND NOT EXISTS (SELECT 1 FROM restricted_areas r WHERE r.tenant_id=t.id);

INSERT INTO mooring_fields (tenant_id, name, geom)
SELECT t.id, 'Pamet basin moorings', ST_GeomFromText('POLYGON((-70.0735 41.9916,-70.0729 41.9916,-70.0728 41.9921,-70.0726 41.9925,-70.0714 41.9926,-70.0714 41.9927,-70.0737 41.9927,-70.0735 41.9920,-70.0735 41.9916))',4326)
FROM seed_tenants t WHERE t.slug='truro-ma'
  AND NOT EXISTS (SELECT 1 FROM mooring_fields c WHERE c.tenant_id=t.id);

INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
SELECT t.id, ST_SetSRID(ST_MakePoint(v.lng, v.lat), 4326), v.status,
       CASE WHEN v.label = 'TR-1' THEN (SELECT id FROM users u WHERE u.tenant_id=t.id ORDER BY u.created_at LIMIT 1) END,
       v.label
FROM seed_tenants t
CROSS JOIN (VALUES
  ('TR-1', -70.0733, 41.99165, 'assigned'),
  ('TR-2', -70.0732, 41.99200, 'assigned'),
  ('TR-3', -70.0733, 41.99235, 'available'),
  ('TR-4', -70.0728, 41.99262, 'expired'),
  ('TR-5', -70.0720, 41.99262, 'derelict')
) AS v (label, lng, lat, status)
WHERE t.slug='truro-ma'
  AND NOT EXISTS (SELECT 1 FROM moorings m WHERE m.tenant_id=t.id);

-- Wellfleet: Wellfleet Harbor, off Mayo Beach (~ -70.0370, 41.9274). Open water: the 9
-- moorings stand in 3 rows, and the channel to the town pier is the restricted area.
INSERT INTO harbor_settings (tenant_id, default_reserved_radius_m, ownership_visibility, center_lng, center_lat, default_zoom, description, season, vhf_channel)
SELECT id, 15, 'occupancy_only', -70.0370, 41.9274, 15,
       'Town moorings in Wellfleet Harbor off Mayo Beach.',
       'May 1 – Oct 31',
       '9'
FROM seed_tenants WHERE slug='wellfleet-ma'
ON CONFLICT (tenant_id) DO NOTHING;

INSERT INTO harbors (tenant_id, name, geom)
SELECT t.id, 'Wellfleet Harbor', ST_Multi(ST_GeomFromText('POLYGON((-70.0404 41.9263,-70.0330 41.9262,-70.0325 41.9272,-70.0330 41.9285,-70.0400 41.9287,-70.0415 41.9280,-70.0414 41.9271,-70.0404 41.9263))',4326))
FROM seed_tenants t WHERE t.slug='wellfleet-ma'
  AND NOT EXISTS (SELECT 1 FROM harbors h WHERE h.tenant_id=t.id);

INSERT INTO restricted_areas (tenant_id, name, geom)
SELECT t.id, 'Town pier channel', ST_GeomFromText('POLYGON((-70.0350 41.9264,-70.0332 41.9264,-70.0332 41.9283,-70.0350 41.9283,-70.0350 41.9264))',4326)
FROM seed_tenants t WHERE t.slug='wellfleet-ma'
  AND NOT EXISTS (SELECT 1 FROM restricted_areas r WHERE r.tenant_id=t.id);

INSERT INTO mooring_fields (tenant_id, name, geom)
SELECT t.id, 'Mayo Beach mooring field', ST_GeomFromText('POLYGON((-70.0410 41.9270,-70.0358 41.9270,-70.0358 41.9284,-70.0400 41.9284,-70.0410 41.9279,-70.0410 41.9270))',4326)
FROM seed_tenants t WHERE t.slug='wellfleet-ma'
  AND NOT EXISTS (SELECT 1 FROM mooring_fields c WHERE c.tenant_id=t.id);

INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
SELECT t.id, ST_SetSRID(ST_MakePoint(v.lng, v.lat), 4326), v.status,
       CASE WHEN v.label = 'WF-1' THEN (SELECT id FROM users u WHERE u.tenant_id=t.id ORDER BY u.created_at LIMIT 1) END,
       v.label
FROM seed_tenants t
CROSS JOIN (VALUES
  ('WF-1', -70.0402, 41.9273, 'assigned'),
  ('WF-2', -70.0385, 41.9273, 'assigned'),
  ('WF-3', -70.0368, 41.9273, 'available'),
  ('WF-4', -70.0402, 41.9277, 'assigned'),
  ('WF-5', -70.0385, 41.9277, 'available'),
  ('WF-6', -70.0368, 41.9277, 'expired_reserved'),
  ('WF-7', -70.0394, 41.9281, 'assigned'),
  ('WF-8', -70.0377, 41.9281, 'available'),
  ('WF-9', -70.0362, 41.9281, 'inactive')
) AS v (label, lng, lat, status)
WHERE t.slug='wellfleet-ma'
  AND NOT EXISTS (SELECT 1 FROM moorings m WHERE m.tenant_id=t.id);

-- Give Chatham a listed town website in full demo environments without touching PR existing rows.
UPDATE towns
SET website = 'https://www.chatham-ma.gov', updated_at = now()
WHERE geoid = '2500112995'
  AND website IS NULL
  AND COALESCE(current_setting('seed.new_only', true), '') <> 'on';
