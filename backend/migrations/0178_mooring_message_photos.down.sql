DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM mooring_photo_drafts WHERE committed_at IS NULL) THEN
        RAISE EXCEPTION '0178 down: unpublished mooring photo drafts remain; discard or expire them before rollback';
    END IF;
    IF EXISTS (SELECT 1 FROM mooring_photos WHERE kind = 'message') THEN
        RAISE EXCEPTION '0178 down: mooring_photos contains message photos; remove them before rollback';
    END IF;
END $$;

DROP TABLE mooring_photo_drafts;
DROP TABLE mooring_message_photos;

DROP INDEX idx_mooring_messages_idempotency;
ALTER TABLE mooring_messages
    DROP COLUMN idempotency_key;

ALTER TABLE mooring_photos
    DROP CONSTRAINT mooring_photos_kind_check,
    ADD CONSTRAINT mooring_photos_kind_check
        CHECK (kind IN ('inspection', 'hardware'));
