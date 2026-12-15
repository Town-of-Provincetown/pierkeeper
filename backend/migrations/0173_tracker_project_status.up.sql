-- Preserve items, transition times, priority and separate issue state.
ALTER TABLE tracker_items DROP CONSTRAINT tracker_items_status_check;
UPDATE tracker_items SET status = CASE
  WHEN status IN ('refinement', 'refinement_review') THEN 'backlog'
  ELSE 'in_review' END
WHERE status IN ('refinement', 'refinement_review', 'staging_review', 'ready_to_promote');
ALTER TABLE tracker_items ADD CONSTRAINT tracker_items_status_check CHECK (status IN
  ('backlog', 'ready', 'in_progress', 'in_review', 'done', 'will_not_do', 'duplicate'));

ALTER TABLE tracker_item_transitions DROP CONSTRAINT tracker_item_transitions_status_check;
UPDATE tracker_item_transitions SET status = CASE
  WHEN status IN ('refinement', 'refinement_review') THEN 'backlog'
  ELSE 'in_review' END
WHERE status IN ('refinement', 'refinement_review', 'staging_review', 'ready_to_promote');
ALTER TABLE tracker_item_transitions ADD CONSTRAINT tracker_item_transitions_status_check CHECK (status IN
  ('backlog', 'ready', 'in_progress', 'in_review', 'done', 'will_not_do', 'duplicate'));
