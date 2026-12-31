CREATE OR REPLACE FUNCTION reject_incident_report_update() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    account_link CONSTANT text[] := ARRAY['filed_by_user_id', 'filed_by_identity_id'];
BEGIN
    IF to_jsonb(NEW) - account_link = to_jsonb(OLD) - account_link
       AND (NEW.filed_by_user_id IS NULL) = (OLD.filed_by_user_id IS NULL)
       AND (NEW.filed_by_identity_id IS NULL) = (OLD.filed_by_identity_id IS NULL) THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'incident reports are immutable once filed'
        USING ERRCODE = '23514', CONSTRAINT = 'incident_reports_immutable';
END;
$$;
