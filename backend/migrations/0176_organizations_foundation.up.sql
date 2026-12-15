-- 0176: Global organizations, tenant-scoped organization town records, and email-less admin guards (#168, GH151-P01).

-- 1. Global organizations (rls=false). Holds shared legal and contact facts only; zero credentials.
CREATE TABLE organizations (
    id                     uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    legal_name             text        NOT NULL CHECK (length(trim(legal_name)) > 0),
    normalized_name        text        NOT NULL CHECK (length(trim(normalized_name)) > 0),
    state                  text        NOT NULL DEFAULT '' CHECK (state = '' OR state ~ '^[A-Z]{2}$'),
    registration_number    text        NOT NULL DEFAULT '',
    entity_kind            text        NOT NULL CHECK (entity_kind IN ('corporation', 'llc', 'nonprofit', 'trust', 'municipal', 'other')),
    mailing_address        jsonb       NOT NULL DEFAULT '{}'::jsonb,
    phone                  text        CHECK (phone IS NULL OR phone ~ '^\+[1-9][0-9]{7,14}$'),
    contact_email          text        CHECK (contact_email IS NULL OR (contact_email = lower(trim(contact_email)) AND length(contact_email) > 0)),
    status                 text        NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'deactivated')),
    source_kind            text        NOT NULL DEFAULT 'staff_entry' CHECK (source_kind IN ('staff_entry', 'application', 'document_evidence', 'import_migration', 'self_service')),
    source_ref             text,
    created_by_identity_id uuid        REFERENCES identities(id) ON DELETE SET NULL,
    created_at             timestamptz NOT NULL DEFAULT now(),
    updated_at             timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX idx_organizations_active_name_state
    ON organizations (normalized_name, state)
    WHERE state <> '' AND status = 'active';

CREATE UNIQUE INDEX idx_organizations_active_state_reg
    ON organizations (state, lower(registration_number))
    WHERE state <> '' AND registration_number <> '' AND status = 'active';

CREATE INDEX idx_organizations_lookup
    ON organizations (normalized_name, state);

-- 2. Town-scoped organization records (rls=true, FORCE). Zero staff role or permissions columns.
CREATE TABLE organization_town_records (
    id                     uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              uuid        NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    organization_id        uuid        NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    local_display_name     text        CHECK (local_display_name IS NULL OR length(trim(local_display_name)) > 0),
    status                 text        NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'deactivated')),
    account_allowed        boolean     NOT NULL DEFAULT false,
    account_limit_cents    integer     CHECK (account_limit_cents IS NULL OR account_limit_cents >= 0),
    source_kind            text        NOT NULL DEFAULT 'staff_entry' CHECK (source_kind IN ('staff_entry', 'application', 'document_evidence', 'import_migration', 'self_service')),
    source_ref             text,
    created_by_identity_id uuid        REFERENCES identities(id) ON DELETE SET NULL,
    created_by_user_id     uuid,
    created_at             timestamptz NOT NULL DEFAULT now(),
    updated_at             timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, organization_id),
    FOREIGN KEY (tenant_id, created_by_user_id)
        REFERENCES users (tenant_id, id) ON DELETE SET NULL (created_by_user_id)
);

CREATE INDEX idx_organization_town_records_org
    ON organization_town_records (organization_id);

ALTER TABLE organization_town_records ENABLE ROW LEVEL SECURITY;
ALTER TABLE organization_town_records FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON organization_town_records
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

-- 3. Database guard: an identity without a row in identity_emails cannot hold users.role = 'admin'.
-- DEFERRABLE INITIALLY DEFERRED lets single-statement writable CTEs and multi-statement
-- transactions insert identity_emails alongside users while rejecting any committed email-less admin.
CREATE FUNCTION enforce_admin_requires_email() RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = public, pg_temp
AS $$
DECLARE
    cur_identity_id uuid;
BEGIN
    SELECT identity_id INTO cur_identity_id
    FROM users
    WHERE id = NEW.id AND role = 'admin';

    IF FOUND AND NOT EXISTS (
        SELECT 1 FROM identity_emails WHERE identity_id = cur_identity_id
    ) THEN
        RAISE EXCEPTION 'admin role requires an email address in identity_emails'
            USING ERRCODE = 'check_violation', CONSTRAINT = 'users_admin_requires_email';
    END IF;
    RETURN NULL;
END;
$$;

REVOKE ALL ON FUNCTION enforce_admin_requires_email() FROM PUBLIC;

CREATE CONSTRAINT TRIGGER users_admin_requires_email
    AFTER INSERT OR UPDATE OF role, identity_id ON users
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION enforce_admin_requires_email();

-- Guard deleting or reassigning the last email of an identity that holds an admin membership in any town.
-- SECURITY DEFINER lets the trigger inspect users across all towns despite FORCE ROW LEVEL SECURITY.
-- DEFERRABLE INITIALLY DEFERRED lets account merge move emails and users in one transaction.
CREATE FUNCTION prevent_removing_last_admin_email() RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = public, pg_temp
AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND NEW.identity_id = OLD.identity_id THEN
        RETURN NULL;
    END IF;
    IF EXISTS (SELECT 1 FROM users WHERE identity_id = OLD.identity_id AND role = 'admin')
       AND NOT EXISTS (SELECT 1 FROM identity_emails WHERE identity_id = OLD.identity_id) THEN
        RAISE EXCEPTION 'cannot remove the last email address of an admin identity'
            USING ERRCODE = 'check_violation', CONSTRAINT = 'identity_emails_admin_requires_email';
    END IF;
    RETURN NULL;
END;
$$;

REVOKE ALL ON FUNCTION prevent_removing_last_admin_email() FROM PUBLIC;

CREATE CONSTRAINT TRIGGER identity_emails_admin_requires_email
    AFTER DELETE OR UPDATE OF identity_id ON identity_emails
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION prevent_removing_last_admin_email();
