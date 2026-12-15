-- Preserve items, transition times, priority and separate issue state.
ALTER TABLE tracker_items DROP CONSTRAINT tracker_items_status_check;
UPDATE tracker_items SET status = 'staging_review' WHERE status = 'in_review';
ALTER TABLE tracker_items ADD CONSTRAINT tracker_items_status_check CHECK (status IN
  ('backlog', 'refinement', 'refinement_review', 'ready', 'in_progress', 'staging_review', 'ready_to_promote', 'done', 'will_not_do', 'duplicate'));

ALTER TABLE tracker_item_transitions DROP CONSTRAINT tracker_item_transitions_status_check;
UPDATE tracker_item_transitions SET status = 'staging_review' WHERE status = 'in_review';
ALTER TABLE tracker_item_transitions ADD CONSTRAINT tracker_item_transitions_status_check CHECK (status IN
  ('backlog', 'refinement', 'refinement_review', 'ready', 'in_progress', 'staging_review', 'ready_to_promote', 'done', 'will_not_do', 'duplicate'));
