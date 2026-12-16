-- 0179: Mooring tackle items, specification revisions, placement intervals, ownership intervals,
-- and mutation idempotency keys (#207, GH151-T1).
-- All tables are tenant-scoped with composite tenant-safe foreign keys and forced RLS.
-- Tackle ownership stays separate from permits and mooring_tenure_history: permit expiry or
-- revocation never transfers tackle ownership automatically.

CREATE TABLE mooring_tackle_items (
    id                       uuid             PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id                uuid             NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    version                  integer          NOT NULL DEFAULT 1 CHECK (version >= 1),

    -- Anchor specifications
    anchor_type              text             CHECK (anchor_type IS NULL OR (length(trim(anchor_type)) > 0 AND char_length(anchor_type) <= 120)),
    anchor_weight            double precision CHECK (anchor_weight IS NULL OR (anchor_weight > 0 AND anchor_weight < 'Infinity'::double precision)),
    anchor_weight_unit       text             CHECK (anchor_weight_unit IS NULL OR anchor_weight_unit IN ('lb', 'kg')),

    -- Buoy specifications
    buoy_type                text             CHECK (buoy_type IS NULL OR (length(trim(buoy_type)) > 0 AND char_length(buoy_type) <= 120)),
    buoy_size                double precision CHECK (buoy_size IS NULL OR (buoy_size > 0 AND buoy_size < 'Infinity'::double precision)),
    buoy_size_unit           text             CHECK (buoy_size_unit IS NULL OR buoy_size_unit IN ('in', 'cm', 'ft', 'm')),
    buoy_color               text             CHECK (buoy_color IS NULL OR (length(trim(buoy_color)) > 0 AND char_length(buoy_color) <= 120)),

    -- Bottom chain specifications
    bottom_chain_size        double precision CHECK (bottom_chain_size IS NULL OR (bottom_chain_size > 0 AND bottom_chain_size < 'Infinity'::double precision)),
    bottom_chain_size_unit   text             CHECK (bottom_chain_size_unit IS NULL OR bottom_chain_size_unit IN ('in', 'mm')),
    bottom_chain_length      double precision CHECK (bottom_chain_length IS NULL OR (bottom_chain_length > 0 AND bottom_chain_length < 'Infinity'::double precision)),
    bottom_chain_length_unit text             CHECK (bottom_chain_length_unit IS NULL OR bottom_chain_length_unit IN ('ft', 'm')),

    -- Top chain specifications
    top_chain_size           double precision CHECK (top_chain_size IS NULL OR (top_chain_size > 0 AND top_chain_size < 'Infinity'::double precision)),
    top_chain_size_unit      text             CHECK (top_chain_size_unit IS NULL OR top_chain_size_unit IN ('in', 'mm')),
    top_chain_length         double precision CHECK (top_chain_length IS NULL OR (top_chain_length > 0 AND top_chain_length < 'Infinity'::double precision)),
    top_chain_length_unit    text             CHECK (top_chain_length_unit IS NULL OR top_chain_length_unit IN ('ft', 'm')),

    -- Pennant specifications
    pennant_material         text             CHECK (pennant_material IS NULL OR (length(trim(pennant_material)) > 0 AND char_length(pennant_material) <= 120)),
    pennant_size             double precision CHECK (pennant_size IS NULL OR (pennant_size > 0 AND pennant_size < 'Infinity'::double precision)),
    pennant_size_unit        text             CHECK (pennant_size_unit IS NULL OR pennant_size_unit IN ('in', 'mm')),
    pennant_length           double precision CHECK (pennant_length IS NULL OR (pennant_length > 0 AND pennant_length < 'Infinity'::double precision)),
    pennant_length_unit      text             CHECK (pennant_length_unit IS NULL OR pennant_length_unit IN ('ft', 'm')),

    -- Swivel specifications
    swivel_size              double precision CHECK (swivel_size IS NULL OR (swivel_size > 0 AND swivel_size < 'Infinity'::double precision)),
    swivel_size_unit         text             CHECK (swivel_size_unit IS NULL OR swivel_size_unit IN ('in', 'mm')),
    swivel_spec              text             CHECK (swivel_spec IS NULL OR (length(trim(swivel_spec)) > 0 AND char_length(swivel_spec) <= 120)),

    report_document_id       uuid             REFERENCES documents(id) ON DELETE RESTRICT,
    notes                    text             NOT NULL DEFAULT '' CHECK (char_length(notes) <= 4000),
    effective_at             timestamptz,
    recorded_at              timestamptz      NOT NULL DEFAULT now(),
    recorded_by_user_id      uuid,
    recorded_by_identity_id  uuid             REFERENCES identities(id) ON DELETE SET NULL,
    created_at               timestamptz      NOT NULL DEFAULT now(),
    updated_at               timestamptz      NOT NULL DEFAULT now(),

    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, recorded_by_user_id)
        REFERENCES users (tenant_id, id) ON DELETE SET NULL (recorded_by_user_id),

    CONSTRAINT mooring_tackle_items_anchor_weight_unit_pair_check
        CHECK ((anchor_weight IS NULL) = (anchor_weight_unit IS NULL)),
    CONSTRAINT mooring_tackle_items_buoy_size_unit_pair_check
        CHECK ((buoy_size IS NULL) = (buoy_size_unit IS NULL)),
    CONSTRAINT mooring_tackle_items_bottom_chain_size_unit_pair_check
        CHECK ((bottom_chain_size IS NULL) = (bottom_chain_size_unit IS NULL)),
    CONSTRAINT mooring_tackle_items_bottom_chain_length_unit_pair_check
        CHECK ((bottom_chain_length IS NULL) = (bottom_chain_length_unit IS NULL)),
    CONSTRAINT mooring_tackle_items_top_chain_size_unit_pair_check
        CHECK ((top_chain_size IS NULL) = (top_chain_size_unit IS NULL)),
    CONSTRAINT mooring_tackle_items_top_chain_length_unit_pair_check
        CHECK ((top_chain_length IS NULL) = (top_chain_length_unit IS NULL)),
    CONSTRAINT mooring_tackle_items_pennant_size_unit_pair_check
        CHECK ((pennant_size IS NULL) = (pennant_size_unit IS NULL)),
    CONSTRAINT mooring_tackle_items_pennant_length_unit_pair_check
        CHECK ((pennant_length IS NULL) = (pennant_length_unit IS NULL)),
    CONSTRAINT mooring_tackle_items_swivel_size_unit_pair_check
        CHECK ((swivel_size IS NULL) = (swivel_size_unit IS NULL))
);

CREATE INDEX idx_mooring_tackle_items_report_doc
    ON mooring_tackle_items (tenant_id, report_document_id)
    WHERE report_document_id IS NOT NULL;

ALTER TABLE mooring_tackle_items ENABLE ROW LEVEL SECURITY;
ALTER TABLE mooring_tackle_items FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON mooring_tackle_items
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

CREATE TABLE mooring_tackle_revisions (
    id                       uuid             PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id                uuid             NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    tackle_item_id           uuid             NOT NULL,
    version                  integer          NOT NULL CHECK (version >= 1),

    -- Anchor specifications
    anchor_type              text             CHECK (anchor_type IS NULL OR (length(trim(anchor_type)) > 0 AND char_length(anchor_type) <= 120)),
    anchor_weight            double precision CHECK (anchor_weight IS NULL OR (anchor_weight > 0 AND anchor_weight < 'Infinity'::double precision)),
    anchor_weight_unit       text             CHECK (anchor_weight_unit IS NULL OR anchor_weight_unit IN ('lb', 'kg')),

    -- Buoy specifications
    buoy_type                text             CHECK (buoy_type IS NULL OR (length(trim(buoy_type)) > 0 AND char_length(buoy_type) <= 120)),
    buoy_size                double precision CHECK (buoy_size IS NULL OR (buoy_size > 0 AND buoy_size < 'Infinity'::double precision)),
    buoy_size_unit           text             CHECK (buoy_size_unit IS NULL OR buoy_size_unit IN ('in', 'cm', 'ft', 'm')),
    buoy_color               text             CHECK (buoy_color IS NULL OR (length(trim(buoy_color)) > 0 AND char_length(buoy_color) <= 120)),

    -- Bottom chain specifications
    bottom_chain_size        double precision CHECK (bottom_chain_size IS NULL OR (bottom_chain_size > 0 AND bottom_chain_size < 'Infinity'::double precision)),
    bottom_chain_size_unit   text             CHECK (bottom_chain_size_unit IS NULL OR bottom_chain_size_unit IN ('in', 'mm')),
    bottom_chain_length      double precision CHECK (bottom_chain_length IS NULL OR (bottom_chain_length > 0 AND bottom_chain_length < 'Infinity'::double precision)),
    bottom_chain_length_unit text             CHECK (bottom_chain_length_unit IS NULL OR bottom_chain_length_unit IN ('ft', 'm')),

    -- Top chain specifications
    top_chain_size           double precision CHECK (top_chain_size IS NULL OR (top_chain_size > 0 AND top_chain_size < 'Infinity'::double precision)),
    top_chain_size_unit      text             CHECK (top_chain_size_unit IS NULL OR top_chain_size_unit IN ('in', 'mm')),
    top_chain_length         double precision CHECK (top_chain_length IS NULL OR (top_chain_length > 0 AND top_chain_length < 'Infinity'::double precision)),
    top_chain_length_unit    text             CHECK (top_chain_length_unit IS NULL OR top_chain_length_unit IN ('ft', 'm')),

    -- Pennant specifications
    pennant_material         text             CHECK (pennant_material IS NULL OR (length(trim(pennant_material)) > 0 AND char_length(pennant_material) <= 120)),
    pennant_size             double precision CHECK (pennant_size IS NULL OR (pennant_size > 0 AND pennant_size < 'Infinity'::double precision)),
    pennant_size_unit        text             CHECK (pennant_size_unit IS NULL OR pennant_size_unit IN ('in', 'mm')),
    pennant_length           double precision CHECK (pennant_length IS NULL OR (pennant_length > 0 AND pennant_length < 'Infinity'::double precision)),
    pennant_length_unit      text             CHECK (pennant_length_unit IS NULL OR pennant_length_unit IN ('ft', 'm')),

    -- Swivel specifications
    swivel_size              double precision CHECK (swivel_size IS NULL OR (swivel_size > 0 AND swivel_size < 'Infinity'::double precision)),
    swivel_size_unit         text             CHECK (swivel_size_unit IS NULL OR swivel_size_unit IN ('in', 'mm')),
    swivel_spec              text             CHECK (swivel_spec IS NULL OR (length(trim(swivel_spec)) > 0 AND char_length(swivel_spec) <= 120)),

    report_document_id       uuid             REFERENCES documents(id) ON DELETE RESTRICT,
    notes                    text             NOT NULL DEFAULT '' CHECK (char_length(notes) <= 4000),
    source_kind              text             NOT NULL DEFAULT 'staff_entry' CHECK (source_kind IN (
        'staff_entry', 'inspection', 'servicer_report', 'document_evidence', 'import_migration', 'unknown'
    )),
    source_ref               text             CHECK (source_ref IS NULL OR (length(trim(source_ref)) > 0 AND char_length(source_ref) <= 240)),
    effective_at             timestamptz,
    recorded_at              timestamptz      NOT NULL DEFAULT now(),
    recorded_by_user_id      uuid,
    recorded_by_identity_id  uuid             REFERENCES identities(id) ON DELETE SET NULL,
    created_at               timestamptz      NOT NULL DEFAULT now(),

    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, tackle_item_id, version),
    FOREIGN KEY (tenant_id, tackle_item_id)
        REFERENCES mooring_tackle_items (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, recorded_by_user_id)
        REFERENCES users (tenant_id, id) ON DELETE SET NULL (recorded_by_user_id),

    CONSTRAINT mooring_tackle_revisions_anchor_weight_unit_pair_check
        CHECK ((anchor_weight IS NULL) = (anchor_weight_unit IS NULL)),
    CONSTRAINT mooring_tackle_revisions_buoy_size_unit_pair_check
        CHECK ((buoy_size IS NULL) = (buoy_size_unit IS NULL)),
    CONSTRAINT mooring_tackle_revisions_bottom_chain_size_unit_pair_check
        CHECK ((bottom_chain_size IS NULL) = (bottom_chain_size_unit IS NULL)),
    CONSTRAINT mooring_tackle_revisions_bottom_chain_length_unit_pair_check
        CHECK ((bottom_chain_length IS NULL) = (bottom_chain_length_unit IS NULL)),
    CONSTRAINT mooring_tackle_revisions_top_chain_size_unit_pair_check
        CHECK ((top_chain_size IS NULL) = (top_chain_size_unit IS NULL)),
    CONSTRAINT mooring_tackle_revisions_top_chain_length_unit_pair_check
        CHECK ((top_chain_length IS NULL) = (top_chain_length_unit IS NULL)),
    CONSTRAINT mooring_tackle_revisions_pennant_size_unit_pair_check
        CHECK ((pennant_size IS NULL) = (pennant_size_unit IS NULL)),
    CONSTRAINT mooring_tackle_revisions_pennant_length_unit_pair_check
        CHECK ((pennant_length IS NULL) = (pennant_length_unit IS NULL)),
    CONSTRAINT mooring_tackle_revisions_swivel_size_unit_pair_check
        CHECK ((swivel_size IS NULL) = (swivel_size_unit IS NULL))
);

CREATE INDEX idx_mooring_tackle_revisions_item
    ON mooring_tackle_revisions (tenant_id, tackle_item_id, version DESC, recorded_at DESC);

CREATE INDEX idx_mooring_tackle_revisions_report_doc
    ON mooring_tackle_revisions (tenant_id, report_document_id)
    WHERE report_document_id IS NOT NULL;

ALTER TABLE mooring_tackle_revisions ENABLE ROW LEVEL SECURITY;
ALTER TABLE mooring_tackle_revisions FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON mooring_tackle_revisions
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

CREATE TABLE mooring_tackle_placements (
    id                      uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id               uuid        NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    tackle_item_id          uuid        NOT NULL,
    mooring_id              uuid        NOT NULL,
    started_at              timestamptz,
    ended_at                timestamptz,
    recorded_at             timestamptz NOT NULL DEFAULT now(),
    ended_recorded_at       timestamptz,
    source_kind             text        NOT NULL DEFAULT 'staff_entry' CHECK (source_kind IN (
        'staff_entry', 'inspection', 'servicer_report', 'document_evidence', 'import_migration', 'unknown'
    )),
    source_ref              text        CHECK (source_ref IS NULL OR (length(trim(source_ref)) > 0 AND char_length(source_ref) <= 240)),
    end_reason              text,
    report_document_id      uuid        REFERENCES documents(id) ON DELETE RESTRICT,
    notes                   text        NOT NULL DEFAULT '' CHECK (char_length(notes) <= 4000),
    recorded_by_user_id     uuid,
    recorded_by_identity_id uuid        REFERENCES identities(id) ON DELETE SET NULL,
    ended_by_user_id        uuid,
    ended_by_identity_id    uuid        REFERENCES identities(id) ON DELETE SET NULL,
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now(),

    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, tackle_item_id)
        REFERENCES mooring_tackle_items (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, mooring_id)
        REFERENCES moorings (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, recorded_by_user_id)
        REFERENCES users (tenant_id, id) ON DELETE SET NULL (recorded_by_user_id),
    FOREIGN KEY (tenant_id, ended_by_user_id)
        REFERENCES users (tenant_id, id) ON DELETE SET NULL (ended_by_user_id),

    CONSTRAINT mooring_tackle_placements_date_order_check
        CHECK (started_at IS NULL OR ended_at IS NULL OR ended_at >= started_at),
    CONSTRAINT mooring_tackle_placements_ended_check
        CHECK (ended_at IS NULL OR ended_recorded_at IS NOT NULL),
    CONSTRAINT mooring_tackle_placements_recorded_order_check
        CHECK (ended_recorded_at IS NULL OR ended_recorded_at >= recorded_at),
    CONSTRAINT mooring_tackle_placements_end_reason_values_check
        CHECK (end_reason IS NULL OR end_reason IN (
            'moved', 'removed', 'replaced', 'damaged', 'correction', 'unknown'
        )),
    CONSTRAINT mooring_tackle_placements_end_reason_check
        CHECK (end_reason IS NULL OR ended_recorded_at IS NOT NULL),
    CONSTRAINT mooring_tackle_placements_ended_actor_check
        CHECK (ended_recorded_at IS NOT NULL OR (ended_by_user_id IS NULL AND ended_by_identity_id IS NULL))
);

CREATE UNIQUE INDEX idx_mooring_tackle_placements_active_item
    ON mooring_tackle_placements (tenant_id, tackle_item_id)
    WHERE ended_recorded_at IS NULL;

CREATE UNIQUE INDEX idx_mooring_tackle_placements_active_mooring
    ON mooring_tackle_placements (tenant_id, mooring_id)
    WHERE ended_recorded_at IS NULL;

CREATE INDEX idx_mooring_tackle_placements_mooring
    ON mooring_tackle_placements (tenant_id, mooring_id, ended_recorded_at, started_at DESC, recorded_at DESC);

CREATE INDEX idx_mooring_tackle_placements_item
    ON mooring_tackle_placements (tenant_id, tackle_item_id, ended_recorded_at, started_at DESC, recorded_at DESC);

CREATE INDEX idx_mooring_tackle_placements_report_doc
    ON mooring_tackle_placements (tenant_id, report_document_id)
    WHERE report_document_id IS NOT NULL;

ALTER TABLE mooring_tackle_placements ENABLE ROW LEVEL SECURITY;
ALTER TABLE mooring_tackle_placements FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON mooring_tackle_placements
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

CREATE TABLE mooring_tackle_ownerships (
    id                           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id                    uuid        NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    tackle_item_id               uuid        NOT NULL,
    owner_kind                   text        NOT NULL CHECK (owner_kind IN ('unknown', 'person', 'organization', 'municipal')),
    owner_user_id                uuid,
    owner_organization_record_id uuid,
    started_at                   timestamptz,
    ended_at                     timestamptz,
    recorded_at                  timestamptz NOT NULL DEFAULT now(),
    ended_recorded_at            timestamptz,
    source_kind                  text        NOT NULL DEFAULT 'staff_entry' CHECK (source_kind IN (
        'staff_entry', 'bill_of_sale', 'application', 'document_evidence', 'import_migration', 'unknown'
    )),
    source_ref                   text        CHECK (source_ref IS NULL OR (length(trim(source_ref)) > 0 AND char_length(source_ref) <= 240)),
    end_reason                   text,
    report_document_id           uuid        REFERENCES documents(id) ON DELETE RESTRICT,
    notes                        text        NOT NULL DEFAULT '' CHECK (char_length(notes) <= 4000),
    recorded_by_user_id          uuid,
    recorded_by_identity_id      uuid        REFERENCES identities(id) ON DELETE SET NULL,
    ended_by_user_id             uuid,
    ended_by_identity_id         uuid        REFERENCES identities(id) ON DELETE SET NULL,
    created_at                   timestamptz NOT NULL DEFAULT now(),
    updated_at                   timestamptz NOT NULL DEFAULT now(),

    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, tackle_item_id)
        REFERENCES mooring_tackle_items (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, owner_user_id)
        REFERENCES users (tenant_id, id) ON DELETE NO ACTION,
    FOREIGN KEY (tenant_id, owner_organization_record_id)
        REFERENCES organization_town_records (tenant_id, id) ON DELETE NO ACTION,
    FOREIGN KEY (tenant_id, recorded_by_user_id)
        REFERENCES users (tenant_id, id) ON DELETE SET NULL (recorded_by_user_id),
    FOREIGN KEY (tenant_id, ended_by_user_id)
        REFERENCES users (tenant_id, id) ON DELETE SET NULL (ended_by_user_id),

    CONSTRAINT mooring_tackle_ownerships_owner_target_check CHECK (
        (owner_kind = 'person' AND owner_user_id IS NOT NULL AND owner_organization_record_id IS NULL)
     OR (owner_kind = 'organization' AND owner_user_id IS NULL AND owner_organization_record_id IS NOT NULL)
     OR (owner_kind IN ('unknown', 'municipal') AND owner_user_id IS NULL AND owner_organization_record_id IS NULL)
    ),
    CONSTRAINT mooring_tackle_ownerships_date_order_check
        CHECK (started_at IS NULL OR ended_at IS NULL OR ended_at >= started_at),
    CONSTRAINT mooring_tackle_ownerships_ended_check
        CHECK (ended_at IS NULL OR ended_recorded_at IS NOT NULL),
    CONSTRAINT mooring_tackle_ownerships_recorded_order_check
        CHECK (ended_recorded_at IS NULL OR ended_recorded_at >= recorded_at),
    CONSTRAINT mooring_tackle_ownerships_end_reason_values_check
        CHECK (end_reason IS NULL OR end_reason IN (
            'sold', 'transferred', 'abandoned', 'removed', 'municipal_takeover', 'correction', 'unknown'
        )),
    CONSTRAINT mooring_tackle_ownerships_end_reason_check
        CHECK (end_reason IS NULL OR ended_recorded_at IS NOT NULL),
    CONSTRAINT mooring_tackle_ownerships_ended_actor_check
        CHECK (ended_recorded_at IS NOT NULL OR (ended_by_user_id IS NULL AND ended_by_identity_id IS NULL))
);

CREATE UNIQUE INDEX idx_mooring_tackle_ownerships_active_item
    ON mooring_tackle_ownerships (tenant_id, tackle_item_id)
    WHERE ended_recorded_at IS NULL;

CREATE INDEX idx_mooring_tackle_ownerships_item
    ON mooring_tackle_ownerships (tenant_id, tackle_item_id, ended_recorded_at, started_at DESC, recorded_at DESC);

CREATE INDEX idx_mooring_tackle_ownerships_owner_user
    ON mooring_tackle_ownerships (tenant_id, owner_user_id)
    WHERE owner_user_id IS NOT NULL;

CREATE INDEX idx_mooring_tackle_ownerships_owner_org
    ON mooring_tackle_ownerships (tenant_id, owner_organization_record_id)
    WHERE owner_organization_record_id IS NOT NULL;

CREATE INDEX idx_mooring_tackle_ownerships_report_doc
    ON mooring_tackle_ownerships (tenant_id, report_document_id)
    WHERE report_document_id IS NOT NULL;

ALTER TABLE mooring_tackle_ownerships ENABLE ROW LEVEL SECURITY;
ALTER TABLE mooring_tackle_ownerships FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON mooring_tackle_ownerships
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

CREATE TABLE mooring_tackle_idempotency_keys (
    id              uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       uuid        NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    operation       text        NOT NULL CHECK (operation IN ('upsert_specs', 'place', 'move', 'remove', 'transfer_ownership')),
    idempotency_key text        NOT NULL CHECK (length(trim(idempotency_key)) > 0 AND char_length(idempotency_key) <= 128),
    request_hash    text        NOT NULL CHECK (length(request_hash) = 64),
    tackle_item_id  uuid        NOT NULL,
    mooring_id      uuid,
    result_version  integer     NOT NULL CHECK (result_version >= 1),
    created_at      timestamptz NOT NULL DEFAULT now(),

    UNIQUE (tenant_id, idempotency_key),
    FOREIGN KEY (tenant_id, tackle_item_id)
        REFERENCES mooring_tackle_items (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, mooring_id)
        REFERENCES moorings (tenant_id, id) ON DELETE SET NULL (mooring_id)
);

ALTER TABLE mooring_tackle_idempotency_keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE mooring_tackle_idempotency_keys FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON mooring_tackle_idempotency_keys
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);
