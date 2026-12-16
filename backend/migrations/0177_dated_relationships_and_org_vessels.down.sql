-- Refuse rollback while organization-owned vessels or organization-held policies exist.
-- Never delete records or invent owners during rollback.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM vessels WHERE owner_organization_id IS NOT NULL) THEN
        RAISE EXCEPTION '0177 down: organization-owned vessels exist; reassign or clear owner_organization_id first';
    END IF;
    IF EXISTS (SELECT 1 FROM insurance_policies WHERE identity_id IS NULL OR owner_organization_id IS NOT NULL) THEN
        RAISE EXCEPTION '0177 down: organization-held insurance policies exist; reassign or remove them first';
    END IF;
END $$;

DROP INDEX IF EXISTS idx_insurance_policies_owner_organization;
ALTER TABLE insurance_policies DROP CONSTRAINT IF EXISTS insurance_policies_holder_xor_check;
ALTER TABLE insurance_policies ALTER COLUMN identity_id SET NOT NULL;
ALTER TABLE insurance_policies DROP COLUMN IF EXISTS owner_organization_id;

DROP INDEX IF EXISTS idx_vessels_owner_organization;
ALTER TABLE vessels DROP CONSTRAINT IF EXISTS vessels_unknown_owner_no_insurance;
ALTER TABLE vessels ADD CONSTRAINT vessels_unknown_owner_no_insurance
    CHECK (identity_id IS NOT NULL OR insurance_policy_id IS NULL);
ALTER TABLE vessels DROP CONSTRAINT IF EXISTS vessels_single_owner_holder_check;
ALTER TABLE vessels DROP COLUMN IF EXISTS owner_organization_id;

DROP TRIGGER IF EXISTS relationships_no_overlap ON relationships;
DROP FUNCTION IF EXISTS enforce_relationships_no_overlap();
DROP TABLE IF EXISTS relationships;
