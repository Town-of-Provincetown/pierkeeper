package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/hotp"
	"github.com/pquerna/otp/totp"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
)

// Two-factor sign-in (#632). Design: docs/superpowers/specs/2026-12-10-two-factor-design.md.

// Strength is how much a check proves. A passkey, an authenticator app and a recovery code
// are strong. An email code is weak: the same inbox can also reset the password.
type Strength int

const (
	StrengthNone Strength = iota
	StrengthWeak
	StrengthStrong
)

func (s Strength) String() string {
	switch s {
	case StrengthStrong:
		return "strong"
	case StrengthWeak:
		return "weak"
	}
	return "none"
}

// The kinds of factor, and the methods a person can use to pass a check.
const (
	FactorPasskey = "passkey"
	FactorTOTP    = "totp"
	FactorEmail   = "email"

	MethodTOTP     = "totp"
	MethodEmail    = "email"
	MethodRecovery = "recovery"
)

// KindStrength is the strength of a factor kind.
func KindStrength(kind string) Strength {
	switch kind {
	case FactorPasskey, FactorTOTP:
		return StrengthStrong
	case FactorEmail:
		return StrengthWeak
	}
	return StrengthNone
}

const (
	totpPeriod          = 30
	emailCodeTTL        = 10 * time.Minute
	emailCodeGap        = time.Minute // at most one email code each minute
	emailCodesPerHour   = 5
	factorMaxFailures   = 5
	factorLockout       = 15 * time.Minute
	recoveryCodeCount   = 10
	recoveryCodeLength  = 10
	maxFactorLabel      = 80
	recoveryCodeLetters = "ABCDEFGHJKMNPQRSTUVWXYZ23456789" // no 0/O or 1/I/L to misread
)

const (
	AuditTwoFactorAdded    = "auth.two_factor_added"
	AuditTwoFactorRemoved  = "auth.two_factor_removed"
	AuditTwoFactorFailed   = "auth.two_factor_failed"
	AuditTwoFactorLocked   = "auth.two_factor_locked"
	AuditRecoveryCodesMade = "auth.recovery_codes_created"
	AuditRecoveryCodeUsed  = "auth.recovery_code_used"
	// AuditPasskeysRemovedOnReset: a password reset by an emailed link removed the passkeys (#633).
	AuditPasskeysRemovedOnReset = "auth.passkeys_removed_on_reset"
)

var (
	ErrFactorCode        = errors.New("the code is not correct or has expired")
	ErrFactorMethod      = errors.New("you have no factor of that kind")
	ErrEmailCodeTooSoon  = errors.New("wait before you ask for another code")
	ErrNoEmailAddress    = errors.New("your account has no email address")
	ErrFactorNotFound    = errors.New("factor not found")
	ErrFactorLabel       = errors.New("use a label of 1 to 80 characters")
	ErrEmailFactorExists = errors.New("you already use email codes")
	ErrNoStrongFactor    = errors.New("add a passkey or an authenticator app first")
)

// FactorLockedError says that too many checks failed and when the person can try again.
type FactorLockedError struct{ Until time.Time }

func (e *FactorLockedError) Error() string {
	return "too many wrong codes; try again after " + e.Until.UTC().Format(time.Kitchen) + " UTC"
}

// SetTwoFactorKey sets the key that encrypts authenticator secrets, and the issuer name that
// authenticator apps show ("PierKeeper", or "PierKeeper (Staging)" on staging).
func (s *Service) SetTwoFactorKey(key []byte, issuer string) {
	s.twoFactorKey = key
	s.totpIssuer = issuer
}

// Factor is one second factor of a person, without its secret.
type Factor struct {
	ID         uuid.UUID
	Kind       string
	Label      string
	CreatedAt  time.Time
	LastUsedAt *time.Time
}

// TwoFactorState is what a person has: the factors and the unused recovery codes.
type TwoFactorState struct {
	Factors           []Factor
	RecoveryCodesLeft int
}

// Strongest is the strength of the strongest factor.
func (st TwoFactorState) Strongest() Strength {
	best := StrengthNone
	for _, f := range st.Factors {
		if k := KindStrength(f.Kind); k > best {
			best = k
		}
	}
	return best
}

// WithoutFactor returns the state as it would be without the factor id. Recovery codes do not
// count as a factor here: they go with the last factor.
func (st TwoFactorState) WithoutFactor(id uuid.UUID) TwoFactorState {
	out := TwoFactorState{RecoveryCodesLeft: st.RecoveryCodesLeft}
	for _, f := range st.Factors {
		if f.ID != id {
			out.Factors = append(out.Factors, f)
		}
	}
	return out
}

// Has reports whether the person has a factor of kind.
func (st TwoFactorState) Has(kind string) bool {
	for _, f := range st.Factors {
		if f.Kind == kind {
			return true
		}
	}
	return false
}

// Methods are the ways the person can pass a check, strongest first.
func (st TwoFactorState) Methods() []string {
	var m []string
	if st.Has(FactorPasskey) {
		m = append(m, MethodPasskey)
	}
	if st.Has(FactorTOTP) {
		m = append(m, MethodTOTP)
	}
	if st.Has(FactorEmail) {
		m = append(m, MethodEmail)
	}
	if st.RecoveryCodesLeft > 0 && len(st.Factors) > 0 {
		m = append(m, MethodRecovery)
	}
	return m
}

// TwoFactorState reads the factors and the count of unused recovery codes.
func (s *Service) TwoFactorState(ctx context.Context, identityID uuid.UUID) (TwoFactorState, error) {
	q := s.store.Queries()
	rows, err := q.ListIdentityFactors(ctx, identityID)
	if err != nil {
		return TwoFactorState{}, err
	}
	st := TwoFactorState{Factors: make([]Factor, 0, len(rows))}
	for _, r := range rows {
		f := Factor{ID: r.ID, Kind: r.Kind, Label: r.Label, CreatedAt: r.CreatedAt.Time}
		if r.LastUsedAt.Valid {
			t := r.LastUsedAt.Time
			f.LastUsedAt = &t
		}
		st.Factors = append(st.Factors, f)
	}
	left, err := q.CountUnusedRecoveryCodes(ctx, identityID)
	if err != nil {
		return TwoFactorState{}, err
	}
	st.RecoveryCodesLeft = int(left)
	return st, nil
}

// ---------- checks ----------

// CheckFactor checks one code for identityID with method (totp, email, or recovery) and
// returns the strength it proves. Every failure counts toward the lockout of the person,
// across all sessions. While the person is locked, even a correct code fails.
func (s *Service) CheckFactor(ctx context.Context, identityID uuid.UUID, method, code string) (Strength, error) {
	switch method {
	case MethodTOTP, MethodEmail, MethodRecovery:
	default:
		// A passkey is never a code (#633). Refuse before an attempt counts.
		return StrengthNone, ErrFactorMethod
	}
	now := s.now()
	q := s.store.Queries()
	attempt, err := s.takeAttempt(ctx, identityID, now)
	if err != nil {
		return StrengthNone, err
	}
	st, err := s.TwoFactorState(ctx, identityID)
	if err != nil {
		return StrengthNone, err
	}
	var strength Strength
	var ok bool
	switch method {
	case MethodTOTP:
		if !st.Has(FactorTOTP) {
			return StrengthNone, ErrFactorMethod
		}
		ok, err = s.checkTOTP(ctx, identityID, code, now)
		strength = StrengthStrong
	case MethodEmail:
		if !st.Has(FactorEmail) {
			return StrengthNone, ErrFactorMethod
		}
		ok, err = s.checkEmailCode(ctx, identityID, code, now)
		strength = StrengthWeak
	case MethodRecovery:
		if len(st.Factors) == 0 {
			return StrengthNone, ErrFactorMethod
		}
		ok, err = s.useRecoveryCode(ctx, identityID, code)
		strength = StrengthStrong
	default:
		return StrengthNone, ErrFactorMethod
	}
	if err != nil {
		return StrengthNone, err
	}
	if !ok {
		return StrengthNone, s.attemptFailed(ctx, identityID, method, attempt, now)
	}
	s.attemptPassed(ctx, identityID, now)
	if method == MethodEmail {
		if err := q.TouchFactorKind(ctx, gen.TouchFactorKindParams{IdentityID: identityID, Kind: FactorEmail}); err != nil {
			return StrengthNone, err
		}
	}
	if method == MethodRecovery {
		s.audit(ctx, identityID, AuditRecoveryCodeUsed, map[string]any{"left": st.RecoveryCodesLeft - 1})
	}
	return strength, nil
}

// takeAttempt reserves one attempt before a check and returns its number in the count. The
// reservation and the count are one statement, so parallel requests cannot get more than
// factorMaxFailures checks before the lock. While the person is locked, it returns a
// *FactorLockedError and the check does not run, even for a correct code.
func (s *Service) takeAttempt(ctx context.Context, identityID uuid.UUID, now time.Time) (int32, error) {
	q := s.store.Queries()
	n, err := q.TakeFactorAttempt(ctx, gen.TakeFactorAttemptParams{
		IdentityID: identityID,
		Now:        pgtype.Timestamptz{Time: now, Valid: true},
	})
	if errors.Is(err, pgx.ErrNoRows) {
		att, err := q.GetFactorAttempts(ctx, identityID)
		if err != nil {
			return 0, err
		}
		return 0, &FactorLockedError{Until: att.LockedUntil.Time}
	} else if err != nil {
		return 0, err
	}
	if n > factorMaxFailures {
		return 0, s.lockFactors(ctx, identityID, now)
	}
	return n, nil
}

// attemptFailed logs one failed check and returns the error for the person. The last
// attempt of the count locks the person.
func (s *Service) attemptFailed(ctx context.Context, identityID uuid.UUID, method string, attempt int32, now time.Time) error {
	s.audit(ctx, identityID, AuditTwoFactorFailed, map[string]any{"method": method})
	if attempt >= factorMaxFailures {
		return s.lockFactors(ctx, identityID, now)
	}
	return ErrFactorCode
}

// lockFactors locks the person for factorLockout and returns the error for the person.
func (s *Service) lockFactors(ctx context.Context, identityID uuid.UUID, now time.Time) error {
	until := now.Add(factorLockout)
	if err := s.store.Queries().LockFactorAttempts(ctx, gen.LockFactorAttemptsParams{
		IdentityID: identityID,
		LockUntil:  pgtype.Timestamptz{Time: until, Valid: true},
	}); err != nil {
		return err
	}
	s.audit(ctx, identityID, AuditTwoFactorLocked, map[string]any{"until": until})
	return &FactorLockedError{Until: until}
}

// attemptPassed clears the count after a correct check. The code is already used, so a
// failure here is logged and the check still passes.
func (s *Service) attemptPassed(ctx context.Context, identityID uuid.UUID, now time.Time) {
	if err := s.store.Queries().ClearFactorFailures(ctx, gen.ClearFactorFailuresParams{
		IdentityID: identityID,
		Now:        pgtype.Timestamptz{Time: now, Valid: true},
	}); err != nil {
		slog.ErrorContext(ctx, "auth: clear two-factor failures", "err", err)
	}
}

// cleanCode removes spaces and dashes and makes letters upper case.
func cleanCode(code string) string {
	return strings.ToUpper(strings.NewReplacer(" ", "", "-", "", "\t", "").Replace(strings.TrimSpace(code)))
}

// totpStep finds the 30-second step of a 6-digit code for secret, one step of clock drift
// either way. It returns false when no step matches.
func totpStep(secret, code string, now time.Time) (int64, bool) {
	code = cleanCode(code)
	if len(code) != 6 {
		return 0, false
	}
	opts := hotp.ValidateOpts{Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1}
	current := now.Unix() / totpPeriod
	for _, step := range []int64{current - 1, current, current + 1} {
		want, err := hotp.GenerateCodeCustom(secret, uint64(step), opts) // #nosec G115 -- a Unix time step is never negative
		if err != nil {
			return 0, false
		}
		if subtle.ConstantTimeCompare([]byte(code), []byte(want)) == 1 {
			return step, true
		}
	}
	return 0, false
}

// checkTOTP tries the code against each authenticator of the person. A matched step is
// accepted only once (compare-and-set in SQL), so a code that was seen cannot be used again.
func (s *Service) checkTOTP(ctx context.Context, identityID uuid.UUID, code string, now time.Time) (bool, error) {
	q := s.store.Queries()
	rows, err := q.GetIdentityTOTPFactors(ctx, identityID)
	if err != nil {
		return false, err
	}
	for _, r := range rows {
		secret, err := openSecret(s.twoFactorKey, identityID, r.SecretEnc)
		if err != nil {
			slog.ErrorContext(ctx, "auth: open authenticator secret", "err", err, "factor", r.ID)
			continue
		}
		step, ok := totpStep(string(secret), code, now)
		if !ok {
			continue
		}
		n, err := q.AcceptTOTPStep(ctx, gen.AcceptTOTPStepParams{ID: r.ID, Step: &step})
		if err != nil {
			return false, err
		}
		return n == 1, nil
	}
	return false, nil
}

// checkEmailCode checks the newest unused email code. A correct code ends every code.
func (s *Service) checkEmailCode(ctx context.Context, identityID uuid.UUID, code string, now time.Time) (bool, error) {
	code = cleanCode(code)
	ok := false
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		row, err := q.LatestEmailCode(ctx, identityID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		if !now.Before(row.ExpiresAt.Time) || len(code) != 6 ||
			subtle.ConstantTimeCompare([]byte(HashToken(code)), []byte(row.CodeHash)) != 1 {
			return nil
		}
		ok = true
		return q.ConsumeEmailCodes(ctx, identityID)
	})
	return ok, err
}

// useRecoveryCode marks one unused recovery code as used.
func (s *Service) useRecoveryCode(ctx context.Context, identityID uuid.UUID, code string) (bool, error) {
	code = cleanCode(code)
	if len(code) != recoveryCodeLength {
		return false, nil
	}
	n, err := s.store.Queries().UseRecoveryCode(ctx, gen.UseRecoveryCodeParams{IdentityID: identityID, CodeHash: s.recoveryCodeHash(identityID, code)})
	return n == 1, err
}

// ---------- email codes ----------

// SendEmailCode sends a 6-digit code to the primary email of the person, for a sign-in check
// or for the setup of email codes. It returns the masked address. At most one code each minute
// and five each hour.
func (s *Service) SendEmailCode(ctx context.Context, identityID uuid.UUID, tenantID *uuid.UUID, purpose string) (string, error) {
	now := s.now()
	q := s.store.Queries()
	ident, err := q.GetIdentityByID(ctx, identityID)
	if err != nil {
		return "", err
	}
	if ident.Email == "" {
		return "", ErrNoEmailAddress
	}
	code, err := generate6DigitCode()
	if err != nil {
		return "", err
	}
	// The lock, the read of the limits and the insert are one transaction, so parallel
	// requests cannot send more codes than the limits allow.
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		if err := q.LockEmailCodeSends(ctx, identityID); err != nil {
			return err
		}
		stats, err := q.EmailCodeSendStats(ctx, gen.EmailCodeSendStatsParams{
			IdentityID: identityID,
			Since:      pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true},
		})
		if err != nil {
			return err
		}
		if stats.LastHour >= emailCodesPerHour || now.Sub(stats.Newest.Time) < emailCodeGap {
			return ErrEmailCodeTooSoon
		}
		return q.InsertEmailCode(ctx, gen.InsertEmailCodeParams{
			IdentityID: identityID,
			CodeHash:   HashToken(code),
			ExpiresAt:  pgtype.Timestamptz{Time: now.Add(emailCodeTTL), Valid: true},
		})
	})
	if err != nil {
		return "", err
	}
	intro := "Enter this code to finish signing in to PierKeeper."
	if purpose == "setup" {
		intro = "Enter this code to turn on email codes for your PierKeeper account."
	}
	htmlBody, textBody := email.Render(email.Message{
		Brand:     s.brand(ctx, tenantID),
		Preheader: "Your PierKeeper code is " + code,
		Heading:   "Your verification code",
		Body: []string{
			intro,
			code,
			"The code expires in 10 minutes. If you did not ask for it, change your password.",
		},
	})
	if _, err := s.mailer.Send(ctx, Email{To: ident.Email, Subject: "Your PierKeeper code", HTMLBody: htmlBody, TextBody: textBody}); err != nil {
		slog.ErrorContext(ctx, "auth: send two-factor email code", "err", err)
		return "", err
	}
	return maskEmail(ident.Email), nil
}

// ---------- setup ----------

// TOTPSetup is a new authenticator secret that the person has not proved yet.
type TOTPSetup struct {
	Secret     string
	OTPAuthURL string
	QRCodePNG  string // a data: URL of the QR code image
}

// BeginTOTP makes a new secret for an authenticator app. The server keeps it in the session
// until the person proves it with a code (AddTOTP).
func (s *Service) BeginTOTP(account string) (TOTPSetup, error) {
	issuer := s.totpIssuer
	if issuer == "" {
		issuer = "PierKeeper"
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: issuer, AccountName: account, SecretSize: 20, Rand: rand.Reader})
	if err != nil {
		return TOTPSetup{}, err
	}
	img, err := key.Image(240, 240)
	if err != nil {
		return TOTPSetup{}, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return TOTPSetup{}, err
	}
	return TOTPSetup{
		Secret:     key.Secret(),
		OTPAuthURL: key.URL(),
		QRCodePNG:  "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()),
	}, nil
}

// AddedFactor is the result of a new factor. RecoveryCodes is set only when the new factor
// made the first recovery codes of the person; the server shows them once.
type AddedFactor struct {
	ID            uuid.UUID
	RecoveryCodes []string
}

func cleanLabel(label, fallback string) (string, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		label = fallback
	}
	if len([]rune(label)) > maxFactorLabel {
		return "", ErrFactorLabel
	}
	return label, nil
}

// AddTOTP saves an authenticator app after the code proves the secret. The step of the code is
// saved as used, so the same code cannot sign in afterwards.
func (s *Service) AddTOTP(ctx context.Context, identityID uuid.UUID, tenantID *uuid.UUID, secret, code, label string) (AddedFactor, error) {
	label, err := cleanLabel(label, "Authenticator app")
	if err != nil {
		return AddedFactor{}, err
	}
	step, ok := totpStep(secret, code, s.now())
	if !ok {
		return AddedFactor{}, ErrFactorCode
	}
	sealed, err := sealSecret(s.twoFactorKey, identityID, []byte(secret))
	if err != nil {
		return AddedFactor{}, err
	}
	var out AddedFactor
	keyVersion := int16(twoFactorKeyVersion)
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		id, err := q.InsertTOTPFactor(ctx, gen.InsertTOTPFactorParams{
			IdentityID: identityID,
			Label:      label,
			SecretEnc:  sealed,
			KeyVersion: &keyVersion,
			LastStep:   &step,
		})
		if err != nil {
			return err
		}
		out.ID = id
		out.RecoveryCodes, err = s.firstRecoveryCodes(ctx, q, identityID)
		return err
	})
	if err != nil {
		return AddedFactor{}, err
	}
	if out.RecoveryCodes != nil {
		s.audit(ctx, identityID, AuditRecoveryCodesMade, nil)
	}
	s.factorChanged(ctx, identityID, tenantID, AuditTwoFactorAdded, FactorTOTP, label)
	return out, nil
}

// AddEmailFactor turns on email codes after the person enters the code from SendEmailCode.
func (s *Service) AddEmailFactor(ctx context.Context, identityID uuid.UUID, tenantID *uuid.UUID, code string) (AddedFactor, error) {
	st, err := s.TwoFactorState(ctx, identityID)
	if err != nil {
		return AddedFactor{}, err
	}
	if st.Has(FactorEmail) {
		return AddedFactor{}, ErrEmailFactorExists
	}
	now := s.now()
	attempt, err := s.takeAttempt(ctx, identityID, now)
	if err != nil {
		return AddedFactor{}, err
	}
	ok, err := s.checkEmailCode(ctx, identityID, code, now)
	if err != nil {
		return AddedFactor{}, err
	}
	if !ok {
		return AddedFactor{}, s.attemptFailed(ctx, identityID, MethodEmail, attempt, now)
	}
	s.attemptPassed(ctx, identityID, now)
	id, err := s.store.Queries().InsertEmailFactor(ctx, gen.InsertEmailFactorParams{IdentityID: identityID, Label: "Email codes"})
	if err != nil {
		return AddedFactor{}, err
	}
	s.factorChanged(ctx, identityID, tenantID, AuditTwoFactorAdded, FactorEmail, "Email codes")
	return AddedFactor{ID: id}, nil
}

// RemoveFactor deletes one factor of the person. When no factor is left, the recovery codes
// go too, because sign-in no longer asks for a second factor.
func (s *Service) RemoveFactor(ctx context.Context, identityID, factorID uuid.UUID, tenantID *uuid.UUID) error {
	var kind string
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		var err error
		kind, err = q.DeleteIdentityFactor(ctx, gen.DeleteIdentityFactorParams{ID: factorID, IdentityID: identityID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrFactorNotFound
		} else if err != nil {
			return err
		}
		left, err := q.CountIdentityFactors(ctx, identityID)
		if err != nil {
			return err
		}
		if left == 0 {
			return q.DeleteRecoveryCodes(ctx, identityID)
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.factorChanged(ctx, identityID, tenantID, AuditTwoFactorRemoved, kind, "")
	return nil
}

// NewRecoveryCodes replaces every recovery code of the person with 10 new codes. The person
// needs a strong factor: a recovery code is as strong as a passkey.
func (s *Service) NewRecoveryCodes(ctx context.Context, identityID uuid.UUID, tenantID *uuid.UUID) ([]string, error) {
	st, err := s.TwoFactorState(ctx, identityID)
	if err != nil {
		return nil, err
	}
	if st.Strongest() < StrengthStrong {
		return nil, ErrNoStrongFactor
	}
	var codes []string
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		if err := q.DeleteRecoveryCodes(ctx, identityID); err != nil {
			return err
		}
		codes, err = s.insertRecoveryCodes(ctx, q, identityID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(ctx, identityID, AuditRecoveryCodesMade, nil)
	s.securityEmail(ctx, identityID, tenantID, "New recovery codes", "New recovery codes were made for your PierKeeper account. The old codes no longer work.")
	return codes, nil
}

// firstRecoveryCodes makes recovery codes when the person has none yet.
func (s *Service) firstRecoveryCodes(ctx context.Context, q *gen.Queries, identityID uuid.UUID) ([]string, error) {
	left, err := q.CountUnusedRecoveryCodes(ctx, identityID)
	if err != nil || left > 0 {
		return nil, err
	}
	if err := q.DeleteRecoveryCodes(ctx, identityID); err != nil {
		return nil, err
	}
	return s.insertRecoveryCodes(ctx, q, identityID)
}

func (s *Service) insertRecoveryCodes(ctx context.Context, q *gen.Queries, identityID uuid.UUID) ([]string, error) {
	codes := make([]string, 0, recoveryCodeCount)
	for range recoveryCodeCount {
		raw, err := randomRecoveryCode()
		if err != nil {
			return nil, err
		}
		if err := q.InsertRecoveryCode(ctx, gen.InsertRecoveryCodeParams{IdentityID: identityID, CodeHash: s.recoveryCodeHash(identityID, raw)}); err != nil {
			return nil, err
		}
		codes = append(codes, raw[:5]+"-"+raw[5:])
	}
	return codes, nil
}

// randomRecoveryCode returns 10 characters from a 31-letter alphabet (about 49 bits).
func randomRecoveryCode() (string, error) {
	buf := make([]byte, recoveryCodeLength)
	out := make([]byte, recoveryCodeLength)
	for i := 0; i < recoveryCodeLength; {
		if _, err := rand.Read(buf[:1]); err != nil {
			return "", err
		}
		// Reject bytes above the last full multiple of the alphabet: no bias.
		if int(buf[0]) >= 256-(256%len(recoveryCodeLetters)) {
			continue
		}
		out[i] = recoveryCodeLetters[int(buf[0])%len(recoveryCodeLetters)]
		i++
	}
	return string(out), nil
}

// ---------- notices ----------

// factorChanged logs a factor change and emails the person.
func (s *Service) factorChanged(ctx context.Context, identityID uuid.UUID, tenantID *uuid.UUID, action, kind, label string) {
	s.audit(ctx, identityID, action, map[string]any{"kind": kind, "label": label})
	name := map[string]string{FactorTOTP: "An authenticator app", FactorEmail: "Email codes", FactorPasskey: "A passkey"}[kind]
	if name == "" {
		name = "A second factor"
	}
	verb := "was added to"
	if action == AuditTwoFactorRemoved {
		verb = "was removed from"
	}
	line := fmt.Sprintf("%s %s your PierKeeper account. Your other sessions were signed out.", name, verb)
	if kind == FactorPasskey && action == AuditTwoFactorAdded {
		// A passkey signs in alone (#633). A reset by the emailed link removes every passkey.
		line += " A passkey can sign in without a password. If you did not add it, reset your password now: a password reset removes every passkey."
	}
	s.securityEmail(ctx, identityID, tenantID, "Two-factor sign-in changed", line)
}

// passkeysRemovedOnReset logs and tells the person that a password reset removed the passkeys.
func (s *Service) passkeysRemovedOnReset(ctx context.Context, identityID uuid.UUID, count int64) {
	s.audit(ctx, identityID, AuditPasskeysRemovedOnReset, map[string]any{"count": count})
	s.securityEmail(ctx, identityID, nil, "Your passkeys were removed",
		"Your PierKeeper password was reset with an emailed link, so your passkeys were removed. Sign in with your new password, then add a passkey again in My profile.")
}

// securityEmail sends a short notice to the primary email of the person. A failure is logged.
func (s *Service) securityEmail(ctx context.Context, identityID uuid.UUID, tenantID *uuid.UUID, subject, line string) {
	ident, err := s.store.Queries().GetIdentityByID(ctx, identityID)
	if err != nil || ident.Email == "" {
		if err != nil {
			slog.ErrorContext(ctx, "auth: load identity for security email", "err", err)
		}
		return
	}
	htmlBody, textBody := email.Render(email.Message{
		Brand:     s.brand(ctx, tenantID),
		Preheader: line,
		Heading:   subject,
		Body:      []string{line, "If you did not do this, reset your password and contact support@pierkeeper.com."},
	})
	if _, err := s.mailer.Send(ctx, Email{To: ident.Email, Subject: subject, HTMLBody: htmlBody, TextBody: textBody}); err != nil {
		slog.ErrorContext(ctx, "auth: send two-factor security email", "err", err)
	}
}

// audit writes one platform audit row about the person. A failure is logged, never returned:
// the check or the change already happened.
func (s *Service) audit(ctx context.Context, identityID uuid.UUID, action string, detail map[string]any) {
	if detail == nil {
		detail = map[string]any{}
	}
	detail["identity"] = identityID
	raw, err := json.Marshal(detail)
	if err != nil {
		slog.ErrorContext(ctx, "auth: encode two-factor audit detail", "err", err, "action", action)
		raw = []byte("{}")
	}
	email := ""
	if ident, err := s.store.Queries().GetIdentityByID(ctx, identityID); err == nil {
		email = strings.ToLower(ident.Email)
	}
	if err := s.store.Queries().InsertPlatformAudit(ctx, gen.InsertPlatformAuditParams{
		ActorAdminID: pgtype.UUID{Bytes: identityID, Valid: true},
		ActorEmail:   email,
		Action:       action,
		Detail:       raw,
	}); err != nil {
		slog.ErrorContext(ctx, "auth: two-factor audit", "err", err, "action", action)
	}
}

// CheckPassword is the check for a person with no second factor before they add one. Wrong
// passwords count toward the same lockout as wrong codes.
func (s *Service) CheckPassword(ctx context.Context, identityID uuid.UUID, password string) error {
	now := s.now()
	attempt, err := s.takeAttempt(ctx, identityID, now)
	if err != nil {
		return err
	}
	ident, err := s.store.Queries().GetIdentityByID(ctx, identityID)
	if err != nil {
		return err
	}
	if ident.PasswordHash == nil {
		return ErrNoPassword
	}
	ok, err := Verify(password, deref(ident.PasswordHash))
	if err != nil {
		return err
	}
	if !ok {
		if err := s.attemptFailed(ctx, identityID, "password", attempt, now); !errors.Is(err, ErrFactorCode) {
			return err
		}
		return ErrInvalidCredentials
	}
	s.attemptPassed(ctx, identityID, now)
	return nil
}
