-- Reverse 0181. The rows of old edits are not restored. The audit log has them.
UPDATE activity_feed SET category = 'harbor' WHERE category = 'incidents';
ALTER TABLE activity_feed DROP CONSTRAINT activity_feed_category_check;
ALTER TABLE activity_feed ADD CONSTRAINT activity_feed_category_check
    CHECK (category IN ('applications', 'permits', 'messages', 'payments', 'sales', 'vessels', 'people', 'email', 'setup', 'system', 'harbor'));
DROP INDEX idx_activity_feed_log_entry;
ALTER TABLE activity_feed DROP COLUMN log_entry_id;
ALTER TABLE log_entries DROP CONSTRAINT log_entries_entry_type_check;
UPDATE log_entries SET entry_type = 'observation' WHERE entry_type = 'customer';
ALTER TABLE log_entries ADD CONSTRAINT log_entries_entry_type_check
    CHECK (entry_type IN ('observation', 'patrol', 'assist', 'enforcement', 'maintenance', 'other'));
