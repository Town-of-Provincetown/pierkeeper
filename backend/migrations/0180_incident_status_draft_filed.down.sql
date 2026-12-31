-- Reverse 0180: allow the menu statuses again. The old values are not restored.
ALTER TABLE incidents DROP CONSTRAINT incidents_status_check;
ALTER TABLE incidents ADD CONSTRAINT incidents_status_check CHECK (status IN ('draft', 'open', 'filed', 'closed'));
