-- Reverse 0179: drop mooring tackle idempotency, ownership, placement, revision, and item tables.
DROP TABLE IF EXISTS mooring_tackle_idempotency_keys;
DROP TABLE IF EXISTS mooring_tackle_ownerships;
DROP TABLE IF EXISTS mooring_tackle_placements;
DROP TABLE IF EXISTS mooring_tackle_revisions;
DROP TABLE IF EXISTS mooring_tackle_items;
