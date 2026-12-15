DROP FUNCTION IF EXISTS get_shared_incident_attachment_for_recipient(uuid, uuid, uuid);
DROP FUNCTION IF EXISTS get_shared_incident_report_for_recipient(uuid, uuid);
DROP FUNCTION IF EXISTS list_shared_incident_reports_for_recipient(uuid);

DROP TABLE IF EXISTS incident_report_shares;
DROP TABLE IF EXISTS evidence_custody_transfers;
DROP TABLE IF EXISTS incident_reports;
DROP TABLE IF EXISTS incident_entries;
DROP TABLE IF EXISTS incidents;
DROP TABLE IF EXISTS incident_counters;
DROP TABLE IF EXISTS log_entry_subjects;
DROP TABLE IF EXISTS log_entries;

DROP FUNCTION IF EXISTS reject_incident_report_update();

ALTER TABLE attachments
    DROP CONSTRAINT IF EXISTS attachments_collected_by_user_fkey,
    DROP COLUMN IF EXISTS evidence_tag,
    DROP COLUMN IF EXISTS collected_location,
    DROP COLUMN IF EXISTS collected_at,
    DROP COLUMN IF EXISTS collected_by_name,
    DROP COLUMN IF EXISTS collected_by_identity_id,
    DROP COLUMN IF EXISTS collected_by_user_id,
    DROP COLUMN IF EXISTS kind,
    DROP COLUMN IF EXISTS original_filename,
    DROP CONSTRAINT IF EXISTS attachments_tenant_id_id_key;

DELETE FROM activity_feed WHERE category = 'harbor';
ALTER TABLE activity_feed DROP CONSTRAINT activity_feed_category_check;
ALTER TABLE activity_feed
    ADD CONSTRAINT activity_feed_category_check
    CHECK (category IN (
        'applications', 'permits', 'messages', 'payments', 'sales',
        'vessels', 'people', 'email', 'setup', 'system'
    ));
