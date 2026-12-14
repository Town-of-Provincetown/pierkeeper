DROP TABLE IF EXISTS mooring_tenure_history;

ALTER TABLE permit_applications
    DROP CONSTRAINT IF EXISTS permit_applications_tenant_id_id_key;

ALTER TABLE permits
    DROP CONSTRAINT IF EXISTS permits_tenant_id_id_key;
