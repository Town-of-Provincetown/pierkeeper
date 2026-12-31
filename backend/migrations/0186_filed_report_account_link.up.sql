-- 0186: A filed report follows the person who filed it when that person merges two accounts.
--
-- The account that filed a report can move to another account. It cannot become empty, so the
-- deletion of an account cannot remove it. Every other column stays as it was on the day, also a
-- column that a later migration adds. The report keeps the name of the person in filed_by_name.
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
