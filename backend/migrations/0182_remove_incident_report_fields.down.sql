-- Reverse 0182: add the four fields again. They are empty. The old text is not restored.
DROP FUNCTION get_shared_incident_report_for_recipient(uuid, uuid);

ALTER TABLE incidents
    ADD COLUMN findings text NOT NULL DEFAULT '' CHECK (char_length(findings) <= 10000),
    ADD COLUMN actions_taken text NOT NULL DEFAULT '' CHECK (char_length(actions_taken) <= 10000),
    ADD COLUMN outcome text NOT NULL DEFAULT '' CHECK (char_length(outcome) <= 10000),
    ADD COLUMN follow_up text NOT NULL DEFAULT '' CHECK (char_length(follow_up) <= 10000);

ALTER TABLE incident_reports
    ADD COLUMN findings text NOT NULL DEFAULT '',
    ADD COLUMN actions_taken text NOT NULL DEFAULT '',
    ADD COLUMN outcome text NOT NULL DEFAULT '',
    ADD COLUMN follow_up text NOT NULL DEFAULT '';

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
