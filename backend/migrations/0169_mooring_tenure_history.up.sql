-- 0169: Dated mooring-tenure intervals and provenance (#176, GH151-H1).
-- Stores holder and permit tenure intervals separately from moorings.physical_state
-- with composite tenant-safe foreign keys, forced RLS, separate effective dates and
-- recorded timestamps, and honest backfill of provable current permits.

ALTER TABLE permits
    ADD CONSTRAINT permits_tenant_id_id_key UNIQUE (tenant_id, id);

ALTER TABLE permit_applications
    ADD CONSTRAINT permit_applications_tenant_id_id_key UNIQUE (tenant_id, id);

CREATE TABLE mooring_tenure_history (
    id                      uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id               uuid        NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    mooring_id              uuid        NOT NULL,
    holder_user_id          uuid        NOT NULL,
    permit_id               uuid,
    application_id          uuid,
    vessel_id               uuid        REFERENCES vessels(id) ON DELETE SET NULL,
    started_at              timestamptz,
    ended_at                timestamptz,
    recorded_at             timestamptz NOT NULL DEFAULT now(),
    ended_recorded_at       timestamptz,
    source_kind             text        NOT NULL DEFAULT 'unknown',
    source_ref              text,
    end_reason              text,
    notes                   text        NOT NULL DEFAULT '',
    recorded_by_user_id     uuid,
    recorded_by_identity_id uuid        REFERENCES identities(id) ON DELETE SET NULL,
    ended_by_user_id        uuid,
    ended_by_identity_id    uuid        REFERENCES identities(id) ON DELETE SET NULL,
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, mooring_id)
        REFERENCES moorings (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, holder_user_id)
        REFERENCES users (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, permit_id)
        REFERENCES permits (tenant_id, id) ON DELETE SET NULL (permit_id),
    FOREIGN KEY (tenant_id, application_id)
        REFERENCES permit_applications (tenant_id, id) ON DELETE SET NULL (application_id),
    FOREIGN KEY (tenant_id, recorded_by_user_id)
        REFERENCES users (tenant_id, id) ON DELETE SET NULL (recorded_by_user_id),
    FOREIGN KEY (tenant_id, ended_by_user_id)
        REFERENCES users (tenant_id, id) ON DELETE SET NULL (ended_by_user_id),
    CONSTRAINT mooring_tenure_history_date_order_check
        CHECK (started_at IS NULL OR ended_at IS NULL OR ended_at >= started_at),
    CONSTRAINT mooring_tenure_history_ended_check
        CHECK (ended_at IS NULL OR ended_recorded_at IS NOT NULL),
    CONSTRAINT mooring_tenure_history_end_reason_values_check
        CHECK (end_reason IS NULL OR end_reason IN (
            'renewed', 'expired', 'revoked', 'released', 'replaced', 'superseded', 'correction', 'unknown'
        )),
    CONSTRAINT mooring_tenure_history_end_reason_check
        CHECK (end_reason IS NULL OR ended_recorded_at IS NOT NULL),
    CONSTRAINT mooring_tenure_history_ended_actor_check
        CHECK (ended_recorded_at IS NOT NULL OR (ended_by_user_id IS NULL AND ended_by_identity_id IS NULL)),
    CONSTRAINT mooring_tenure_history_source_kind_check
        CHECK (source_kind IN (
            'grant', 'renewal', 'offer_accept', 'counter_issue',
            'staff_entry', 'document_evidence', 'import_migration', 'backfill', 'unknown'
        ))
);

CREATE UNIQUE INDEX idx_mooring_tenure_active_mooring
    ON mooring_tenure_history (tenant_id, mooring_id)
    WHERE ended_recorded_at IS NULL;

CREATE INDEX idx_mooring_tenure_history_mooring
    ON mooring_tenure_history (tenant_id, mooring_id, ended_recorded_at, started_at DESC, recorded_at DESC);

CREATE INDEX idx_mooring_tenure_history_holder
    ON mooring_tenure_history (tenant_id, holder_user_id, recorded_at DESC);

CREATE INDEX idx_mooring_tenure_history_permit
    ON mooring_tenure_history (tenant_id, permit_id)
    WHERE permit_id IS NOT NULL;

CREATE INDEX idx_mooring_tenure_history_vessel
    ON mooring_tenure_history (tenant_id, vessel_id)
    WHERE vessel_id IS NOT NULL;

ALTER TABLE mooring_tenure_history ENABLE ROW LEVEL SECURITY;
ALTER TABLE mooring_tenure_history FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON mooring_tenure_history
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

-- Backfill provable current (active) permits linked to a non-removed mooring in the same
-- municipality. Missing historical start dates stay NULL (never fabricated from moorings
-- static fields or permit created_at).
INSERT INTO mooring_tenure_history (
    tenant_id,
    mooring_id,
    holder_user_id,
    permit_id,
    application_id,
    vessel_id,
    started_at,
    ended_at,
    recorded_at,
    ended_recorded_at,
    source_kind
)
SELECT DISTINCT ON (p.tenant_id, p.mooring_id)
    p.tenant_id,
    p.mooring_id,
    p.holder_user_id,
    p.id,
    pa.id,
    v.id,
    CASE
        WHEN p.period_start IS NOT NULL THEN (p.period_start::timestamp AT TIME ZONE 'UTC')
        ELSE NULL
    END,
    NULL,
    now(),
    NULL,
    'backfill'
FROM permits p
JOIN moorings m
    ON m.tenant_id = p.tenant_id
   AND m.id = p.mooring_id
   AND m.removed_at IS NULL
JOIN users u
    ON u.tenant_id = p.tenant_id
   AND u.id = p.holder_user_id
LEFT JOIN permit_applications pa
    ON pa.tenant_id = p.tenant_id
   AND pa.id = p.application_id
LEFT JOIN vessels v
    ON v.id = pa.vessel_id
WHERE p.status = 'active'
  AND p.mooring_id IS NOT NULL
ORDER BY p.tenant_id, p.mooring_id, p.created_at DESC, p.id DESC;
