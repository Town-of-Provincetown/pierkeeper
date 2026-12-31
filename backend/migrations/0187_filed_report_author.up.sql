-- MarkMergeChallengeExecuted sets executed_at to now() in the transaction that moves the reports.
-- The merge removes the challenge when it deletes the second account.
CREATE OR REPLACE FUNCTION reject_incident_report_update() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    account_link CONSTANT text[] := ARRAY['filed_by_user_id', 'filed_by_identity_id'];
BEGIN
    IF to_jsonb(NEW) - account_link = to_jsonb(OLD) - account_link
       AND (NEW.filed_by_user_id IS NULL) = (OLD.filed_by_user_id IS NULL)
       AND EXISTS (
           SELECT 1 FROM identity_merge_challenges c
           WHERE c.secondary_identity_id = OLD.filed_by_identity_id
             AND c.primary_identity_id = NEW.filed_by_identity_id
             AND c.verified_at IS NOT NULL
             AND c.executed_at = transaction_timestamp()
             AND c.xmin = pg_current_xact_id()::xid
       )
       AND (NEW.filed_by_user_id IS NULL OR EXISTS (
           SELECT 1 FROM users u
           WHERE u.tenant_id = NEW.tenant_id AND u.id = NEW.filed_by_user_id
             AND u.identity_id = NEW.filed_by_identity_id
       )) THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'incident reports are immutable once filed'
        USING ERRCODE = '23514', CONSTRAINT = 'incident_reports_immutable';
END;
$$;
