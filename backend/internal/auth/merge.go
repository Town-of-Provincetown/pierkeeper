package auth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/phone"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
)

const (
	AuditAccountMerged = "auth.account_merged"

	mergeChallengeTTL      = 10 * time.Minute
	mergeVerifiedTTL       = 15 * time.Minute
	mergeMaxStartsPerHour  = 10
	mergeMaxVerifyAttempts = 5

	mergeChannelAuto  = "auto"
	mergeChannelEmail = "email"
	mergeChannelSMS   = "sms"

	mergeChoicePrimary   = "primary"
	mergeChoiceSecondary = "secondary"
)

// MergeError represents a structured refusal during self-service account merge.
type MergeError struct {
	Status  int
	Field   string
	Message string
}

func (e *MergeError) Error() string { return e.Message }

// IdentityEmailRecord is one verified or primary email address on an identity.
type IdentityEmailRecord struct {
	ID         uuid.UUID
	Email      string
	IsPrimary  bool
	Verified   bool
	VerifiedAt *time.Time
}

// MergeStartResult is returned after creating a merge verification challenge.
type MergeStartResult struct {
	ChallengeToken    string
	Channel           string
	MaskedDestination string
	SMSAvailable      bool
}

// MergeTownSummary summarizes one municipality membership on the secondary account.
type MergeTownSummary struct {
	TenantID uuid.UUID
	Slug     string
	Name     string
	Overlap  bool
}

// MergeFieldConflict describes a profile or contact value conflict between the accounts.
type MergeFieldConflict struct {
	Key              string
	Label            string
	FieldType        string
	TownNames        []string
	PrimaryDisplay   string
	SecondaryDisplay string
}

// MergeSecondarySummary summarizes the verified secondary account prior to execution.
type MergeSecondarySummary struct {
	PrimaryEmail     *string
	Emails           []string
	Phone            *string
	DisplayName      *string
	Towns            []MergeTownSummary
	VesselCount      int
	ApplicationCount int
	PermitCount      int
}

// MergeVerifyResult is returned after verifying the merge OTP code.
type MergeVerifyResult struct {
	MergeToken string
	Secondary  MergeSecondarySummary
	Conflicts  []MergeFieldConflict
}

// MergeExecuteResult summarizes the completed account merge.
type MergeExecuteResult struct {
	SurvivingIdentityID uuid.UUID
	Emails              []IdentityEmailRecord
	MergedTownCount     int
	MovedVesselCount    int
}

type townRecord struct {
	UserID            uuid.UUID
	TenantID          uuid.UUID
	Slug              string
	Name              string
	Role              string
	Status            string
	Permissions       []string
	AccountAllowed    bool
	AccountLimitCents *int32
}

// ListEmails returns the identity's primary and verified alias email addresses.
func (s *Service) ListEmails(ctx context.Context, identityID uuid.UUID) ([]IdentityEmailRecord, error) {
	rows, err := s.store.Queries().ListIdentityEmails(ctx, identityID)
	if err != nil {
		return nil, err
	}
	return toIdentityEmailRecords(rows), nil
}

// StartMerge starts a self-service account merge by creating a verification challenge and
// sending a 6-digit code via email or SMS without leaking account existence.
func (s *Service) StartMerge(ctx context.Context, primaryID uuid.UUID, tenantID *uuid.UUID, identifier, channel string) (MergeStartResult, error) {
	ch := strings.TrimSpace(strings.ToLower(channel))
	if ch == "" {
		ch = mergeChannelAuto
	}
	if ch != mergeChannelAuto && ch != mergeChannelEmail && ch != mergeChannelSMS {
		return MergeStartResult{}, &MergeError{
			Status:  400,
			Field:   "channel",
			Message: "Choose a valid verification channel.",
		}
	}

	clean := strings.TrimSpace(identifier)
	if clean == "" {
		return MergeStartResult{}, &MergeError{
			Status:  400,
			Field:   "identifier",
			Message: "Enter an email address or phone number.",
		}
	}

	since := pgtype.Timestamptz{Time: s.now().Add(-1 * time.Hour), Valid: true}
	recentCount, err := s.store.Queries().CountRecentMergeChallenges(ctx, gen.CountRecentMergeChallengesParams{
		PrimaryIdentityID: primaryID,
		CreatedAt:         since,
	})
	if err != nil {
		return MergeStartResult{}, err
	}
	if recentCount >= mergeMaxStartsPerHour {
		return MergeStartResult{}, &MergeError{
			Status:  429,
			Message: "Too many merge requests. Wait a while before trying again.",
		}
	}

	if strings.Contains(clean, "@") {
		addr, err := parseEmail(clean)
		if err != nil {
			return MergeStartResult{}, &MergeError{
				Status:  400,
				Field:   "identifier",
				Message: "Enter a valid email address, for example name@example.com.",
			}
		}

		ownEmails, err := s.store.Queries().ListIdentityEmails(ctx, primaryID)
		if err != nil {
			return MergeStartResult{}, err
		}
		for _, own := range ownEmails {
			if strings.EqualFold(own.Email, addr) {
				return MergeStartResult{}, &MergeError{
					Status:  400,
					Field:   "identifier",
					Message: "That email already belongs to your signed-in account.",
				}
			}
		}

		if ch == mergeChannelSMS && !s.SMSAvailable() {
			return MergeStartResult{}, &MergeError{
				Status:  400,
				Field:   "identifier",
				Message: "Text message verification is not configured yet. Enter the other account's email address instead.",
			}
		}

		target, err := s.store.Queries().GetIdentityByEmail(ctx, addr)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return MergeStartResult{}, err
		}
		eligible := err == nil && target.ID != primaryID && target.Status == "active" && !target.IsPlatformAdmin

		challengeRaw, code, expiresAt, err := s.newMergeChallengeSecrets()
		if err != nil {
			return MergeStartResult{}, err
		}

		if ch == mergeChannelSMS {
			if eligible && target.Phone != "" {
				if _, err := s.store.Queries().CreateMergeChallenge(ctx, gen.CreateMergeChallengeParams{
					PrimaryIdentityID:   primaryID,
					SecondaryIdentityID: pgUUID(target.ID),
					Channel:             mergeChannelSMS,
					Destination:         target.Phone,
					CodeHash:            HashToken(code),
					ChallengeTokenHash:  HashToken(challengeRaw),
					ExpiresAt:           expiresAt,
				}); err != nil {
					return MergeStartResult{}, err
				}
				if _, err := s.sms.Send(ctx, target.Phone, "Your PierKeeper account merge code is: "+code); err != nil {
					slog.ErrorContext(ctx, "auth: send merge sms", "err", err)
					return MergeStartResult{}, err
				}
				return MergeStartResult{
					ChallengeToken:    challengeRaw,
					Channel:           mergeChannelSMS,
					MaskedDestination: maskPhone(target.Phone),
					SMSAvailable:      s.SMSAvailable(),
				}, nil
			}
			// Anti-enumeration: never leak whether an email account exists or has a phone.
			if _, err := s.store.Queries().CreateMergeChallenge(ctx, gen.CreateMergeChallengeParams{
				PrimaryIdentityID:  primaryID,
				Channel:            mergeChannelSMS,
				Destination:        addr,
				CodeHash:           HashToken(code),
				ChallengeTokenHash: HashToken(challengeRaw),
				ExpiresAt:          expiresAt,
			}); err != nil {
				return MergeStartResult{}, err
			}
			return MergeStartResult{
				ChallengeToken:    challengeRaw,
				Channel:           mergeChannelSMS,
				MaskedDestination: "***",
				SMSAvailable:      s.SMSAvailable(),
			}, nil
		}

		var secID pgtype.UUID
		if eligible {
			secID = pgUUID(target.ID)
		}
		if _, err := s.store.Queries().CreateMergeChallenge(ctx, gen.CreateMergeChallengeParams{
			PrimaryIdentityID:   primaryID,
			SecondaryIdentityID: secID,
			Channel:             mergeChannelEmail,
			Destination:         addr,
			CodeHash:            HashToken(code),
			ChallengeTokenHash:  HashToken(challengeRaw),
			ExpiresAt:           expiresAt,
		}); err != nil {
			return MergeStartResult{}, err
		}
		if eligible {
			htmlBody, textBody := email.Render(email.Message{
				Brand:     s.brand(ctx, tenantID),
				Preheader: "Your PierKeeper account merge code",
				Heading:   "Verify account merge",
				Body: []string{
					"Enter this 6-digit code to verify merging this account into another PierKeeper account:",
					code,
					"This code expires in 10 minutes. If you did not request this, you can ignore this email.",
				},
			})
			if _, err := s.mailer.Send(ctx, Email{
				To:       addr,
				Subject:  "Verify account merge",
				HTMLBody: htmlBody,
				TextBody: textBody,
				Track:    false,
			}); err != nil {
				slog.ErrorContext(ctx, "auth: send merge email", "err", err)
				return MergeStartResult{}, err
			}
		}
		return MergeStartResult{
			ChallengeToken:    challengeRaw,
			Channel:           mergeChannelEmail,
			MaskedDestination: maskEmail(addr),
			SMSAvailable:      s.SMSAvailable(),
		}, nil
	}

	e164, err := phone.Normalize(clean)
	if err != nil {
		if ch == mergeChannelSMS && !s.SMSAvailable() {
			return MergeStartResult{}, &MergeError{
				Status:  400,
				Field:   "identifier",
				Message: "Text message verification is not configured yet. Enter the other account's email address instead.",
			}
		}
		return MergeStartResult{}, &MergeError{
			Status:  400,
			Field:   "identifier",
			Message: "Enter a valid email address or 10-digit phone number.",
		}
	}

	if !s.SMSAvailable() {
		return MergeStartResult{}, &MergeError{
			Status:  400,
			Field:   "identifier",
			Message: "Text message verification is not configured yet. Enter the other account's email address instead.",
		}
	}
	if ch == mergeChannelEmail {
		return MergeStartResult{}, &MergeError{
			Status:  400,
			Field:   "channel",
			Message: "Enter an email address to verify by email.",
		}
	}

	matches, err := s.store.Queries().ListActiveIdentitiesByPhone(ctx, gen.ListActiveIdentitiesByPhoneParams{
		Phone: &e164,
		ID:    primaryID,
	})
	if err != nil {
		return MergeStartResult{}, err
	}
	if len(matches) > 1 {
		return MergeStartResult{}, &MergeError{
			Status:  400,
			Field:   "identifier",
			Message: "More than one account uses this phone number. Enter the account's email address instead.",
		}
	}

	challengeRaw, code, expiresAt, err := s.newMergeChallengeSecrets()
	if err != nil {
		return MergeStartResult{}, err
	}

	var secID pgtype.UUID
	if len(matches) == 1 {
		secID = pgUUID(matches[0].ID)
	}
	if _, err := s.store.Queries().CreateMergeChallenge(ctx, gen.CreateMergeChallengeParams{
		PrimaryIdentityID:   primaryID,
		SecondaryIdentityID: secID,
		Channel:             mergeChannelSMS,
		Destination:         e164,
		CodeHash:            HashToken(code),
		ChallengeTokenHash:  HashToken(challengeRaw),
		ExpiresAt:           expiresAt,
	}); err != nil {
		return MergeStartResult{}, err
	}
	if len(matches) == 1 {
		if _, err := s.sms.Send(ctx, e164, "Your PierKeeper account merge code is: "+code); err != nil {
			slog.ErrorContext(ctx, "auth: send merge sms", "err", err)
			return MergeStartResult{}, err
		}
	}
	return MergeStartResult{
		ChallengeToken:    challengeRaw,
		Channel:           mergeChannelSMS,
		MaskedDestination: maskPhone(e164),
		SMSAvailable:      s.SMSAvailable(),
	}, nil
}

// VerifyMerge verifies the 6-digit OTP code,
// issues a short-lived merge token, and inspects towns and profile/contact conflicts.
func (s *Service) VerifyMerge(ctx context.Context, primaryID uuid.UUID, challengeToken, code string) (MergeVerifyResult, error) {
	tok := strings.TrimSpace(challengeToken)
	cleanCode := strings.TrimSpace(code)
	if tok == "" || cleanCode == "" {
		return MergeVerifyResult{}, &MergeError{
			Status:  400,
			Field:   "code",
			Message: "Invalid or expired verification code.",
		}
	}

	ch, err := s.store.Queries().GetMergeChallengeByTokenHash(ctx, gen.GetMergeChallengeByTokenHashParams{
		ChallengeTokenHash: HashToken(tok),
		PrimaryIdentityID:  primaryID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return MergeVerifyResult{}, &MergeError{
			Status:  400,
			Field:   "code",
			Message: "Invalid or expired verification code.",
		}
	}
	if err != nil {
		return MergeVerifyResult{}, err
	}

	if ch.VerifiedAt.Valid || ch.ExecutedAt.Valid || s.now().After(ch.ExpiresAt.Time) {
		return MergeVerifyResult{}, &MergeError{
			Status:  400,
			Field:   "code",
			Message: "Invalid or expired verification code.",
		}
	}
	if ch.Attempts >= mergeMaxVerifyAttempts {
		return MergeVerifyResult{}, &MergeError{
			Status:  400,
			Field:   "code",
			Message: "Too many verification attempts. Start a new merge request.",
		}
	}

	actualHash := HashToken(cleanCode)
	mismatch := subtle.ConstantTimeCompare([]byte(actualHash), []byte(ch.CodeHash)) != 1
	if !ch.SecondaryIdentityID.Valid || mismatch {
		if err := s.store.Queries().IncrementMergeChallengeAttempts(ctx, ch.ID); err != nil {
			return MergeVerifyResult{}, err
		}
		return MergeVerifyResult{}, &MergeError{
			Status:  400,
			Field:   "code",
			Message: "Invalid or expired verification code.",
		}
	}

	secondaryID := uuid.UUID(ch.SecondaryIdentityID.Bytes)
	secondary, err := s.store.Queries().GetIdentityForMerge(ctx, secondaryID)
	if errors.Is(err, pgx.ErrNoRows) {
		return MergeVerifyResult{}, &MergeError{
			Status:  409,
			Field:   "code",
			Message: "That account is no longer available to merge.",
		}
	}
	if err != nil {
		return MergeVerifyResult{}, err
	}
	if secondary.Status != "active" || secondary.IsPlatformAdmin {
		return MergeVerifyResult{}, &MergeError{
			Status:  409,
			Field:   "code",
			Message: "That account cannot be merged.",
		}
	}
	// A merge proves only an email or phone code. It must never close an account that a
	// second factor protects (#632).
	if n, err := s.store.Queries().CountIdentityFactors(ctx, secondaryID); err != nil {
		return MergeVerifyResult{}, err
	} else if n > 0 {
		return MergeVerifyResult{}, &MergeError{Status: 409, Field: "code", Message: "That account uses two-factor sign-in. Sign in to that account and merge this account into it instead."}
	}

	mergeRaw, err := NewToken()
	if err != nil {
		return MergeVerifyResult{}, err
	}
	mergeHash := HashToken(mergeRaw)
	updated, err := s.store.Queries().MarkMergeChallengeVerified(ctx, gen.MarkMergeChallengeVerifiedParams{
		ID:             ch.ID,
		MergeTokenHash: &mergeHash,
		ExpiresAt:      pgtype.Timestamptz{Time: s.now().Add(mergeVerifiedTTL), Valid: true},
	})
	if err != nil {
		return MergeVerifyResult{}, err
	}
	if updated == 0 {
		return MergeVerifyResult{}, &MergeError{
			Status:  400,
			Field:   "code",
			Message: "Invalid or expired verification code.",
		}
	}

	primary, err := s.store.Queries().GetIdentityForMerge(ctx, primaryID)
	if err != nil {
		return MergeVerifyResult{}, err
	}
	primaryTowns, err := loadTownRecords(ctx, s.store.Pool(), primaryID)
	if err != nil {
		return MergeVerifyResult{}, err
	}
	secondaryTowns, err := loadTownRecords(ctx, s.store.Pool(), secondaryID)
	if err != nil {
		return MergeVerifyResult{}, err
	}
	secEmails, err := s.store.Queries().ListIdentityEmails(ctx, secondaryID)
	if err != nil {
		return MergeVerifyResult{}, err
	}
	vesselCount, err := s.store.Queries().CountVesselsByIdentity(ctx, pgUUID(secondaryID))
	if err != nil {
		return MergeVerifyResult{}, err
	}

	var appCount, permitCount int32
	for _, t := range secondaryTowns {
		if err := s.store.WithTenantTx(ctx, t.TenantID, func(q *gen.Queries) error {
			ac, e := q.CountApplicationsByUser(ctx, t.UserID)
			if e != nil {
				return e
			}
			pc, e := q.CountPermitsByHolder(ctx, t.UserID)
			if e != nil {
				return e
			}
			appCount += ac
			permitCount += pc
			return nil
		}); err != nil {
			return MergeVerifyResult{}, err
		}
	}

	conflicts, err := buildMergeConflicts(ctx, func(tid uuid.UUID) ([]gen.ListProfileFieldsForMergeRow, error) {
		var rows []gen.ListProfileFieldsForMergeRow
		err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
			r, e := q.ListProfileFieldsForMerge(ctx)
			rows = r
			return e
		})
		return rows, err
	}, s.store.Queries().GetDocumentFilenamesByIDs, primary, secondary, primaryTowns, secondaryTowns)
	if err != nil {
		return MergeVerifyResult{}, err
	}

	primarySet := make(map[uuid.UUID]bool, len(primaryTowns))
	for _, t := range primaryTowns {
		primarySet[t.TenantID] = true
	}
	townSummaries := make([]MergeTownSummary, 0, len(secondaryTowns))
	for _, t := range secondaryTowns {
		townSummaries = append(townSummaries, MergeTownSummary{
			TenantID: t.TenantID,
			Slug:     t.Slug,
			Name:     t.Name,
			Overlap:  primarySet[t.TenantID],
		})
	}

	emailList := make([]string, 0, len(secEmails))
	var primaryEmailPtr *string
	for _, em := range secEmails {
		if em.IsPrimary {
			e := em.Email
			primaryEmailPtr = &e
		}
		if em.VerifiedAt.Valid || (ch.Channel == mergeChannelEmail && strings.EqualFold(em.Email, ch.Destination)) {
			emailList = append(emailList, em.Email)
		}
	}

	return MergeVerifyResult{
		MergeToken: mergeRaw,
		Secondary: MergeSecondarySummary{
			PrimaryEmail:     primaryEmailPtr,
			Emails:           emailList,
			Phone:            ptrOrNil(secondary.Phone),
			DisplayName:      secondary.DisplayName,
			Towns:            townSummaries,
			VesselCount:      int(vesselCount),
			ApplicationCount: int(appCount),
			PermitCount:      int(permitCount),
		},
		Conflicts: conflicts,
	}, nil
}

// ExecuteMerge atomically merges the verified secondary account into primaryID.
func (s *Service) ExecuteMerge(ctx context.Context, primaryID uuid.UUID, mergeToken string, resolutions map[string]string) (MergeExecuteResult, error) {
	tok := strings.TrimSpace(mergeToken)
	if tok == "" {
		return MergeExecuteResult{}, &MergeError{
			Status:  400,
			Field:   "mergeToken",
			Message: "Invalid or expired merge token.",
		}
	}

	// 1. Unlocked read of challenge before acquiring any row locks (AB-BA deadlock prevention).
	mergeHash := HashToken(tok)
	ch, err := s.store.Queries().GetMergeChallengeByMergeTokenHash(ctx, gen.GetMergeChallengeByMergeTokenHashParams{
		MergeTokenHash:    &mergeHash,
		PrimaryIdentityID: primaryID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return MergeExecuteResult{}, &MergeError{
			Status:  400,
			Field:   "mergeToken",
			Message: "Invalid or expired merge token.",
		}
	}
	if err != nil {
		return MergeExecuteResult{}, err
	}
	if !ch.SecondaryIdentityID.Valid || !ch.VerifiedAt.Valid || ch.ExecutedAt.Valid || s.now().After(ch.ExpiresAt.Time) {
		return MergeExecuteResult{}, &MergeError{
			Status:  400,
			Field:   "mergeToken",
			Message: "Invalid or expired merge token.",
		}
	}
	secondaryID := uuid.UUID(ch.SecondaryIdentityID.Bytes)
	if secondaryID == primaryID {
		return MergeExecuteResult{}, &MergeError{
			Status:  400,
			Field:   "mergeToken",
			Message: "Invalid or expired merge token.",
		}
	}

	delay := mergeRetryDelay
	for attempt := 1; ; attempt++ {
		result, err := s.executeMergeOnce(ctx, primaryID, secondaryID, ch.ID, resolutions)
		if !pgerr.IsLockConflict(err) {
			return result, err
		}
		slog.WarnContext(ctx, "auth: account merge gave way to another request", "attempt", attempt, "err", err)
		if attempt == mergeAttempts {
			return MergeExecuteResult{}, &MergeError{
				Status:  409,
				Message: "Your records are in use. Try again in a moment.",
			}
		}
		select {
		case <-ctx.Done():
			return MergeExecuteResult{}, ctx.Err()
		case <-time.After(delay):
		}
		delay *= 2
	}
}

// A merge locks the person first and then changes almost every type of record. Most other requests
// lock a record first and then link it to a person, so the two can wait for each other. The merge
// gives way: it stops when it waits longer than mergeLockTimeout, rolls back and starts again. The
// timeout is shorter than the deadlock_timeout of PostgreSQL (1 second by default), because the
// request that waits that long first is the one that fails.
const (
	mergeLockTimeout = "300ms"
	mergeAttempts    = 5
	mergeRetryDelay  = 100 * time.Millisecond
)

// executeMergeOnce does the whole merge in one transaction. It can run again after a lock conflict,
// so it must not send an email or call another service before the commit.
func (s *Service) executeMergeOnce(ctx context.Context, primaryID, secondaryID, challengeID uuid.UUID, resolutions map[string]string) (MergeExecuteResult, error) {
	ctx = feed.WithLockConflictsReturned(ctx)
	tx, err := s.store.Pool().Begin(ctx)
	if err != nil {
		return MergeExecuteResult{}, fmt.Errorf("begin merge tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '"+mergeLockTimeout+"'"); err != nil {
		return MergeExecuteResult{}, fmt.Errorf("set merge lock timeout: %w", err)
	}

	// 2. Defer checkout holder FK so invoices and payments update together cleanly.
	if _, err := tx.Exec(ctx, "SET CONSTRAINTS payments_tenant_checkout_holder_key DEFERRED"); err != nil {
		return MergeExecuteResult{}, fmt.Errorf("defer constraint: %w", err)
	}

	q := gen.New(tx)

	// 3. Lock both identities in deterministic ascending ID order.
	lockedIdents, err := q.LockIdentitiesForMerge(ctx, gen.LockIdentitiesForMergeParams{
		ID:   primaryID,
		ID_2: secondaryID,
	})
	if err != nil {
		return MergeExecuteResult{}, err
	}
	if len(lockedIdents) != 2 {
		return MergeExecuteResult{}, &MergeError{
			Status:  409,
			Message: "One of the accounts was already merged or removed.",
		}
	}
	var primaryRow, secondaryRow gen.GetIdentityForMergeRow
	for _, row := range lockedIdents {
		r := gen.GetIdentityForMergeRow{
			ID:              row.ID,
			PrimaryEmail:    row.PrimaryEmail,
			Phone:           row.Phone,
			DisplayName:     row.DisplayName,
			ProfileValues:   row.ProfileValues,
			Status:          row.Status,
			IsPlatformAdmin: row.IsPlatformAdmin,
		}
		if row.ID == primaryID {
			primaryRow = r
		} else if row.ID == secondaryID {
			secondaryRow = r
		}
	}

	// 4. Lock the merge challenge row FOR UPDATE and mark executed.
	lockedCh, err := q.LockMergeChallengeForExecute(ctx, challengeID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return MergeExecuteResult{}, err
	}
	if err != nil || !lockedCh.VerifiedAt.Valid || lockedCh.ExecutedAt.Valid || s.now().After(lockedCh.ExpiresAt.Time) {
		return MergeExecuteResult{}, &MergeError{
			Status:  400,
			Field:   "mergeToken",
			Message: "Invalid or expired merge token.",
		}
	}
	if err := q.MarkMergeChallengeExecuted(ctx, challengeID); err != nil {
		return MergeExecuteResult{}, err
	}

	// 5. Re-check account states under lock.
	if primaryRow.Status != "active" || secondaryRow.Status != "active" || secondaryRow.IsPlatformAdmin {
		return MergeExecuteResult{}, &MergeError{
			Status:  409,
			Message: "One of the accounts cannot be merged in its current state.",
		}
	}
	if n, err := q.CountIdentityFactors(ctx, secondaryID); err != nil {
		return MergeExecuteResult{}, err
	} else if n > 0 {
		return MergeExecuteResult{}, &MergeError{Status: 409, Field: "mergeToken", Message: "That account uses two-factor sign-in. Sign in to that account and merge this account into it instead."}
	}

	// 6. Load town records and all tenant IDs.
	primaryTowns, err := loadTownRecords(ctx, tx, primaryID)
	if err != nil {
		return MergeExecuteResult{}, err
	}
	secondaryTowns, err := loadTownRecords(ctx, tx, secondaryID)
	if err != nil {
		return MergeExecuteResult{}, err
	}
	allTenantIDs, err := q.ListAllTenantIDs(ctx)
	if err != nil {
		return MergeExecuteResult{}, err
	}

	// 7. Re-compute conflicts, validate resolutions, and merge profile/contact values.
	conflicts, err := buildMergeConflicts(ctx, func(tid uuid.UUID) ([]gen.ListProfileFieldsForMergeRow, error) {
		if err := q.SetFeedTenant(ctx, tid.String()); err != nil {
			return nil, err
		}
		return q.ListProfileFieldsForMerge(ctx)
	}, q.GetDocumentFilenamesByIDs, primaryRow, secondaryRow, primaryTowns, secondaryTowns)
	if err != nil {
		return MergeExecuteResult{}, err
	}

	for _, c := range conflicts {
		choice := resolutions[c.Key]
		if choice != mergeChoicePrimary && choice != mergeChoiceSecondary {
			return MergeExecuteResult{}, &MergeError{
				Status:  400,
				Field:   "resolutions." + c.Key,
				Message: "Choose which value to keep for " + c.Label + ".",
			}
		}
	}

	mergedFull, storedMap, mergedDisplayName, mergedPhone := resolveMergedProfile(primaryRow, secondaryRow, conflicts, resolutions)
	rawProfile, err := json.Marshal(storedMap)
	if err != nil {
		return MergeExecuteResult{}, err
	}
	if len(storedMap) == 0 {
		rawProfile = []byte("{}")
	}
	if err := q.UpdateIdentityMergedProfile(ctx, gen.UpdateIdentityMergedProfileParams{
		ID:            primaryID,
		DisplayName:   mergedDisplayName,
		Phone:         mergedPhone,
		ProfileValues: rawProfile,
	}); err != nil {
		return MergeExecuteResult{}, err
	}

	// 8. Transfer emails.
	if lockedCh.Channel == mergeChannelEmail {
		if err := q.VerifyIdentityEmailByAddress(ctx, gen.VerifyIdentityEmailByAddressParams{
			IdentityID: secondaryID,
			Lower:      lockedCh.Destination,
		}); err != nil {
			return MergeExecuteResult{}, err
		}
	}
	hasPrimaryEmail, err := q.IdentityHasPrimaryEmail(ctx, primaryID)
	if err != nil {
		return MergeExecuteResult{}, err
	}
	if hasPrimaryEmail {
		if err := q.DeleteUnverifiedIdentityEmails(ctx, secondaryID); err != nil {
			return MergeExecuteResult{}, err
		}
	}
	secRemainingEmails, err := q.ListIdentityEmails(ctx, secondaryID)
	if err != nil {
		return MergeExecuteResult{}, err
	}
	mergedEmailStrings := make([]string, 0, len(secRemainingEmails))
	for _, em := range secRemainingEmails {
		mergedEmailStrings = append(mergedEmailStrings, em.Email)
	}
	if hasPrimaryEmail {
		if err := q.MoveIdentityEmailsAsAliases(ctx, gen.MoveIdentityEmailsAsAliasesParams{
			IdentityID:   secondaryID,
			IdentityID_2: primaryID,
		}); err != nil {
			return MergeExecuteResult{}, err
		}
	} else {
		if err := q.MoveIdentityEmailsKeepPrimary(ctx, gen.MoveIdentityEmailsKeepPrimaryParams{
			IdentityID:   secondaryID,
			IdentityID_2: primaryID,
		}); err != nil {
			return MergeExecuteResult{}, err
		}
	}

	// 9. Global transfers (rls=false).
	movedVessels, err := q.MergeMoveVessels(ctx, gen.MergeMoveVesselsParams{
		IdentityID:   pgUUID(secondaryID),
		IdentityID_2: pgUUID(primaryID),
	})
	if err != nil {
		return MergeExecuteResult{}, err
	}
	if err := mergeGlobalIdentityOwnedData(ctx, q, primaryID, secondaryID); err != nil {
		return MergeExecuteResult{}, err
	}

	// 10. Per-town RLS-scoped transfers across all tenants.
	primaryByTenant := make(map[uuid.UUID]townRecord, len(primaryTowns))
	for _, t := range primaryTowns {
		primaryByTenant[t.TenantID] = t
	}
	secondaryByTenant := make(map[uuid.UUID]townRecord, len(secondaryTowns))
	for _, t := range secondaryTowns {
		secondaryByTenant[t.TenantID] = t
	}

	var mergedTownCount int
	var mergedTownSlugs []string
	var survivingActiveTowns []townRecord

	for _, tid := range allTenantIDs {
		if err := q.SetFeedTenant(ctx, tid.String()); err != nil {
			return MergeExecuteResult{}, err
		}
		pRec, hasP := primaryByTenant[tid]
		sRec, hasS := secondaryByTenant[tid]

		switch {
		case !hasP && hasS:
			// Case A: Move secondary's town record to primary.
			if err := q.MergeMoveTownUserToIdentity(ctx, gen.MergeMoveTownUserToIdentityParams{
				ID:         sRec.UserID,
				IdentityID: primaryID,
			}); err != nil {
				return MergeExecuteResult{}, err
			}
			mergedTownCount++
			mergedTownSlugs = append(mergedTownSlugs, sRec.Slug)
			if sRec.Status == "active" {
				survivingActiveTowns = append(survivingActiveTowns, sRec)
			}

		case hasP && hasS:
			// Case B: Symmetric last-active-admin check, flag merge, dedupe, reassign FKs, delete secondary user.
			if err := q.MergeLockApplications(ctx, sRec.UserID); err != nil {
				return MergeExecuteResult{}, err
			}
			if err := q.MergeLockPayments(ctx, sRec.UserID); err != nil {
				return MergeExecuteResult{}, err
			}
			if err := q.MergeLockInvoices(ctx, sRec.UserID); err != nil {
				return MergeExecuteResult{}, err
			}
			if err := q.MergeLockCharges(ctx, sRec.UserID); err != nil {
				return MergeExecuteResult{}, err
			}
			members, err := q.MergeLockTownUsers(ctx, gen.MergeLockTownUsersParams{
				PrimaryUserID: pRec.UserID, PrimaryIdentityID: primaryID,
				SecondaryUserID: sRec.UserID, SecondaryIdentityID: secondaryID,
			})
			if err != nil {
				return MergeExecuteResult{}, err
			}
			if len(members) != 2 {
				return MergeExecuteResult{}, &MergeError{Status: 409, Message: "The accounts changed. Start the merge again."}
			}
			for _, member := range members {
				rec := &pRec
				if member.ID == sRec.UserID {
					rec = &sRec
				}
				rec.Role, rec.Status, rec.Permissions = member.Role, member.Status, member.Permissions
				rec.AccountAllowed, rec.AccountLimitCents = member.AccountAllowed, member.AccountLimitCents
			}
			pBlockedAdmin := sRec.Status == "deactivated" && pRec.Status == "active" && pRec.Role == RoleAdmin
			sBlockedAdmin := pRec.Status == "deactivated" && sRec.Status == "active" && sRec.Role == RoleAdmin
			if pBlockedAdmin || sBlockedAdmin {
				adminID := pRec.UserID
				if sBlockedAdmin {
					adminID = sRec.UserID
				}
				if _, err := q.LockMemberForRole(ctx, adminID); err != nil {
					return MergeExecuteResult{}, err
				}
				others, err := q.LockOtherActiveAdmins(ctx, adminID)
				if err != nil {
					return MergeExecuteResult{}, err
				}
				if len(others) == 0 {
					return MergeExecuteResult{}, &MergeError{
						Status:  409,
						Message: fmt.Sprintf("Cannot merge accounts because %s would have no active administrator left.", pRec.Name),
					}
				}
			}

			role := pRec.Role
			perms := append([]string{}, pRec.Permissions...)
			if sRec.Role == RoleAdmin && sRec.Status == "active" {
				role = RoleAdmin
				for _, perm := range sRec.Permissions {
					if !slices.Contains(perms, perm) {
						perms = append(perms, perm)
					}
				}
			}
			if perms == nil {
				perms = []string{}
			}
			status := pRec.Status
			if sRec.Status == "deactivated" {
				status = "deactivated"
			}
			accountAllowed, accountLimitCents := mergeAccountSettings(pRec, sRec)
			if err := q.MergeUpdateTownUserFlags(ctx, gen.MergeUpdateTownUserFlagsParams{
				ID:                pRec.UserID,
				Role:              role,
				Status:            status,
				Permissions:       perms,
				AccountAllowed:    accountAllowed,
				AccountLimitCents: accountLimitCents,
			}); err != nil {
				return MergeExecuteResult{}, err
			}

			if err := mergeTownUserData(ctx, q, pRec.UserID, sRec.UserID); err != nil {
				return MergeExecuteResult{}, err
			}
			if err := q.MergeDeleteSecondaryTownUser(ctx, sRec.UserID); err != nil {
				return MergeExecuteResult{}, err
			}
			mergedTownCount++
			mergedTownSlugs = append(mergedTownSlugs, sRec.Slug)
			if status == "active" {
				pRec.Role = role
				pRec.Status = status
				survivingActiveTowns = append(survivingActiveTowns, pRec)
			}

		case hasP && !hasS:
			if pRec.Status == "active" {
				survivingActiveTowns = append(survivingActiveTowns, pRec)
			}
		}

		if err := mergeTenantIdentityRefs(ctx, q, primaryID, secondaryID); err != nil {
			return MergeExecuteResult{}, err
		}
	}

	// 11. Conditional permit auto-clear across ALL active primary towns.
	for _, t := range survivingActiveTowns {
		if err := q.SetFeedTenant(ctx, t.TenantID.String()); err != nil {
			return MergeExecuteResult{}, err
		}
		pfRows, err := q.ListProfileFields(ctx)
		if err != nil {
			return MergeExecuteResult{}, err
		}
		schema := make([]profile.ProfileField, 0, len(pfRows))
		for _, r := range pfRows {
			schema = append(schema, profile.ProfileField{
				Key:         r.FieldKey,
				Label:       r.Label,
				Type:        r.FieldType,
				Requirement: r.Requirement,
				BuiltIn:     r.BuiltIn,
				Position:    int(r.Position),
			})
		}
		if profile.ProfileComplete(schema, mergedFull) {
			cleared, err := q.ClearConditionalForHolder(ctx, t.UserID)
			if err != nil {
				return MergeExecuteResult{}, err
			}
			if err := feed.RecordConditionalCleared(ctx, q, t.TenantID, cleared); err != nil {
				return MergeExecuteResult{}, err
			}
		}
	}

	// 12. Audit & Logbook.
	survivingEmails, err := q.ListIdentityEmails(ctx, primaryID)
	if err != nil {
		return MergeExecuteResult{}, err
	}
	survivingEmail := ""
	for _, em := range survivingEmails {
		if em.IsPrimary {
			survivingEmail = em.Email
			break
		}
	}
	if survivingEmail == "" && len(survivingEmails) > 0 {
		survivingEmail = survivingEmails[0].Email
	}

	auditDetail, _ := json.Marshal(map[string]any{
		"survivingIdentityId": primaryID,
		"mergedIdentityId":    secondaryID,
		"mergedEmails":        mergedEmailStrings,
		"mergedTowns":         mergedTownSlugs,
	})
	if err := q.InsertPlatformAudit(ctx, gen.InsertPlatformAuditParams{
		ActorAdminID: pgUUID(primaryID),
		ActorEmail:   survivingEmail,
		Action:       AuditAccountMerged,
		Detail:       auditDetail,
	}); err != nil {
		return MergeExecuteResult{}, err
	}

	actorName := feed.Or(feed.PersonName(deref(mergedDisplayName), survivingEmail, deref(mergedPhone)), "A resident")
	for _, t := range survivingActiveTowns {
		if err := q.SetFeedTenant(ctx, t.TenantID.String()); err != nil {
			return MergeExecuteResult{}, err
		}
		uid := t.UserID
		iid := primaryID
		if err := feed.Record(ctx, q, t.TenantID, feed.Event{
			Kind:            "person.accounts_merged",
			ActorKind:       feed.ActorResident,
			ActorUserID:     &uid,
			ActorIdentityID: &iid,
			ActorName:       actorName,
			SubjectUserID:   &uid,
			SubjectName:     actorName,
			Summary:         actorName + " merged another account into theirs",
			Link:            "/admin/users/" + uid.String(),
			Detail:          map[string]any{"mergedEmails": mergedEmailStrings},
		}); err != nil {
			return MergeExecuteResult{}, err
		}
	}

	// 13. Delete secondary identity.
	if err := q.MergeDeleteIdentity(ctx, secondaryID); err != nil {
		return MergeExecuteResult{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return MergeExecuteResult{}, fmt.Errorf("commit merge tx: %w", err)
	}

	// 14. Post-commit session cleanup for merged secondary identity.
	if err := s.invalidate(secondaryID); err != nil {
		slog.ErrorContext(ctx, "auth: invalidate merged secondary sessions", "err", err)
	}

	return MergeExecuteResult{
		SurvivingIdentityID: primaryID,
		Emails:              toIdentityEmailRecords(survivingEmails),
		MergedTownCount:     mergedTownCount,
		MovedVesselCount:    int(movedVessels),
	}, nil
}

func (s *Service) newMergeChallengeSecrets() (challengeToken, code string, expiresAt pgtype.Timestamptz, err error) {
	challengeToken, err = NewToken()
	if err != nil {
		return "", "", pgtype.Timestamptz{}, err
	}
	code, err = generate6DigitCode()
	if err != nil {
		return "", "", pgtype.Timestamptz{}, err
	}
	expiresAt = pgtype.Timestamptz{Time: s.now().Add(mergeChallengeTTL), Valid: true}
	return challengeToken, code, expiresAt, nil
}

func toIdentityEmailRecords(rows []gen.IdentityEmail) []IdentityEmailRecord {
	out := make([]IdentityEmailRecord, 0, len(rows))
	for _, r := range rows {
		var vat *time.Time
		if r.VerifiedAt.Valid {
			t := r.VerifiedAt.Time
			vat = &t
		}
		out = append(out, IdentityEmailRecord{
			ID:         r.ID,
			Email:      r.Email,
			IsPrimary:  r.IsPrimary,
			Verified:   r.VerifiedAt.Valid,
			VerifiedAt: vat,
		})
	}
	return out
}

type queryRunner interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func loadTownRecords(ctx context.Context, db queryRunner, identityID uuid.UUID) ([]townRecord, error) {
	rows, err := db.Query(ctx,
		`SELECT user_id, tenant_id, slug, name, role, status, permissions, account_allowed, account_limit_cents
		 FROM identity_town_records($1)`, identityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []townRecord
	for rows.Next() {
		var r townRecord
		if err := rows.Scan(
			&r.UserID, &r.TenantID, &r.Slug, &r.Name, &r.Role, &r.Status,
			&r.Permissions, &r.AccountAllowed, &r.AccountLimitCents,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type mergeFieldMeta struct {
	label     string
	fieldType string
	townNames []string
}

var builtinMergeFieldOrder = map[string]int{
	"full_name":        0,
	"phone":            1,
	"mailing_address":  2,
	"seasonal_address": 3,
}

var builtinMergeFieldMeta = map[string]struct{ label, fieldType string }{
	"full_name":        {label: "Full name", fieldType: "text"},
	"phone":            {label: "Phone", fieldType: "text"},
	"mailing_address":  {label: "Mailing address", fieldType: "address"},
	"seasonal_address": {label: "Seasonal address", fieldType: "address"},
}

func buildMergeConflicts(
	ctx context.Context,
	readFields func(tid uuid.UUID) ([]gen.ListProfileFieldsForMergeRow, error),
	readDocFilenames func(ctx context.Context, ids []uuid.UUID) ([]gen.GetDocumentFilenamesByIDsRow, error),
	primary, secondary gen.GetIdentityForMergeRow,
	primaryTowns, secondaryTowns []townRecord,
) ([]MergeFieldConflict, error) {
	secondaryTownSet := make(map[uuid.UUID]bool, len(secondaryTowns))
	for _, t := range secondaryTowns {
		secondaryTownSet[t.TenantID] = true
	}

	fieldMeta := map[string]*mergeFieldMeta{}
	for _, t := range primaryTowns {
		if !secondaryTownSet[t.TenantID] {
			continue
		}
		rows, err := readFields(t.TenantID)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			meta, ok := fieldMeta[r.FieldKey]
			if !ok {
				fieldMeta[r.FieldKey] = &mergeFieldMeta{
					label:     r.Label,
					fieldType: r.FieldType,
					townNames: []string{t.Name},
				}
				continue
			}
			if !slices.Contains(meta.townNames, t.Name) {
				meta.townNames = append(meta.townNames, t.Name)
			}
		}
	}

	pVals := effectiveProfileMap(primary)
	sVals := effectiveProfileMap(secondary)

	keys := make([]string, 0, len(pVals))
	for k := range pVals {
		if _, ok := sVals[k]; ok {
			keys = append(keys, k)
		}
	}
	sortKeysForMerge(keys)

	type rawConflict struct {
		key       string
		label     string
		fieldType string
		townNames []string
		pv        any
		sv        any
	}
	var rawConflicts []rawConflict
	docUUIDSet := map[uuid.UUID]bool{}

	for _, k := range keys {
		pv, sv := pVals[k], sVals[k]
		if mergeValueBlank(pv) || mergeValueBlank(sv) {
			continue
		}
		label, fieldType := "", ""
		townNames := []string{}
		if meta, ok := fieldMeta[k]; ok {
			label, fieldType = meta.label, meta.fieldType
			townNames = append(townNames, meta.townNames...)
		} else if b, ok := builtinMergeFieldMeta[k]; ok {
			label, fieldType = b.label, b.fieldType
		} else {
			label = humanizeFieldKey(k)
			fieldType = inferMergeFieldType(pv)
		}
		if mergeValuesEqual(fieldType, k, pv, sv) {
			continue
		}
		if fieldType == "document" {
			for _, idStr := range append(fields.DocumentIDs(pv), fields.DocumentIDs(sv)...) {
				if uid, err := uuid.Parse(strings.TrimSpace(idStr)); err == nil {
					docUUIDSet[uid] = true
				}
			}
		}
		rawConflicts = append(rawConflicts, rawConflict{
			key:       k,
			label:     label,
			fieldType: fieldType,
			townNames: townNames,
			pv:        pv,
			sv:        sv,
		})
	}

	docNames := map[string]string{}
	if len(docUUIDSet) > 0 {
		ids := make([]uuid.UUID, 0, len(docUUIDSet))
		for id := range docUUIDSet {
			ids = append(ids, id)
		}
		rows, err := readDocFilenames(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			docNames[r.ID.String()] = r.OriginalFilename
		}
	}

	out := make([]MergeFieldConflict, 0, len(rawConflicts))
	for _, rc := range rawConflicts {
		out = append(out, MergeFieldConflict{
			Key:              rc.key,
			Label:            rc.label,
			FieldType:        rc.fieldType,
			TownNames:        rc.townNames,
			PrimaryDisplay:   formatMergeDisplayValue(rc.fieldType, rc.key, rc.pv, docNames),
			SecondaryDisplay: formatMergeDisplayValue(rc.fieldType, rc.key, rc.sv, docNames),
		})
	}
	return out, nil
}

func resolveMergedProfile(
	primary, secondary gen.GetIdentityForMergeRow,
	conflicts []MergeFieldConflict,
	resolutions map[string]string,
) (full map[string]any, stored map[string]any, displayName *string, phoneOut *string) {
	pVals := effectiveProfileMap(primary)
	sVals := effectiveProfileMap(secondary)

	conflictChoice := make(map[string]string, len(conflicts))
	for _, c := range conflicts {
		conflictChoice[c.Key] = resolutions[c.Key]
	}

	full = maps.Clone(pVals)
	if full == nil {
		full = map[string]any{}
	}
	for k, sv := range sVals {
		if mergeValueBlank(sv) {
			continue
		}
		pv, pExists := pVals[k]
		if !pExists || mergeValueBlank(pv) {
			full[k] = sv
			continue
		}
		if conflictChoice[k] == mergeChoiceSecondary {
			full[k] = sv
		}
	}

	if v, ok := full["full_name"].(string); ok && strings.TrimSpace(v) != "" {
		trimmed := strings.TrimSpace(v)
		full["full_name"] = trimmed
		displayName = &trimmed
	} else {
		displayName = primary.DisplayName
	}

	stored = maps.Clone(full)
	if v, ok := full[profile.PhoneKey].(string); ok && strings.TrimSpace(v) != "" {
		if e164, err := phone.Normalize(v); err == nil {
			full[profile.PhoneKey] = e164
			phoneOut = &e164
			delete(stored, profile.PhoneKey)
		} else {
			phoneOut = ptrOrNil(primary.Phone)
		}
	} else {
		delete(stored, profile.PhoneKey)
		phoneOut = ptrOrNil(primary.Phone)
	}

	return full, stored, displayName, phoneOut
}

func decodeProfileMap(raw []byte) map[string]any {
	out := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	if out == nil {
		out = map[string]any{}
	}
	return out
}

func effectiveProfileMap(ident gen.GetIdentityForMergeRow) map[string]any {
	m := decodeProfileMap(ident.ProfileValues)
	if s, ok := m["full_name"].(string); !ok || strings.TrimSpace(s) == "" {
		if ident.DisplayName != nil && strings.TrimSpace(*ident.DisplayName) != "" {
			m["full_name"] = strings.TrimSpace(*ident.DisplayName)
		} else {
			delete(m, "full_name")
		}
	}
	if strings.TrimSpace(ident.Phone) != "" {
		m[profile.PhoneKey] = ident.Phone
	} else if s, ok := m[profile.PhoneKey].(string); !ok || strings.TrimSpace(s) == "" {
		delete(m, profile.PhoneKey)
	}
	return m
}

func sortKeysForMerge(keys []string) {
	sort.Slice(keys, func(i, j int) bool {
		oi, oki := builtinMergeFieldOrder[keys[i]]
		oj, okj := builtinMergeFieldOrder[keys[j]]
		if oki && okj {
			return oi < oj
		}
		if oki != okj {
			return oki
		}
		return keys[i] < keys[j]
	})
}

func mergeValueBlank(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(t) == ""
	case []string:
		for _, s := range t {
			if strings.TrimSpace(s) != "" {
				return false
			}
		}
		return true
	case []any:
		return len(fields.DocumentIDs(t)) == 0
	case map[string]any:
		for _, val := range t {
			if s, ok := val.(string); ok && strings.TrimSpace(s) != "" {
				return false
			}
			if _, ok := val.(string); !ok && val != nil {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func mergeValuesEqual(fieldType, key string, pv, sv any) bool {
	if key == profile.PhoneKey {
		ps, pok := pv.(string)
		ss, sok := sv.(string)
		if pok && sok {
			pe, perr := phone.Normalize(ps)
			se, serr := phone.Normalize(ss)
			if perr == nil && serr == nil {
				return pe == se
			}
			return strings.TrimSpace(ps) == strings.TrimSpace(ss)
		}
	}
	if fieldType == "document" {
		return slices.Equal(fields.DocumentIDs(pv), fields.DocumentIDs(sv))
	}
	if fieldType == "address" {
		pm, pok := pv.(map[string]any)
		sm, sok := sv.(map[string]any)
		if pok && sok {
			for _, part := range []string{"street", "street2", "city", "state", "zip"} {
				ps, _ := pm[part].(string)
				ss, _ := sm[part].(string)
				if strings.TrimSpace(ps) != strings.TrimSpace(ss) {
					return false
				}
			}
			return true
		}
	}
	if ps, pok := pv.(string); pok {
		if ss, sok := sv.(string); sok {
			return strings.TrimSpace(ps) == strings.TrimSpace(ss)
		}
	}
	pb, perr := json.Marshal(pv)
	sb, serr := json.Marshal(sv)
	if perr == nil && serr == nil {
		return string(pb) == string(sb)
	}
	return reflect.DeepEqual(pv, sv)
}

func formatMergeDisplayValue(fieldType, key string, v any, docNames map[string]string) string {
	if key == profile.PhoneKey {
		if s, ok := v.(string); ok {
			if e164, err := phone.Normalize(s); err == nil {
				return phone.Format(e164)
			}
			return strings.TrimSpace(s)
		}
	}
	if fieldType == "document" {
		ids := fields.DocumentIDs(v)
		names := make([]string, 0, len(ids))
		for _, idStr := range ids {
			name := docNames[strings.TrimSpace(idStr)]
			if name == "" {
				name = "Uploaded document"
			}
			names = append(names, name)
		}
		return strings.Join(names, ", ")
	}
	if fieldType == "address" {
		if m, ok := v.(map[string]any); ok {
			return formatAddressDisplay(m)
		}
	}
	switch t := v.(type) {
	case bool:
		if t {
			return "Yes"
		}
		return "No"
	case string:
		return strings.TrimSpace(t)
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case map[string]any:
		return formatAddressDisplay(t)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprint(v)
		}
		return string(b)
	}
}

func formatAddressDisplay(m map[string]any) string {
	get := func(k string) string {
		s, _ := m[k].(string)
		return strings.TrimSpace(s)
	}
	var parts []string
	if s := get("street"); s != "" {
		parts = append(parts, s)
	}
	if s := get("street2"); s != "" {
		parts = append(parts, s)
	}
	city, state, zip := get("city"), get("state"), get("zip")
	if city != "" {
		parts = append(parts, city)
	}
	stateZip := strings.TrimSpace(strings.Join(nonEmptyStrings(state, zip), " "))
	if stateZip != "" {
		parts = append(parts, stateZip)
	}
	if len(parts) > 0 {
		return strings.Join(parts, ", ")
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func nonEmptyStrings(xs ...string) []string {
	var out []string
	for _, x := range xs {
		if x != "" {
			out = append(out, x)
		}
	}
	return out
}

func inferMergeFieldType(v any) string {
	switch v.(type) {
	case bool:
		return "boolean"
	case float64, int, int64, json.Number:
		return "number"
	case map[string]any:
		return "address"
	default:
		return "text"
	}
}

func humanizeFieldKey(key string) string {
	s := strings.ReplaceAll(strings.TrimSpace(key), "_", " ")
	s = strings.ReplaceAll(s, "-", " ")
	if s == "" {
		return key
	}
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

func mergeAccountSettings(pRec, sRec townRecord) (bool, *int32) {
	allowed := pRec.AccountAllowed || sRec.AccountAllowed
	if !allowed {
		return false, nil
	}
	pUnlimited := pRec.AccountAllowed && pRec.AccountLimitCents == nil
	sUnlimited := sRec.AccountAllowed && sRec.AccountLimitCents == nil
	if pUnlimited || sUnlimited {
		return true, nil
	}
	var best int32
	var hasBest bool
	if pRec.AccountAllowed && pRec.AccountLimitCents != nil {
		best = *pRec.AccountLimitCents
		hasBest = true
	}
	if sRec.AccountAllowed && sRec.AccountLimitCents != nil {
		if !hasBest || *sRec.AccountLimitCents > best {
			best = *sRec.AccountLimitCents
			hasBest = true
		}
	}
	if !hasBest {
		return true, nil
	}
	return true, &best
}

func runMergeSteps(steps ...func() error) error {
	for _, fn := range steps {
		if err := fn(); err != nil {
			return err
		}
	}
	return nil
}

func mergeGlobalIdentityOwnedData(ctx context.Context, q *gen.Queries, primaryID, secondaryID uuid.UUID) error {
	pPG, sPG := pgUUID(primaryID), pgUUID(secondaryID)
	return runMergeSteps(
		func() error {
			return q.MergeMoveInsurancePolicies(ctx, gen.MergeMoveInsurancePoliciesParams{IdentityID: sPG, IdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveDocuments(ctx, gen.MergeMoveDocumentsParams{IdentityID: secondaryID, IdentityID_2: primaryID})
		},
		func() error {
			return q.MergeMoveInsuranceExtractions(ctx, gen.MergeMoveInsuranceExtractionsParams{IdentityID: secondaryID, IdentityID_2: primaryID})
		},
		func() error {
			return q.MergeMoveVesselPhotosByIdentity(ctx, gen.MergeMoveVesselPhotosByIdentityParams{UploaderIdentityID: sPG, UploaderIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTrackerEmailOptOut(ctx, gen.MergeMoveTrackerEmailOptOutParams{PrimaryIdentityID: primaryID, SecondaryIdentityID: secondaryID})
		},
		func() error { return q.MergeDeleteSecondaryTrackerEmailOptOut(ctx, secondaryID) },
		func() error {
			return q.MergeMoveGlobalIdentityRefs(ctx, gen.MergeMoveGlobalIdentityRefsParams{CreatedByIdentityID: sPG, CreatedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTrackerAttachments(ctx, gen.MergeMoveTrackerAttachmentsParams{UploaderIdentityID: sPG, UploaderIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTrackerComments(ctx, gen.MergeMoveTrackerCommentsParams{AuthorIdentityID: sPG, AuthorIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTrackerUnsubscribeTokens(ctx, gen.MergeMoveTrackerUnsubscribeTokensParams{IdentityID: secondaryID, IdentityID_2: primaryID})
		},
		func() error {
			return q.MergeMoveTrackerItemEvents(ctx, gen.MergeMoveTrackerItemEventsParams{ActorIdentityID: sPG, ActorIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTrackerItems(ctx, gen.MergeMoveTrackerItemsParams{ReporterIdentityID: sPG, ReporterIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveComplianceDevices(ctx, gen.MergeMoveComplianceDevicesParams{OwnerIdentityID: sPG, OwnerIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveComplianceEvidence(ctx, gen.MergeMoveComplianceEvidenceParams{RecordedByIdentityID: sPG, RecordedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveComplianceProgram(ctx, gen.MergeMoveComplianceProgramParams{AdoptedByIdentityID: sPG, AdoptedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveComplianceReviews(ctx, gen.MergeMoveComplianceReviewsParams{ReviewerIdentityID: sPG, ReviewerIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveComplianceTraining(ctx, gen.MergeMoveComplianceTrainingParams{IdentityID: secondaryID, IdentityID_2: primaryID})
		},
		func() error {
			return q.MergeMoveAuthorityFacts(ctx, gen.MergeMoveAuthorityFactsParams{ProposerIdentityID: sPG, ProposerIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveAuthorityFields(ctx, gen.MergeMoveAuthorityFieldsParams{ProposerIdentityID: sPG, ProposerIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveAuthorityLogos(ctx, gen.MergeMoveAuthorityLogosParams{ProposerIdentityID: sPG, ProposerIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveResearchSettings(ctx, gen.MergeMoveResearchSettingsParams{UpdatedByIdentityID: sPG, UpdatedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveOrganizationsCreatedByIdentity(ctx, gen.MergeMoveOrganizationsCreatedByIdentityParams{CreatedByIdentityID: sPG, CreatedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMovePlatformAuditLog(ctx, gen.MergeMovePlatformAuditLogParams{ActorAdminID: sPG, ActorAdminID_2: pPG})
		},
		func() error { return q.MergeDeleteIdentityAuthTokens(ctx, secondaryID) },
	)
}

func mergeTownUserData(ctx context.Context, q *gen.Queries, primaryUserID, secondaryUserID uuid.UUID) error {
	pPG, sPG := pgUUID(primaryUserID), pgUUID(secondaryUserID)
	return runMergeSteps(
		// Deduplicate read-receipt and recipient tables.
		func() error {
			return q.MergeDedupeAppMessageReadsUpdate(ctx, gen.MergeDedupeAppMessageReadsUpdateParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		func() error {
			return q.MergeDedupeAppMessageReadsDelete(ctx, gen.MergeDedupeAppMessageReadsDeleteParams{SecondaryUserID: secondaryUserID, PrimaryUserID: primaryUserID})
		},
		func() error {
			return q.MergeMoveAppMessageReads(ctx, gen.MergeMoveAppMessageReadsParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		func() error {
			return q.MergeDedupeVesselMessageReadsUpdate(ctx, gen.MergeDedupeVesselMessageReadsUpdateParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		func() error {
			return q.MergeDedupeVesselMessageReadsDelete(ctx, gen.MergeDedupeVesselMessageReadsDeleteParams{SecondaryUserID: secondaryUserID, PrimaryUserID: primaryUserID})
		},
		func() error {
			return q.MergeMoveVesselMessageReads(ctx, gen.MergeMoveVesselMessageReadsParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		func() error {
			return q.MergeDedupeBroadcastRecipientsUpdate(ctx, gen.MergeDedupeBroadcastRecipientsUpdateParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		func() error {
			return q.MergeDedupeBroadcastRecipientsDelete(ctx, gen.MergeDedupeBroadcastRecipientsDeleteParams{SecondaryUserID: secondaryUserID, PrimaryUserID: primaryUserID})
		},
		func() error {
			return q.MergeMoveBroadcastRecipients(ctx, gen.MergeMoveBroadcastRecipientsParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		// Reconcile person_threads and person_message_reads BEFORE deleting overlapping secondary thread.
		func() error {
			return q.MergeMoveOverlappingPersonMessages(ctx, gen.MergeMoveOverlappingPersonMessagesParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		func() error {
			return q.MergeUpdateOverlappingPersonThreads(ctx, gen.MergeUpdateOverlappingPersonThreadsParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		func() error {
			return q.MergeReconcileOverlappingPersonMessageReads(ctx, gen.MergeReconcileOverlappingPersonMessageReadsParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		func() error {
			return q.MergeDeleteOverlappingSecondaryPersonThreads(ctx, gen.MergeDeleteOverlappingSecondaryPersonThreadsParams{SecondaryUserID: secondaryUserID, PrimaryUserID: primaryUserID})
		},
		func() error {
			return q.MergeDedupePersonMessageReadsUpdate(ctx, gen.MergeDedupePersonMessageReadsUpdateParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		func() error {
			return q.MergeDedupePersonMessageReadsDelete(ctx, gen.MergeDedupePersonMessageReadsDeleteParams{SecondaryUserID: secondaryUserID, PrimaryUserID: primaryUserID})
		},
		func() error {
			return q.MergeMovePersonMessageReads(ctx, gen.MergeMovePersonMessageReadsParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		func() error {
			return q.MergeMovePersonThreads(ctx, gen.MergeMovePersonThreadsParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		// Reconcile mooring_threads and mooring_message_reads BEFORE deleting overlapping secondary thread.
		func() error {
			return q.MergeMoveOverlappingMooringMessages(ctx, gen.MergeMoveOverlappingMooringMessagesParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		func() error {
			return q.MergeUpdateOverlappingMooringThreads(ctx, gen.MergeUpdateOverlappingMooringThreadsParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		func() error {
			return q.MergeReconcileOverlappingMooringMessageReads(ctx, gen.MergeReconcileOverlappingMooringMessageReadsParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		func() error {
			return q.MergeDeleteOverlappingSecondaryMooringThreads(ctx, gen.MergeDeleteOverlappingSecondaryMooringThreadsParams{SecondaryUserID: secondaryUserID, PrimaryUserID: primaryUserID})
		},
		func() error {
			return q.MergeDedupeMooringMessageReadsUpdate(ctx, gen.MergeDedupeMooringMessageReadsUpdateParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		func() error {
			return q.MergeDedupeMooringMessageReadsDelete(ctx, gen.MergeDedupeMooringMessageReadsDeleteParams{SecondaryUserID: secondaryUserID, PrimaryUserID: primaryUserID})
		},
		func() error {
			return q.MergeMoveMooringMessageReads(ctx, gen.MergeMoveMooringMessageReadsParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		func() error {
			return q.MergeMoveMooringThreads(ctx, gen.MergeMoveMooringThreadsParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		// Reassign all remaining users(id) foreign key columns.
		func() error {
			return q.MergeMovePermitsHolder(ctx, gen.MergeMovePermitsHolderParams{HolderUserID: secondaryUserID, HolderUserID_2: primaryUserID})
		},
		func() error {
			return q.MergeMovePermitApplicationsUser(ctx, gen.MergeMovePermitApplicationsUserParams{UserID: secondaryUserID, UserID_2: primaryUserID})
		},
		func() error {
			return q.MergeMovePermitApplicationEventsActorUser(ctx, gen.MergeMovePermitApplicationEventsActorUserParams{ActorUserID: sPG, ActorUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveApplicationMessagesAuthorUser(ctx, gen.MergeMoveApplicationMessagesAuthorUserParams{AuthorUserID: sPG, AuthorUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveChargesUsers(ctx, gen.MergeMoveChargesUsersParams{HolderUserID: secondaryUserID, HolderUserID_2: primaryUserID})
		},
		func() error {
			return q.MergeMoveInvoicesUsers(ctx, gen.MergeMoveInvoicesUsersParams{HolderUserID: secondaryUserID, HolderUserID_2: primaryUserID})
		},
		func() error {
			return q.MergeMovePaymentsUsers(ctx, gen.MergeMovePaymentsUsersParams{HolderUserID: secondaryUserID, HolderUserID_2: primaryUserID})
		},
		func() error {
			return q.MergeMovePaymentRefundsUser(ctx, gen.MergeMovePaymentRefundsUserParams{RequestedBy: sPG, RequestedBy_2: pPG})
		},
		func() error {
			return q.MergeMovePurchaseTokensUser(ctx, gen.MergeMovePurchaseTokensUserParams{HolderUserID: secondaryUserID, HolderUserID_2: primaryUserID})
		},
		func() error {
			return q.MergeMoveSalesUsers(ctx, gen.MergeMoveSalesUsersParams{HolderUserID: secondaryUserID, HolderUserID_2: primaryUserID})
		},
		func() error {
			return q.MergeMoveBroadcastsSenderUser(ctx, gen.MergeMoveBroadcastsSenderUserParams{SenderUserID: sPG, SenderUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveEmailMessagesRecipientUser(ctx, gen.MergeMoveEmailMessagesRecipientUserParams{RecipientUserID: sPG, RecipientUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveMooringsOwnerUser(ctx, gen.MergeMoveMooringsOwnerUserParams{OwnerUserID: sPG, OwnerUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveMooringInspectionsUser(ctx, gen.MergeMoveMooringInspectionsUserParams{RecordedByUserID: sPG, RecordedByUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveMooringPositionChecksUsers(ctx, gen.MergeMoveMooringPositionChecksUsersParams{AdoptedByUserID: sPG, AdoptedByUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveMooringMessagesAuthorUser(ctx, gen.MergeMoveMooringMessagesAuthorUserParams{AuthorUserID: sPG, AuthorUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveMooringPhotosUploaderUser(ctx, gen.MergeMoveMooringPhotosUploaderUserParams{UploaderUserID: sPG, UploaderUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveMooringPhotoDraftsUploaderUser(ctx, gen.MergeMoveMooringPhotoDraftsUploaderUserParams{UploaderUserID: sPG, UploaderUserID_2: pPG})
		},
		func() error {
			return q.MergeMovePersonMessagesAuthorUser(ctx, gen.MergeMovePersonMessagesAuthorUserParams{AuthorUserID: sPG, AuthorUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveVesselThreadsOwnerUser(ctx, gen.MergeMoveVesselThreadsOwnerUserParams{OwnerUserID: secondaryUserID, OwnerUserID_2: primaryUserID})
		},
		func() error {
			return q.MergeMoveVesselMessagesAuthorUser(ctx, gen.MergeMoveVesselMessagesAuthorUserParams{AuthorUserID: sPG, AuthorUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveVesselPhotosUploaderUser(ctx, gen.MergeMoveVesselPhotosUploaderUserParams{UploaderUserID: sPG, UploaderUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveVesselPhotoDraftsUploaderUser(ctx, gen.MergeMoveVesselPhotoDraftsUploaderUserParams{UploaderUserID: sPG, UploaderUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveVesselTenderLinksRecordedByUser(ctx, gen.MergeMoveVesselTenderLinksRecordedByUserParams{RecordedByUserID: sPG, RecordedByUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveEvidenceRecordsUsers(ctx, gen.MergeMoveEvidenceRecordsUsersParams{CheckedByUserID: sPG, CheckedByUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveEvidenceRecordsPerson(ctx, gen.MergeMoveEvidenceRecordsPersonParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		func() error {
			return q.MergeMovePatonsCreatedByUser(ctx, gen.MergeMovePatonsCreatedByUserParams{CreatedByUserID: sPG, CreatedByUserID_2: pPG})
		},
		func() error {
			return q.MergeMovePatonChecksCheckedByUser(ctx, gen.MergeMovePatonChecksCheckedByUserParams{CheckedByUserID: sPG, CheckedByUserID_2: pPG})
		},
		func() error {
			return q.MergeMovePatonCheckPhotosUploaderUser(ctx, gen.MergeMovePatonCheckPhotosUploaderUserParams{UploaderUserID: sPG, UploaderUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveAdminAuditLogUsers(ctx, gen.MergeMoveAdminAuditLogUsersParams{ActorUserID: sPG, ActorUserID_2: pPG})
		},
		// Staff lock an incident, then its entries, then the Logbook row. The same order here prevents a deadlock.
		func() error {
			return q.MergeMoveIncidentsUsers(ctx, gen.MergeMoveIncidentsUsersParams{CreatedByUserID: sPG, CreatedByUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveIncidentPeople(ctx, gen.MergeMoveIncidentPeopleParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		func() error {
			return q.MergeMoveLogEntriesUsers(ctx, gen.MergeMoveLogEntriesUsersParams{AuthorUserID: sPG, AuthorUserID_2: pPG})
		},
		func() error {
			return q.MergeLogEntrySubjects(ctx, gen.MergeLogEntrySubjectsParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
		func() error {
			return feed.Guard(ctx, q, "person.accounts_merged", func() error {
				return q.MergeActivitySubjects(ctx, gen.MergeActivitySubjectsParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
			})
		},
		func() error {
			return q.MergeMoveActivityFeedUsers(ctx, gen.MergeMoveActivityFeedUsersParams{ActorUserID: sPG, ActorUserID_2: pPG})
		},
		func() error {
			return mergeTownUserRelationships(ctx, q, primaryUserID, secondaryUserID)
		},
		func() error {
			return q.MergeMoveRelationshipsActorUsers(ctx, gen.MergeMoveRelationshipsActorUsersParams{RecordedByUserID: sPG, RecordedByUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveOrganizationTownRecordsCreatedByUser(ctx, gen.MergeMoveOrganizationTownRecordsCreatedByUserParams{CreatedByUserID: sPG, CreatedByUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveMooringTackleItemsUser(ctx, gen.MergeMoveMooringTackleItemsUserParams{RecordedByUserID: sPG, RecordedByUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveMooringTackleRevisionsUser(ctx, gen.MergeMoveMooringTackleRevisionsUserParams{RecordedByUserID: sPG, RecordedByUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveMooringTacklePlacementsUsers(ctx, gen.MergeMoveMooringTacklePlacementsUsersParams{RecordedByUserID: sPG, RecordedByUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveMooringTackleOwnershipsUsers(ctx, gen.MergeMoveMooringTackleOwnershipsUsersParams{OwnerUserID: sPG, OwnerUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveMooringTenureHistoryUsers(ctx, gen.MergeMoveMooringTenureHistoryUsersParams{HolderUserID: secondaryUserID, HolderUserID_2: primaryUserID})
		},
		func() error {
			return q.MergeMoveCollectedAttachmentsUsers(ctx, gen.MergeMoveCollectedAttachmentsUsersParams{CollectedByUserID: sPG, CollectedByUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveIncidentEntriesUsers(ctx, gen.MergeMoveIncidentEntriesUsersParams{AddedByUserID: sPG, AddedByUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveEvidenceCustodyTransfersUsers(ctx, gen.MergeMoveEvidenceCustodyTransfersUsersParams{RecordedByUserID: sPG, RecordedByUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveIncidentReportSharesUsers(ctx, gen.MergeMoveIncidentReportSharesUsersParams{ApprovedByUserID: sPG, ApprovedByUserID_2: pPG})
		},
		func() error {
			return q.MergeMoveIncidentReportsUsers(ctx, gen.MergeMoveIncidentReportsUsersParams{FiledByUserID: sPG, FiledByUserID_2: pPG})
		},
		func() error {
			return q.MergeMovePermitVesselsUsers(ctx, gen.MergeMovePermitVesselsUsersParams{RequestedByUserID: sPG, RequestedByUserID_2: pPG})
		},
		func() error {
			return q.MergeRecordMentions(ctx, gen.MergeRecordMentionsParams{PrimaryUserID: primaryUserID, SecondaryUserID: secondaryUserID})
		},
	)
}

func mergeTenantIdentityRefs(ctx context.Context, q *gen.Queries, primaryID, secondaryID uuid.UUID) error {
	pPG, sPG := pgUUID(primaryID), pgUUID(secondaryID)
	return runMergeSteps(
		func() error {
			return q.MergeMoveTenantIdentityRefsVesselPhotoDrafts(ctx, gen.MergeMoveTenantIdentityRefsVesselPhotoDraftsParams{UploaderIdentityID: secondaryID, UploaderIdentityID_2: primaryID})
		},
		// Incidents, then entries, then the Logbook row, as in mergeTownUserData.
		func() error {
			return q.MergeMoveTenantIdentityRefsIncidents(ctx, gen.MergeMoveTenantIdentityRefsIncidentsParams{CreatedByIdentityID: sPG, CreatedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsLogEntries(ctx, gen.MergeMoveTenantIdentityRefsLogEntriesParams{AuthorIdentityID: sPG, AuthorIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsActivityFeed(ctx, gen.MergeMoveTenantIdentityRefsActivityFeedParams{ActorIdentityID: sPG, ActorIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsAdminAuditLog(ctx, gen.MergeMoveTenantIdentityRefsAdminAuditLogParams{ActorIdentityID: sPG, ActorIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsApplicationMessages(ctx, gen.MergeMoveTenantIdentityRefsApplicationMessagesParams{AuthorIdentityID: sPG, AuthorIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsAttachments(ctx, gen.MergeMoveTenantIdentityRefsAttachmentsParams{UploadedByIdentityID: sPG, UploadedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsBroadcasts(ctx, gen.MergeMoveTenantIdentityRefsBroadcastsParams{SenderIdentityID: sPG, SenderIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsCharges(ctx, gen.MergeMoveTenantIdentityRefsChargesParams{RecordedByIdentityID: sPG, RecordedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsEvidenceRecords(ctx, gen.MergeMoveTenantIdentityRefsEvidenceRecordsParams{CheckedByIdentityID: sPG, CheckedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsInvoices(ctx, gen.MergeMoveTenantIdentityRefsInvoicesParams{CreatedByIdentityID: sPG, CreatedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsMooringInspections(ctx, gen.MergeMoveTenantIdentityRefsMooringInspectionsParams{RecordedByIdentityID: sPG, RecordedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsMooringMessages(ctx, gen.MergeMoveTenantIdentityRefsMooringMessagesParams{AuthorIdentityID: sPG, AuthorIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsMooringPhotos(ctx, gen.MergeMoveTenantIdentityRefsMooringPhotosParams{UploaderIdentityID: sPG, UploaderIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsMooringPhotoDrafts(ctx, gen.MergeMoveTenantIdentityRefsMooringPhotoDraftsParams{UploaderIdentityID: secondaryID, UploaderIdentityID_2: primaryID})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsMooringPositionChecks(ctx, gen.MergeMoveTenantIdentityRefsMooringPositionChecksParams{AdoptedByIdentityID: sPG, AdoptedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsPatonCheckPhotos(ctx, gen.MergeMoveTenantIdentityRefsPatonCheckPhotosParams{UploaderIdentityID: sPG, UploaderIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsPatonChecks(ctx, gen.MergeMoveTenantIdentityRefsPatonChecksParams{CheckedByIdentityID: sPG, CheckedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsPatons(ctx, gen.MergeMoveTenantIdentityRefsPatonsParams{CreatedByIdentityID: sPG, CreatedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsPaymentRefunds(ctx, gen.MergeMoveTenantIdentityRefsPaymentRefundsParams{RequestedByIdentityID: sPG, RequestedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsPayments(ctx, gen.MergeMoveTenantIdentityRefsPaymentsParams{RecordedByIdentityID: sPG, RecordedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsPermitAppEvents(ctx, gen.MergeMoveTenantIdentityRefsPermitAppEventsParams{ActorIdentityID: sPG, ActorIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsPersonMessages(ctx, gen.MergeMoveTenantIdentityRefsPersonMessagesParams{AuthorIdentityID: sPG, AuthorIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsSales(ctx, gen.MergeMoveTenantIdentityRefsSalesParams{SoldByIdentityID: sPG, SoldByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsVesselMessages(ctx, gen.MergeMoveTenantIdentityRefsVesselMessagesParams{AuthorIdentityID: sPG, AuthorIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsVesselTenderLinks(ctx, gen.MergeMoveTenantIdentityRefsVesselTenderLinksParams{RecordedByIdentityID: sPG, RecordedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsRelationships(ctx, gen.MergeMoveTenantIdentityRefsRelationshipsParams{RecordedByIdentityID: sPG, RecordedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsOrganizationTownRecords(ctx, gen.MergeMoveTenantIdentityRefsOrganizationTownRecordsParams{CreatedByIdentityID: sPG, CreatedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsMooringTackleItems(ctx, gen.MergeMoveTenantIdentityRefsMooringTackleItemsParams{RecordedByIdentityID: sPG, RecordedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsMooringTackleRevisions(ctx, gen.MergeMoveTenantIdentityRefsMooringTackleRevisionsParams{RecordedByIdentityID: sPG, RecordedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsMooringTacklePlacements(ctx, gen.MergeMoveTenantIdentityRefsMooringTacklePlacementsParams{RecordedByIdentityID: sPG, RecordedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsMooringTackleOwnerships(ctx, gen.MergeMoveTenantIdentityRefsMooringTackleOwnershipsParams{RecordedByIdentityID: sPG, RecordedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsMooringTenureHistory(ctx, gen.MergeMoveTenantIdentityRefsMooringTenureHistoryParams{RecordedByIdentityID: sPG, RecordedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsCollectedAttachments(ctx, gen.MergeMoveTenantIdentityRefsCollectedAttachmentsParams{CollectedByIdentityID: sPG, CollectedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsIncidentEntries(ctx, gen.MergeMoveTenantIdentityRefsIncidentEntriesParams{AddedByIdentityID: sPG, AddedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsEvidenceCustodyTransfers(ctx, gen.MergeMoveTenantIdentityRefsEvidenceCustodyTransfersParams{RecordedByIdentityID: sPG, RecordedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsIncidentReportShares(ctx, gen.MergeMoveTenantIdentityRefsIncidentReportSharesParams{ApprovedByIdentityID: sPG, ApprovedByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsIncidentReports(ctx, gen.MergeMoveTenantIdentityRefsIncidentReportsParams{FiledByIdentityID: sPG, FiledByIdentityID_2: pPG})
		},
		func() error {
			return q.MergeMoveTenantIdentityRefsPermitVessels(ctx, gen.MergeMoveTenantIdentityRefsPermitVesselsParams{RequestedByIdentityID: sPG, RequestedByIdentityID_2: pPG})
		},
	)
}

type relMergeGroupKey struct {
	direction string // "subject" or "object"
	otherKind string
	otherID   uuid.UUID
	role      string
}

// mergeTownUserRelationships reconciles dated relationships when secondaryUserID merges
// into primaryUserID inside one municipality. It removes direct links between the two users
// (preventing self-link CHECK failures), preserves non-overlapping intervals, and coalesces
// overlapping or duplicate active intervals without violating database constraints.
func mergeTownUserRelationships(ctx context.Context, q *gen.Queries, primaryUserID, secondaryUserID uuid.UUID) error {
	rows, err := q.MergeLockRelationshipsForUsers(ctx, gen.MergeLockRelationshipsForUsersParams{
		PrimaryUserID:   primaryUserID,
		SecondaryUserID: secondaryUserID,
	})
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}

	var toDelete []uuid.UUID
	groups := make(map[relMergeGroupKey][]gen.Relationship)

	for _, r := range rows {
		subjIsMerged := r.SubjectKind == "person" && (r.SubjectID == primaryUserID || r.SubjectID == secondaryUserID)
		objIsMerged := r.ObjectKind == "person" && (r.ObjectID == primaryUserID || r.ObjectID == secondaryUserID)
		if subjIsMerged && objIsMerged {
			// Direct link between the two records of the same person would become a self-link.
			toDelete = append(toDelete, r.ID)
			continue
		}
		if subjIsMerged {
			key := relMergeGroupKey{
				direction: "subject",
				otherKind: r.ObjectKind,
				otherID:   r.ObjectID,
				role:      r.Role,
			}
			groups[key] = append(groups[key], r)
		} else if objIsMerged {
			key := relMergeGroupKey{
				direction: "object",
				otherKind: r.SubjectKind,
				otherID:   r.SubjectID,
				role:      r.Role,
			}
			groups[key] = append(groups[key], r)
		}
	}

	var updates []gen.MergeUpdateRelationshipAfterMergeParams
	for key, group := range groups {
		hasSecondary := false
		for _, r := range group {
			if (key.direction == "subject" && r.SubjectID == secondaryUserID) ||
				(key.direction == "object" && r.ObjectID == secondaryUserID) {
				hasSecondary = true
				break
			}
		}
		if !hasSecondary {
			continue
		}

		// Sort by start_at ASC, non-null end_at ASC (open NULL last), id ASC so overlapping
		// half-open intervals (including zero-length intervals) partition cleanly in one sweep.
		sort.Slice(group, func(i, j int) bool {
			a, b := group[i], group[j]
			if !a.StartAt.Time.Equal(b.StartAt.Time) {
				return a.StartAt.Time.Before(b.StartAt.Time)
			}
			if a.EndAt.Valid != b.EndAt.Valid {
				return a.EndAt.Valid
			}
			if a.EndAt.Valid && !a.EndAt.Time.Equal(b.EndAt.Time) {
				return a.EndAt.Time.Before(b.EndAt.Time)
			}
			return a.ID.String() < b.ID.String()
		})

		clusters := partitionOverlappingRelationships(group)
		for _, cluster := range clusters {
			if len(cluster) == 1 {
				r := cluster[0]
				subjID, objID := r.SubjectID, r.ObjectID
				if key.direction == "subject" {
					if subjID != secondaryUserID {
						continue
					}
					subjID = primaryUserID
				} else {
					if objID != secondaryUserID {
						continue
					}
					objID = primaryUserID
				}
				updates = append(updates, gen.MergeUpdateRelationshipAfterMergeParams{
					ID:                r.ID,
					SubjectID:         subjID,
					ObjectID:          objID,
					ContextKind:       r.ContextKind,
					Notes:             r.Notes,
					StartAt:           r.StartAt,
					EndAt:             r.EndAt,
					EndedByIdentityID: r.EndedByIdentityID,
					EndedByUserID:     remapMergedUserPG(r.EndedByUserID, secondaryUserID, primaryUserID),
					EndedRecordedAt:   r.EndedRecordedAt,
				})
				continue
			}

			keep := pickSurvivingRelationship(cluster, key.direction, primaryUserID)
			mergedStart := cluster[0].StartAt
			var (
				hasOpen     bool
				maxEnd      pgtype.Timestamptz
				maxEndRow   gen.Relationship
				maxEndSet   bool
				contextKind = keep.ContextKind
				notes       = keep.Notes
			)
			for _, r := range cluster {
				if r.ID != keep.ID {
					toDelete = append(toDelete, r.ID)
				}
				if contextKind == "" && r.ContextKind != "" {
					contextKind = r.ContextKind
				}
				if notes == "" && r.Notes != "" {
					notes = r.Notes
				}
				if !r.EndAt.Valid {
					hasOpen = true
					continue
				}
				if !maxEndSet || r.EndAt.Time.After(maxEnd.Time) ||
					(r.EndAt.Time.Equal(maxEnd.Time) && relationshipBelongsTo(r, key.direction, primaryUserID)) {
					maxEnd = r.EndAt
					maxEndRow = r
					maxEndSet = true
				}
			}

			var (
				finalEnd             pgtype.Timestamptz
				finalEndedByIdentity pgtype.UUID
				finalEndedByUser     pgtype.UUID
				finalEndedRecordedAt pgtype.Timestamptz
			)
			if !hasOpen && maxEndSet {
				finalEnd = maxEnd
				finalEndedByIdentity = maxEndRow.EndedByIdentityID
				finalEndedByUser = remapMergedUserPG(maxEndRow.EndedByUserID, secondaryUserID, primaryUserID)
				finalEndedRecordedAt = maxEndRow.EndedRecordedAt
			}

			subjID, objID := keep.SubjectID, keep.ObjectID
			if key.direction == "subject" {
				subjID = primaryUserID
			} else {
				objID = primaryUserID
			}
			updates = append(updates, gen.MergeUpdateRelationshipAfterMergeParams{
				ID:                keep.ID,
				SubjectID:         subjID,
				ObjectID:          objID,
				ContextKind:       contextKind,
				Notes:             notes,
				StartAt:           mergedStart,
				EndAt:             finalEnd,
				EndedByIdentityID: finalEndedByIdentity,
				EndedByUserID:     finalEndedByUser,
				EndedRecordedAt:   finalEndedRecordedAt,
			})
		}
	}

	if len(toDelete) > 0 {
		if err := q.MergeDeleteRelationshipsByIDs(ctx, toDelete); err != nil {
			return err
		}
	}
	for _, u := range updates {
		if err := q.MergeUpdateRelationshipAfterMerge(ctx, u); err != nil {
			return err
		}
	}
	return nil
}

func partitionOverlappingRelationships(sorted []gen.Relationship) [][]gen.Relationship {
	if len(sorted) == 0 {
		return nil
	}
	var clusters [][]gen.Relationship
	cur := []gen.Relationship{sorted[0]}
	curStart := sorted[0].StartAt.Time
	curEnd := sorted[0].EndAt

	for _, r := range sorted[1:] {
		overlaps := (!r.EndAt.Valid || curStart.Before(r.EndAt.Time)) &&
			(!curEnd.Valid || r.StartAt.Time.Before(curEnd.Time))
		if overlaps {
			cur = append(cur, r)
			if !r.EndAt.Valid {
				curEnd = pgtype.Timestamptz{}
			} else if curEnd.Valid && r.EndAt.Time.After(curEnd.Time) {
				curEnd = r.EndAt
			}
			continue
		}
		clusters = append(clusters, cur)
		cur = []gen.Relationship{r}
		curStart = r.StartAt.Time
		curEnd = r.EndAt
	}
	clusters = append(clusters, cur)
	return clusters
}

func relationshipBelongsTo(r gen.Relationship, direction string, userID uuid.UUID) bool {
	if direction == "subject" {
		return r.SubjectID == userID
	}
	return r.ObjectID == userID
}

func pickSurvivingRelationship(cluster []gen.Relationship, direction string, primaryUserID uuid.UUID) gen.Relationship {
	best := cluster[0]
	for _, r := range cluster[1:] {
		if betterSurvivingRelationship(r, best, direction, primaryUserID) {
			best = r
		}
	}
	return best
}

func betterSurvivingRelationship(cand, cur gen.Relationship, direction string, primaryUserID uuid.UUID) bool {
	candOpen, curOpen := !cand.EndAt.Valid, !cur.EndAt.Valid
	if candOpen != curOpen {
		return candOpen
	}
	candPrimary := relationshipBelongsTo(cand, direction, primaryUserID)
	curPrimary := relationshipBelongsTo(cur, direction, primaryUserID)
	if candPrimary != curPrimary {
		return candPrimary
	}
	if !cand.StartAt.Time.Equal(cur.StartAt.Time) {
		return cand.StartAt.Time.Before(cur.StartAt.Time)
	}
	return cand.ID.String() < cur.ID.String()
}

func remapMergedUserPG(u pgtype.UUID, fromID, toID uuid.UUID) pgtype.UUID {
	if u.Valid && uuid.UUID(u.Bytes) == fromID {
		return pgUUID(toID)
	}
	return u
}
