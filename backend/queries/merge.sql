-- Account merge challenges, inspection helpers, and atomic merge transfer queries (#55).
-- Global queries run in the merge transaction without tenant RLS; tenant-scoped queries run
-- after setting app.current_tenant_id via SetFeedTenant (or WithTenantTx).

-- ---------- challenge lifecycle ----------

-- name: CountRecentMergeChallenges :one
SELECT count(*)::int
FROM identity_merge_challenges
WHERE primary_identity_id = $1 AND created_at > $2;

-- name: CreateMergeChallenge :one
INSERT INTO identity_merge_challenges (
    primary_identity_id, secondary_identity_id, channel, destination,
    code_hash, challenge_token_hash, expires_at
)
VALUES ($1, sqlc.narg(secondary_identity_id), $2, $3, $4, $5, $6)
RETURNING id, created_at;

-- name: GetMergeChallengeByTokenHash :one
SELECT id, primary_identity_id, secondary_identity_id, channel, destination,
       code_hash, attempts, expires_at, verified_at, executed_at
FROM identity_merge_challenges
WHERE challenge_token_hash = $1 AND primary_identity_id = $2;

-- name: IncrementMergeChallengeAttempts :exec
UPDATE identity_merge_challenges
SET attempts = attempts + 1
WHERE id = $1;

-- name: MarkMergeChallengeVerified :execrows
UPDATE identity_merge_challenges
SET verified_at = now(), merge_token_hash = $2, expires_at = $3
WHERE id = $1 AND verified_at IS NULL AND executed_at IS NULL;

-- name: GetMergeChallengeByMergeTokenHash :one
SELECT id, primary_identity_id, secondary_identity_id, channel, destination,
       expires_at, verified_at, executed_at
FROM identity_merge_challenges
WHERE merge_token_hash = $1 AND primary_identity_id = $2;

-- name: LockMergeChallengeForExecute :one
SELECT id, channel, destination, expires_at, verified_at, executed_at
FROM identity_merge_challenges
WHERE id = $1
FOR UPDATE;

-- name: MarkMergeChallengeExecuted :exec
UPDATE identity_merge_challenges
SET executed_at = now()
WHERE id = $1;

-- ---------- identity & inspection helpers ----------

-- name: ListActiveIdentitiesByPhone :many
SELECT id, COALESCE(phone, '')::text AS phone, is_platform_admin, status
FROM identities
WHERE phone = $1 AND id <> $2 AND status = 'active' AND NOT is_platform_admin;

-- name: GetIdentityForMerge :one
SELECT i.id, COALESCE(ie.email, '')::text AS primary_email,
       COALESCE(i.phone, '')::text AS phone,
       i.display_name, i.profile_values, i.status, i.is_platform_admin
FROM identities i
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE i.id = $1;

-- name: LockIdentitiesForMerge :many
SELECT i.id, COALESCE(ie.email, '')::text AS primary_email,
       COALESCE(i.phone, '')::text AS phone,
       i.display_name, i.profile_values, i.status, i.is_platform_admin
FROM identities i
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE i.id IN ($1, $2)
ORDER BY i.id
FOR UPDATE OF i;

-- name: UpdateIdentityMergedProfile :exec
UPDATE identities
SET display_name = sqlc.narg(display_name),
    phone = sqlc.narg(phone),
    profile_values = sqlc.arg(profile_values)
WHERE id = $1;

-- name: ListAllTenantIDs :many
SELECT id FROM tenants ORDER BY id;

-- name: ListProfileFieldsForMerge :many
SELECT field_key, label, field_type
FROM profile_fields
ORDER BY position;

-- name: GetDocumentFilenamesByIDs :many
SELECT id, original_filename
FROM documents
WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- name: CountVesselsByIdentity :one
SELECT count(*)::int
FROM vessels
WHERE identity_id = $1 AND removed_at IS NULL;

-- name: CountApplicationsByUser :one
SELECT count(*)::int
FROM permit_applications
WHERE user_id = $1;

-- name: CountPermitsByHolder :one
SELECT count(*)::int
FROM permits
WHERE holder_user_id = $1;

-- ---------- email transfer (step 5) ----------

-- name: VerifyIdentityEmailByAddress :exec
UPDATE identity_emails
SET verified_at = COALESCE(verified_at, now())
WHERE identity_id = $1 AND email = lower($2);

-- name: IdentityHasPrimaryEmail :one
SELECT EXISTS (
    SELECT 1 FROM identity_emails WHERE identity_id = $1 AND is_primary
)::boolean;

-- name: DeleteUnverifiedIdentityEmails :exec
DELETE FROM identity_emails
WHERE identity_id = $1 AND verified_at IS NULL;

-- name: MoveIdentityEmailsAsAliases :exec
UPDATE identity_emails
SET identity_id = $2, is_primary = false
WHERE identity_id = $1;

-- name: MoveIdentityEmailsKeepPrimary :exec
UPDATE identity_emails
SET identity_id = $2
WHERE identity_id = $1;

-- ---------- global transfers (step 6 & step 9) ----------

-- name: MergeMoveVessels :execrows
UPDATE vessels SET identity_id = $2 WHERE identity_id = $1;

-- name: MergeMoveInsurancePolicies :exec
UPDATE insurance_policies SET identity_id = $2 WHERE identity_id = $1;

-- name: MergeMoveDocuments :exec
UPDATE documents SET identity_id = $2 WHERE identity_id = $1;

-- name: MergeMoveInsuranceExtractions :exec
UPDATE insurance_extractions SET identity_id = $2 WHERE identity_id = $1;

-- name: MergeMoveVesselPhotosByIdentity :exec
UPDATE vessel_photos SET uploader_identity_id = $2 WHERE uploader_identity_id = $1;

-- name: MergeMoveTrackerEmailOptOut :exec
UPDATE tracker_email_opt_outs t
SET identity_id = sqlc.arg(primary_identity_id)
WHERE t.identity_id = sqlc.arg(secondary_identity_id)
  AND NOT EXISTS (
      SELECT 1 FROM tracker_email_opt_outs p WHERE p.identity_id = sqlc.arg(primary_identity_id)
  );

-- name: MergeDeleteSecondaryTrackerEmailOptOut :exec
DELETE FROM tracker_email_opt_outs WHERE identity_id = $1;

-- name: MergeMoveGlobalIdentityRefs :exec
UPDATE tracker_api_keys SET created_by_identity_id = $2 WHERE created_by_identity_id = $1;

-- name: MergeMovePlatformAuditLog :exec
UPDATE platform_audit_log SET actor_admin_id = $2 WHERE actor_admin_id = $1;

-- name: MergeMoveTrackerAttachments :exec
UPDATE tracker_attachments SET uploader_identity_id = $2 WHERE uploader_identity_id = $1;

-- name: MergeMoveTrackerComments :exec
UPDATE tracker_comments SET author_identity_id = $2 WHERE author_identity_id = $1;

-- name: MergeMoveTrackerUnsubscribeTokens :exec
UPDATE tracker_email_unsubscribe_tokens SET identity_id = $2 WHERE identity_id = $1;

-- name: MergeMoveTrackerItemEvents :exec
UPDATE tracker_item_events SET actor_identity_id = $2 WHERE actor_identity_id = $1;

-- name: MergeMoveTrackerItems :exec
UPDATE tracker_items SET reporter_identity_id = $2 WHERE reporter_identity_id = $1;

-- name: MergeMoveComplianceDevices :exec
UPDATE compliance_devices SET owner_identity_id = $2 WHERE owner_identity_id = $1;

-- name: MergeMoveComplianceEvidence :exec
UPDATE compliance_evidence SET recorded_by_identity_id = $2 WHERE recorded_by_identity_id = $1;

-- name: MergeMoveComplianceProgram :exec
UPDATE compliance_program
SET adopted_by_identity_id = CASE WHEN adopted_by_identity_id = $1 THEN $2 ELSE adopted_by_identity_id END,
    backup_identity_id = CASE WHEN backup_identity_id = $1 THEN $2 ELSE backup_identity_id END,
    responsible_identity_id = CASE WHEN responsible_identity_id = $1 THEN $2 ELSE responsible_identity_id END
WHERE adopted_by_identity_id = $1 OR backup_identity_id = $1 OR responsible_identity_id = $1;

-- name: MergeMoveComplianceReviews :exec
UPDATE compliance_reviews SET reviewer_identity_id = $2 WHERE reviewer_identity_id = $1;

-- name: MergeMoveComplianceTraining :exec
UPDATE compliance_training SET identity_id = $2 WHERE identity_id = $1;

-- name: MergeMoveAuthorityFacts :exec
UPDATE authority_facts
SET proposer_identity_id = CASE WHEN proposer_identity_id = $1 THEN $2 ELSE proposer_identity_id END,
    reviewer_identity_id = CASE WHEN reviewer_identity_id = $1 THEN $2 ELSE reviewer_identity_id END
WHERE proposer_identity_id = $1 OR reviewer_identity_id = $1;

-- name: MergeMoveAuthorityFields :exec
UPDATE authority_fields
SET proposer_identity_id = CASE WHEN proposer_identity_id = $1 THEN $2 ELSE proposer_identity_id END,
    reviewer_identity_id = CASE WHEN reviewer_identity_id = $1 THEN $2 ELSE reviewer_identity_id END
WHERE proposer_identity_id = $1 OR reviewer_identity_id = $1;

-- name: MergeMoveAuthorityLogos :exec
UPDATE authority_logos
SET proposer_identity_id = CASE WHEN proposer_identity_id = $1 THEN $2 ELSE proposer_identity_id END,
    reviewer_identity_id = CASE WHEN reviewer_identity_id = $1 THEN $2 ELSE reviewer_identity_id END
WHERE proposer_identity_id = $1 OR reviewer_identity_id = $1;

-- name: MergeMoveResearchSettings :exec
UPDATE research_settings SET updated_by_identity_id = $2 WHERE updated_by_identity_id = $1;

-- name: MergeMoveOrganizationsCreatedByIdentity :exec
UPDATE organizations SET created_by_identity_id = $2 WHERE created_by_identity_id = $1;

-- name: MergeDeleteIdentityAuthTokens :exec
DELETE FROM identity_auth_tokens WHERE identity_id = $1;

-- name: MergeDeleteIdentity :exec
DELETE FROM identities WHERE id = $1;

-- ---------- per-town RLS-scoped transfers (step 7) ----------

-- name: MergeMoveTownUserToIdentity :exec
UPDATE users SET identity_id = $2 WHERE id = $1;

-- Other requests lock an application, a payment, an invoice or a charge, and then save a permit, a
-- payment or a charge that links to the person. A refund and a card payment lock the payment before
-- the invoice. The merge locks in the same order, before MergeLockTownUsers, which prevents a
-- deadlock.

-- name: MergeLockApplications :exec
SELECT id FROM permit_applications WHERE user_id = $1 ORDER BY id FOR UPDATE;

-- name: MergeLockPayments :exec
SELECT id FROM payments WHERE holder_user_id = $1 ORDER BY id FOR UPDATE;

-- name: MergeLockInvoices :exec
SELECT id FROM invoices WHERE holder_user_id = $1 ORDER BY id FOR UPDATE;

-- name: MergeLockCharges :exec
-- A charge can have no invoice. The order of the rows is the same as in the billing run for account
-- purchases (ListUnbilledAccountLinesThrough).
SELECT id FROM charges WHERE holder_user_id = $1 ORDER BY created_at, id FOR UPDATE;

-- name: MergeLockTownUsers :many
-- A new record that links to one of these people waits for the merge. The deletion of the second
-- town user would delete a record that another request saved after its table was moved.
-- Staff can change the settings before this lock. Use the values that the lock returns.
SELECT id, role, status, permissions, account_allowed, account_limit_cents
FROM users
WHERE (id = sqlc.arg(primary_user_id)::uuid AND identity_id = sqlc.arg(primary_identity_id)::uuid)
   OR (id = sqlc.arg(secondary_user_id)::uuid AND identity_id = sqlc.arg(secondary_identity_id)::uuid)
ORDER BY id
FOR UPDATE;

-- name: MergeUpdateTownUserFlags :exec
UPDATE users
SET role = $2,
    status = $3,
    permissions = $4,
    account_allowed = $5,
    account_limit_cents = sqlc.narg(account_limit_cents)
WHERE id = $1;

-- name: MergeDedupeAppMessageReadsUpdate :exec
UPDATE application_message_reads p
SET read_at = GREATEST(p.read_at, s.read_at)
FROM application_message_reads s
WHERE p.user_id = sqlc.arg(primary_user_id)
  AND s.user_id = sqlc.arg(secondary_user_id)
  AND p.application_id = s.application_id;

-- name: MergeDedupeAppMessageReadsDelete :exec
DELETE FROM application_message_reads s
USING application_message_reads p
WHERE s.user_id = sqlc.arg(secondary_user_id)
  AND p.user_id = sqlc.arg(primary_user_id)
  AND s.application_id = p.application_id;

-- name: MergeMoveAppMessageReads :exec
UPDATE application_message_reads
SET user_id = sqlc.arg(primary_user_id)
WHERE user_id = sqlc.arg(secondary_user_id);

-- name: MergeDedupeVesselMessageReadsUpdate :exec
UPDATE vessel_message_reads p
SET read_at = GREATEST(p.read_at, s.read_at)
FROM vessel_message_reads s
WHERE p.user_id = sqlc.arg(primary_user_id)
  AND s.user_id = sqlc.arg(secondary_user_id)
  AND p.thread_id = s.thread_id;

-- name: MergeDedupeVesselMessageReadsDelete :exec
DELETE FROM vessel_message_reads s
USING vessel_message_reads p
WHERE s.user_id = sqlc.arg(secondary_user_id)
  AND p.user_id = sqlc.arg(primary_user_id)
  AND s.thread_id = p.thread_id;

-- name: MergeMoveVesselMessageReads :exec
UPDATE vessel_message_reads
SET user_id = sqlc.arg(primary_user_id)
WHERE user_id = sqlc.arg(secondary_user_id);

-- name: MergeDedupeBroadcastRecipientsUpdate :exec
UPDATE broadcast_recipients p
SET read_at = COALESCE(LEAST(p.read_at, s.read_at), p.read_at, s.read_at)
FROM broadcast_recipients s
WHERE p.user_id = sqlc.arg(primary_user_id)
  AND s.user_id = sqlc.arg(secondary_user_id)
  AND p.broadcast_id = s.broadcast_id;

-- name: MergeDedupeBroadcastRecipientsDelete :exec
DELETE FROM broadcast_recipients s
USING broadcast_recipients p
WHERE s.user_id = sqlc.arg(secondary_user_id)
  AND p.user_id = sqlc.arg(primary_user_id)
  AND s.broadcast_id = p.broadcast_id;

-- name: MergeMoveBroadcastRecipients :exec
UPDATE broadcast_recipients
SET user_id = sqlc.arg(primary_user_id)
WHERE user_id = sqlc.arg(secondary_user_id);

-- name: MergeMoveOverlappingPersonMessages :exec
UPDATE person_messages pm
SET thread_id = p.id
FROM person_threads p
JOIN person_threads s ON s.tenant_id = p.tenant_id
WHERE p.user_id = sqlc.arg(primary_user_id)
  AND s.user_id = sqlc.arg(secondary_user_id)
  AND pm.thread_id = s.id;

-- name: MergeUpdateOverlappingPersonThreads :exec
UPDATE person_threads p
SET last_message_at = GREATEST(p.last_message_at, s.last_message_at),
    awaiting_person = p.awaiting_person OR s.awaiting_person
FROM person_threads s
WHERE p.tenant_id = s.tenant_id
  AND p.user_id = sqlc.arg(primary_user_id)
  AND s.user_id = sqlc.arg(secondary_user_id);

-- name: MergeReconcileOverlappingPersonMessageReads :exec
INSERT INTO person_message_reads (tenant_id, user_id, thread_id, read_at)
SELECT p.tenant_id, sqlc.arg(primary_user_id), p.id, r.read_at
FROM person_threads p
JOIN person_threads s ON s.tenant_id = p.tenant_id
JOIN person_message_reads r ON r.thread_id = s.id AND r.user_id = sqlc.arg(secondary_user_id)
WHERE p.user_id = sqlc.arg(primary_user_id)
  AND s.user_id = sqlc.arg(secondary_user_id)
ON CONFLICT (user_id, thread_id) DO UPDATE
SET read_at = GREATEST(person_message_reads.read_at, EXCLUDED.read_at);

-- name: MergeDeleteOverlappingSecondaryPersonThreads :exec
DELETE FROM person_threads s
USING person_threads p
WHERE s.tenant_id = p.tenant_id
  AND s.user_id = sqlc.arg(secondary_user_id)
  AND p.user_id = sqlc.arg(primary_user_id);

-- name: MergeDedupePersonMessageReadsUpdate :exec
UPDATE person_message_reads p
SET read_at = GREATEST(p.read_at, s.read_at)
FROM person_message_reads s
WHERE p.user_id = sqlc.arg(primary_user_id)
  AND s.user_id = sqlc.arg(secondary_user_id)
  AND p.thread_id = s.thread_id;

-- name: MergeDedupePersonMessageReadsDelete :exec
DELETE FROM person_message_reads s
USING person_message_reads p
WHERE s.user_id = sqlc.arg(secondary_user_id)
  AND p.user_id = sqlc.arg(primary_user_id)
  AND s.thread_id = p.thread_id;

-- name: MergeMovePersonMessageReads :exec
UPDATE person_message_reads
SET user_id = sqlc.arg(primary_user_id)
WHERE user_id = sqlc.arg(secondary_user_id);

-- name: MergeMovePersonThreads :exec
UPDATE person_threads
SET user_id = sqlc.arg(primary_user_id)
WHERE user_id = sqlc.arg(secondary_user_id);

-- name: MergeMoveOverlappingMooringMessages :exec
UPDATE mooring_messages mm
SET thread_id = p.id,
    idempotency_key = CASE
        WHEN mm.idempotency_key IS NOT NULL AND EXISTS (
            SELECT 1 FROM mooring_messages existing
            WHERE existing.thread_id = p.id
              AND existing.author_role = mm.author_role
              AND existing.idempotency_key = mm.idempotency_key
        ) THEN NULL
        ELSE mm.idempotency_key
    END
FROM mooring_threads p
JOIN mooring_threads s ON s.tenant_id = p.tenant_id AND s.mooring_id = p.mooring_id
WHERE p.holder_user_id = sqlc.arg(primary_user_id)
  AND s.holder_user_id = sqlc.arg(secondary_user_id)
  AND mm.thread_id = s.id;

-- name: MergeUpdateOverlappingMooringThreads :exec
UPDATE mooring_threads p
SET last_message_at = GREATEST(p.last_message_at, s.last_message_at),
    awaiting_holder = p.awaiting_holder OR s.awaiting_holder
FROM mooring_threads s
WHERE p.tenant_id = s.tenant_id
  AND p.mooring_id = s.mooring_id
  AND p.holder_user_id = sqlc.arg(primary_user_id)
  AND s.holder_user_id = sqlc.arg(secondary_user_id);

-- name: MergeReconcileOverlappingMooringMessageReads :exec
INSERT INTO mooring_message_reads (tenant_id, user_id, thread_id, read_at)
SELECT p.tenant_id, sqlc.arg(primary_user_id), p.id, r.read_at
FROM mooring_threads p
JOIN mooring_threads s ON s.tenant_id = p.tenant_id AND s.mooring_id = p.mooring_id
JOIN mooring_message_reads r ON r.thread_id = s.id AND r.user_id = sqlc.arg(secondary_user_id)
WHERE p.holder_user_id = sqlc.arg(primary_user_id)
  AND s.holder_user_id = sqlc.arg(secondary_user_id)
ON CONFLICT (user_id, thread_id) DO UPDATE
SET read_at = GREATEST(mooring_message_reads.read_at, EXCLUDED.read_at);

-- name: MergeDeleteOverlappingSecondaryMooringThreads :exec
DELETE FROM mooring_threads s
USING mooring_threads p
WHERE s.tenant_id = p.tenant_id
  AND s.mooring_id = p.mooring_id
  AND s.holder_user_id = sqlc.arg(secondary_user_id)
  AND p.holder_user_id = sqlc.arg(primary_user_id);

-- name: MergeDedupeMooringMessageReadsUpdate :exec
UPDATE mooring_message_reads p
SET read_at = GREATEST(p.read_at, s.read_at)
FROM mooring_message_reads s
WHERE p.user_id = sqlc.arg(primary_user_id)
  AND s.user_id = sqlc.arg(secondary_user_id)
  AND p.thread_id = s.thread_id;

-- name: MergeDedupeMooringMessageReadsDelete :exec
DELETE FROM mooring_message_reads s
USING mooring_message_reads p
WHERE s.user_id = sqlc.arg(secondary_user_id)
  AND p.user_id = sqlc.arg(primary_user_id)
  AND s.thread_id = p.thread_id;

-- name: MergeMoveMooringMessageReads :exec
UPDATE mooring_message_reads
SET user_id = sqlc.arg(primary_user_id)
WHERE user_id = sqlc.arg(secondary_user_id);

-- name: MergeMoveMooringThreads :exec
UPDATE mooring_threads
SET holder_user_id = sqlc.arg(primary_user_id)
WHERE holder_user_id = sqlc.arg(secondary_user_id);

-- Reassign remaining users(id) FK columns in town T (primary_user_id, secondary_user_id):

-- name: MergeMovePermitsHolder :exec
UPDATE permits SET holder_user_id = $2 WHERE holder_user_id = $1;

-- name: MergeMovePermitApplicationsUser :exec
UPDATE permit_applications SET user_id = $2 WHERE user_id = $1;

-- name: MergeMovePermitApplicationEventsActorUser :exec
UPDATE permit_application_events SET actor_user_id = $2 WHERE actor_user_id = $1;

-- name: MergeMoveApplicationMessagesAuthorUser :exec
UPDATE application_messages SET author_user_id = $2 WHERE author_user_id = $1;

-- name: MergeMoveChargesUsers :exec
UPDATE charges
SET holder_user_id = CASE WHEN holder_user_id = $1 THEN $2 ELSE holder_user_id END,
    recorded_by = CASE WHEN recorded_by = $1 THEN $2 ELSE recorded_by END,
    sold_by_user_id = CASE WHEN sold_by_user_id = $1 THEN $2 ELSE sold_by_user_id END
WHERE holder_user_id = $1 OR recorded_by = $1 OR sold_by_user_id = $1;

-- name: MergeMoveInvoicesUsers :exec
UPDATE invoices
SET holder_user_id = CASE WHEN holder_user_id = $1 THEN $2 ELSE holder_user_id END,
    created_by_user_id = CASE WHEN created_by_user_id = $1 THEN $2 ELSE created_by_user_id END
WHERE holder_user_id = $1 OR created_by_user_id = $1;

-- name: MergeMovePaymentsUsers :exec
UPDATE payments
SET holder_user_id = CASE WHEN holder_user_id = $1 THEN $2 ELSE holder_user_id END,
    recorded_by = CASE WHEN recorded_by = $1 THEN $2 ELSE recorded_by END,
    refunded_by = CASE WHEN refunded_by = $1 THEN $2 ELSE refunded_by END
WHERE holder_user_id = $1 OR recorded_by = $1 OR refunded_by = $1;

-- name: MergeMovePaymentRefundsUser :exec
UPDATE payment_refunds SET requested_by = $2 WHERE requested_by = $1;

-- name: MergeMovePurchaseTokensUser :exec
UPDATE purchase_tokens SET holder_user_id = $2 WHERE holder_user_id = $1;

-- name: MergeMoveSalesUsers :exec
UPDATE sales
SET holder_user_id = CASE WHEN holder_user_id = $1 THEN $2 ELSE holder_user_id END,
    sold_by_user_id = CASE WHEN sold_by_user_id = $1 THEN $2 ELSE sold_by_user_id END
WHERE holder_user_id = $1 OR sold_by_user_id = $1;

-- name: MergeMoveBroadcastsSenderUser :exec
UPDATE broadcasts SET sender_user_id = $2 WHERE sender_user_id = $1;

-- name: MergeMoveEmailMessagesRecipientUser :exec
UPDATE email_messages SET recipient_user_id = $2 WHERE recipient_user_id = $1;

-- name: MergeMoveMooringsOwnerUser :exec
UPDATE moorings SET owner_user_id = $2 WHERE owner_user_id = $1;

-- name: MergeMoveMooringInspectionsUser :exec
UPDATE mooring_inspections SET recorded_by_user_id = $2 WHERE recorded_by_user_id = $1;

-- name: MergeMoveMooringPositionChecksUsers :exec
UPDATE mooring_position_checks
SET adopted_by_user_id = CASE WHEN adopted_by_user_id = $1 THEN $2 ELSE adopted_by_user_id END,
    recorded_by_user_id = CASE WHEN recorded_by_user_id = $1 THEN $2 ELSE recorded_by_user_id END
WHERE adopted_by_user_id = $1 OR recorded_by_user_id = $1;

-- name: MergeMoveMooringMessagesAuthorUser :exec
UPDATE mooring_messages SET author_user_id = $2 WHERE author_user_id = $1;

-- name: MergeMoveMooringPhotosUploaderUser :exec
UPDATE mooring_photos SET uploader_user_id = $2 WHERE uploader_user_id = $1;

-- name: MergeMoveMooringPhotoDraftsUploaderUser :exec
UPDATE mooring_photo_drafts SET uploader_user_id = $2 WHERE uploader_user_id = $1;

-- name: MergeMovePersonMessagesAuthorUser :exec
UPDATE person_messages SET author_user_id = $2 WHERE author_user_id = $1;

-- name: MergeMoveVesselThreadsOwnerUser :exec
UPDATE vessel_threads SET owner_user_id = $2 WHERE owner_user_id = $1;

-- name: MergeMoveVesselMessagesAuthorUser :exec
UPDATE vessel_messages SET author_user_id = $2 WHERE author_user_id = $1;

-- name: MergeMoveVesselPhotosUploaderUser :exec
UPDATE vessel_photos SET uploader_user_id = $2 WHERE uploader_user_id = $1;

-- name: MergeMoveVesselPhotoDraftsUploaderUser :exec
UPDATE vessel_photo_drafts SET uploader_user_id = $2 WHERE uploader_user_id = $1;

-- name: MergeMoveVesselTenderLinksRecordedByUser :exec
UPDATE vessel_tender_links SET recorded_by_user_id = $2 WHERE recorded_by_user_id = $1;

-- name: MergeMoveEvidenceRecordsUsers :exec
UPDATE evidence_records
SET checked_by_user_id = CASE WHEN checked_by_user_id = $1 THEN $2 ELSE checked_by_user_id END,
    submitted_by_user_id = CASE WHEN submitted_by_user_id = $1 THEN $2 ELSE submitted_by_user_id END
WHERE checked_by_user_id = $1 OR submitted_by_user_id = $1;

-- name: MergeMoveEvidenceRecordsPerson :exec
UPDATE evidence_records SET subject_id = sqlc.arg(primary_user_id)::uuid
WHERE subject_kind = 'person' AND subject_id = sqlc.arg(secondary_user_id)::uuid;

-- name: MergeMovePatonsCreatedByUser :exec
UPDATE patons SET created_by_user_id = $2 WHERE created_by_user_id = $1;

-- name: MergeMovePatonChecksCheckedByUser :exec
UPDATE paton_checks SET checked_by_user_id = $2 WHERE checked_by_user_id = $1;

-- name: MergeMovePatonCheckPhotosUploaderUser :exec
UPDATE paton_check_photos SET uploader_user_id = $2 WHERE uploader_user_id = $1;

-- name: MergeMoveAdminAuditLogUsers :exec
UPDATE admin_audit_log
SET actor_user_id = CASE WHEN actor_user_id = $1 THEN $2 ELSE actor_user_id END,
    target_user_id = CASE WHEN target_user_id = $1 THEN $2 ELSE target_user_id END
WHERE actor_user_id = $1 OR target_user_id = $1;

-- name: MergeLogEntrySubjects :exec
WITH moved AS (
    DELETE FROM log_entry_subjects
    WHERE subject_kind = 'person' AND subject_id = sqlc.arg(secondary_user_id)::uuid
    RETURNING id, tenant_id, log_entry_id, role_label, created_at
)
INSERT INTO log_entry_subjects (id, tenant_id, log_entry_id, subject_kind, subject_id, role_label, created_at)
SELECT id, tenant_id, log_entry_id, 'person', sqlc.arg(primary_user_id)::uuid, role_label, created_at
FROM moved
ON CONFLICT (log_entry_id, subject_kind, subject_id) DO UPDATE
SET role_label = COALESCE(NULLIF(log_entry_subjects.role_label, ''), EXCLUDED.role_label);

-- name: MergeActivitySubjects :exec
WITH moved AS (
    DELETE FROM activity_subject_tags
    WHERE subject_kind = 'person' AND subject_id = sqlc.arg(secondary_user_id)::uuid
    RETURNING id, tenant_id, activity_id, created_at
), linked AS (
    INSERT INTO activity_subject_tags (id, tenant_id, activity_id, subject_kind, subject_id, created_at)
    SELECT id, tenant_id, activity_id, 'person', sqlc.arg(primary_user_id)::uuid, created_at
    FROM moved
    ON CONFLICT (activity_id, subject_kind, subject_id) DO NOTHING
)
UPDATE activity_feed SET recorded_at = clock_timestamp()
WHERE id IN (SELECT activity_id FROM moved) AND log_entry_id IS NOT NULL;

-- name: MergeMoveActivityFeedUsers :exec
UPDATE activity_feed
SET actor_user_id = CASE WHEN actor_user_id = $1 THEN $2 ELSE actor_user_id END,
    subject_user_id = CASE WHEN subject_user_id = $1 THEN $2 ELSE subject_user_id END
WHERE actor_user_id = $1 OR subject_user_id = $1;

-- name: MergeLockRelationshipsForUsers :many
SELECT id, tenant_id, subject_kind, subject_id, object_kind, object_id,
       role, context_kind, notes, start_at, end_at,
       source_kind, source_ref, recorded_by_identity_id, recorded_by_user_id, recorded_at,
       ended_by_identity_id, ended_by_user_id, ended_recorded_at, updated_at
FROM relationships
WHERE (subject_kind = 'person' AND subject_id IN (sqlc.arg(primary_user_id), sqlc.arg(secondary_user_id)))
   OR (object_kind = 'person' AND object_id IN (sqlc.arg(primary_user_id), sqlc.arg(secondary_user_id)))
ORDER BY id ASC
FOR UPDATE;

-- name: MergeDeleteRelationshipsByIDs :exec
DELETE FROM relationships
WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- name: MergeUpdateRelationshipAfterMerge :exec
UPDATE relationships
SET subject_id = sqlc.arg(subject_id),
    object_id = sqlc.arg(object_id),
    context_kind = sqlc.arg(context_kind),
    notes = sqlc.arg(notes),
    start_at = sqlc.arg(start_at),
    end_at = sqlc.narg(end_at),
    ended_by_identity_id = sqlc.narg(ended_by_identity_id),
    ended_by_user_id = sqlc.narg(ended_by_user_id),
    ended_recorded_at = sqlc.narg(ended_recorded_at),
    updated_at = now()
WHERE id = sqlc.arg(id);

-- name: MergeMoveRelationshipsActorUsers :exec
UPDATE relationships
SET recorded_by_user_id = CASE WHEN recorded_by_user_id = $1 THEN $2 ELSE recorded_by_user_id END,
    ended_by_user_id = CASE WHEN ended_by_user_id = $1 THEN $2 ELSE ended_by_user_id END
WHERE recorded_by_user_id = $1 OR ended_by_user_id = $1;

-- name: MergeMoveOrganizationTownRecordsCreatedByUser :exec
UPDATE organization_town_records
SET created_by_user_id = $2
WHERE created_by_user_id = $1;

-- name: MergeDeleteSecondaryTownUser :exec
DELETE FROM users WHERE id = $1;

-- Reassign RLS-forced *_identity_id columns in town T (always run for every town):

-- name: MergeMoveTenantIdentityRefsVesselPhotoDrafts :exec
UPDATE vessel_photo_drafts SET uploader_identity_id = $2 WHERE uploader_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsActivityFeed :exec
UPDATE activity_feed SET actor_identity_id = $2 WHERE actor_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsAdminAuditLog :exec
UPDATE admin_audit_log SET actor_identity_id = $2 WHERE actor_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsApplicationMessages :exec
UPDATE application_messages SET author_identity_id = $2 WHERE author_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsAttachments :exec
UPDATE attachments SET uploaded_by_identity_id = $2 WHERE uploaded_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsBroadcasts :exec
UPDATE broadcasts SET sender_identity_id = $2 WHERE sender_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsCharges :exec
UPDATE charges
SET recorded_by_identity_id = CASE WHEN recorded_by_identity_id = $1 THEN $2 ELSE recorded_by_identity_id END,
    sold_by_identity_id = CASE WHEN sold_by_identity_id = $1 THEN $2 ELSE sold_by_identity_id END
WHERE recorded_by_identity_id = $1 OR sold_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsEvidenceRecords :exec
UPDATE evidence_records
SET checked_by_identity_id = CASE WHEN checked_by_identity_id = $1 THEN $2 ELSE checked_by_identity_id END,
    submitted_by_identity_id = CASE WHEN submitted_by_identity_id = $1 THEN $2 ELSE submitted_by_identity_id END
WHERE checked_by_identity_id = $1 OR submitted_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsInvoices :exec
UPDATE invoices SET created_by_identity_id = $2 WHERE created_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsMooringInspections :exec
UPDATE mooring_inspections SET recorded_by_identity_id = $2 WHERE recorded_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsMooringMessages :exec
UPDATE mooring_messages SET author_identity_id = $2 WHERE author_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsMooringPhotos :exec
UPDATE mooring_photos SET uploader_identity_id = $2 WHERE uploader_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsMooringPhotoDrafts :exec
UPDATE mooring_photo_drafts SET uploader_identity_id = $2 WHERE uploader_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsMooringPositionChecks :exec
UPDATE mooring_position_checks
SET adopted_by_identity_id = CASE WHEN adopted_by_identity_id = $1 THEN $2 ELSE adopted_by_identity_id END,
    recorded_by_identity_id = CASE WHEN recorded_by_identity_id = $1 THEN $2 ELSE recorded_by_identity_id END
WHERE adopted_by_identity_id = $1 OR recorded_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsPatonCheckPhotos :exec
UPDATE paton_check_photos SET uploader_identity_id = $2 WHERE uploader_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsPatonChecks :exec
UPDATE paton_checks SET checked_by_identity_id = $2 WHERE checked_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsPatons :exec
UPDATE patons SET created_by_identity_id = $2 WHERE created_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsPaymentRefunds :exec
UPDATE payment_refunds SET requested_by_identity_id = $2 WHERE requested_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsPayments :exec
UPDATE payments
SET recorded_by_identity_id = CASE WHEN recorded_by_identity_id = $1 THEN $2 ELSE recorded_by_identity_id END,
    refunded_by_identity_id = CASE WHEN refunded_by_identity_id = $1 THEN $2 ELSE refunded_by_identity_id END
WHERE recorded_by_identity_id = $1 OR refunded_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsPermitAppEvents :exec
UPDATE permit_application_events SET actor_identity_id = $2 WHERE actor_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsPersonMessages :exec
UPDATE person_messages SET author_identity_id = $2 WHERE author_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsSales :exec
UPDATE sales SET sold_by_identity_id = $2 WHERE sold_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsVesselMessages :exec
UPDATE vessel_messages SET author_identity_id = $2 WHERE author_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsVesselTenderLinks :exec
UPDATE vessel_tender_links SET recorded_by_identity_id = $2 WHERE recorded_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsRelationships :exec
UPDATE relationships
SET recorded_by_identity_id = CASE WHEN recorded_by_identity_id = $1 THEN $2 ELSE recorded_by_identity_id END,
    ended_by_identity_id = CASE WHEN ended_by_identity_id = $1 THEN $2 ELSE ended_by_identity_id END
WHERE recorded_by_identity_id = $1 OR ended_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsOrganizationTownRecords :exec
UPDATE organization_town_records
SET created_by_identity_id = $2
WHERE created_by_identity_id = $1;

-- Mooring tackle (0179): reassign users(id) FKs before deleting the secondary town user.

-- name: MergeMoveMooringTackleItemsUser :exec
UPDATE mooring_tackle_items SET recorded_by_user_id = $2 WHERE recorded_by_user_id = $1;

-- name: MergeMoveMooringTackleRevisionsUser :exec
UPDATE mooring_tackle_revisions SET recorded_by_user_id = $2 WHERE recorded_by_user_id = $1;

-- name: MergeMoveMooringTacklePlacementsUsers :exec
UPDATE mooring_tackle_placements
SET recorded_by_user_id = CASE WHEN recorded_by_user_id = $1 THEN $2 ELSE recorded_by_user_id END,
    ended_by_user_id = CASE WHEN ended_by_user_id = $1 THEN $2 ELSE ended_by_user_id END
WHERE recorded_by_user_id = $1 OR ended_by_user_id = $1;

-- name: MergeMoveMooringTackleOwnershipsUsers :exec
UPDATE mooring_tackle_ownerships
SET owner_user_id = CASE WHEN owner_user_id = $1 THEN $2 ELSE owner_user_id END,
    recorded_by_user_id = CASE WHEN recorded_by_user_id = $1 THEN $2 ELSE recorded_by_user_id END,
    ended_by_user_id = CASE WHEN ended_by_user_id = $1 THEN $2 ELSE ended_by_user_id END
WHERE owner_user_id = $1 OR recorded_by_user_id = $1 OR ended_by_user_id = $1;

-- Mooring tackle (0179): reassign RLS-forced *_identity_id columns in town T.

-- name: MergeMoveTenantIdentityRefsMooringTackleItems :exec
UPDATE mooring_tackle_items SET recorded_by_identity_id = $2 WHERE recorded_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsMooringTackleRevisions :exec
UPDATE mooring_tackle_revisions SET recorded_by_identity_id = $2 WHERE recorded_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsMooringTacklePlacements :exec
UPDATE mooring_tackle_placements
SET recorded_by_identity_id = CASE WHEN recorded_by_identity_id = $1 THEN $2 ELSE recorded_by_identity_id END,
    ended_by_identity_id = CASE WHEN ended_by_identity_id = $1 THEN $2 ELSE ended_by_identity_id END
WHERE recorded_by_identity_id = $1 OR ended_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsMooringTackleOwnerships :exec
UPDATE mooring_tackle_ownerships
SET recorded_by_identity_id = CASE WHEN recorded_by_identity_id = $1 THEN $2 ELSE recorded_by_identity_id END,
    ended_by_identity_id = CASE WHEN ended_by_identity_id = $1 THEN $2 ELSE ended_by_identity_id END
WHERE recorded_by_identity_id = $1 OR ended_by_identity_id = $1;

-- Mooring tenure, Logbook entries, incidents and vessel requests: reassign users(id) FKs before deleting the secondary town user.

-- name: MergeMoveMooringTenureHistoryUsers :exec
UPDATE mooring_tenure_history
SET holder_user_id = CASE WHEN holder_user_id = $1 THEN $2 ELSE holder_user_id END,
    recorded_by_user_id = CASE WHEN recorded_by_user_id = $1 THEN $2 ELSE recorded_by_user_id END,
    ended_by_user_id = CASE WHEN ended_by_user_id = $1 THEN $2 ELSE ended_by_user_id END
WHERE holder_user_id = $1 OR recorded_by_user_id = $1 OR ended_by_user_id = $1;

-- name: MergeMoveLogEntriesUsers :exec
UPDATE log_entries SET author_user_id = $2 WHERE author_user_id = $1;

-- name: MergeMoveCollectedAttachmentsUsers :exec
UPDATE attachments SET collected_by_user_id = $2 WHERE collected_by_user_id = $1;

-- name: MergeMoveIncidentsUsers :exec
UPDATE incidents
SET created_by_user_id = CASE WHEN created_by_user_id = $1 THEN $2 ELSE created_by_user_id END,
    responsible_user_id = CASE WHEN responsible_user_id = $1 THEN $2 ELSE responsible_user_id END
WHERE created_by_user_id = $1 OR responsible_user_id = $1;

-- name: MergeMoveIncidentEntriesUsers :exec
UPDATE incident_entries SET added_by_user_id = $2 WHERE added_by_user_id = $1;

-- name: MergeMoveEvidenceCustodyTransfersUsers :exec
UPDATE evidence_custody_transfers SET recorded_by_user_id = $2 WHERE recorded_by_user_id = $1;

-- name: MergeMoveIncidentReportSharesUsers :exec
UPDATE incident_report_shares
SET approved_by_user_id = CASE WHEN approved_by_user_id = $1 THEN $2 ELSE approved_by_user_id END,
    revoked_by_user_id = CASE WHEN revoked_by_user_id = $1 THEN $2 ELSE revoked_by_user_id END
WHERE approved_by_user_id = $1 OR revoked_by_user_id = $1;

-- name: MergeMoveIncidentReportsUsers :exec
-- Move both links together so that the report always names one person.
UPDATE incident_reports r
SET filed_by_user_id = $2, filed_by_identity_id = u.identity_id
FROM users u
WHERE r.filed_by_user_id = $1 AND u.id = $2 AND u.tenant_id = r.tenant_id;

-- name: MergeMovePermitVesselsUsers :exec
UPDATE permit_vessels
SET requested_by_user_id = CASE WHEN requested_by_user_id = $1 THEN $2 ELSE requested_by_user_id END,
    reviewed_by_user_id = CASE WHEN reviewed_by_user_id = $1 THEN $2 ELSE reviewed_by_user_id END
WHERE requested_by_user_id = $1 OR reviewed_by_user_id = $1;

-- The people involved in an incident are JSON, so no foreign key protects them. An incident with a
-- link to a deleted person cannot be saved again. A filed report keeps its own copy.

-- name: MergeMoveIncidentPeople :exec
UPDATE incidents
SET involved_people = (
    SELECT jsonb_agg(
        CASE WHEN person ->> 'userId' = sqlc.arg(secondary_user_id)::uuid::text
             THEN jsonb_set(person, '{userId}', to_jsonb(sqlc.arg(primary_user_id)::uuid::text))
             ELSE person
        END ORDER BY position)
    FROM jsonb_array_elements(involved_people) WITH ORDINALITY AS involved (person, position)
)
WHERE involved_people @> jsonb_build_array(jsonb_build_object('userId', sqlc.arg(secondary_user_id)::uuid::text));

-- name: MergeRecordMentions :exec
WITH moved AS (
    DELETE FROM record_mentions
    WHERE subject_kind = 'person' AND subject_id = sqlc.arg(secondary_user_id)::uuid
    RETURNING tenant_id, name, created_at
)
INSERT INTO record_mentions (tenant_id, name, subject_kind, subject_id, created_at)
SELECT tenant_id, name, 'person', sqlc.arg(primary_user_id)::uuid, created_at
FROM moved
ON CONFLICT DO NOTHING;

-- Mooring tenure, Logbook entries, incidents and vessel requests: reassign RLS-forced *_identity_id columns in town T.

-- name: MergeMoveTenantIdentityRefsMooringTenureHistory :exec
UPDATE mooring_tenure_history
SET recorded_by_identity_id = CASE WHEN recorded_by_identity_id = $1 THEN $2 ELSE recorded_by_identity_id END,
    ended_by_identity_id = CASE WHEN ended_by_identity_id = $1 THEN $2 ELSE ended_by_identity_id END
WHERE recorded_by_identity_id = $1 OR ended_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsLogEntries :exec
UPDATE log_entries SET author_identity_id = $2 WHERE author_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsCollectedAttachments :exec
UPDATE attachments SET collected_by_identity_id = $2 WHERE collected_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsIncidents :exec
UPDATE incidents
SET created_by_identity_id = CASE WHEN created_by_identity_id = $1 THEN $2 ELSE created_by_identity_id END,
    responsible_identity_id = CASE WHEN responsible_identity_id = $1 THEN $2 ELSE responsible_identity_id END
WHERE created_by_identity_id = $1 OR responsible_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsIncidentEntries :exec
UPDATE incident_entries SET added_by_identity_id = $2 WHERE added_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsEvidenceCustodyTransfers :exec
UPDATE evidence_custody_transfers SET recorded_by_identity_id = $2 WHERE recorded_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsIncidentReportShares :exec
UPDATE incident_report_shares
SET approved_by_identity_id = CASE WHEN approved_by_identity_id = $1 THEN $2 ELSE approved_by_identity_id END,
    revoked_by_identity_id = CASE WHEN revoked_by_identity_id = $1 THEN $2 ELSE revoked_by_identity_id END
WHERE approved_by_identity_id = $1 OR revoked_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsPermitVessels :exec
UPDATE permit_vessels
SET requested_by_identity_id = CASE WHEN requested_by_identity_id = $1 THEN $2 ELSE requested_by_identity_id END,
    reviewed_by_identity_id = CASE WHEN reviewed_by_identity_id = $1 THEN $2 ELSE reviewed_by_identity_id END
WHERE requested_by_identity_id = $1 OR reviewed_by_identity_id = $1;

-- name: MergeMoveTenantIdentityRefsIncidentReports :exec
-- The filer has no town record, or the same town record now belongs to the surviving account.
UPDATE incident_reports SET filed_by_identity_id = $2 WHERE filed_by_identity_id = $1;
