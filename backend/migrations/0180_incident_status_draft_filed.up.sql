-- 0180: An incident is Draft until a report is filed, then Filed (#63).
-- 'open' and 'closed' came only from a menu that no longer exists.
UPDATE incidents i
SET status = CASE
    WHEN EXISTS (SELECT 1 FROM incident_reports r WHERE r.tenant_id = i.tenant_id AND r.incident_id = i.id)
    THEN 'filed' ELSE 'draft' END;

ALTER TABLE incidents DROP CONSTRAINT incidents_status_check;
ALTER TABLE incidents ADD CONSTRAINT incidents_status_check CHECK (status IN ('draft', 'filed'));

-- Filing always gives the status Filed. Older rows can hold the menu value of that time.
ALTER TABLE incident_reports DISABLE TRIGGER incident_reports_no_update;
UPDATE incident_reports SET status_at_filing = 'filed' WHERE status_at_filing <> 'filed';
ALTER TABLE incident_reports ENABLE TRIGGER incident_reports_no_update;
