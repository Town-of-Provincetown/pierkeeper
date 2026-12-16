package vessels

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

type Service struct {
	store      *db.Store
	blob       storage.Store  // where photo bytes live; nil until SetBlob (the photo routes then refuse)
	chatNotify ChatNotifier   // emails a vessel conversation (the owner, the admins); nil = no emails
	chatWG     sync.WaitGroup // the email work started after a commit (see goChat)
}

func NewService(store *db.Store) *Service { return &Service{store: store} }

// SetBlob gives the service the object store for vessel photos (the same Store the
// documents and the raster ingest use). It returns s so it chains in a constructor.
func (s *Service) SetBlob(blob storage.Store) *Service {
	s.blob = blob
	return s
}

var (
	ErrNotOwner          = errors.New("not the owner")
	ErrRemoved           = errors.New("the owner removed this vessel")
	ErrNotFound          = errors.New("vessel not found")
	ErrVesselTypeUnknown = errors.New("vessel type not found")
	ErrInvalidInsurance  = errors.New("insurance policy not found")
	ErrPolicyNotFound    = errors.New("insurance policy not found or archived")
)

// --- DTOs (json tags become the API/handler mapping source) ---

type TypeField struct {
	Key, Label, Type, Show, Requirement string
	RequiredCommercialOnly              bool
	Options                             []string
	Config                              map[string]any
	Position                            int
}

type VesselType struct {
	ID                uuid.UUID
	Name, Slug        string
	InsuranceShow     string
	InsuranceRequired string
	Fields            []TypeField
}

const (
	// RoleManager grants edit and billing authority for a vessel.
	RoleManager = "Manager"
	// RoleAssociate grants read-only visibility for a vessel.
	RoleAssociate = "Associate"
)

type VesselRole struct {
	Role        string
	IdentityID  uuid.UUID
	UserID      *uuid.UUID
	DisplayName *string
	Email       *string
	Verified    bool
}

type Vessel struct {
	ID                uuid.UUID
	VesselTypeID      uuid.UUID
	TypeName          string
	Name              string
	LengthFt          float64
	Commercial        bool
	InsurancePolicyID *uuid.UUID
	FieldValues       map[string]any
	HeroPhotoID       *uuid.UUID // the owner's profile photo
	RemovedAt         *time.Time // set when the owner removed it (harbormaster reads only)
	Roles             []VesselRole
}

type VesselWrite struct {
	VesselTypeID      uuid.UUID
	Name              string
	LengthFt          float64
	Commercial        bool
	InsurancePolicyID *uuid.UUID
	FieldValues       map[string]any
}

type Policy struct {
	ID                        uuid.UUID
	InsuredName, Provider     string
	PolicyNumber              string
	EffectiveDate, ExpiryDate *string // YYYY-MM-DD or nil
	// The certificate the policy was read from (a document the owner holds), nil = none.
	DocumentID *uuid.UUID
	// Liability (protection and indemnity) limit each occurrence; nil = not stated.
	LiabilityLimitCents               *int64
	VesselName, HullID                string
	AgentName, AgentPhone, AgentEmail string
	RemovedAt                         *time.Time
}

// policyFrom builds the DTO from the columns every policy read selects.
func policyFrom(id uuid.UUID, insured, provider, number string, eff, exp pgtype.Date, doc pgtype.UUID, liability *int64, vessel, hull, agentName, agentPhone, agentEmail string, removedAt pgtype.Timestamptz) Policy {
	p := Policy{
		ID: id, InsuredName: insured, Provider: provider, PolicyNumber: number,
		EffectiveDate: fromPgDate(eff), ExpiryDate: fromPgDate(exp),
		LiabilityLimitCents: liability, VesselName: vessel, HullID: hull,
		AgentName: agentName, AgentPhone: agentPhone, AgentEmail: agentEmail,
		RemovedAt: fromPgTime(removedAt),
	}
	if doc.Valid {
		d := uuid.UUID(doc.Bytes)
		p.DocumentID = &d
	}
	return p
}

// --- pgtype helpers (the spatial pkg's pgUUID/pgUUIDToStr are package-private) ---

func toPgUUID(p *uuid.UUID) pgtype.UUID {
	if p == nil || *p == uuid.Nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *p, Valid: true}
}

// pgUUID wraps a (valid) uuid for queries whose param maps to a nullable column (identity_id on
// users, vessels, and insurance_policies).
func pgUUID(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }

func fromPgUUID(u pgtype.UUID) *uuid.UUID {
	if !u.Valid {
		return nil
	}
	id := uuid.UUID(u.Bytes)
	return &id
}

func toPgDate(s *string) pgtype.Date {
	if s == nil || *s == "" {
		return pgtype.Date{}
	}
	t, err := time.Parse("2006-01-02", *s)
	if err != nil {
		return pgtype.Date{}
	}
	return pgtype.Date{Time: t, Valid: true}
}

func fromPgTime(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

func fromPgDate(d pgtype.Date) *string {
	if !d.Valid {
		return nil
	}
	s := d.Time.Format("2006-01-02")
	return &s
}

func decodeFieldValues(b []byte) map[string]any {
	out := map[string]any{}
	if len(b) > 0 {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// --- vessel type reads ---

// ListTypes returns the active vessel types with their field schemas assembled,
// mirroring permits.List. RLS-scoped to the tenant.
func (s *Service) ListTypes(ctx context.Context, tid uuid.UUID) ([]VesselType, error) {
	var out []VesselType
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListActiveVesselTypes(ctx)
		if e != nil {
			return e
		}
		fieldRows, e := q.ListVesselTypeFields(ctx)
		if e != nil {
			return e
		}
		byType := map[uuid.UUID][]TypeField{}
		for _, f := range fieldRows {
			byType[f.VesselTypeID] = append(byType[f.VesselTypeID], TypeField{
				Key: f.FieldKey, Label: f.Label, Type: f.FieldType,
				Show: f.Show, Requirement: f.Requirement, RequiredCommercialOnly: f.RequiredCommercialOnly,
				Options: fields.DecodeOptions(f.Options), Config: decodeConfig(f.Config), Position: int(f.Position),
			})
		}
		for _, r := range rows {
			vt := VesselType{
				ID: r.ID, Name: r.Name, Slug: r.Slug,
				InsuranceShow: r.InsuranceShow, InsuranceRequired: r.InsuranceRequired,
				Fields: byType[r.ID],
			}
			if vt.Fields == nil {
				vt.Fields = []TypeField{}
			}
			out = append(out, vt)
		}
		return nil
	})
	return out, err
}

// typeSchemaForVessel loads ONE vessel type (including inactive — so a deactivated
// type can still be edited) plus its field schema, returning the []SchemaField for
// validation and the type's insurance settings. ErrVesselTypeUnknown if missing.
func (s *Service) typeSchemaForVessel(ctx context.Context, q *gen.Queries, vesselTypeID uuid.UUID) ([]SchemaField, VesselType, error) {
	t, err := q.GetVesselType(ctx, vesselTypeID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, VesselType{}, ErrVesselTypeUnknown
		}
		return nil, VesselType{}, err
	}
	fieldRows, err := q.ListFieldsForVesselType(ctx, vesselTypeID)
	if err != nil {
		return nil, VesselType{}, err
	}
	schema := make([]SchemaField, 0, len(fieldRows))
	for _, f := range fieldRows {
		schema = append(schema, SchemaField{
			Key: f.FieldKey, Type: f.FieldType, Show: f.Show,
			Requirement: f.Requirement, RequiredCommercialOnly: f.RequiredCommercialOnly,
			Options: fields.DecodeOptions(f.Options),
		})
	}
	vt := VesselType{
		ID: t.ID, Name: t.Name, Slug: t.Slug,
		InsuranceShow: t.InsuranceShow, InsuranceRequired: t.InsuranceRequired,
	}
	return schema, vt, nil
}

// --- vessel CRUD (global, identity-owned) ---

func managerRoles(identityID, userID *uuid.UUID, displayName *string, email string) []VesselRole {
	if identityID == nil || *identityID == uuid.Nil {
		return []VesselRole{}
	}
	var emailPtr *string
	if email != "" {
		e := email
		emailPtr = &e
	}
	return []VesselRole{{
		Role:        RoleManager,
		IdentityID:  *identityID,
		UserID:      userID,
		DisplayName: displayName,
		Email:       emailPtr,
		Verified:    true,
	}}
}

// ListMine returns the identity's vessels (global; the denormalized type name needs no tenant
// context). Reads on the plain pool — vessels carry no RLS.
func (s *Service) ListMine(ctx context.Context, identityID uuid.UUID) ([]Vessel, error) {
	rows, err := s.store.Queries().ListVesselsByIdentity(ctx, pgUUID(identityID))
	if err != nil {
		return nil, err
	}
	out := make([]Vessel, 0, len(rows))
	for _, r := range rows {
		id := fromPgUUID(r.IdentityID)
		out = append(out, Vessel{
			ID: r.ID, VesselTypeID: r.VesselTypeID, TypeName: r.TypeName,
			Name: r.Name, LengthFt: r.LengthFt, Commercial: r.Commercial,
			InsurancePolicyID: fromPgUUID(r.InsurancePolicyID),
			FieldValues:       decodeFieldValues(r.FieldValues),
			HeroPhotoID:       fromPgUUID(r.HeroPhotoID), RemovedAt: fromPgTime(r.RemovedAt),
			Roles: managerRoles(id, nil, r.OwnerName, r.OwnerEmail),
		})
	}
	return out, nil
}

// TenantVessel is a vessel with its owner, for the HM all-vessels table and the vessel page.
type TenantVessel struct {
	ID                uuid.UUID
	IdentityID        *uuid.UUID
	OwnerEmail        string
	OwnerPhone        string
	OwnerName         *string
	OwnerMemberID     *uuid.UUID // the owner's record at this municipality, nil until one exists
	VesselTypeID      uuid.UUID
	TypeName          string
	Name              string
	LengthFt          float64
	Commercial        bool
	InsurancePolicyID *uuid.UUID
	FieldValues       map[string]any
	HeroPhotoID       *uuid.UUID
	RemovedAt         *time.Time
	Roles             []VesselRole
}

// ListForTenant lists the vessels USED at this tenant (referenced by an application/permit
// here) — the usage-link HM view. Runs inside WithTenantTx so RLS on permit_applications/permits
// roots the visibility; a vessel from another municipality's catalog is invisible unless used here.
func (s *Service) ListForTenant(ctx context.Context, tid uuid.UUID) ([]TenantVessel, error) {
	var out []TenantVessel
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListVesselsUsedAtTenant(ctx)
		if e != nil {
			return e
		}
		for _, r := range rows {
			id := fromPgUUID(r.IdentityID)
			memberID := fromPgUUID(r.OwnerMemberID)
			out = append(out, TenantVessel{
				ID: r.ID, IdentityID: id, OwnerEmail: r.OwnerEmail, OwnerName: r.OwnerName,
				OwnerMemberID: memberID,
				VesselTypeID:  r.VesselTypeID, TypeName: r.TypeName, Name: r.Name,
				LengthFt: r.LengthFt, Commercial: r.Commercial,
				InsurancePolicyID: fromPgUUID(r.InsurancePolicyID),
				FieldValues:       decodeFieldValues(r.FieldValues),
				HeroPhotoID:       fromPgUUID(r.HeroPhotoID), RemovedAt: fromPgTime(r.RemovedAt),
				Roles: managerRoles(id, memberID, r.OwnerName, r.OwnerEmail),
			})
		}
		return nil
	})
	return out, err
}

// tenantVesselFromRow maps the single-vessel harbormaster read.
func tenantVesselFromRow(r gen.GetVesselForTenantRow) TenantVessel {
	id := fromPgUUID(r.IdentityID)
	memberID := fromPgUUID(r.OwnerMemberID)
	return TenantVessel{
		ID: r.ID, IdentityID: id, OwnerEmail: r.OwnerEmail, OwnerPhone: r.OwnerPhone, OwnerName: r.OwnerName,
		OwnerMemberID: memberID,
		VesselTypeID:  r.VesselTypeID, TypeName: r.TypeName, Name: r.Name,
		LengthFt: r.LengthFt, Commercial: r.Commercial,
		InsurancePolicyID: fromPgUUID(r.InsurancePolicyID),
		FieldValues:       decodeFieldValues(r.FieldValues),
		HeroPhotoID:       fromPgUUID(r.HeroPhotoID), RemovedAt: fromPgTime(r.RemovedAt),
		Roles: managerRoles(id, memberID, r.OwnerName, r.OwnerEmail),
	}
}

// GetForTenant is the harbormaster's single-vessel read, through the usage-link. Not used
// here → ErrNotFound (a 404, never a 403: another municipality's vessels do not exist here).
// A removed vessel is still read (RemovedAt set).
func (s *Service) GetForTenant(ctx context.Context, tid, id uuid.UUID) (TenantVessel, error) {
	var out TenantVessel
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		v, e := s.tenantVessel(ctx, q, id)
		out = v
		return e
	})
	return out, err
}

// tenantVessel is the usage-link gate inside a tenant tx: not used here → ErrNotFound.
func (s *Service) tenantVessel(ctx context.Context, q *gen.Queries, vesselID uuid.UUID) (TenantVessel, error) {
	used, err := q.VesselUsedAtTenant(ctx, pgUUID(vesselID))
	if err != nil {
		return TenantVessel{}, err
	}
	if !used {
		return TenantVessel{}, ErrNotFound
	}
	r, err := q.GetVesselForTenant(ctx, vesselID)
	if errors.Is(err, pgx.ErrNoRows) {
		return TenantVessel{}, ErrNotFound
	}
	if err != nil {
		return TenantVessel{}, err
	}
	return tenantVesselFromRow(r), nil
}

// ListForUser lists one person's vessels for the HM — scoped to vessels USED at this tenant
// (the usage root) AND owned by identityID. The route guards admin.
func (s *Service) ListForUser(ctx context.Context, tid, identityID uuid.UUID) ([]Vessel, error) {
	var out []Vessel
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListVesselsUsedAtTenantForIdentity(ctx, pgUUID(identityID))
		if e != nil {
			return e
		}
		for _, r := range rows {
			id := fromPgUUID(r.IdentityID)
			memberID := fromPgUUID(r.OwnerMemberID)
			out = append(out, Vessel{
				ID: r.ID, VesselTypeID: r.VesselTypeID, TypeName: r.TypeName,
				Name: r.Name, LengthFt: r.LengthFt, Commercial: r.Commercial,
				InsurancePolicyID: fromPgUUID(r.InsurancePolicyID),
				FieldValues:       decodeFieldValues(r.FieldValues),
				HeroPhotoID:       fromPgUUID(r.HeroPhotoID), RemovedAt: fromPgTime(r.RemovedAt),
				Roles: managerRoles(id, memberID, r.OwnerName, r.OwnerEmail),
			})
		}
		return nil
	})
	return out, err
}

// Get reads one of the identity's vessels. A different owner → ErrNotOwner (403; "unknown"
// and "someone else's" are the same answer, so ids never leak). A vessel the owner removed →
// ErrRemoved (404). Delete and the photo routes go through Get first.
func (s *Service) Get(ctx context.Context, identityID, id uuid.UUID) (Vessel, error) {
	r, err := s.store.Queries().GetVessel(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Vessel{}, ErrNotOwner
	}
	if err != nil {
		return Vessel{}, err
	}
	if !r.IdentityID.Valid || uuid.UUID(r.IdentityID.Bytes) != identityID {
		return Vessel{}, ErrNotOwner
	}
	if r.RemovedAt.Valid {
		return Vessel{}, ErrRemoved
	}
	ownerID := fromPgUUID(r.IdentityID)
	return Vessel{
		ID: r.ID, VesselTypeID: r.VesselTypeID, TypeName: r.VesselTypeName,
		Name: r.Name, LengthFt: r.LengthFt, Commercial: r.Commercial,
		InsurancePolicyID: fromPgUUID(r.InsurancePolicyID),
		FieldValues:       decodeFieldValues(r.FieldValues),
		HeroPhotoID:       fromPgUUID(r.HeroPhotoID),
		Roles:             managerRoles(ownerID, nil, r.OwnerName, r.OwnerEmail),
	}, nil
}

// validateWrite loads the (RLS-scoped) type schema fresh under the origin tenant, runs
// ValidateVessel, and (when a policy is linked) asserts the policy belongs to the identity.
// Returns the marshaled field values + the resolved type name/slug to denormalize onto the vessel.
func validateWrite(ctx context.Context, q *gen.Queries, svc *Service, identityID uuid.UUID, in VesselWrite) ([]byte, VesselType, error) {
	schema, vt, err := svc.typeSchemaForVessel(ctx, q, in.VesselTypeID)
	if err != nil {
		return nil, VesselType{}, err
	}
	if identityID == uuid.Nil {
		if in.InsurancePolicyID != nil {
			return nil, VesselType{}, &ValidationError{Field: "insurance", Message: "An owner is needed before you can link insurance."}
		}
		vt.InsuranceShow = "never"
		for i := range schema {
			if schema[i].Type == "document" {
				if len(fields.DocumentIDs(in.FieldValues[schema[i].Key])) > 0 {
					return nil, VesselType{}, &ValidationError{Field: "field." + schema[i].Key, Message: "An owner is needed before you can link documents."}
				}
				schema[i].Show = "never"
			}
		}
	}
	var polStr *string
	if in.InsurancePolicyID != nil {
		s := in.InsurancePolicyID.String()
		polStr = &s
	}
	if err := ValidateVessel(schema, VesselInput{
		LengthFt: in.LengthFt, Commercial: in.Commercial, InsurancePolicyID: polStr,
		FieldValues: in.FieldValues, InsuranceShow: vt.InsuranceShow, InsuranceRequired: vt.InsuranceRequired,
	}); err != nil {
		return nil, VesselType{}, err
	}
	if in.InsurancePolicyID != nil {
		pol, e := q.GetInsurancePolicy(ctx, *in.InsurancePolicyID)
		if e != nil {
			if errors.Is(e, pgx.ErrNoRows) {
				return nil, VesselType{}, ErrInvalidInsurance
			}
			return nil, VesselType{}, e
		}
		if !pol.IdentityID.Valid || uuid.UUID(pol.IdentityID.Bytes) != identityID || pol.RemovedAt.Valid {
			return nil, VesselType{}, ErrInvalidInsurance
		}
	}
	// A vessel can make its document references visible to staff. Never accept another
	// identity's document, including on the owner's existing create/update routes.
	for _, f := range schema {
		if f.Type != "document" {
			continue
		}
		for _, ref := range fields.DocumentIDs(in.FieldValues[f.Key]) {
			id, err := uuid.Parse(ref)
			if err != nil {
				return nil, VesselType{}, &ValidationError{Field: "field." + f.Key, Message: "Choose a document belonging to the vessel owner."}
			}
			doc, err := q.GetDocument(ctx, id)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, VesselType{}, &ValidationError{Field: "field." + f.Key, Message: "Choose a document belonging to the vessel owner."}
			}
			if err != nil {
				return nil, VesselType{}, err
			}
			if doc.IdentityID != identityID || doc.RemovedAt.Valid {
				return nil, VesselType{}, &ValidationError{Field: "field." + f.Key, Message: "Choose a document belonging to the vessel owner."}
			}
		}
	}
	fv, err := fields.MarshalFieldValues(in.FieldValues)
	return fv, vt, err
}

// Create validates against the CURRENT tenant's catalog (the origin for a new vessel) and inserts
// the global, identity-owned vessel — snapshotting the type name/slug for cross-municipality display.
func (s *Service) Create(ctx context.Context, identityID, originTenant uuid.UUID, in VesselWrite) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.store.WithTenantTx(ctx, originTenant, func(q *gen.Queries) error {
		var e error
		id, e = s.createTx(ctx, q, identityID, originTenant, in)
		return e
	})
	return id, err
}

// createTx is the shared creation path. The caller supplies an already authorized owner.
func (s *Service) createTx(ctx context.Context, q *gen.Queries, identityID, originTenant uuid.UUID, in VesselWrite) (uuid.UUID, error) {
	fv, vt, err := validateWrite(ctx, q, s, identityID, in)
	if err != nil {
		return uuid.Nil, err
	}
	owner := pgUUID(identityID)
	if identityID == uuid.Nil {
		owner.Valid = false
	}
	return q.CreateVessel(ctx, gen.CreateVesselParams{
		IdentityID: owner, OriginTenantID: originTenant, VesselTypeID: in.VesselTypeID,
		VesselTypeName: vt.Name, VesselTypeSlug: vt.Slug,
		Name: in.Name, LengthFt: in.LengthFt, Commercial: in.Commercial,
		InsurancePolicyID: toPgUUID(in.InsurancePolicyID), FieldValues: fv,
	})
}

// Update validates the identity's vessel against its ORIGIN tenant's catalog (resolved from the
// vessel's origin_tenant_id, so a boater can edit it while visiting a different municipality).
func (s *Service) Update(ctx context.Context, identityID, id uuid.UUID, in VesselWrite) error {
	// Resolve the vessel + its origin tenant (global read, ownership-checked).
	v, err := s.store.Queries().GetVessel(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotOwner
		}
		return err
	}
	if !v.IdentityID.Valid || uuid.UUID(v.IdentityID.Bytes) != identityID {
		return ErrNotOwner
	}
	if v.RemovedAt.Valid {
		return ErrRemoved
	}
	return s.store.WithTenantTx(ctx, v.OriginTenantID, func(q *gen.Queries) error {
		fv, vt, e := validateWrite(ctx, q, s, identityID, in)
		if e != nil {
			return e
		}
		return q.UpdateVessel(ctx, gen.UpdateVesselParams{
			VesselTypeID: in.VesselTypeID, VesselTypeName: vt.Name, VesselTypeSlug: vt.Slug,
			Name: in.Name, LengthFt: in.LengthFt, Commercial: in.Commercial,
			InsurancePolicyID: toPgUUID(in.InsurancePolicyID), FieldValues: fv,
			ID: id, IdentityID: pgUUID(identityID),
		})
	})
}

// Delete is a soft remove: the vessel leaves the owner's account; every harbormaster read
// still shows it with RemovedAt. 0 rows (already removed) → ErrRemoved.
func (s *Service) Delete(ctx context.Context, identityID, id uuid.UUID) error {
	n, err := s.store.Queries().RemoveVessel(ctx, gen.RemoveVesselParams{ID: id, IdentityID: pgUUID(identityID)})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrRemoved
	}
	return nil
}

// --- insurance policy CRUD (global, identity-owned) ---

// ListPoliciesForUser lists one person's insurance policies for the HM — scoped to policies
// linked to a vessel USED at this tenant (the usage root). The route guards admin.
func (s *Service) ListPoliciesForUser(ctx context.Context, tid, identityID uuid.UUID) ([]Policy, error) {
	var out []Policy
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListInsuranceUsedAtTenantForIdentity(ctx, pgUUID(identityID))
		if e != nil {
			return e
		}
		for _, r := range rows {
			out = append(out, policyFrom(r.ID, r.InsuredName, r.Provider, r.PolicyNumber, r.EffectiveDate, r.ExpiryDate, r.DocumentID, r.LiabilityLimitCents, r.VesselName, r.HullID, r.AgentName, r.AgentPhone, r.AgentEmail, r.RemovedAt))
		}
		return nil
	})
	return out, err
}

// ListPolicies returns the identity's active insurance policies (global, self-service).
func (s *Service) ListPolicies(ctx context.Context, identityID uuid.UUID) ([]Policy, error) {
	rows, err := s.store.Queries().ListInsuranceByIdentity(ctx, pgUUID(identityID))
	if err != nil {
		return nil, err
	}
	out := make([]Policy, 0, len(rows))
	for _, r := range rows {
		out = append(out, policyFrom(r.ID, r.InsuredName, r.Provider, r.PolicyNumber, r.EffectiveDate, r.ExpiryDate, r.DocumentID, r.LiabilityLimitCents, r.VesselName, r.HullID, r.AgentName, r.AgentPhone, r.AgentEmail, r.RemovedAt))
	}
	return out, nil
}

// ListArchivedPolicies returns the identity's soft-deleted insurance policies, newest removed first.
func (s *Service) ListArchivedPolicies(ctx context.Context, identityID uuid.UUID) ([]Policy, error) {
	rows, err := s.store.Queries().ListArchivedInsuranceByIdentity(ctx, pgUUID(identityID))
	if err != nil {
		return nil, err
	}
	out := make([]Policy, 0, len(rows))
	for _, r := range rows {
		out = append(out, policyFrom(r.ID, r.InsuredName, r.Provider, r.PolicyNumber, r.EffectiveDate, r.ExpiryDate, r.DocumentID, r.LiabilityLimitCents, r.VesselName, r.HullID, r.AgentName, r.AgentPhone, r.AgentEmail, r.RemovedAt))
	}
	return out, nil
}

func (s *Service) CreatePolicy(ctx context.Context, identityID uuid.UUID, in Policy) (uuid.UUID, error) {
	return s.store.Queries().CreateInsurancePolicy(ctx, gen.CreateInsurancePolicyParams{
		IdentityID: pgUUID(identityID), InsuredName: in.InsuredName,
		Provider: in.Provider, PolicyNumber: in.PolicyNumber,
		EffectiveDate: toPgDate(in.EffectiveDate), ExpiryDate: toPgDate(in.ExpiryDate),
		DocumentID: toPgUUID(in.DocumentID), LiabilityLimitCents: in.LiabilityLimitCents,
		VesselName: in.VesselName, HullID: in.HullID,
		AgentName: in.AgentName, AgentPhone: in.AgentPhone, AgentEmail: in.AgentEmail,
	})
}

func (s *Service) UpdatePolicy(ctx context.Context, identityID, id uuid.UUID, in Policy) error {
	cur, err := s.store.Queries().GetInsurancePolicy(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPolicyNotFound
	}
	if err != nil {
		return err
	}
	if !cur.IdentityID.Valid || uuid.UUID(cur.IdentityID.Bytes) != identityID {
		return ErrNotOwner
	}
	if cur.RemovedAt.Valid {
		return ErrPolicyNotFound
	}
	n, err := s.store.Queries().UpdateInsurancePolicy(ctx, gen.UpdateInsurancePolicyParams{
		InsuredName: in.InsuredName, Provider: in.Provider, PolicyNumber: in.PolicyNumber,
		EffectiveDate: toPgDate(in.EffectiveDate), ExpiryDate: toPgDate(in.ExpiryDate),
		DocumentID: toPgUUID(in.DocumentID), LiabilityLimitCents: in.LiabilityLimitCents,
		VesselName: in.VesselName, HullID: in.HullID,
		AgentName: in.AgentName, AgentPhone: in.AgentPhone, AgentEmail: in.AgentEmail,
		ID: id, IdentityID: pgUUID(identityID),
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrPolicyNotFound
	}
	return nil
}

// DeletePolicy soft-deletes an active policy owned by identityID.
func (s *Service) DeletePolicy(ctx context.Context, identityID, id uuid.UUID) error {
	cur, err := s.store.Queries().GetInsurancePolicy(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPolicyNotFound
	}
	if err != nil {
		return err
	}
	if !cur.IdentityID.Valid || uuid.UUID(cur.IdentityID.Bytes) != identityID {
		return ErrNotOwner
	}
	if cur.RemovedAt.Valid {
		return ErrPolicyNotFound
	}
	n, err := s.store.Queries().DeleteInsurancePolicy(ctx, gen.DeleteInsurancePolicyParams{ID: id, IdentityID: pgUUID(identityID)})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrPolicyNotFound
	}
	return nil
}

// RestorePolicy restores an archived policy owned by identityID.
func (s *Service) RestorePolicy(ctx context.Context, identityID, id uuid.UUID) (Policy, error) {
	cur, err := s.store.Queries().GetInsurancePolicy(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Policy{}, ErrPolicyNotFound
	}
	if err != nil {
		return Policy{}, err
	}
	if !cur.IdentityID.Valid || uuid.UUID(cur.IdentityID.Bytes) != identityID {
		return Policy{}, ErrNotOwner
	}
	if !cur.RemovedAt.Valid {
		return Policy{}, ErrPolicyNotFound
	}
	r, err := s.store.Queries().RestoreInsurancePolicy(ctx, gen.RestoreInsurancePolicyParams{ID: id, IdentityID: pgUUID(identityID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Policy{}, ErrPolicyNotFound
	}
	if err != nil {
		return Policy{}, err
	}
	return policyFrom(r.ID, r.InsuredName, r.Provider, r.PolicyNumber, r.EffectiveDate, r.ExpiryDate, r.DocumentID, r.LiabilityLimitCents, r.VesselName, r.HullID, r.AgentName, r.AgentPhone, r.AgentEmail, r.RemovedAt), nil
}

// PolicyByID reads one insurance policy by id (global). nil, nil when there is none. The
// caller holds a vessel that links it, which is the authorization.
func (s *Service) PolicyByID(ctx context.Context, id uuid.UUID) (*Policy, error) {
	r, err := s.store.Queries().GetInsurancePolicy(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p := policyFrom(r.ID, r.InsuredName, r.Provider, r.PolicyNumber, r.EffectiveDate, r.ExpiryDate, r.DocumentID, r.LiabilityLimitCents, r.VesselName, r.HullID, r.AgentName, r.AgentPhone, r.AgentEmail, r.RemovedAt)
	return &p, nil
}
