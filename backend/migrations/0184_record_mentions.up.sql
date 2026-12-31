-- 0184: The people and vessels that staff link with "@" in a staff text (#63).
--
-- A text keeps the plain name, such as "@Sea Breeze MS1234". This table keeps which record that
-- name means in the municipality, so the page can show the name as a link in any staff text. The
-- name stays here after the record gets a new name, so an old text still opens the record.
CREATE TABLE record_mentions (
    tenant_id    uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name         text NOT NULL CHECK (name = btrim(name) AND char_length(name) BETWEEN 1 AND 300),
    subject_kind text NOT NULL CHECK (subject_kind IN ('person', 'vessel')),
    subject_id   uuid NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, name, subject_kind, subject_id)
);

ALTER TABLE record_mentions ENABLE ROW LEVEL SECURITY;
ALTER TABLE record_mentions FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON record_mentions
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

GRANT SELECT, INSERT, UPDATE, DELETE ON record_mentions TO harbor_app;
