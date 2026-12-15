-- 0172: Per-mooring-field waitlists with field open/closed status (#4).
ALTER TABLE mooring_fields
  ADD COLUMN waitlist_open boolean NOT NULL DEFAULT false;

ALTER TABLE permit_applications DROP CONSTRAINT IF EXISTS permit_applications_kind_check;
ALTER TABLE permit_applications
  ADD CONSTRAINT permit_applications_kind_check
    CHECK (kind IS NULL OR kind IN ('point', 'claim_existing', 'field_waitlist'));

CREATE INDEX idx_permit_applications_field_waitlist
  ON permit_applications (tenant_id, mooring_field_id, waitlisted_at, id)
  WHERE status IN ('waitlisted', 'offered') AND mooring_field_id IS NOT NULL;
