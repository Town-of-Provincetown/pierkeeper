-- 0169: Multi-vessel links on mooring permits (#23).
-- Allows a Customer or Admin to request adding extra vessels to a mooring permit,
-- requires Admin approval before taking effect, and tracks the approved vessels whose
-- largest LOA drives the mooring swing circle and per-foot fees.

CREATE TABLE permit_vessels (
    id                       uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id                uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    permit_id                uuid NOT NULL REFERENCES permits(id) ON DELETE CASCADE,
    vessel_id                uuid NOT NULL REFERENCES vessels(id) ON DELETE CASCADE,
    status                   text NOT NULL DEFAULT 'pending_approval',
    is_primary               boolean NOT NULL DEFAULT false,
    requested_by_user_id     uuid REFERENCES users(id) ON DELETE SET NULL,
    requested_by_identity_id uuid REFERENCES identities(id) ON DELETE SET NULL,
    reviewed_by_user_id      uuid REFERENCES users(id) ON DELETE SET NULL,
    reviewed_by_identity_id  uuid REFERENCES identities(id) ON DELETE SET NULL,
    review_note              text NOT NULL DEFAULT '',
    created_at               timestamptz NOT NULL DEFAULT now(),
    reviewed_at              timestamptz,
    removed_at               timestamptz,
    CONSTRAINT permit_vessels_status_check
        CHECK (status IN ('pending_approval', 'approved', 'rejected', 'removed'))
);

CREATE UNIQUE INDEX idx_permit_vessels_active_pair
    ON permit_vessels (tenant_id, permit_id, vessel_id)
    WHERE status IN ('pending_approval', 'approved');

CREATE INDEX idx_permit_vessels_permit
    ON permit_vessels (tenant_id, permit_id, status, created_at);

CREATE INDEX idx_permit_vessels_vessel
    ON permit_vessels (tenant_id, vessel_id, status);

ALTER TABLE permit_vessels ENABLE ROW LEVEL SECURITY;
ALTER TABLE permit_vessels FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON permit_vessels
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

GRANT SELECT, INSERT, UPDATE, DELETE ON permit_vessels TO harbor_app;

-- Backfill existing granted mooring permits that have a linked vessel on their source application.
INSERT INTO permit_vessels (
    tenant_id, permit_id, vessel_id, status, is_primary,
    requested_by_user_id, created_at, reviewed_at
)
SELECT
    p.tenant_id, p.id, a.vessel_id, 'approved', true,
    p.holder_user_id, p.created_at, p.created_at
FROM permits p
JOIN permit_applications a ON a.id = p.application_id
WHERE p.mooring_id IS NOT NULL
  AND a.vessel_id IS NOT NULL
ON CONFLICT DO NOTHING;
