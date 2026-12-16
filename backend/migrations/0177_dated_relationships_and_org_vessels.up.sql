-- 0177: Dated tenant-scoped relationships, overlap guard, and organization vessel/insurance links (#188, GH151-P02).

-- 1. Tenant-scoped dated relationships (rls=true, FORCE).
-- Stores links between people (users.id), organizations (organization_town_records.id),
-- vessels (vessels.id via tenant_vessel_usage), and moorings (moorings.id).
-- Authority is strictly 'manager' or 'associate' (never 'owner'); descriptive context stays separate.
-- Grants zero login credentials and zero staff roles.
CREATE TABLE relationships (
    id                      uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id               uuid        NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    subject_kind            text        NOT NULL,
    subject_id              uuid        NOT NULL,
    object_kind             text        NOT NULL,
    object_id               uuid        NOT NULL,
    role                    text        NOT NULL,
    context_kind            text        NOT NULL DEFAULT '',
    notes                   text        NOT NULL DEFAULT '',
    start_at                timestamptz NOT NULL DEFAULT now(),
    end_at                  timestamptz,
    source_kind             text        NOT NULL DEFAULT 'staff_entry',
    source_ref              text,
    recorded_by_identity_id uuid        REFERENCES identities(id) ON DELETE SET NULL,
    recorded_by_user_id     uuid,
    recorded_at             timestamptz NOT NULL DEFAULT now(),
    ended_by_identity_id    uuid        REFERENCES identities(id) ON DELETE SET NULL,
    ended_by_user_id        uuid,
    ended_recorded_at       timestamptz,
    updated_at              timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, recorded_by_user_id)
        REFERENCES users (tenant_id, id) ON DELETE SET NULL (recorded_by_user_id),
    FOREIGN KEY (tenant_id, ended_by_user_id)
        REFERENCES users (tenant_id, id) ON DELETE SET NULL (ended_by_user_id),
    CONSTRAINT relationships_subject_kind_check
        CHECK (subject_kind IN ('person', 'organization', 'vessel', 'mooring')),
    CONSTRAINT relationships_object_kind_check
        CHECK (object_kind IN ('person', 'organization', 'vessel', 'mooring')),
    CONSTRAINT relationships_no_self_link_check
        CHECK (NOT (subject_kind = object_kind AND subject_id = object_id)),
    CONSTRAINT relationships_role_check
        CHECK (role IN ('manager', 'associate')),
    CONSTRAINT relationships_context_kind_check
        CHECK (context_kind IN ('', 'emergency', 'household', 'agent', 'crew', 'servicer', 'captain', 'billing', 'other')),
    CONSTRAINT relationships_notes_length_check
        CHECK (char_length(notes) <= 500),
    CONSTRAINT relationships_dates_check
        CHECK (end_at IS NULL OR end_at >= start_at),
    CONSTRAINT relationships_source_kind_check
        CHECK (source_kind IN ('staff_entry', 'application', 'document_evidence', 'import_migration', 'self_service')),
    CONSTRAINT relationships_ended_audit_check
        CHECK (ended_recorded_at IS NULL OR end_at IS NOT NULL),
    CONSTRAINT relationships_ended_actor_check
        CHECK (ended_recorded_at IS NOT NULL OR (ended_by_user_id IS NULL AND ended_by_identity_id IS NULL))
);

CREATE UNIQUE INDEX idx_relationships_active_tuple
    ON relationships (tenant_id, subject_kind, subject_id, object_kind, object_id, role)
    WHERE end_at IS NULL;

CREATE INDEX idx_relationships_subject
    ON relationships (tenant_id, subject_kind, subject_id, end_at, start_at);

CREATE INDEX idx_relationships_object
    ON relationships (tenant_id, object_kind, object_id, end_at, start_at);

CREATE INDEX idx_relationships_tuple_window
    ON relationships (tenant_id, subject_kind, subject_id, object_kind, object_id, role, start_at, end_at);

-- Reject overlapping half-open [start_at, end_at) intervals for the same tuple and role,
-- while allowing seamless boundary handoffs (prev.end_at = next.start_at).
-- Acquires a transaction-scoped advisory lock per tuple so concurrent inserts serialize safely.
CREATE FUNCTION enforce_relationships_no_overlap() RETURNS trigger
LANGUAGE plpgsql
SET search_path = public, pg_temp
AS $$
BEGIN
    IF (NEW.end_at IS NOT NULL AND NEW.end_at < NEW.start_at)
       OR (NEW.subject_kind = NEW.object_kind AND NEW.subject_id = NEW.object_id) THEN
        RETURN NEW;
    END IF;

    PERFORM pg_advisory_xact_lock(
        hashtextextended(
            'relationships:' ||
            NEW.tenant_id::text || ':' ||
            NEW.subject_kind || ':' ||
            NEW.subject_id::text || ':' ||
            NEW.object_kind || ':' ||
            NEW.object_id::text || ':' ||
            NEW.role,
            0
        )
    );

    IF EXISTS (
        SELECT 1
        FROM relationships r
        WHERE r.tenant_id = NEW.tenant_id
          AND r.subject_kind = NEW.subject_kind
          AND r.subject_id = NEW.subject_id
          AND r.object_kind = NEW.object_kind
          AND r.object_id = NEW.object_id
          AND r.role = NEW.role
          AND r.id IS DISTINCT FROM NEW.id
          AND NOT (NEW.end_at IS NULL AND r.end_at IS NULL)
          AND (NEW.end_at IS NULL OR r.start_at < NEW.end_at)
          AND (r.end_at IS NULL OR NEW.start_at < r.end_at)
    ) THEN
        RAISE EXCEPTION 'relationship interval overlaps an existing relationship for the same tuple and role'
            USING ERRCODE = 'exclusion_violation', CONSTRAINT = 'relationships_no_overlapping_intervals';
    END IF;

    RETURN NEW;
END;
$$;

REVOKE ALL ON FUNCTION enforce_relationships_no_overlap() FROM PUBLIC;

CREATE TRIGGER relationships_no_overlap
    BEFORE INSERT OR UPDATE OF tenant_id, subject_kind, subject_id, object_kind, object_id, role, start_at, end_at
    ON relationships
    FOR EACH ROW EXECUTE FUNCTION enforce_relationships_no_overlap();

ALTER TABLE relationships ENABLE ROW LEVEL SECURITY;
ALTER TABLE relationships FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON relationships
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

-- 2. Deferred #168 columns: organization vessel holders (ADR section 3.4).
ALTER TABLE vessels
    ADD COLUMN owner_organization_id uuid REFERENCES organizations(id) ON DELETE SET NULL;

ALTER TABLE vessels
    ADD CONSTRAINT vessels_single_owner_holder_check
        CHECK (NOT (identity_id IS NOT NULL AND owner_organization_id IS NOT NULL));

ALTER TABLE vessels
    DROP CONSTRAINT vessels_unknown_owner_no_insurance;

ALTER TABLE vessels
    ADD CONSTRAINT vessels_unknown_owner_no_insurance
        CHECK ((identity_id IS NOT NULL OR owner_organization_id IS NOT NULL) OR insurance_policy_id IS NULL);

CREATE INDEX idx_vessels_owner_organization
    ON vessels (owner_organization_id)
    WHERE owner_organization_id IS NOT NULL;

-- 3. Deferred #168 columns: organization-held insurance policies (ADR section 3.4).
ALTER TABLE insurance_policies
    ADD COLUMN owner_organization_id uuid REFERENCES organizations(id) ON DELETE RESTRICT;

ALTER TABLE insurance_policies
    ALTER COLUMN identity_id DROP NOT NULL;

ALTER TABLE insurance_policies
    ADD CONSTRAINT insurance_policies_holder_xor_check
        CHECK (
            (identity_id IS NOT NULL AND owner_organization_id IS NULL)
            OR (identity_id IS NULL AND owner_organization_id IS NOT NULL)
        );

CREATE INDEX idx_insurance_policies_owner_organization
    ON insurance_policies (owner_organization_id)
    WHERE owner_organization_id IS NOT NULL;
