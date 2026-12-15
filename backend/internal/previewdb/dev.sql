-- Only the first deploy to an empty dev database runs this transaction.
CREATE TEMP TABLE demo_people ON COMMIT DROP AS
SELECT n, t.id AS town, gen_random_uuid() AS person, gen_random_uuid() AS member,
       gen_random_uuid() AS vessel, gen_random_uuid() AS policy, gen_random_uuid() AS invoice,
       'Demo Resident ' || n AS resident, 'resident' || n || '@example.invalid' AS email,
       'Tide ' || n AS vessel_name, now() - n * interval '1 day' AS issued
FROM tenants t CROSS JOIN generate_series(1, 500) n WHERE t.slug = 'provincetown-ma';

INSERT INTO identities (id, display_name) SELECT person, resident FROM demo_people;
INSERT INTO identity_emails (identity_id, email, is_primary) SELECT person, email, true FROM demo_people;
INSERT INTO users (id, tenant_id, identity_id, email, role) SELECT member, town, person, email, 'user' FROM demo_people;
INSERT INTO insurance_policies (id, identity_id, insured_name, vessel_name, effective_date, expiry_date)
SELECT policy, person, resident, vessel_name, current_date - 365, current_date + (n % 61 - 30) FROM demo_people;
INSERT INTO vessels (id, origin_tenant_id, identity_id, vessel_type_id, vessel_type_name, name, length_ft, insurance_policy_id)
SELECT vessel, town, person, vt.id, vt.name, vessel_name, 12 + n % 50, policy FROM demo_people
JOIN LATERAL (SELECT id, name FROM vessel_types WHERE tenant_id = town ORDER BY position, id LIMIT 1) vt ON true;
INSERT INTO moorings (tenant_id, geom, label)
SELECT town, ST_SetSRID(ST_MakePoint(-70.19 + (n%25)*0.0004, 42.037 + (n/25)*0.0003),4326), 'DEV-' || n FROM demo_people;
INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, vessel_id, vessel_name, created_at)
SELECT town, member, pt.id, n, vessel, vessel_name, issued FROM demo_people
JOIN LATERAL (SELECT id FROM permit_types WHERE tenant_id = town AND active ORDER BY slug LIMIT 1) pt ON true;
INSERT INTO invoices (id, tenant_id, holder_user_id, invoice_number, created_at, issued_at)
SELECT invoice, town, member, n, issued, issued FROM demo_people;
INSERT INTO charges (tenant_id, holder_user_id, invoice_id, kind, gl_code, description, amount_cents, created_at)
SELECT town, member, invoice, 'manual', gl.code, 'Demo harbor fee', 5000 + n, issued FROM demo_people
JOIN LATERAL (SELECT code FROM gl_codes WHERE tenant_id = town ORDER BY code LIMIT 1) gl ON true;
