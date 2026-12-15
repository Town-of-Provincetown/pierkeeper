-- 0174: Harbor staff log entries, incidents, immutable reports, custody transfers, and
-- cross-municipality report sharing (#63).
-- All new tables carry tenant_id with forced RLS and composite tenant foreign keys.

-- 1. Extend activity_feed category check constraint with 'harbor'.
ALTER TABLE activity_feed DROP CONSTRAINT activity_feed_category_check;
ALTER TABLE activity_feed
    ADD CONSTRAINT activity_feed_category_check
    CHECK (category IN (
        'applications', 'permits', 'messages', 'payments', 'sales',
        'vessels', 'people', 'email', 'setup', 'system', 'harbor'
    ));

-- 2. Extend attachments for staff evidence metadata and composite tenant references.
ALTER TABLE attachments
    ADD CONSTRAINT attachments_tenant_id_id_key UNIQUE (tenant_id, id),
    ADD COLUMN original_filename text NOT NULL DEFAULT '',
    ADD COLUMN kind text NOT NULL DEFAULT 'photo' CHECK (kind IN ('photo', 'document')),
    ADD COLUMN collected_by_user_id uuid,
    ADD COLUMN collected_by_identity_id uuid REFERENCES identities(id) ON DELETE SET NULL,
    ADD COLUMN collected_by_name text NOT NULL DEFAULT '',
    ADD COLUMN collected_at timestamptz,
    ADD COLUMN collected_location text NOT NULL DEFAULT '' CHECK (char_length(collected_location) <= 200),
    ADD COLUMN evidence_tag text NOT NULL DEFAULT '' CHECK (char_length(evidence_tag) <= 80),
    ADD CONSTRAINT attachments_collected_by_user_fkey
        FOREIGN KEY (tenant_id, collected_by_user_id) REFERENCES users (tenant_id, id) ON DELETE SET NULL (collected_by_user_id);

-- 3. Staff harbor log entries (separate from activity_feed so originals are preserved).
CREATE TABLE log_entries (
    id                 uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id          uuid        NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    entry_type         text        NOT NULL DEFAULT 'observation'
        CHECK (entry_type IN ('observation', 'patrol', 'assist', 'enforcement', 'maintenance', 'other')),
    occurred_at        timestamptz NOT NULL DEFAULT now(),
    recorded_at        timestamptz NOT NULL DEFAULT clock_timestamp(),
    note               text        NOT NULL DEFAULT '' CHECK (char_length(note) <= 10000),
    location_text      text        NOT NULL DEFAULT '' CHECK (char_length(location_text) <= 200),
    location_geom      geometry(Point, 4326),
    author_user_id     uuid,
    author_identity_id uuid        REFERENCES identities(id) ON DELETE SET NULL,
    author_name        text        NOT NULL DEFAULT '',
    corrects_entry_id  uuid,
    superseded_at      timestamptz,
    superseded_by_id   uuid,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    CONSTRAINT log_entries_not_self_corrects CHECK (corrects_entry_id IS DISTINCT FROM id),
    CONSTRAINT log_entries_not_self_superseded CHECK (superseded_by_id IS DISTINCT FROM id),
    CONSTRAINT log_entries_supersession_check CHECK ((superseded_at IS NULL) = (superseded_by_id IS NULL)),
    FOREIGN KEY (tenant_id, author_user_id) REFERENCES users (tenant_id, id) ON DELETE SET NULL (author_user_id),
    FOREIGN KEY (tenant_id, corrects_entry_id) REFERENCES log_entries (tenant_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (tenant_id, superseded_by_id) REFERENCES log_entries (tenant_id, id) ON DELETE SET NULL (superseded_by_id)
);

CREATE INDEX idx_log_entries_timeline
    ON log_entries (tenant_id, occurred_at DESC, recorded_at DESC, id DESC);

CREATE INDEX idx_log_entries_corrections
    ON log_entries (tenant_id, corrects_entry_id)
    WHERE corrects_entry_id IS NOT NULL;

ALTER TABLE log_entries ENABLE ROW LEVEL SECURITY;
ALTER TABLE log_entries FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON log_entries
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

-- 4. Related records linked to each log entry.
CREATE TABLE log_entry_subjects (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id    uuid        NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    log_entry_id uuid        NOT NULL,
    subject_kind text        NOT NULL CHECK (subject_kind IN ('person', 'vessel', 'mooring', 'application', 'permit', 'invoice')),
    subject_id   uuid        NOT NULL,
    role_label   text        NOT NULL DEFAULT '' CHECK (char_length(role_label) <= 80),
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (log_entry_id, subject_kind, subject_id),
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, log_entry_id) REFERENCES log_entries (tenant_id, id) ON DELETE CASCADE
);

CREATE INDEX idx_log_entry_subjects_entry
    ON log_entry_subjects (tenant_id, log_entry_id, created_at ASC, id ASC);

CREATE INDEX idx_log_entry_subjects_subject
    ON log_entry_subjects (tenant_id, subject_kind, subject_id, log_entry_id);

ALTER TABLE log_entry_subjects ENABLE ROW LEVEL SECURITY;
ALTER TABLE log_entry_subjects FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON log_entry_subjects
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

-- 5. Per-tenant yearly sequence counters for incident numbers (INC-YYYY-NNN).
CREATE TABLE incident_counters (
    tenant_id uuid    NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    year      integer NOT NULL CHECK (year >= 2000 AND year <= 9999),
    last_seq  integer NOT NULL DEFAULT 0 CHECK (last_seq >= 0),
    PRIMARY KEY (tenant_id, year)
);

ALTER TABLE incident_counters ENABLE ROW LEVEL SECURITY;
ALTER TABLE incident_counters FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON incident_counters
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

-- 6. Harbor incidents (separate from platform compliance_incidents).
CREATE TABLE incidents (
    id                      uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id               uuid        NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    incident_number         text        NOT NULL CHECK (char_length(trim(incident_number)) > 0),
    title                   text        NOT NULL CHECK (char_length(trim(title)) > 0 AND char_length(title) <= 200),
    incident_type           text        NOT NULL DEFAULT 'other'
        CHECK (incident_type IN (
            'navigation', 'grounding', 'collision', 'mooring', 'salvage_debris',
            'assist', 'enforcement', 'medical', 'environmental', 'weather',
            'property_damage', 'theft_vandalism', 'patrol', 'other'
        )),
    status                  text        NOT NULL DEFAULT 'draft'
        CHECK (status IN ('draft', 'open', 'filed', 'closed')),
    occurred_at             timestamptz NOT NULL DEFAULT now(),
    location_text           text        NOT NULL DEFAULT '' CHECK (char_length(location_text) <= 200),
    weather_text            text        NOT NULL DEFAULT '' CHECK (char_length(weather_text) <= 200),
    responsible_user_id     uuid,
    responsible_identity_id uuid        REFERENCES identities(id) ON DELETE SET NULL,
    responsible_name        text        NOT NULL DEFAULT '',
    involved_people         jsonb       NOT NULL DEFAULT '[]'::jsonb,
    selected_attachment_ids uuid[]      NOT NULL DEFAULT '{}'::uuid[],
    narrative               text        NOT NULL DEFAULT '' CHECK (char_length(narrative) <= 20000),
    findings                text        NOT NULL DEFAULT '' CHECK (char_length(findings) <= 10000),
    actions_taken           text        NOT NULL DEFAULT '' CHECK (char_length(actions_taken) <= 10000),
    outcome                 text        NOT NULL DEFAULT '' CHECK (char_length(outcome) <= 10000),
    follow_up               text        NOT NULL DEFAULT '' CHECK (char_length(follow_up) <= 10000),
    created_by_user_id      uuid,
    created_by_identity_id  uuid        REFERENCES identities(id) ON DELETE SET NULL,
    created_by_name         text        NOT NULL DEFAULT '',
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, incident_number),
    FOREIGN KEY (tenant_id, responsible_user_id) REFERENCES users (tenant_id, id) ON DELETE SET NULL (responsible_user_id),
    FOREIGN KEY (tenant_id, created_by_user_id) REFERENCES users (tenant_id, id) ON DELETE SET NULL (created_by_user_id)
);

CREATE INDEX idx_incidents_occurred
    ON incidents (tenant_id, occurred_at DESC, created_at DESC, id DESC);

CREATE INDEX idx_incidents_status
    ON incidents (tenant_id, status, updated_at DESC);

ALTER TABLE incidents ENABLE ROW LEVEL SECURITY;
ALTER TABLE incidents FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON incidents
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

-- 7. Many-to-many links between incidents and log_entries.
CREATE TABLE incident_entries (
    id                 uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id          uuid        NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    incident_id        uuid        NOT NULL,
    log_entry_id       uuid        NOT NULL,
    added_by_user_id   uuid,
    added_by_identity_id uuid      REFERENCES identities(id) ON DELETE SET NULL,
    added_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (incident_id, log_entry_id),
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, incident_id) REFERENCES incidents (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, log_entry_id) REFERENCES log_entries (tenant_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (tenant_id, added_by_user_id) REFERENCES users (tenant_id, id) ON DELETE SET NULL (added_by_user_id)
);

CREATE INDEX idx_incident_entries_incident
    ON incident_entries (tenant_id, incident_id, added_at ASC);

CREATE INDEX idx_incident_entries_entry
    ON incident_entries (tenant_id, log_entry_id);

ALTER TABLE incident_entries ENABLE ROW LEVEL SECURITY;
ALTER TABLE incident_entries FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON incident_entries
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

-- 8. Immutable filed incident report versions (initial and supplemental).
CREATE TABLE incident_reports (
    id                  uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id           uuid        NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    incident_id         uuid        NOT NULL,
    version_number      integer     NOT NULL CHECK (version_number >= 1),
    report_kind         text        NOT NULL CHECK (report_kind IN ('initial', 'supplemental')),
    title               text        NOT NULL,
    incident_number     text        NOT NULL,
    incident_type       text        NOT NULL,
    status_at_filing    text        NOT NULL,
    occurred_at         timestamptz NOT NULL,
    location_text       text        NOT NULL DEFAULT '',
    weather_text        text        NOT NULL DEFAULT '',
    responsible_name    text        NOT NULL DEFAULT '',
    involved_people     jsonb       NOT NULL DEFAULT '[]'::jsonb,
    narrative           text        NOT NULL,
    findings            text        NOT NULL DEFAULT '',
    actions_taken       text        NOT NULL DEFAULT '',
    outcome             text        NOT NULL DEFAULT '',
    follow_up           text        NOT NULL DEFAULT '',
    timeline_snapshot   jsonb       NOT NULL DEFAULT '[]'::jsonb,
    evidence_snapshot   jsonb       NOT NULL DEFAULT '[]'::jsonb,
    custody_snapshot    jsonb       NOT NULL DEFAULT '[]'::jsonb,
    filed_by_user_id    uuid,
    filed_by_identity_id uuid       REFERENCES identities(id) ON DELETE SET NULL,
    filed_by_name       text        NOT NULL DEFAULT '',
    filed_at            timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (tenant_id, id),
    UNIQUE (incident_id, version_number),
    FOREIGN KEY (tenant_id, incident_id) REFERENCES incidents (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, filed_by_user_id) REFERENCES users (tenant_id, id) ON DELETE SET NULL (filed_by_user_id)
);

CREATE FUNCTION reject_incident_report_update() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'incident reports are immutable once filed'
        USING ERRCODE = '23514', CONSTRAINT = 'incident_reports_immutable';
END;
$$;

CREATE TRIGGER incident_reports_no_update
    BEFORE UPDATE ON incident_reports
    FOR EACH ROW EXECUTE FUNCTION reject_incident_report_update();

ALTER TABLE incident_reports ENABLE ROW LEVEL SECURITY;
ALTER TABLE incident_reports FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON incident_reports
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

-- 9. Chain of custody transfers for physical items and evidence.
CREATE TABLE evidence_custody_transfers (
    id                      uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id               uuid        NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    incident_id             uuid        NOT NULL,
    attachment_id           uuid,
    item_label              text        NOT NULL CHECK (char_length(trim(item_label)) > 0 AND char_length(item_label) <= 200),
    evidence_tag            text        NOT NULL DEFAULT '' CHECK (char_length(evidence_tag) <= 80),
    from_custodian          text        NOT NULL CHECK (char_length(trim(from_custodian)) > 0 AND char_length(from_custodian) <= 160),
    to_custodian            text        NOT NULL CHECK (char_length(trim(to_custodian)) > 0 AND char_length(to_custodian) <= 160),
    transferred_at          timestamptz NOT NULL DEFAULT now(),
    location_text           text        NOT NULL DEFAULT '' CHECK (char_length(location_text) <= 200),
    notes                   text        NOT NULL DEFAULT '' CHECK (char_length(notes) <= 2000),
    recorded_by_user_id     uuid,
    recorded_by_identity_id uuid        REFERENCES identities(id) ON DELETE SET NULL,
    recorded_by_name        text        NOT NULL DEFAULT '',
    created_at              timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, incident_id) REFERENCES incidents (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, attachment_id) REFERENCES attachments (tenant_id, id) ON DELETE SET NULL (attachment_id),
    FOREIGN KEY (tenant_id, recorded_by_user_id) REFERENCES users (tenant_id, id) ON DELETE SET NULL (recorded_by_user_id)
);

CREATE INDEX idx_evidence_custody_transfers_incident
    ON evidence_custody_transfers (tenant_id, incident_id, transferred_at ASC, created_at ASC);

ALTER TABLE evidence_custody_transfers ENABLE ROW LEVEL SECURITY;
ALTER TABLE evidence_custody_transfers FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON evidence_custody_transfers
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

-- 10. Explicit cross-municipality shares of a single approved incident report version.
CREATE TABLE incident_report_shares (
    id                      uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id               uuid        NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    incident_id             uuid        NOT NULL,
    report_id               uuid        NOT NULL,
    recipient_tenant_id     uuid        NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    selected_attachment_ids uuid[]      NOT NULL DEFAULT '{}'::uuid[],
    note                    text        NOT NULL DEFAULT '' CHECK (char_length(note) <= 1000),
    status                  text        NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
    approved_by_user_id     uuid,
    approved_by_identity_id uuid        REFERENCES identities(id) ON DELETE SET NULL,
    approved_by_name        text        NOT NULL DEFAULT '',
    approved_at             timestamptz NOT NULL DEFAULT clock_timestamp(),
    revoked_by_user_id      uuid,
    revoked_by_identity_id  uuid        REFERENCES identities(id) ON DELETE SET NULL,
    revoked_by_name         text        NOT NULL DEFAULT '',
    revoked_at              timestamptz,
    revoke_reason           text        NOT NULL DEFAULT '' CHECK (char_length(revoke_reason) <= 500),
    UNIQUE (tenant_id, id),
    CONSTRAINT incident_report_shares_no_self_share CHECK (recipient_tenant_id <> tenant_id),
    CONSTRAINT incident_report_shares_revoke_check CHECK (
        (status = 'active' AND revoked_at IS NULL AND revoked_by_user_id IS NULL AND revoked_by_identity_id IS NULL)
        OR (status = 'revoked' AND revoked_at IS NOT NULL)
    ),
    FOREIGN KEY (tenant_id, incident_id) REFERENCES incidents (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, report_id) REFERENCES incident_reports (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, approved_by_user_id) REFERENCES users (tenant_id, id) ON DELETE SET NULL (approved_by_user_id),
    FOREIGN KEY (tenant_id, revoked_by_user_id) REFERENCES users (tenant_id, id) ON DELETE SET NULL (revoked_by_user_id)
);

CREATE UNIQUE INDEX idx_incident_report_shares_active_unique
    ON incident_report_shares (report_id, recipient_tenant_id)
    WHERE status = 'active';

CREATE INDEX idx_incident_report_shares_incident
    ON incident_report_shares (tenant_id, incident_id, approved_at DESC);

CREATE INDEX idx_incident_report_shares_recipient
    ON incident_report_shares (recipient_tenant_id, status, approved_at DESC);

ALTER TABLE incident_report_shares ENABLE ROW LEVEL SECURITY;
ALTER TABLE incident_report_shares FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON incident_report_shares
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

-- 11. Narrowly scoped SECURITY DEFINER readers for recipient Authorities.
-- These bypass RLS only to return active shares addressed to p_recipient_tenant_id.
CREATE FUNCTION list_shared_incident_reports_for_recipient(p_recipient_tenant_id uuid)
RETURNS TABLE (
    share_id                  uuid,
    originating_tenant_id     uuid,
    originating_tenant_slug   text,
    originating_tenant_name   text,
    incident_id               uuid,
    report_id                 uuid,
    incident_number           text,
    version_number            integer,
    report_kind               text,
    title                     text,
    incident_type             text,
    occurred_at               timestamptz,
    location_text             text,
    approved_by_name          text,
    approved_at               timestamptz,
    note                      text,
    selected_attachment_count integer
)
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = public, pg_temp
AS $$
    SELECT
        s.id AS share_id,
        s.tenant_id AS originating_tenant_id,
        t.slug AS originating_tenant_slug,
        t.name AS originating_tenant_name,
        r.incident_id,
        s.report_id,
        r.incident_number,
        r.version_number,
        r.report_kind,
        r.title,
        r.incident_type,
        r.occurred_at,
        r.location_text,
        s.approved_by_name,
        s.approved_at,
        s.note,
        cardinality(s.selected_attachment_ids)::integer AS selected_attachment_count
    FROM incident_report_shares s
    JOIN incident_reports r
      ON r.tenant_id = s.tenant_id
     AND r.id = s.report_id
    JOIN tenants t
      ON t.id = s.tenant_id
    WHERE s.recipient_tenant_id = p_recipient_tenant_id
      AND s.status = 'active'
    ORDER BY s.approved_at DESC, s.id DESC;
$$;
REVOKE ALL ON FUNCTION list_shared_incident_reports_for_recipient(uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION list_shared_incident_reports_for_recipient(uuid) TO harbor_app;

CREATE FUNCTION get_shared_incident_report_for_recipient(p_recipient_tenant_id uuid, p_share_id uuid)
RETURNS TABLE (
    share_id                uuid,
    originating_tenant_id   uuid,
    originating_tenant_slug text,
    originating_tenant_name text,
    incident_id             uuid,
    report_id               uuid,
    incident_number         text,
    version_number          integer,
    report_kind             text,
    title                   text,
    incident_type           text,
    status_at_filing        text,
    occurred_at             timestamptz,
    location_text           text,
    weather_text            text,
    responsible_name        text,
    involved_people         jsonb,
    narrative               text,
    findings                text,
    actions_taken           text,
    outcome                 text,
    follow_up               text,
    timeline_snapshot       jsonb,
    evidence_snapshot       jsonb,
    custody_snapshot        jsonb,
    filed_by_name           text,
    filed_at                timestamptz,
    selected_attachment_ids uuid[],
    approved_by_name        text,
    approved_at             timestamptz,
    note                    text
)
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = public, pg_temp
AS $$
    SELECT
        s.id AS share_id,
        s.tenant_id AS originating_tenant_id,
        t.slug AS originating_tenant_slug,
        t.name AS originating_tenant_name,
        r.incident_id,
        s.report_id,
        r.incident_number,
        r.version_number,
        r.report_kind,
        r.title,
        r.incident_type,
        r.status_at_filing,
        r.occurred_at,
        r.location_text,
        r.weather_text,
        r.responsible_name,
        r.involved_people,
        r.narrative,
        r.findings,
        r.actions_taken,
        r.outcome,
        r.follow_up,
        r.timeline_snapshot,
        r.evidence_snapshot,
        r.custody_snapshot,
        r.filed_by_name,
        r.filed_at,
        s.selected_attachment_ids,
        s.approved_by_name,
        s.approved_at,
        s.note
    FROM incident_report_shares s
    JOIN incident_reports r
      ON r.tenant_id = s.tenant_id
     AND r.id = s.report_id
    JOIN tenants t
      ON t.id = s.tenant_id
    WHERE s.id = p_share_id
      AND s.recipient_tenant_id = p_recipient_tenant_id
      AND s.status = 'active';
$$;
REVOKE ALL ON FUNCTION get_shared_incident_report_for_recipient(uuid, uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION get_shared_incident_report_for_recipient(uuid, uuid) TO harbor_app;

CREATE FUNCTION get_shared_incident_attachment_for_recipient(p_recipient_tenant_id uuid, p_share_id uuid, p_attachment_id uuid)
RETURNS TABLE (
    storage_key       text,
    thumb_storage_key text,
    original_filename text,
    content_type      text,
    size_bytes        bigint
)
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = public, pg_temp
AS $$
    SELECT
        a.storage_key,
        a.thumb_storage_key,
        a.original_filename,
        a.content_type,
        a.size_bytes
    FROM incident_report_shares s
    JOIN attachments a
      ON a.tenant_id = s.tenant_id
     AND a.id = p_attachment_id
    WHERE s.id = p_share_id
      AND s.recipient_tenant_id = p_recipient_tenant_id
      AND s.status = 'active'
      AND p_attachment_id = ANY(s.selected_attachment_ids)
      AND a.removed_at IS NULL;
$$;
REVOKE ALL ON FUNCTION get_shared_incident_attachment_for_recipient(uuid, uuid, uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION get_shared_incident_attachment_for_recipient(uuid, uuid, uuid) TO harbor_app;
