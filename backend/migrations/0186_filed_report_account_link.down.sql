CREATE OR REPLACE FUNCTION reject_incident_report_update() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'incident reports are immutable once filed'
        USING ERRCODE = '23514', CONSTRAINT = 'incident_reports_immutable';
END;
$$;
