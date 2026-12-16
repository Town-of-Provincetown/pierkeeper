-- Global organizations (rls=false) and tenant-scoped organization town records (rls=true, FORCE).
-- Tenant-scoped queries and SearchGlobalOrganizations MUST run inside WithTenantTx (#168).

-- name: CreateOrganization :one
INSERT INTO organizations (
    legal_name, normalized_name, state, registration_number, entity_kind,
    mailing_address, phone, contact_email, status, source_kind, source_ref, created_by_identity_id
)
VALUES (
    sqlc.arg(legal_name),
    sqlc.arg(normalized_name),
    sqlc.arg(state),
    sqlc.arg(registration_number),
    sqlc.arg(entity_kind),
    COALESCE(sqlc.narg(mailing_address)::jsonb, '{}'::jsonb),
    sqlc.narg(phone),
    sqlc.narg(contact_email),
    COALESCE(NULLIF(sqlc.arg(status)::text, ''), 'active'),
    sqlc.arg(source_kind),
    sqlc.narg(source_ref),
    sqlc.narg(created_by_identity_id)
)
RETURNING id, legal_name, normalized_name, state, registration_number, entity_kind,
          mailing_address, phone, contact_email, status, source_kind, source_ref,
          created_by_identity_id, created_at, updated_at;

-- name: GetOrganizationByID :one
SELECT id, legal_name, normalized_name, state, registration_number, entity_kind,
       mailing_address, phone, contact_email, status, source_kind, source_ref,
       created_by_identity_id, created_at, updated_at
FROM organizations
WHERE id = $1;

-- name: GetOrganizationByNormalizedNameAndState :one
SELECT id, legal_name, normalized_name, state, registration_number, entity_kind,
       mailing_address, phone, contact_email, status, source_kind, source_ref,
       created_by_identity_id, created_at, updated_at
FROM organizations
WHERE normalized_name = sqlc.arg(normalized_name)
  AND state = sqlc.arg(state)
  AND state <> ''
  AND status = 'active';

-- name: GetOrganizationByRegistrationNumber :one
SELECT id, legal_name, normalized_name, state, registration_number, entity_kind,
       mailing_address, phone, contact_email, status, source_kind, source_ref,
       created_by_identity_id, created_at, updated_at
FROM organizations
WHERE state = sqlc.arg(state)
  AND lower(registration_number) = lower(sqlc.arg(registration_number))
  AND state <> ''
  AND registration_number <> ''
  AND status = 'active';

-- name: SearchGlobalOrganizations :many
-- Cross-town organization lookup inside WithTenantTx (#158 d2: opt_b, #168).
-- Returns only allowed global fields plus already_in_this_town and local_record_id for the
-- caller's town; never exposes contact_email, phone, mailing_address, or other towns' data.
SELECT
    o.id,
    o.legal_name,
    o.state,
    o.entity_kind,
    o.registration_number,
    (otr.id IS NOT NULL)::boolean AS already_in_this_town,
    otr.id AS local_record_id
FROM organizations o
LEFT JOIN organization_town_records otr ON otr.organization_id = o.id
WHERE o.status = 'active'
  AND (sqlc.arg('name_pattern')::text = '' OR o.normalized_name LIKE sqlc.arg('name_pattern')::text ESCAPE '\')
  AND (sqlc.arg('state')::text = '' OR o.state = sqlc.arg('state')::text)
  AND (sqlc.arg('registration_number')::text = '' OR lower(o.registration_number) = lower(sqlc.arg('registration_number')::text))
ORDER BY o.normalized_name ASC, o.state ASC, o.id ASC
LIMIT sqlc.arg('limit_rows')::int;

-- name: ListActiveOrganizationsByNormalizedName :many
-- Exact normalized_name match inside WithTenantTx for nameless-state duplicate warnings (#226).
-- Returns only allowed global lookup fields plus already_in_this_town and local_record_id.
SELECT
    o.id,
    o.legal_name,
    o.state,
    o.entity_kind,
    o.registration_number,
    (otr.id IS NOT NULL)::boolean AS already_in_this_town,
    otr.id AS local_record_id
FROM organizations o
LEFT JOIN organization_town_records otr ON otr.organization_id = o.id
WHERE o.status = 'active'
  AND o.normalized_name = sqlc.arg('normalized_name')::text
ORDER BY o.state ASC, o.id ASC
LIMIT sqlc.arg('limit_rows')::int;

-- name: OrgSavepoint :exec
SAVEPOINT org_write;

-- name: OrgRollbackToSavepoint :exec
ROLLBACK TO SAVEPOINT org_write;

-- name: OrgReleaseSavepoint :exec
RELEASE SAVEPOINT org_write;

-- name: CreateOrganizationTownRecord :one
INSERT INTO organization_town_records (
    tenant_id, organization_id, local_display_name, status,
    account_allowed, account_limit_cents, source_kind, source_ref,
    created_by_identity_id, created_by_user_id
)
VALUES (
    sqlc.arg(tenant_id),
    sqlc.arg(organization_id),
    sqlc.narg(local_display_name),
    COALESCE(NULLIF(sqlc.arg(status)::text, ''), 'active'),
    sqlc.arg(account_allowed),
    sqlc.narg(account_limit_cents),
    sqlc.arg(source_kind),
    sqlc.narg(source_ref),
    sqlc.narg(created_by_identity_id),
    sqlc.narg(created_by_user_id)
)
RETURNING id, tenant_id, organization_id, local_display_name, status,
          account_allowed, account_limit_cents, source_kind, source_ref,
          created_by_identity_id, created_by_user_id, created_at, updated_at;

-- name: GetOrganizationTownRecordByID :one
SELECT
    otr.id,
    otr.tenant_id,
    otr.organization_id,
    otr.local_display_name,
    otr.status,
    otr.account_allowed,
    otr.account_limit_cents,
    otr.source_kind,
    otr.source_ref,
    otr.created_by_identity_id,
    otr.created_by_user_id,
    otr.created_at,
    otr.updated_at,
    o.legal_name,
    o.normalized_name,
    o.state,
    o.registration_number,
    o.entity_kind,
    o.mailing_address,
    o.phone,
    o.contact_email,
    o.status AS organization_status
FROM organization_town_records otr
JOIN organizations o ON o.id = otr.organization_id
WHERE otr.id = $1;

-- name: GetOrganizationTownRecordByOrganizationID :one
SELECT id, tenant_id, organization_id, local_display_name, status,
       account_allowed, account_limit_cents, source_kind, source_ref,
       created_by_identity_id, created_by_user_id, created_at, updated_at
FROM organization_town_records
WHERE organization_id = $1;

-- name: ListOrganizationTownRecords :many
SELECT
    otr.id,
    otr.tenant_id,
    otr.organization_id,
    otr.local_display_name,
    otr.status,
    otr.account_allowed,
    otr.account_limit_cents,
    otr.source_kind,
    otr.source_ref,
    otr.created_by_identity_id,
    otr.created_by_user_id,
    otr.created_at,
    otr.updated_at,
    o.legal_name,
    o.normalized_name,
    o.state,
    o.registration_number,
    o.entity_kind,
    o.mailing_address,
    o.phone,
    o.contact_email,
    o.status AS organization_status
FROM organization_town_records otr
JOIN organizations o ON o.id = otr.organization_id
ORDER BY lower(COALESCE(otr.local_display_name, o.legal_name)) ASC, otr.id ASC;

-- name: UpdateOrganizationTownRecord :one
UPDATE organization_town_records
SET
    local_display_name = sqlc.narg(local_display_name),
    status = sqlc.arg(status),
    account_allowed = sqlc.arg(account_allowed),
    account_limit_cents = sqlc.narg(account_limit_cents),
    updated_at = now()
WHERE id = sqlc.arg(id)
RETURNING id, tenant_id, organization_id, local_display_name, status,
          account_allowed, account_limit_cents, source_kind, source_ref,
          created_by_identity_id, created_by_user_id, created_at, updated_at;
