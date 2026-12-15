DROP INDEX IF EXISTS idx_permit_applications_field_waitlist;

UPDATE permit_applications SET kind = NULL WHERE kind = 'field_waitlist';

ALTER TABLE permit_applications DROP CONSTRAINT IF EXISTS permit_applications_kind_check;
ALTER TABLE permit_applications
  ADD CONSTRAINT permit_applications_kind_check
    CHECK (kind IS NULL OR kind IN ('point', 'claim_existing'));

ALTER TABLE mooring_fields DROP COLUMN IF EXISTS waitlist_open;
