-- 0178: Mooring message photo attachments, private uploader-bound mooring photo drafts,
-- and idempotency keys on mooring_messages (Refs #245; prepares #252).
-- Mirrors vessel_message_photos (0086) and vessel_photo_drafts (0099) with composite
-- tenant-safe FKs and forced row-level security.

-- 1. Allow private message-only photos in mooring_photos without exposing them in the
--    inspection/hardware gallery (inspections.sql filters gallery reads to inspection/hardware).
ALTER TABLE mooring_photos
    DROP CONSTRAINT mooring_photos_kind_check,
    ADD CONSTRAINT mooring_photos_kind_check
        CHECK (kind IN ('inspection', 'hardware', 'message'));

-- 2. Optional idempotency key on mooring_messages so retried sends/replies never duplicate
--    messages, photo promotions, audit rows, feed rows, or outbound emails.
ALTER TABLE mooring_messages
    ADD COLUMN idempotency_key text
        CHECK (idempotency_key IS NULL OR (char_length(trim(idempotency_key)) > 0 AND char_length(idempotency_key) <= 128));

CREATE UNIQUE INDEX idx_mooring_messages_idempotency
    ON mooring_messages (tenant_id, thread_id, author_role, idempotency_key)
    WHERE idempotency_key IS NOT NULL;

-- 3. Join table linking mooring_messages to authorized mooring_photos of the same tenant.
CREATE TABLE mooring_message_photos (
    tenant_id  uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    message_id uuid NOT NULL,
    photo_id   uuid NOT NULL,
    position   integer NOT NULL DEFAULT 0 CHECK (position >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (message_id, photo_id),
    FOREIGN KEY (tenant_id, message_id) REFERENCES mooring_messages (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, photo_id) REFERENCES mooring_photos (tenant_id, id) ON DELETE CASCADE
);

CREATE INDEX idx_mooring_message_photos_tenant
    ON mooring_message_photos (tenant_id);

CREATE INDEX idx_mooring_message_photos_message
    ON mooring_message_photos (tenant_id, message_id, position, photo_id);

CREATE INDEX idx_mooring_message_photos_photo
    ON mooring_message_photos (tenant_id, photo_id);

ALTER TABLE mooring_message_photos ENABLE ROW LEVEL SECURITY;
ALTER TABLE mooring_message_photos FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON mooring_message_photos
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

-- 4. Private, uploader-bound mooring message photo drafts (mirrors 0099_vessel_photo_drafts).
--    Uncommitted drafts never join gallery or thread reads; promoted atomically into
--    mooring_photos (kind = 'message') + mooring_message_photos only on message send success.
CREATE TABLE mooring_photo_drafts (
    id                   uuid PRIMARY KEY,
    tenant_id            uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    mooring_id           uuid NOT NULL,
    uploader_identity_id uuid NOT NULL REFERENCES identities(id) ON DELETE CASCADE,
    uploader_user_id     uuid,
    source               text NOT NULL CHECK (source IN ('holder', 'staff')),
    storage_key          text NOT NULL DEFAULT '' CHECK (storage_key = '' OR storage_key LIKE 'mooring-photo-drafts/%'),
    thumb_storage_key    text NOT NULL DEFAULT '' CHECK (thumb_storage_key = '' OR thumb_storage_key LIKE 'mooring-photo-drafts/%'),
    content_hash         text NOT NULL DEFAULT '',
    content_type         text NOT NULL DEFAULT '',
    size_bytes           bigint NOT NULL DEFAULT 0 CHECK (size_bytes >= 0 AND size_bytes <= 20971520),
    width                integer NOT NULL DEFAULT 0 CHECK (width >= 0),
    height               integer NOT NULL DEFAULT 0 CHECK (height >= 0),
    ready_at             timestamptz,
    cancelled_at         timestamptz,
    committed_at         timestamptz,
    expires_at           timestamptz NOT NULL DEFAULT (now() + interval '24 hours'),
    created_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, mooring_id) REFERENCES moorings (tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (tenant_id, uploader_user_id) REFERENCES users (tenant_id, id) ON DELETE SET NULL (uploader_user_id),
    CHECK (ready_at IS NULL OR (length(content_hash) = 64 AND size_bytes > 0 AND width > 0 AND height > 0 AND storage_key <> '' AND thumb_storage_key <> ''))
);

CREATE INDEX idx_mooring_photo_drafts_uploader
    ON mooring_photo_drafts (tenant_id, uploader_identity_id, expires_at)
    WHERE committed_at IS NULL;

CREATE INDEX idx_mooring_photo_drafts_expiry
    ON mooring_photo_drafts (tenant_id, expires_at)
    WHERE committed_at IS NULL;

ALTER TABLE mooring_photo_drafts ENABLE ROW LEVEL SECURITY;
ALTER TABLE mooring_photo_drafts FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON mooring_photo_drafts
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

GRANT SELECT, INSERT, UPDATE, DELETE ON mooring_message_photos TO harbor_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON mooring_photo_drafts TO harbor_app;
