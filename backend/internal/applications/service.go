package applications

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/phone"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
)

// Sentinel errors (handlers map these to status codes).
var (
	ErrBadRequest         = errors.New("bad request")
	ErrInvalidPermitType  = errors.New("invalid or inactive permit type")
	ErrMooringUnavailable = errors.New("mooring is not available")
	// ErrSpotUnavailable: the chosen inventory unit already holds an active permit (→ 409).
	ErrSpotUnavailable = errors.New("that spot was just taken")
	// ErrUnitNotSold: the chosen inventory unit is not an active unit this permit type sells (→ 400).
	ErrUnitNotSold       = errors.New("that spot is not sold by this permit")
	ErrNotOwner          = errors.New("not the applicant")
	ErrIllegalTransition = errors.New("illegal status transition")
	ErrSoldOut             = errors.New("sold out — applications closed")
	ErrWaitlistsDisabled   = errors.New("waitlists are not enabled")
	ErrFieldWaitlistClosed = errors.New("mooring field waitlist is closed")
	ErrNotFound            = errors.New("not found")
	// ErrPermitNumberRequired: a harbor master granting a permit must assign a permit number.
	ErrPermitNumberRequired = errors.New("permit number is required to grant")
	// ErrPermitNumberTaken: the requested permit number already belongs to another permit in
	// this tenant (the partial unique index on permit_number, migration 0058) → 409.
	ErrPermitNumberTaken = errors.New("permit number already in use")
	// ErrProfileIncomplete is returned when granting a permit non-conditionally to a holder
	// whose required applicant profile is incomplete (→ 409).
	ErrProfileIncomplete = errors.New("applicant profile is incomplete")
)

// Spatial modes a permit type can declare (mirrors permit_types.spatial_mode).
const (
	spatialNone      = "none"
	spatialArea      = "area"
	spatialInventory = "inventory"
	spatialMooring   = "mooring"
)

// Waitlist policy a permit type can declare (mirrors permit_types.waitlist_mode).
const (
	waitlistNone     = "none"
	waitlistAlways   = "always"
	waitlistWhenFull = "when_full"
)

// Capacity models a permit type can declare (mirrors permit_types.capacity_mode).
const (
	capacityUnlimited = "unlimited"
	capacityFixed     = "fixed"
	capacityInventory = "inventory"
)

// permitTypeFull reports whether a permit type is at capacity ("sold" = active permits only),
// computed inside the caller's tx (q is tx-scoped). unlimited → never full; fixed → active
// permits ≥ capacity; inventory → units-with-active-permit ≥ total units. A burst-apply race
// beyond capacity is an accepted, documented limitation (no reservation locking).
func permitTypeFull(ctx context.Context, q *gen.Queries, typeID uuid.UUID, capacityMode string, capacity int) (bool, error) {
	switch capacityMode {
	case capacityFixed:
		sold, e := q.CountActivePermitsForType(ctx, typeID)
		if e != nil {
			return false, e
		}
		return sold >= int64(capacity), nil
	case capacityInventory:
		// The quantity comes from the places: full when no place has a limit left to sell. A
		// place with no limit is never full.
		c, e := q.InventoryCapacityForType(ctx, typeID)
		if e != nil {
			return false, e
		}
		return !c.Unlimited && c.Open == 0, nil
	default: // capacityUnlimited (and any unknown) → never full
		return false, nil
	}
}

// ErrInvalidPlacement carries the placement reason codes (→ 422).
type ErrInvalidPlacement struct{ Reasons []string }

func (e ErrInvalidPlacement) Error() string { return fmt.Sprintf("invalid placement: %v", e.Reasons) }

// ValidationError identifies a specific input field that failed validation (→ 400).
// It wraps ErrBadRequest so callers checking errors.Is(err, ErrBadRequest) still match.
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string { return e.Message }
func (e *ValidationError) Unwrap() error { return ErrBadRequest }

func badField(field, msg string) error {
	return &ValidationError{Field: field, Message: msg}
}

// Service owns the application lifecycle. Email is best-effort; ResetLink builds the
// claim URL for new unclaimed applicants. billing provides invoice detail reads for
// the invoice email (finance slice 2); the tx-scoped invoice CREATE goes through
// billing.CreateInvoiceTx inside this package's own transactions.
type Service struct {
	store   *db.Store
	mailer  auth.Mailer
	baseFor func(slug string) string // a town's public base URL, for email links with no request
	billing *billing.Service
	// cardPaymentsAvailable reports whether this municipality can take a card right now.
	// Injected rather than importing finance, mirroring baseFor. NIL ⇒ false, so the
	// invoice email never offers a payment route the town cannot actually accept.
	cardPaymentsAvailable func(ctx context.Context, tenantID uuid.UUID) bool
	// claimLink issues a set-password link for a new customer (auth.Service.ClaimLink), for the
	// in-person welcome email. Injected like baseFor. NIL ⇒ the welcome email has no link.
	claimLink func(ctx context.Context, base, email, next string) (string, error)
}

// SetClaimLinker wires the set-password link the in-person welcome email carries.
func (s *Service) SetClaimLinker(fn func(ctx context.Context, base, email, next string) (string, error)) {
	s.claimLink = fn
}

// SetCardPaymentsAvailable wires the card-availability check used by the invoice email.
func (s *Service) SetCardPaymentsAvailable(fn func(ctx context.Context, tenantID uuid.UUID) bool) {
	s.cardPaymentsAvailable = fn
}

// acceptsCards is the nil-safe read: an unwired service says no.
func (s *Service) acceptsCards(ctx context.Context, tenantID uuid.UUID) bool {
	return s.cardPaymentsAvailable != nil && s.cardPaymentsAvailable(ctx, tenantID)
}

func NewService(store *db.Store, mailer auth.Mailer, baseFor func(slug string) string, billingsvc *billing.Service) *Service {
	return &Service{store: store, mailer: mailer, baseFor: baseFor, billing: billingsvc}
}

type SubmitInput struct {
	Kind             string
	PermitTypeID     *uuid.UUID     // nil → built-in Mooring type (back-compat)
	FieldValues      map[string]any // values for the type's custom fields, keyed by field id
	InventoryUnitID  *uuid.UUID     // chosen unit for a spatial_mode='inventory' type
	Point            *string        // GeoJSON Point text (point)
	MooringID        *uuid.UUID
	MooringFieldID   *uuid.UUID
	Note             string
	ApplicantEmail   string
	ApplicantName    string
	Phone            string
	VesselName       string
	VesselType       string
	VesselLoaFt      *float64
	VesselID         *uuid.UUID     // optional: a holder-owned vessel to size the swing radius + snapshot
	AuthedUserID     *uuid.UUID     // membership user-id when the request is authenticated (permit holder)
	AuthedIdentityID *uuid.UUID     // global identity-id when authenticated (owns vessels/insurance)
	Profile          map[string]any // applicant-profile field values captured at apply (keyed by field_key)
	Base             string         // the request base, for the email links
	// IssuedBy is the admin issuing this permit for a customer in person (IssueForCustomer).
	// It changes four things: the required-profile gate does not refuse (the grant is then
	// conditional, and the customer finishes their profile later); the waitlist is skipped (a
	// full type is still refused); the "application received" and admin-review emails are not
	// sent; and the first event records the admin as the actor.
	IssuedBy          *uuid.UUID
	DisallowWaitlists bool
}

// tenantAllowanceM returns the harbor's configured swing allowance (meters), defaulting
// to 5 when there's no harbor_settings row. Used to size swing radii at submit/propose/grant.
// GetHarborSettings is RLS-scoped but still takes the tenant id explicitly (matches the
// generated signature); callers pass the tenant they're already operating within.
func tenantAllowanceM(ctx context.Context, q *gen.Queries, tenantID uuid.UUID) float64 {
	st, err := q.GetHarborSettings(ctx, tenantID)
	if err != nil {
		return spatial.DefaultSwingAllowanceM
	}
	return st.MooringSwingAllowanceM
}

// Submit creates an application atomically: resolve/create the applicant, validate
// placement, flip a claim_existing target, and write the application + event — all in
// ONE transaction. Returns the new application id and whether a new account was made.
func (s *Service) Submit(ctx context.Context, tenantID uuid.UUID, in SubmitInput) (uuid.UUID, bool, error) {
	id, _, created, err := s.SubmitWithStatus(ctx, tenantID, in)
	return id, created, err
}

// SubmitWithStatus creates an application atomically and also returns its initial status.
func (s *Service) SubmitWithStatus(ctx context.Context, tenantID uuid.UUID, in SubmitInput) (uuid.UUID, string, bool, error) {
	// Anonymous submitters must supply an email (authenticated ones already have an account).
	// The applicant's name now comes from the required profile (full_name) — enforced below by
	// the tenant-wide required-profile gate, which subsumes the old hardcoded name gate.
	// Mooring-specific intake (vessel) is enforced below, gated on the resolved permit type's
	// spatial mode (generic types don't require vessel info).
	// Need an applicant: an existing membership, an authenticated identity (auto-joins this
	// municipality), or an anonymous email (seamless).
	if in.AuthedUserID == nil && in.AuthedIdentityID == nil && strings.TrimSpace(in.ApplicantEmail) == "" {
		return uuid.Nil, "", false, badField("email", "Enter your email address.")
	}

	var appID uuid.UUID
	var appStatus string
	var created bool
	var toEmail string
	var applicantUserID uuid.UUID   // lifted out of the tx for the post-commit email tracking record
	var permitTypeName string       // captured for the confirmation/notify emails
	var waitlisted bool             // resolved type's waitlist was open → app landed on the waitlist
	var waitlistInvoiceID uuid.UUID // invoice wrapping the waitlist fee (uuid.Nil = no fee)

	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		// 1. resolve applicant. The seamless-created account's display_name is sourced from the
		// merged profile's full_name (falling back to a legacy ApplicantName), so the name is
		// captured once via the profile schema.
		seamlessName := profileNameValue(in.Profile)
		if seamlessName == "" {
			seamlessName = in.ApplicantName
		}
		// Resolve the applicant: their global identity + a membership at THIS tenant. Three cases:
		//   (a) authed member here       → reuse both;
		//   (b) authed, NOT a member here → AUTO-JOIN: reuse the identity, create a membership
		//       (a logged-in person applying at a new municipality joins it — never a new account);
		//   (c) anonymous (email)         → seamless: find/mint the identity, then the membership.
		var userID, identityID uuid.UUID
		joined := false
		switch {
		case in.AuthedUserID != nil:
			userID = *in.AuthedUserID
			if in.AuthedIdentityID != nil {
				identityID = *in.AuthedIdentityID
			} else {
				var e error
				if identityID, e = holderIdentityID(ctx, q, userID); e != nil {
					return e
				}
			}
			// A member applying again is told their application arrived, like everyone else.
			// This arm once left toEmail empty, so only anonymous and newly joined applicants
			// got the "application received" email.
			i, e := q.GetIdentityByID(ctx, identityID)
			if e != nil {
				return e
			}
			toEmail = i.Email
		case in.AuthedIdentityID != nil:
			identityID = *in.AuthedIdentityID
			i, e := q.GetIdentityByID(ctx, identityID)
			if e != nil {
				return e
			}
			toEmail = i.Email
			rid, madeNow, ce := auth.EnsureTownRecordTx(ctx, q, tenantID, identityID)
			if ce != nil {
				return ce
			}
			userID, joined = rid, madeNow // joined = the internal record is new; NOT a new account
		default:
			if strings.TrimSpace(in.ApplicantEmail) == "" {
				return badField("email", "Enter your email address.")
			}
			toEmail = in.ApplicantEmail
			lowEmail := strings.ToLower(in.ApplicantEmail)
			if i, e := q.GetIdentityByEmail(ctx, lowEmail); e == nil {
				identityID = i.ID
			} else if errors.Is(e, pgx.ErrNoRows) {
				ci, ce := q.CreateIdentity(ctx, gen.CreateIdentityParams{
					Email: &lowEmail, PasswordHash: nil, DisplayName: ptrOrNil(seamlessName),
				})
				if ce != nil {
					return ce
				}
				identityID = ci.ID
			} else {
				return e
			}
			if m, e := q.GetMembership(ctx, gen.GetMembershipParams{IdentityID: identityID, TenantID: tenantID}); e == nil {
				userID = m.ID
			} else if errors.Is(e, pgx.ErrNoRows) {
				cm, ce := q.CreateMembership(ctx, gen.CreateMembershipParams{
					TenantID: tenantID, IdentityID: identityID, Email: &lowEmail, Role: "user",
				})
				if ce != nil {
					return ce
				}
				userID, created = cm.ID, true
			} else {
				return e
			}
		}

		// Progressive capture: merge the incoming profile values onto the person's GLOBAL
		// profile_values (identity-owned, shared across municipalities — never blanking a present
		// value), persist them, sync full_name → the identity's display_name, then enforce THIS
		// tenant's REQUIRED profile fields. A returning boater's profile is already filled, so a
		// new municipality asks only for any field IT requires that isn't present yet.
		schema, e := loadProfileSchema(ctx, q)
		if e != nil {
			return e
		}
		curProfile, e := loadProfileValues(ctx, q, identityID)
		if e != nil {
			return e
		}
		incomingProfile := in.Profile
		if v, _ := curProfile[profile.PhoneKey].(string); in.IssuedBy != nil && strings.TrimSpace(v) != "" {
			// A harbormaster who issues a permit never changes the phone the account already has.
			incomingProfile = maps.Clone(in.Profile)
			delete(incomingProfile, profile.PhoneKey)
		}
		mergedProfile := mergeProfileNotBlank(curProfile, incomingProfile)
		// The profile "phone" is the phone of the account: it goes to identities.phone.
		mergedProfile, storedProfile, e := profile.SyncPhone(ctx, q, identityID, mergedProfile, incomingProfile)
		if errors.Is(e, profile.ErrPhone) {
			return badField("profile."+profile.PhoneKey, phone.ErrInvalid.Error())
		}
		if e != nil {
			return e
		}
		rawProfile, e := json.Marshal(storedProfile)
		if e != nil {
			return e
		}
		if len(storedProfile) == 0 {
			rawProfile = []byte("{}")
		}
		if e := q.UpdateIdentityProfileValues(ctx, gen.UpdateIdentityProfileValuesParams{
			ID: identityID, ProfileValues: rawProfile,
		}); e != nil {
			return e
		}
		if nm := profileNameValue(mergedProfile); nm != "" {
			if e := q.SetIdentityDisplayName(ctx, gen.SetIdentityDisplayNameParams{ID: identityID, DisplayName: &nm}); e != nil {
				return e
			}
		}
		if created || joined {
			if e := recordAccountCreated(ctx, q, tenantID, userID, in.IssuedBy, joined); e != nil {
				return e
			}
		}
		missingKeys, missingLabels := missingRequiredProfileDetails(schema, mergedProfile)
		if len(missingKeys) > 0 && in.IssuedBy == nil {
			msg := fmt.Sprintf("Fill in %s.", missingLabels[0])
			if len(missingLabels) > 1 {
				msg = fmt.Sprintf("Fill in required profile details: %s.", strings.Join(missingLabels, ", "))
			}
			return badField("profile."+missingKeys[0], msg)
		}
		if e := fields.ValidateFieldValues(profileFieldDefs(schema, incomingProfile), incomingProfile); e != nil {
			var verr *fields.ValidationError
			if errors.As(e, &verr) {
				return badField("profile."+verr.FieldID, verr.Message)
			}
			return badField("profile", e.Error())
		}
		// With the required profile complete for THIS tenant, clear any conditional permit the
		// applicant holds here. Tenant-scoped (each municipality has its own required fields).
		// No-op when they hold none. (An admin issuing for a customer with an incomplete
		// profile gets past the gate; that grant is then conditional.)
		if len(missingKeys) == 0 {
			cleared, e := q.ClearConditionalForHolder(ctx, userID)
			if e != nil {
				return e
			}
			if e := feed.RecordConditionalCleared(ctx, q, tenantID, cleared); e != nil {
				return e
			}
		}

		// 2. resolve the permit type. An explicit permitTypeId selects any active type for
		// this tenant; absent it, fall back to the built-in Mooring type (back-compat with the
		// existing map "Get a mooring" flow, which sends no permitTypeId).
		var permitTypeID uuid.UUID
		spatialMode := spatialMooring
		var waitlistMode, capacityMode string
		var capacity int
		// requiresVessel comes from the permit TYPE, not the spatial mode: kayak rack, dry
		// storage, dock space and dinghy dock all name a boat without being map features.
		var requiresVessel bool
		if in.PermitTypeID != nil {
			pt, e := q.GetActivePermitType(ctx, *in.PermitTypeID)
			if errors.Is(e, pgx.ErrNoRows) {
				return ErrInvalidPermitType
			} else if e != nil {
				return e
			}
			if !pt.Active {
				return ErrInvalidPermitType
			}
			permitTypeID, spatialMode, permitTypeName = pt.ID, pt.SpatialMode, pt.Name
			waitlistMode, capacityMode, capacity = pt.WaitlistMode, pt.CapacityMode, int(pt.Capacity)
			requiresVessel = pt.RequiresVessel
		} else {
			mt, e := q.GetMooringPermitTypeID(ctx)
			if e != nil {
				return e
			}
			permitTypeID, permitTypeName = mt.ID, mt.Name
			waitlistMode, capacityMode, capacity = mt.WaitlistMode, mt.CapacityMode, int(mt.Capacity)
			requiresVessel = mt.RequiresVessel
		}

		// Capacity-driven decision: is the type full (sold = active permits), and given its
		// waitlist policy, does this NEW application sell, waitlist, or get rejected sold-out?
		//   always    → always waitlist
		//   when_full → waitlist iff full
		//   none      → reject (ErrSoldOut) if full, else sell normally
		full, e := permitTypeFull(ctx, q, permitTypeID, capacityMode, capacity)
		if e != nil {
			return e
		}
		// soldOut is the refusal for a full type. When the person chose a place and that place
		// has no room, the answer names the place ("That spot was just taken"), so the person
		// knows to choose another, not that the whole permit is closed.
		soldOut := func() error {
			if capacityMode == capacityInventory && in.InventoryUnitID != nil {
				unitFull, e := q.UnitIsFull(ctx, *in.InventoryUnitID)
				if e == nil && unitFull {
					return ErrSpotUnavailable
				}
			}
			return ErrSoldOut
		}
		var waitlistApp bool
		var resolvedFieldID *uuid.UUID
		if spatialMode == spatialMooring && in.Kind == KindFieldWaitlist {
			if in.IssuedBy != nil {
				return badField("kind", "Choose an existing mooring or map location when issuing in person.")
			}
			if in.DisallowWaitlists {
				return ErrWaitlistsDisabled
			}
			if in.MooringFieldID == nil || *in.MooringFieldID == uuid.Nil {
				return badField("mooringFieldId", "Choose a mooring field.")
			}
			mf, fe := q.GetActiveMooringField(ctx, *in.MooringFieldID)
			if errors.Is(fe, pgx.ErrNoRows) {
				return badField("mooringFieldId", "Choose an active mooring field.")
			} else if fe != nil {
				return fe
			}
			if !mf.WaitlistOpen {
				return ErrFieldWaitlistClosed
			}
			waitlistApp = true
			resolvedFieldID = &mf.ID
		} else {
			switch {
			case in.IssuedBy != nil:
				// The harbormaster is issuing it now: no waitlist, but never beyond capacity.
				if full {
					return soldOut()
				}
			default:
				switch waitlistMode {
				case waitlistAlways:
					waitlistApp = true
				case waitlistWhenFull:
					waitlistApp = full
				default: // waitlistNone (and any unknown) → no waitlist; sold out if full
					if full {
						return soldOut()
					}
				}
			}
		}
		if waitlistApp && in.DisallowWaitlists {
			return ErrWaitlistsDisabled
		}

		// Resolve a picked vessel (holder-scoped) and snapshot LOA + name + type from it BEFORE
		// the intake check, so a picker selection satisfies the mooring intake requirement the
		// same way free-text does (the web picker sends only vesselId, no free-text vessel). A
		// foreign/unknown vessel id (no rows) is ignored — the free-text fields stand.
		// vesselDraftFt is the candidate's draft in FEET, snapshotted onto the application
		// (frozen-at-submit, mirroring VesselLoaFt). Resolved from the picked vessel below; 0
		// when no vessel / no recorded draft (→ no depth check).
		var vesselDraftFt float64
		vesselResolved := false
		typedLoa := in.VesselLoaFt != nil
		// An admin issuing for a customer picks among THAT customer's vessels (identityID is the
		// customer's). An anonymous submitter never names a vessel by id.
		if in.VesselID != nil && (in.AuthedIdentityID != nil || in.IssuedBy != nil) {
			// Vessels are global (identity-owned): the chosen vessel must belong to the acting
			// identity, not just a same-tenant membership.
			if v, e := q.GetVesselForIdentity(ctx, gen.GetVesselForIdentityParams{ID: *in.VesselID, IdentityID: pgUUID(&identityID)}); e == nil {
				vesselResolved = true
				if in.VesselLoaFt == nil {
					loa := v.LengthFt
					in.VesselLoaFt = &loa
				}
				if in.VesselName == "" {
					in.VesselName = v.Name
				}
				if in.VesselType == "" {
					in.VesselType = v.TypeName
				}
				vesselDraftFt = spatial.DraftFeetFromFieldValues(v.FieldValues)
			} else if !errors.Is(e, pgx.ErrNoRows) {
				return e
			}
		}

		if in.VesselLoaFt != nil {
			loa := *in.VesselLoaFt
			if math.IsNaN(loa) || math.IsInf(loa, 0) || loa <= 0 || loa > spatial.MaxVesselLoaFt {
				if vesselResolved && !typedLoa {
					return badField("vesselId", "Choose a boat with a length greater than 0 and at most 1000 ft.")
				}
				return badField("vesselLoaFt", "Enter a boat length greater than 0 and at most 1000 ft.")
			}
		}

		// Vessel intake is required when the TYPE says so (migration 0066), which a mooring
		// always does. Phone is no longer gated here — it's captured via the applicant
		// profile, so the tenant's profile-required policy governs it instead of a
		// hardcoded apply gate.
		if requiresVessel || spatialMode == spatialMooring {
			in.VesselName = strings.TrimSpace(in.VesselName)
			in.VesselType = strings.TrimSpace(in.VesselType)
			if in.VesselID != nil && !vesselResolved && in.VesselName == "" && in.VesselType == "" && in.VesselLoaFt == nil {
				return badField("vesselId", "Choose one of your saved vessels.")
			}
			if in.VesselName == "" && in.VesselType == "" && in.VesselLoaFt == nil && in.AuthedIdentityID != nil && in.IssuedBy == nil {
				return badField("vesselId", "Choose your boat, or add one to your account.")
			}
			if in.VesselName == "" {
				return badField("vesselName", "Enter the boat's name.")
			}
			if in.VesselType == "" {
				return badField("vesselType", "Enter the boat's type.")
			}
			if in.VesselLoaFt == nil {
				return badField("vesselLoaFt", "Enter the boat's length in feet.")
			}
		}

		// 3. validate the type's custom field values.
		defs, e := s.fieldDefs(ctx, q, permitTypeID)
		if e != nil {
			return e
		}
		if e := fields.ValidateFieldValues(defs, in.FieldValues); e != nil {
			var verr *fields.ValidationError
			if errors.As(e, &verr) {
				return badField("custom."+verr.FieldID, verr.Message)
			}
			return badField("fieldValues", e.Error())
		}
		fv, e := fields.MarshalFieldValues(in.FieldValues)
		if e != nil {
			return badField("fieldValues", "Custom field values must be valid.")
		}

		// When this application waitlists (per the capacity-driven decision above), it goes
		// straight onto the waitlist (status='waitlisted' + waitlisted_at) instead of 'submitted'.
		// Field/spatial validation below still runs (a waitlisted mooring app still validates its
		// point), but a waitlisted claim does NOT reserve the target mooring — placement/reservation
		// happens when the spot is offered/granted (B2).
		initialStatus := StatusSubmitted
		var waitlistedAt pgtype.Timestamptz
		if waitlistApp {
			initialStatus = StatusWaitlisted
			waitlistedAt = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
		}

		// Snapshot the draft (feet) onto the application when one was resolved (>0); nil
		// preserves the legacy NULL (no draft recorded → no depth check at propose/grant).
		var draftFtPtr *float64
		if vesselDraftFt > 0 {
			d := vesselDraftFt
			draftFtPtr = &d
		}
		// Next per-tenant monotonic application number (RLS-scoped). MAX+1 under low submit
		// volume; the UNIQUE(tenant_id, application_number) constraint is the backstop against a
		// burst race — a documented accepted limitation (like the burst-apply race). No locking.
		appNumber, e := q.NextApplicationNumber(ctx)
		if e != nil {
			return e
		}

		params := gen.CreateApplicationParams{
			TenantID: tenantID, UserID: userID, PermitTypeID: permitTypeID, Note: in.Note,
			ApplicantPhone: in.Phone, VesselName: in.VesselName, VesselType: in.VesselType, VesselLoaFt: in.VesselLoaFt,
			VesselDraftFt: draftFtPtr,
			VesselID:      pgUUID(in.VesselID),
			FieldValues:   fv, Status: initialStatus, WaitlistedAt: waitlistedAt,
			ApplicationNumber: appNumber,
		}

		// 4. spatial validation by the resolved type's spatial mode.
		switch spatialMode {
		case spatialMooring:
			params.Kind = &in.Kind
			switch in.Kind {
			case KindPoint:
				if in.Point == nil || strings.TrimSpace(*in.Point) == "" {
					return badField("point", "Choose a location on the map for the new mooring.")
				}
				cleanPoint, pe := spatial.ValidatePointGeoJSON(*in.Point)
				if pe != nil {
					return badField("point", "Choose a valid map point for the new mooring.")
				}
				in.Point = &cleanPoint
				// Size the candidate swing radius from the (possibly snapshotted) LOA; nil → 0
				// (legacy point-only behavior). The vessel was resolved + snapshotted above.
				rc := 0.0
				if in.VesselLoaFt != nil {
					rc = spatial.SwingRadiusM(*in.VesselLoaFt, tenantAllowanceM(ctx, q, tenantID))
				}
				// candidate_draft_m sizes the too-shallow depth check (feet → meters); 0 = no
				// draft check (legacy behavior, bit-identical when no draft was recorded).
				draftM := vesselDraftFt * 0.3048
				row, e := q.ValidateMooringPoint(ctx, gen.ValidateMooringPointParams{Point: *in.Point, CandidateRadius: rc, CandidateDraftM: draftM})
				if e != nil {
					return e
				}
				if reasons := spatial.ReasonsFor(row.InMooringField, row.InRestricted, row.TooClose, row.TooShallow); len(reasons) > 0 {
					return ErrInvalidPlacement{Reasons: reasons}
				}
				params.Point = in.Point
				// Record which mooring field the point lands in (the placement gate).
				fid, fe := q.FieldContainingPoint(ctx, *in.Point)
				if fe != nil {
					return fe
				}
				params.MooringFieldID = pgUUID(&fid)
				// On the non-waitlist path, reserve a placeholder 'applied_for' mooring at the
				// requested point AT SUBMIT (sized by the swing radius). This makes the pending
				// spot visible on the public map (amber + swing circle) and lets the validator
				// block conflicting applications nearby (the too_close term considers ALL
				// moorings). Grant flips this same mooring to 'assigned'; reject/withdraw deletes
				// it. A WAITLISTED point app records the point but reserves NOTHING — mirrors the
				// claim_existing deferral (placement happens when a spot is offered/granted).
				if !waitlistApp {
					count, ce := q.CountMoorings(ctx)
					if ce != nil {
						return ce
					}
					var reservedRadius *float64
					if in.VesselLoaFt != nil {
						reservedRadius = &rc
					}
					mid, me := q.CreateAppliedForMooring(ctx, gen.CreateAppliedForMooringParams{
						TenantID:        tenantID,
						Geom:            *in.Point,
						Label:           fmt.Sprintf("Mooring %d", count+1),
						ReservedRadiusM: reservedRadius,
					})
					if me != nil {
						return me
					}
					params.MooringID = pgUUID(&mid)
				}
			case KindClaimExisting:
				if in.MooringID == nil || *in.MooringID == uuid.Nil {
					return badField("mooringId", "Choose an available mooring.")
				}
				// A waitlisted claim records the target but does NOT lock it — multiple boaters
				// may waitlist the same mooring; reservation happens when a spot is offered (B2).
				if waitlistApp {
					params.MooringID = pgUUID(in.MooringID)
				} else {
					if _, e := q.ClaimMooringIfAvailable(ctx, *in.MooringID); errors.Is(e, pgx.ErrNoRows) {
						return ErrMooringUnavailable
					} else if e != nil {
						return e
					}
					params.MooringID = pgUUID(in.MooringID)
				}
				if fid, fe := q.FieldContainingMooring(ctx, *in.MooringID); fe == nil {
					params.MooringFieldID = pgUUID(&fid)
				} else if !errors.Is(fe, pgx.ErrNoRows) {
					return fe
				}
			case KindFieldWaitlist:
				params.MooringFieldID = pgUUID(resolvedFieldID)
			default:
				return badField("kind", "Choose an existing mooring, a new location, or an open field waitlist.")
			}
		case spatialInventory:
			// A waitlisted inventory application has no open unit to choose (the type is full),
			// so a nil inventoryUnitId is allowed here: the unit is assigned at grant. A
			// non-waitlist application must pick an open unit the type sells.
			if in.InventoryUnitID == nil {
				if !waitlistApp {
					return ErrUnitNotSold
				}
			} else {
				sold, e := q.UnitSoldByType(ctx, gen.UnitSoldByTypeParams{PermitTypeID: permitTypeID, UnitID: *in.InventoryUnitID})
				if e != nil {
					return e
				}
				if !sold {
					return ErrUnitNotSold
				}
				full, e := q.UnitIsFull(ctx, *in.InventoryUnitID)
				if e != nil {
					return e
				}
				if full {
					return ErrSpotUnavailable
				}
				params.InventoryUnitID = pgUUID(in.InventoryUnitID)
			}
		case spatialNone, spatialArea:
			// No spatial selection is stored; ignore any point/spot supplied.
		default:
			return badField("permitTypeId", "Choose an active permit type.")
		}

		// 5. create application + event
		app, e := q.CreateApplication(ctx, params)
		if e != nil {
			return e
		}
		appID = app.ID
		appStatus = app.Status
		applicantUserID = userID
		waitlisted = waitlistApp
		// A new application joining the waitlist raises the type's waitlist fee (if any),
		// wrapped in an invoice emailed post-commit.
		if waitlistApp {
			if waitlistInvoiceID, e = s.raiseWaitlistFee(ctx, q, tenantID, appID, permitTypeID, userID); e != nil {
				return e
			}
		}
		actor, actorKind, note := userID, "applicant", ""
		if in.IssuedBy != nil {
			actor, actorKind, note = *in.IssuedBy, "admin", "Issued in person by the harbormaster"
		}
		return recordAppEvent(ctx, q, tenantID, gen.InsertApplicationEventParams{
			TenantID: tenantID, ApplicationID: appID, FromStatus: nil, ToStatus: initialStatus,
			ActorUserID: pgUUID(&actor), ActorKind: actorKind, Note: note,
		}, nil)
	})
	if err != nil {
		return uuid.Nil, "", false, err
	}
	// Issued in person: the grant that follows sends what the customer needs; nothing here.
	if in.IssuedBy != nil {
		return appID, appStatus, created, nil
	}

	// best-effort emails (after commit). A waitlisted application gets the waitlist
	// confirmation; otherwise the normal submitted confirmation + admin review notice.
	emailTo := emailMeta{RecipientUserID: &applicantUserID, ApplicationID: &appID}
	if waitlisted {
		if toEmail != "" {
			s.sendWaitlisted(ctx, tenantID, in.Base, toEmail, created, permitTypeName, emailTo)
		}
		if waitlistInvoiceID != uuid.Nil {
			_ = s.SendInvoiceEmail(ctx, tenantID, waitlistInvoiceID, in.Base) // best-effort
		}
	} else {
		if toEmail != "" {
			s.sendSubmitted(ctx, tenantID, in.Base, toEmail, created, permitTypeName, emailTo)
		}
		// The new profile-based form sends the name in profile.full_name (not ApplicantName).
		notifyName := profileNameValue(in.Profile)
		if notifyName == "" {
			notifyName = in.ApplicantName
		}
		s.notifyAdmins(ctx, tenantID, appID, in.Base, notifyName, in.VesselName, permitTypeName)
	}
	return appID, appStatus, created, nil
}

// OpenCount returns the number of applications awaiting harbor-master action
// (submitted / under_review / proposed) — for the admin's in-app badge.
func (s *Service) OpenCount(ctx context.Context, tenantID uuid.UUID) (int, error) {
	var n int32
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		c, e := q.CountOpenApplications(ctx)
		n = c
		return e
	})
	return int(n), err
}

// ---------- DTOs ----------

// applicationReference renders the human-readable per-tenant application number as
// "{submission_year}-{NNNN}" (e.g. 2026-0001). The sequence does NOT reset per year — the
// year is just the submission year; the number is per-tenant monotonic.
func applicationReference(createdAt time.Time, n int32) string {
	return fmt.Sprintf("%d-%04d", createdAt.Year(), n)
}

type Application struct {
	ID             uuid.UUID      `json:"id"`
	Kind           string         `json:"kind"`
	Status         string         `json:"status"`
	Reference      string         `json:"reference"`
	Note           string         `json:"note"`
	PointJSON      string         `json:"point"`
	ProposedPoint  string         `json:"proposedPoint"`
	MooringID      *string        `json:"mooringId"`
	PermitTypeName string         `json:"permitTypeName"`
	FieldValues    map[string]any `json:"fieldValues"`
	// FIFO waitlist position + size + entry timestamp, populated only when status ∈ {waitlisted, offered}.
	WaitlistPosition *int       `json:"waitlistPosition,omitempty"`
	WaitlistSize     *int       `json:"waitlistSize,omitempty"`
	WaitlistedAt     *time.Time `json:"waitlistedAt,omitempty"`
}

type QueueApplication struct {
	Application
	ApplicantEmail string   `json:"applicantEmail"`
	ApplicantName  *string  `json:"applicantName"`
	Phone          string   `json:"phone"`
	VesselName     string   `json:"vesselName"`
	VesselType     string   `json:"vesselType"`
	VesselLoaFt    *float64 `json:"vesselLoaFt"`
	// The granted permit, when there is one: its number ("" = pending a number) and status.
	PermitNumber *string
	PermitStatus *string
	// PaymentState describes the record's charges with the ledger's own precedence
	// (billing.StatusForLines): unbilled when there are none. BalanceCents is the owed total.
	PaymentState string
	BalanceCents int
	// PaidCents is what has been paid toward the permit fee. FeeCents is the permit fee: what
	// is billed, or before billing the estimate (FeeEstimated) from the same pure pricing the
	// grant uses. Nil when the type's price cannot be worked out.
	PaidCents    int
	FeeCents     *int
	FeeEstimated bool
	// PaymentFailed: a bank payment on the record failed and its fee is owed again.
	PaymentFailed bool
}

// ---------- applicant ----------

// Withdraw lets the applicant cancel a not-yet-approved application; a claim_existing
// target is released back to available.
func (s *Service) Withdraw(ctx context.Context, tenantID, appID, userID uuid.UUID) error {
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		if e := q.LockWaitlistApplication(ctx, appID); e != nil {
			return e
		}
		app, e := q.GetApplication(ctx, appID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrBadRequest
		} else if e != nil {
			return e
		}
		if app.UserID != userID {
			return ErrNotOwner
		}
		if !CanTransition(app.Status, StatusWithdrawn) {
			return ErrIllegalTransition
		}
		if app.MooringID.Valid {
			// A claim_existing reservation is RELEASED back to available; a point app's
			// applied_for placeholder is DELETED (it was created for this app only).
			if reservedMooring(app.Status, derefStr(app.Kind)) {
				if e := q.ReleaseMooring(ctx, uuid.UUID(app.MooringID.Bytes)); e != nil {
					return e
				}
			} else if pointReserved(app.Status, derefStr(app.Kind)) {
				if e := q.DeleteAppliedForMooring(ctx, uuid.UUID(app.MooringID.Bytes)); e != nil {
					return e
				}
			}
		}
		if e := q.SetApplicationStatus(ctx, gen.SetApplicationStatusParams{ID: appID, Status: StatusWithdrawn}); e != nil {
			return e
		}
		// Withdrawing voids any still-owed waitlist fee for this application (+ invoice sync).
		voided, e := q.VoidOwedWaitlistChargesForApplication(ctx, pgUUID(&appID))
		if e != nil {
			return e
		}
		if e := syncVoidedInvoices(ctx, q, voided); e != nil {
			return e
		}
		return recordAppEvent(ctx, q, tenantID, gen.InsertApplicationEventParams{
			TenantID: tenantID, ApplicationID: appID, FromStatus: &app.Status, ToStatus: StatusWithdrawn,
			ActorUserID: pgUUID(&userID), ActorKind: "applicant",
		}, nil)
	})
	return checkoutTransitionError(err)
}

func (s *Service) ListMine(ctx context.Context, tenantID, userID uuid.UUID) ([]Application, error) {
	var out []Application
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		rows, e := q.ListMyApplications(ctx, userID)
		if e != nil {
			return e
		}
		for _, r := range rows {
			a := Application{ID: r.ID, Kind: derefStr(r.Kind), Status: r.Status, Reference: applicationReference(r.CreatedAt.Time, r.ApplicationNumber), Note: r.Note, PointJSON: r.PointJson, ProposedPoint: r.ProposedPointJson, MooringID: pgUUIDToStr(r.MooringID), PermitTypeName: r.PermitTypeName, FieldValues: decodeFieldValues(r.FieldValues)}
			a.WaitlistPosition, a.WaitlistSize = waitlistInfo(ctx, q, r.ID, r.Status)
			a.WaitlistedAt = waitlistedAtPtr(r.Status, r.WaitlistedAt)
			out = append(out, a)
		}
		return nil
	})
	return out, err
}

// ---------- admin ----------

// The rich single-application read (GET /admin/applications/{id}) lives in Service.GetDetail
// (detail.go) — it returns AdminApplicationDetail (applicant + full vessel + insurance +
// events). The queue list read is Service.Queue, below.

// Queue lists every application for the console, or one applicant's when `applicant` is set
// (the admin person page).
func (s *Service) Queue(ctx context.Context, tenantID uuid.UUID, applicant *uuid.UUID) ([]QueueApplication, error) {
	var out []QueueApplication
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		rows, e := q.ListApplicationsForQueue(ctx, pgUUID(applicant))
		if e != nil {
			return e
		}
		for _, r := range rows {
			app := Application{ID: r.ID, Kind: derefStr(r.Kind), Status: r.Status, Reference: applicationReference(r.CreatedAt.Time, r.ApplicationNumber), Note: r.Note, PointJSON: r.PointJson, MooringID: pgUUIDToStr(r.MooringID), PermitTypeName: r.PermitTypeName, FieldValues: decodeFieldValues(r.FieldValues)}
			app.WaitlistPosition, app.WaitlistSize = waitlistInfo(ctx, q, r.ID, r.Status)
			app.WaitlistedAt = waitlistedAtPtr(r.Status, r.WaitlistedAt)
			var permitNumber, permitStatus *string
			if r.PermitStatus != "" { // "" = no permit yet
				permitNumber, permitStatus = &r.PermitNumber, &r.PermitStatus
			}
			state := "unbilled"
			if len(r.ChargeStatuses) > 0 {
				state = billing.StatusForLines(r.ChargeStatuses)
			}
			out = append(out, QueueApplication{
				Application:    app,
				ApplicantEmail: r.ApplicantEmail, ApplicantName: r.ApplicantName,
				Phone: r.ApplicantPhone, VesselName: r.VesselName, VesselType: r.VesselType, VesselLoaFt: r.VesselLoaFt,
				PermitNumber: permitNumber, PermitStatus: permitStatus,
				PaymentState: state, BalanceCents: int(r.BalanceCents),
				PaidCents: int(r.PaidCents), PaymentFailed: r.PaymentFailed,
			})
			last := &out[len(out)-1]
			if r.BilledCents > 0 {
				fee := int(r.BilledCents)
				last.FeeCents = &fee
			} else if len(r.ChargeStatuses) == 0 {
				loa := 0.0
				if r.VesselLoaFt != nil {
					loa = *r.VesselLoaFt
				}
				fee := billing.PermitFeeCents(r.PricingMode, int(r.PriceCents), loa, int(r.MinimumChargeCents))
				last.FeeCents, last.FeeEstimated = &fee, true
			}
		}
		return nil
	})
	return out, err
}

func (s *Service) StartReview(ctx context.Context, tenantID, appID, admin uuid.UUID, base, note string) error {
	return s.transition(ctx, tenantID, appID, StatusUnderReview, admin, note, "admin", base, nil)
}
func (s *Service) Approve(ctx context.Context, tenantID, appID, admin uuid.UUID, base, note string) error {
	return s.transition(ctx, tenantID, appID, StatusApproved, admin, note, "admin", base, nil)
}
func (s *Service) Reject(ctx context.Context, tenantID, appID, admin uuid.UUID, base, note string) error {
	return s.transition(ctx, tenantID, appID, StatusRejected, admin, note, "admin", base, nil)
}

// Propose records the harbor master's suggested location (validated) + optional permit
// and moves the application to `proposed`, pending the applicant's accept/decline.
func (s *Service) Propose(ctx context.Context, tenantID, appID, admin uuid.UUID, point, permitNumber, note string) error {
	if point == "" {
		return ErrBadRequest
	}
	var toEmail, base, typeName string
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		if e := q.LockWaitlistApplication(ctx, appID); e != nil {
			return e
		}
		app, e := q.GetApplicationForAdmin(ctx, appID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrBadRequest
		} else if e != nil {
			return e
		}
		typeName = app.PermitTypeName
		if !CanTransition(app.Status, StatusProposed) {
			return ErrIllegalTransition
		}
		// Size the proposed location's swing radius from the application's vessel LOA; nil → 0.
		radius := 0.0
		if app.VesselLoaFt != nil {
			radius = spatial.SwingRadiusM(*app.VesselLoaFt, tenantAllowanceM(ctx, q, tenantID))
		}
		// Re-validate depth at the proposed location using the snapshotted draft (frozen at
		// submit, consistent with VesselLoaFt — no live vessel read); nil → 0 (no depth check).
		draftM := 0.0
		if app.VesselDraftFt != nil {
			draftM = *app.VesselDraftFt * 0.3048
		}
		// Exclude the application's OWN applied_for placeholder mooring (created at submit for a
		// point app) from the too_close check so the proposed location doesn't self-conflict.
		vr, e := q.ValidateMooringPoint(ctx, gen.ValidateMooringPointParams{
			Point: point, CandidateRadius: radius, CandidateDraftM: draftM,
			ExcludeMooringID: app.MooringID,
		})
		if e != nil {
			return e
		}
		if reasons := spatial.ReasonsFor(vr.InMooringField, vr.InRestricted, vr.TooClose, vr.TooShallow); len(reasons) > 0 {
			return ErrInvalidPlacement{Reasons: reasons}
		}
		if e := q.SetApplicationProposal(ctx, gen.SetApplicationProposalParams{ID: appID, Point: point, ProposedPermitNumber: permitNumber}); e != nil {
			return e
		}
		if e := q.SetApplicationStatus(ctx, gen.SetApplicationStatusParams{ID: appID, Status: StatusProposed}); e != nil {
			return e
		}
		from := app.Status
		toEmail = app.ApplicantEmail
		return recordAppEvent(ctx, q, tenantID, gen.InsertApplicationEventParams{
			TenantID: tenantID, ApplicationID: appID, FromStatus: &from, ToStatus: StatusProposed,
			ActorUserID: pgUUID(&admin), ActorKind: "admin", Note: note,
		}, nil)
	})
	if err != nil {
		return checkoutTransitionError(err)
	}
	_ = base
	s.sendStatus(ctx, tenantID, toEmail, StatusProposed, typeName, "", uuid.Nil, emailMeta{ApplicationID: &appID})
	return nil
}

// Accept (applicant) accepts a proposed location → assigned at the proposed point.
func (s *Service) Accept(ctx context.Context, tenantID, appID, userID uuid.UUID, base string) error {
	if err := s.requireOwner(ctx, tenantID, appID, userID); err != nil {
		return err
	}
	return s.transition(ctx, tenantID, appID, StatusGranted, userID, "", "applicant", base, nil)
}

// Decline (applicant) rejects a proposed location → back to under_review.
func (s *Service) Decline(ctx context.Context, tenantID, appID, userID uuid.UUID, base string) error {
	if err := s.requireOwner(ctx, tenantID, appID, userID); err != nil {
		return err
	}
	return s.transition(ctx, tenantID, appID, StatusUnderReview, userID, "", "applicant", base, nil)
}

// requireOwner verifies the application belongs to userID (for applicant actions).
func (s *Service) requireOwner(ctx context.Context, tenantID, appID, userID uuid.UUID) error {
	return s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		app, e := q.GetApplication(ctx, appID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrBadRequest
		} else if e != nil {
			return e
		}
		if app.UserID != userID {
			return ErrNotOwner
		}
		return nil
	})
}

// AssignOpts carries the harbor master's final placement decision (Slice 2): an
// optional moved location and a permit number.
type AssignOpts struct {
	Point        *string // GeoJSON Point override; nil keeps the requested point
	PermitNumber string
	// Conditional grants the permit even when the holder's required profile is incomplete,
	// marking permits.conditional=true. A non-conditional grant on an incomplete profile is
	// refused (ErrProfileIncomplete → 409).
	Conditional bool
	// FieldValues holds the harbormaster's values for the type's HM-assigned custom fields
	// (keyed by field id). Validated against the type's hm_assigned subset and merged onto the
	// application's stored field_values, landing on the granted permit's field_values.
	FieldValues map[string]any
	// SpecialConditions is optional per-permit text attached at grant.
	SpecialConditions string
	// SkipInvoiceEmail: the fee is settled at the counter (paid now, or waived), so the
	// "invoice due" email would be wrong. The granted email still goes.
	SkipInvoiceEmail bool
	// SkipStatusEmail: the caller sends its own message instead of the "granted" email (a new
	// customer issued in person gets ONE welcome email, with the set-password link).
	SkipStatusEmail bool
	// counterIssue marks an in-person IssueForCustomer grant so mooring tenure records
	// source_kind = 'counter_issue'.
	counterIssue bool
}

func (s *Service) Assign(ctx context.Context, tenantID, appID, admin uuid.UUID, base, note string, opts AssignOpts) error {
	return s.transition(ctx, tenantID, appID, StatusGranted, admin, note, "admin", base, &opts)
}

// transition validates the move, applies mooring-status effects, records the event,
// and emails the applicant (best-effort, after commit) — all in one tx. opts is non-nil
// only for assign (the moved location + permit number); actorKind is "admin" or "applicant".
func (s *Service) transition(ctx context.Context, tenantID, appID uuid.UUID, to string, admin uuid.UUID, note, actorKind, base string, opts *AssignOpts) error {
	var toEmail, typeName string
	// needsNumber: this grant landed without a permit number on a boater-driven path
	// (a waitlist-offer accept or a numberless counter-proposal) — the HM must assign one
	// to finalize. Captured for the post-commit admin notification.
	var needsNumber bool
	var holderName string
	// grantedPermitID is the permit minted on a granted transition; threaded to the granted
	// status email so it can link the holder straight to their permit page.
	var grantedPermitID uuid.UUID
	// grantInvoiceID is the invoice wrapping the grant's permit-fee charge (uuid.Nil for
	// a $0 type) — emailed post-commit alongside the status email.
	var grantInvoiceID uuid.UUID
	var grantedConds permitConditions
	var specialConditions string
	if opts != nil {
		var verr error
		specialConditions, verr = validateSpecialConditions(opts.SpecialConditions)
		if verr != nil {
			return verr
		}
	}
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		if e := q.LockWaitlistApplication(ctx, appID); e != nil {
			return e
		}
		app, e := q.GetApplicationForAdmin(ctx, appID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrBadRequest
		} else if e != nil {
			return e
		}
		if !CanTransition(app.Status, to) {
			return ErrIllegalTransition
		}
		toEmail = app.ApplicantEmail
		typeName = app.PermitTypeName
		// grantDetail is what the feed row of a grant adds (conditional or not).
		var grantDetail map[string]any

		// Leaving toward rejected voids any still-owed waitlist fee for this application.
		if to == StatusRejected {
			voided, e := q.VoidOwedWaitlistChargesForApplication(ctx, pgUUID(&appID))
			if e != nil {
				return e
			}
			if e := syncVoidedInvoices(ctx, q, voided); e != nil {
				return e
			}
		}

		switch {
		case to == StatusRejected && app.MooringID.Valid && reservedMooring(app.Status, derefStr(app.Kind)):
			// claim_existing reject: release the reserved target back to available.
			if e := q.ReleaseMooring(ctx, uuid.UUID(app.MooringID.Bytes)); e != nil {
				return e
			}
		case to == StatusRejected && app.MooringID.Valid && pointReserved(app.Status, derefStr(app.Kind)):
			// point reject: delete the applied_for placeholder mooring created for this app.
			if e := q.DeleteAppliedForMooring(ctx, uuid.UUID(app.MooringID.Bytes)); e != nil {
				return e
			}
		case to == StatusGranted:
			holder := ""
			if app.ApplicantName != nil {
				holder = *app.ApplicantName
			}
			// Placement + permit: default to the requested point; accepting a proposal uses
			// the proposed point + permit; an HM assign override (opts) takes precedence.
			finalPoint := app.PointJson
			permit := ""
			if app.Status == StatusProposed {
				if app.ProposedPointJson != "" {
					finalPoint = app.ProposedPointJson
				}
				permit = app.ProposedPermitNumber
			}
			if opts != nil {
				if opts.Point != nil {
					finalPoint = *opts.Point
				}
				if opts.PermitNumber != "" {
					permit = opts.PermitNumber
				}
			}

			// A harbor master must assign a permit number when granting (every permit carries
			// one — it's also the mooring's name on the map). Enforced only on the HM grant
			// (actorKind "admin"); boater-driven grants — accepting a counter-proposal or a
			// waitlist offer — carry the number the HM set earlier (or none) and aren't blocked.
			if actorKind == "admin" && permit == "" {
				return ErrPermitNumberRequired
			}
			// A boater-driven grant with no number is allowed but lands "pending the HM's
			// number" (the empty permit_number IS the pending signal). Flag it so the admins
			// get a post-commit notification to assign the number.
			if actorKind != "admin" && permit == "" {
				needsNumber = true
				holderName = holder
			}

			// The granted permit instance + any spatial target depend on the permit type's
			// spatial mode. Granting is atomic with the status flip (all in this tx).
			gi, e := q.GetPermitTypeGrantInfo(ctx, app.PermitTypeID)
			if e != nil {
				return e
			}

			var mooringID *uuid.UUID
			var unitID *uuid.UUID
			switch gi.SpatialMode {
			case spatialMooring:
				// Size the swing radius from the application's vessel LOA; nil → 0 (no radius
				// stored, legacy point-only validation). Used both to re-validate the final
				// placement and to stamp reserved_radius_m on the granted mooring.
				radius := 0.0
				var reservedRadius *float64
				if app.VesselLoaFt != nil {
					r := spatial.SwingRadiusM(*app.VesselLoaFt, tenantAllowanceM(ctx, q, tenantID))
					radius = r
					reservedRadius = &r
				}
				// Re-validate depth at the final placement with the snapshotted draft (feet →
				// meters); nil → 0 (no depth check). Frozen at submit, consistent with LOA.
				draftM := 0.0
				if app.VesselDraftFt != nil {
					draftM = *app.VesselDraftFt * 0.3048
				}
				// Mooring create/assign (unchanged behavior), capturing the mooring id so the
				// permit can reference it.
				switch derefStr(app.Kind) {
				case KindPoint, KindFieldWaitlist:
					if derefStr(app.Kind) == KindFieldWaitlist && strings.TrimSpace(finalPoint) == "" {
						return badField("point", "Place the mooring on the map before granting.")
					}
					// The harbor master's placement obeys the same rules as an applicant's.
					// Exclude the application's OWN applied_for mooring (created at submit) from the
					// too_close check — otherwise the final point would self-conflict against the
					// placeholder sitting there. A waitlisted point app has no placeholder, so the
					// exclusion is NULL (no rows excluded).
					vr, e := q.ValidateMooringPoint(ctx, gen.ValidateMooringPointParams{
						Point: finalPoint, CandidateRadius: radius, CandidateDraftM: draftM,
						ExcludeMooringID: app.MooringID,
					})
					if e != nil {
						return e
					}
					if reasons := spatial.ReasonsFor(vr.InMooringField, vr.InRestricted, vr.TooClose, vr.TooShallow); len(reasons) > 0 {
						return ErrInvalidPlacement{Reasons: reasons}
					}
					if app.MooringID.Valid {
						// Normal (non-waitlist) path: the placeholder mooring was created at submit.
						// Flip it to 'assigned' and move its geom to the final point (the HM may have
						// dragged the pin). Do NOT create a second mooring; the application already
						// points at this one.
						mid := uuid.UUID(app.MooringID.Bytes)
						n, e := q.AssignPointMooring(ctx, gen.AssignPointMooringParams{
							ID: mid, Geom: finalPoint, OwnerUserID: pgUUID(&app.UserID),
							PermitNumber: permit, HolderName: holder,
							VesselName: app.VesselName, VesselType: app.VesselType, VesselLoaFt: app.VesselLoaFt,
							ReservedRadiusM: reservedRadius,
						})
						if e != nil {
							return e
						}
						if n == 0 {
							return ErrIllegalTransition
						}
						mooringID = &mid
						break
					}
					// Waitlisted point app that never reserved a placeholder: create the mooring now.
					// Give it a default name so nothing is ever unnamed; the admin can rename it
					// later in the harbor editor.
					count, e := q.CountMoorings(ctx)
					if e != nil {
						return e
					}
					// The permit number is the mooring's name on the map; fall back to a default
					// when the HM didn't assign one.
					label := permit
					if label == "" {
						label = fmt.Sprintf("Mooring %d", count+1)
					}
					m, e := q.CreateAssignedMooring(ctx, gen.CreateAssignedMooringParams{
						TenantID: tenantID, Geom: finalPoint, OwnerUserID: pgUUID(&app.UserID),
						Label:        label,
						PermitNumber: permit, HolderName: holder,
						VesselName: app.VesselName, VesselType: app.VesselType, VesselLoaFt: app.VesselLoaFt,
						ReservedRadiusM: reservedRadius,
					})
					if e != nil {
						return e
					}
					if e := q.SetApplicationMooring(ctx, gen.SetApplicationMooringParams{ID: appID, MooringID: pgUUID(&m)}); e != nil {
						return e
					}
					mooringID = &m
				case KindClaimExisting:
					if !app.MooringID.Valid {
						return ErrBadRequest
					}
					mid := uuid.UUID(app.MooringID.Bytes)
					n, e := q.AssignExistingMooring(ctx, gen.AssignExistingMooringParams{
						ID: mid, OwnerUserID: pgUUID(&app.UserID),
						PermitNumber: permit, HolderName: holder,
						VesselName: app.VesselName, VesselType: app.VesselType, VesselLoaFt: app.VesselLoaFt,
						ReservedRadiusM: reservedRadius,
					})
					if e != nil {
						return e
					}
					if n == 0 {
						return ErrIllegalTransition
					}
					mooringID = &mid
				}
			case spatialInventory:
				// Resolve the unit to occupy. A waitlisted inventory application carries NO chosen
				// unit (none was open at submit): assign the first open unit here; none open →
				// ErrInvalidPlacement (422). An application that picked a unit at submit keeps it.
				targetUnit := app.InventoryUnitID
				if app.InventoryUnitID.Valid {
					// The unit chosen at submit may have been retired, or unlinked from the type,
					// since then. Check again that the type still sells it.
					sold, e := q.UnitSoldByType(ctx, gen.UnitSoldByTypeParams{
						PermitTypeID: app.PermitTypeID, UnitID: uuid.UUID(app.InventoryUnitID.Bytes),
					})
					if e != nil {
						return e
					}
					if !sold {
						return ErrUnitNotSold
					}
				} else {
					next, e := q.NextAvailableUnit(ctx, app.PermitTypeID)
					if errors.Is(e, pgx.ErrNoRows) {
						return ErrInvalidPlacement{Reasons: []string{"no_available_spot"}}
					} else if e != nil {
						return e
					}
					unitID = &next
					targetUnit = pgUUID(&next)
				}
				// Double-grant guard: re-check the resolved unit INSIDE this tx. Two pending
				// applications for the last room of one unit → the first grant wins; the second
				// 409s. The trigger permits_unit_capacity is the backstop for a race.
				full, e := q.UnitIsFull(ctx, uuid.UUID(targetUnit.Bytes))
				if e != nil {
					return e
				}
				if full {
					return ErrSpotUnavailable
				}
			case spatialNone, spatialArea:
				// No spatial target; just the permit instance below.
			}

			// Conditional grant gate: a permit may only be granted to a holder whose REQUIRED
			// applicant profile is complete — unless the HM explicitly grants conditionally
			// (opts.Conditional), which marks the permit conditional (it auto-clears when the
			// holder later completes their profile, via profile.SaveProfile). A non-conditional
			// grant on an incomplete profile is refused. Complete profile → never conditional
			// (a stray opts.Conditional=true is ignored). Read via the shared tx-scoped queries.
			pschema, e := loadProfileSchema(ctx, q)
			if e != nil {
				return e
			}
			holderIdentity, e := holderIdentityID(ctx, q, app.UserID)
			if e != nil {
				return e
			}
			pvalues, e := loadProfileValues(ctx, q, holderIdentity)
			if e != nil {
				return e
			}
			// The applicant's permit-type fields drive the approve-gate (required_to_approve
			// fields/documents) + which documents to finalize at grant.
			permitFields, e := q.ListFieldsForPermitType(ctx, app.PermitTypeID)
			if e != nil {
				return e
			}
			conditional := false
			// Grant is refused unless the holder's submit-required profile is complete AND every
			// required-to-approve field (permit-type applicant fields + profile, documents
			// included) is satisfied — unless the HM grants conditionally (→ a conditional permit
			// that auto-clears when the data is later completed).
			if !profile.ProfileComplete(pschema, pvalues) ||
				!approveRequirementsMet(permitFields, decodeFieldValues(app.FieldValues), pschema, pvalues) {
				wantConditional := opts != nil && opts.Conditional
				if !wantConditional {
					return ErrProfileIncomplete
				}
				conditional = true
			}

			// HM-assigned fields: the harbormaster fills these at grant (the applicant never
			// provided them). Validate the supplied values against the type's hm_assigned subset
			// (required missing/invalid → 400) and merge them onto the application's stored
			// field_values so applicant + HM values both land on the granted permit.
			var hmInput map[string]any
			if opts != nil {
				hmInput = opts.FieldValues
			}
			hmDefs, e := s.hmAssignedDefs(ctx, q, app.PermitTypeID)
			if e != nil {
				return e
			}
			if e := fields.ValidateFieldValues(hmDefs, hmInput); e != nil {
				var verr *fields.ValidationError
				if errors.As(e, &verr) {
					return badField("hm."+verr.FieldID, verr.Message)
				}
				return badField("fieldValues", e.Error())
			}
			mergedFieldValues, e := mergeHMFieldValues(app.FieldValues, hmDefs, hmInput)
			if e != nil {
				return e
			}

			permitID, issuedAt, e := s.grantPermit(ctx, q, tenantID, app, gi.BillingPeriod, gi.ExpirationMode, int(gi.ExpirationIntervalMonths), permit, mooringID, unitID, conditional, mergedFieldValues, gi.StandardConditions, specialConditions)
			if e != nil {
				return e
			}
			if mooringID != nil {
				sourceKind := "grant"
				if opts != nil && opts.counterIssue {
					sourceKind = "counter_issue"
				} else if app.Status == StatusOffered {
					sourceKind = "offer_accept"
				}
				if e := recordMooringTenureGrant(ctx, q, tenantID, *mooringID, app.UserID, permitID, &appID, app.VesselID, issuedAt, issuedAt, sourceKind, admin); e != nil {
					return e
				}
			}
			grantedPermitID = permitID
			grantedConds = permitConditions{Standard: strings.TrimSpace(gi.StandardConditions), Special: specialConditions}
			grantDetail = map[string]any{"conditional": conditional}

			// Finalize (lock from deletion) every document this now-granted application relied on —
			// its permit-type document fields + the holder's profile document fields. Once part of
			// an approved record the owner can no longer remove them.
			if docIDs := collectGrantDocumentIDs(permitFields, decodeFieldValues(app.FieldValues), pschema, pvalues); len(docIDs) > 0 {
				if e := q.FinalizeDocuments(ctx, docIDs); e != nil {
					return e
				}
			}

			// Raise the permit-fee charge (offline; status 'owed') for this grant and wrap
			// it in a fresh system invoice (one lifecycle event → one invoice → one email
			// post-commit). Skip entirely when the type is free ($0). The charge references
			// the new permit; application_id is left null.
			// A per-foot type prices off the LOA snapshotted onto the application at
			// submit; a flat type ignores it. The description spells the arithmetic out
			// so the invoice line is self-explaining to boater and auditor alike.
			feeCents := billing.PermitFeeCents(gi.PricingMode, int(gi.PriceCents), loaFtOrZero(app.VesselLoaFt), int(gi.MinimumChargeCents))
			if feeCents > 0 {
				desc := permitChargeDescription(gi.Name, gi.PricingMode, int(gi.PriceCents), app.VesselLoaFt)
				chargeID, e := q.CreateCharge(ctx, gen.CreateChargeParams{
					TenantID:     tenantID,
					HolderUserID: app.UserID,
					Kind:         "permit_fee",
					PermitID:     pgUUID(&permitID),
					Description:  desc,
					AmountCents:  int32(feeCents),
					GlCode:       gi.GlCode,
				})
				if e != nil {
					return e
				}
				if grantInvoiceID, e = invoiceForCharge(ctx, q, tenantID, app.UserID, chargeID, desc); e != nil {
					return e
				}
			}
		}

		if e := q.SetApplicationStatus(ctx, gen.SetApplicationStatusParams{ID: appID, Status: to}); e != nil {
			return e
		}
		from := app.Status
		return recordAppEvent(ctx, q, tenantID, gen.InsertApplicationEventParams{
			TenantID: tenantID, ApplicationID: appID, FromStatus: &from, ToStatus: to,
			ActorUserID: pgUUID(&admin), ActorKind: actorKind, Note: note,
		}, grantDetail)
	})
	if err != nil {
		return checkoutTransitionError(err)
	}
	sendStatus := opts == nil || !opts.SkipStatusEmail
	sendInvoice := opts == nil || !opts.SkipInvoiceEmail
	if to == StatusGranted {
		// One email for the grant and its fee (best-effort).
		s.sendGrantEmails(ctx, tenantID, toEmail, typeName, base, grantedPermitID, grantInvoiceID, grantedConds, emailMeta{ApplicationID: &appID}, sendStatus, sendInvoice)
	} else {
		if sendStatus {
			s.sendStatus(ctx, tenantID, toEmail, to, typeName, base, grantedPermitID, emailMeta{ApplicationID: &appID})
		}
		if grantInvoiceID != uuid.Nil && sendInvoice {
			_ = s.SendInvoiceEmail(ctx, tenantID, grantInvoiceID, base) // best-effort, like the status mail
		}
	}
	if needsNumber {
		// Best-effort, after commit: a boater-driven grant landed without a number; the HM
		// must assign one in Permits to finalize.
		s.notifyAdminsPermitNeedsNumber(ctx, tenantID, holderName, typeName)
	}
	return nil
}

// checkoutTransitionError maps the database's stale-session guard onto the existing
// lifecycle 409. The entire lifecycle transaction has already rolled back at this point.
func checkoutTransitionError(err error) error {
	if pgerr.IsConstraint(err, "charges_no_active_checkout") {
		return ErrIllegalTransition
	}
	return err
}

func ptrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func pgUUID(p *uuid.UUID) pgtype.UUID {
	if p == nil || *p == uuid.Nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *p, Valid: true}
}

func pgUUIDToStr(u pgtype.UUID) *string {
	if !u.Valid {
		return nil
	}
	s := uuid.UUID(u.Bytes).String()
	return &s
}

// reservedMooring reports whether a claim_existing application leaving from `status` actually
// holds a mooring reservation (status='applied_for') that must be released. A waitlisted or
// offered claim never reserved the target (B1 deferred reservation until grant), so releasing
// it would wrongly free a DIFFERENT application's legitimate reservation. Only claim_existing
// applications that passed through the normal (non-waitlist) flow hold a reservation.
func reservedMooring(status, kind string) bool {
	if kind != KindClaimExisting {
		return false
	}
	return status != StatusWaitlisted && status != StatusOffered
}

// pointReserved reports whether a `point` application leaving from `status` created an
// applied_for placeholder mooring at submit (the non-waitlist path) that must now be DELETED
// (it was a placeholder for this app, never an existing mooring to release-to-available — that
// is the claim_existing behavior). A waitlisted/offered point app never reserved a placeholder.
func pointReserved(status, kind string) bool {
	if kind != KindPoint {
		return false
	}
	return status != StatusWaitlisted && status != StatusOffered
}

// waitlistedAtPtr returns the UTC waitlist-entry timestamp when the application is still on the
// waitlist (waitlisted/offered) and waitlisted_at is recorded; missing historical timestamps stay nil.
func waitlistedAtPtr(status string, ts pgtype.Timestamptz) *time.Time {
	if (status != StatusWaitlisted && status != StatusOffered) || !ts.Valid {
		return nil
	}
	v := ts.Time.UTC()
	return &v
}

// derefStr unwraps a nullable string column to "" when absent. The application
// `kind` column became nullable in migration 0025 (generic non-mooring permits
// won't set it), so sqlc now generates *string; mooring applications always set it.
func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
