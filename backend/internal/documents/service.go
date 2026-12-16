// Package documents manages uploaded files (driver's license, insurance, boat photo, …) referenced
// by `document` custom fields. Documents are GLOBAL + identity-owned (non-RLS, like vessels) —
// uploaded once, reused at every municipality the owner applies to. Bytes live in object storage
// (storage.Store); only metadata lives in the DB. A document is finalized (locked from deletion)
// once it becomes part of an approved permit's record (set at grant by the applications service).
package documents

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

// MaxUploadBytes caps a single uploaded document (25 MB) — documents are licenses/photos/PDFs, not
// the multi-hundred-MB rasters the ingest path handles.
const MaxUploadBytes int64 = 25 << 20

// allowedContentTypes is the baseline upload allowlist (PDFs + common images). Per-field
// acceptedTypes narrow this further where the document is attached to a field.
var allowedContentTypes = map[string]bool{
	"application/pdf": true,
	"image/jpeg":      true,
	"image/png":       true,
	"image/heic":      true,
	"image/webp":      true,
}

var (
	ErrTooLarge        = errors.New("document too large")
	ErrUnsupported     = errors.New("unsupported document type")
	ErrNotFound        = errors.New("document not found")
	ErrSubjectNotFound = errors.New("record not found in this town")
	ErrNotOwner        = errors.New("not the document owner")
	ErrFinalized       = errors.New("document is part of an approved permit and can't be deleted")
	ErrUploadFailed    = errors.New("upload failed")
)

// Document is the read DTO for an uploaded document (metadata only; bytes are fetched separately).
type Document struct {
	ID               uuid.UUID  `json:"id"`
	IdentityID       uuid.UUID  `json:"-"`
	TenantID         *uuid.UUID `json:"-"`
	StorageKey       string     `json:"-"`
	OriginalFilename string     `json:"originalFilename"`
	ContentType      string     `json:"contentType"`
	SizeBytes        int64      `json:"sizeBytes"`
	ExpiryDate       *string    `json:"expiryDate"`
	FinalizedAt      *time.Time `json:"finalizedAt"`
	CreatedAt        time.Time  `json:"createdAt"`
	RemovedAt        *time.Time `json:"removedAt"`
}

type Service struct {
	store *db.Store
	blob  storage.Store
}

func NewService(store *db.Store, blob storage.Store) *Service {
	return &Service{store: store, blob: blob}
}

// Upload streams a file to object storage and records a documents row owned by identityID. tenantID
// is set only for documents attached to a tenant-scoped permit application (nil → global). It
// enforces the size cap + baseline content-type allowlist. expiryDate is an optional YYYY-MM-DD.
func (s *Service) Upload(ctx context.Context, identityID uuid.UUID, tenantID *uuid.UUID, filename, contentType string, size int64, expiryDate string, r io.Reader) (Document, error) {
	if size > MaxUploadBytes {
		return Document{}, ErrTooLarge
	}
	contentType = strings.TrimSpace(strings.ToLower(contentType))
	if i := strings.IndexByte(contentType, ';'); i >= 0 { // strip "; charset=…"
		contentType = strings.TrimSpace(contentType[:i])
	}
	if !allowedContentTypes[contentType] {
		return Document{}, ErrUnsupported
	}
	key := "documents/" + identityID.String() + "/" + uuid.NewString()
	// Stream to storage. size may be -1 (unknown, chunked) → the Store handles it.
	if err := s.blob.Put(ctx, key, io.LimitReader(r, MaxUploadBytes+1), size); err != nil {
		return Document{}, fmt.Errorf("%w: %v", ErrUploadFailed, err)
	}
	var doc gen.Document
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		row, e := q.InsertDocument(ctx, gen.InsertDocumentParams{
			IdentityID: identityID, StorageKey: key, OriginalFilename: filename,
			ContentType: contentType, SizeBytes: size, TenantID: pgUUID(tenantID), ExpiryDate: pgDate(expiryDate),
		})
		doc = row
		return e
	})
	if err != nil {
		_ = s.blob.Delete(ctx, key) // best-effort: don't leak the object if the row failed
		return Document{}, err
	}
	return toDocument(doc), nil
}

// Open returns a document's metadata + an open reader for its bytes (the caller closes it).
// Authorization (owner or HM-with-access) is the handler's job — this is the raw read.
func (s *Service) Open(ctx context.Context, id uuid.UUID) (Document, io.ReadCloser, error) {
	doc, err := s.store.Queries().GetDocument(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, nil, ErrNotFound
	} else if err != nil {
		return Document{}, nil, err
	}
	rc, err := s.blob.Get(ctx, doc.StorageKey)
	if err != nil {
		return Document{}, nil, fmt.Errorf("read object: %w", err)
	}
	return toDocument(doc), rc, nil
}

// Meta returns just a document's metadata + its owner (for authorization decisions).
func (s *Service) Meta(ctx context.Context, id uuid.UUID) (Document, error) {
	doc, err := s.store.Queries().GetDocument(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, ErrNotFound
	} else if err != nil {
		return Document{}, err
	}
	return toDocument(doc), nil
}

// ReferencedInTenant reports whether the document is a value in any of the tenant's applications' or
// permits' field_values, insurance policies on used vessels, used vessels' field_values, or town
// members' profile_values — the usage-link that authorizes an HM to view an applicant's document
// (the HM is not the owner). RLS-scoped, so it can't see another municipality's references.
func (s *Service) ReferencedInTenant(ctx context.Context, tenantID, id uuid.UUID) (bool, error) {
	var referenced bool
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		ok, e := q.DocumentReferencedInTenant(ctx, id)
		referenced = ok
		return e
	})
	return referenced, err
}

// HasAccessInTenant reports whether a tenant admin at tenantID may inspect doc (either it was
// uploaded for a member of tenantID via staff upload, or it is referenced in tenantID).
// Runs inside WithTenantTx with forced RLS so foreign tenants never match.
func (s *Service) HasAccessInTenant(ctx context.Context, tenantID uuid.UUID, doc Document) (bool, error) {
	var allowed bool
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		if doc.TenantID != nil && *doc.TenantID == tenantID {
			m, e := q.GetMembership(ctx, gen.GetMembershipParams{
				IdentityID: doc.IdentityID,
				TenantID:   tenantID,
			})
			if e == nil && m.Status == "active" {
				allowed = true
				return nil
			}
			if e != nil && !errors.Is(e, pgx.ErrNoRows) {
				return e
			}
		}
		ref, e := q.DocumentReferencedInTenant(ctx, doc.ID)
		if e != nil {
			return e
		}
		allowed = ref
		return nil
	})
	return allowed, err
}

// EvidenceSource identifies an authorized record that references a document.
type EvidenceSource struct {
	Kind     string
	Label    string
	RecordID *uuid.UUID
}

// EvidenceInsurance carries linked insurance_policies metadata for a certificate document.
type EvidenceInsurance struct {
	ID                  uuid.UUID
	InsuredName         string
	Provider            string
	PolicyNumber        string
	EffectiveDate       *string
	ExpiryDate          *string
	LiabilityLimitCents *int64
	VesselName          string
	HullID              string
	AgentName           string
	AgentPhone          string
	AgentEmail          string
}

// EvidenceItem is a deduplicated document projection with its authorized sources
// and linked typed evidence records.
type EvidenceItem struct {
	ID                uuid.UUID
	Filename          string
	ContentType       string
	SizeBytes         int64
	ExpiryDate        *string
	CreatedAt         time.Time
	FinalizedAt       *time.Time
	RemovedAt         *time.Time
	Sources           []EvidenceSource
	InsurancePolicy   *EvidenceInsurance
	VerificationState VerificationState
	Evidence          []EvidenceRecord
}

// ListMyEvidence returns documents owned by identityID with deduplicated sources across their
// profile, non-removed vessels, insurance policies, current-town applications and permits,
// and active typed evidence records. Pass includeSuperseded=true to include superseded typed
// evidence history linked to each returned document.
func (s *Service) ListMyEvidence(ctx context.Context, tenantID, identityID uuid.UUID, includeSuperseded ...bool) ([]EvidenceItem, error) {
	incSup := len(includeSuperseded) > 0 && includeSuperseded[0]
	var (
		rows   []gen.ListMyDocumentEvidenceRow
		evRows []gen.ListMyEvidenceRecordsRow
	)
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		var e error
		rows, e = q.ListMyDocumentEvidence(ctx, identityID)
		if e != nil {
			return e
		}
		evRows, e = q.ListMyEvidenceRecords(ctx, gen.ListMyEvidenceRecordsParams{
			IncludeSuperseded: incSup,
			IdentityID:        identityID,
		})
		return e
	})
	if err != nil {
		return nil, err
	}
	flat := make([]evidenceRow, 0, len(rows))
	for _, r := range rows {
		flat = append(flat, evidenceRow{
			ID:                        r.ID,
			OriginalFilename:          r.OriginalFilename,
			ContentType:               r.ContentType,
			SizeBytes:                 r.SizeBytes,
			ExpiryDate:                r.ExpiryDate,
			FinalizedAt:               r.FinalizedAt,
			CreatedAt:                 r.CreatedAt,
			RemovedAt:                 r.RemovedAt,
			SourceKind:                r.SourceKind,
			SourceLabel:               r.SourceLabel,
			SourceRecordID:            r.SourceRecordID,
			PolicyID:                  r.PolicyID,
			PolicyInsuredName:         r.PolicyInsuredName,
			PolicyProvider:            r.PolicyProvider,
			PolicyNumber:              r.PolicyNumber,
			PolicyEffectiveDate:       r.PolicyEffectiveDate,
			PolicyExpiryDate:          r.PolicyExpiryDate,
			PolicyLiabilityLimitCents: r.PolicyLiabilityLimitCents,
			PolicyVesselName:          r.PolicyVesselName,
			PolicyHullID:              r.PolicyHullID,
			PolicyAgentName:           r.PolicyAgentName,
			PolicyAgentPhone:          r.PolicyAgentPhone,
			PolicyAgentEmail:          r.PolicyAgentEmail,
		})
	}
	items := aggregateEvidenceRows(flat, true)
	records := make([]EvidenceRecord, 0, len(evRows))
	for _, r := range evRows {
		records = append(records, toEvidenceRecordFromMyRow(r))
	}
	attachTypedEvidence(items, records)
	return items, nil
}

// ListMyArchivedEvidence returns soft-deleted documents owned by identityID with deduplicated
// source labels. Runs inside WithTenantTx so field catalogs and applications/permits are RLS-scoped.
func (s *Service) ListMyArchivedEvidence(ctx context.Context, tenantID, identityID uuid.UUID) ([]EvidenceItem, error) {
	var rows []gen.ListMyArchivedDocumentEvidenceRow
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		var e error
		rows, e = q.ListMyArchivedDocumentEvidence(ctx, identityID)
		return e
	})
	if err != nil {
		return nil, err
	}
	flat := make([]evidenceRow, 0, len(rows))
	for _, r := range rows {
		flat = append(flat, evidenceRow{
			ID:                        r.ID,
			OriginalFilename:          r.OriginalFilename,
			ContentType:               r.ContentType,
			SizeBytes:                 r.SizeBytes,
			ExpiryDate:                r.ExpiryDate,
			FinalizedAt:               r.FinalizedAt,
			CreatedAt:                 r.CreatedAt,
			RemovedAt:                 r.RemovedAt,
			SourceKind:                r.SourceKind,
			SourceLabel:               r.SourceLabel,
			SourceRecordID:            r.SourceRecordID,
			PolicyID:                  r.PolicyID,
			PolicyInsuredName:         r.PolicyInsuredName,
			PolicyProvider:            r.PolicyProvider,
			PolicyNumber:              r.PolicyNumber,
			PolicyEffectiveDate:       r.PolicyEffectiveDate,
			PolicyExpiryDate:          r.PolicyExpiryDate,
			PolicyLiabilityLimitCents: r.PolicyLiabilityLimitCents,
			PolicyVesselName:          r.PolicyVesselName,
			PolicyHullID:              r.PolicyHullID,
			PolicyAgentName:           r.PolicyAgentName,
			PolicyAgentPhone:          r.PolicyAgentPhone,
			PolicyAgentEmail:          r.PolicyAgentEmail,
		})
	}
	return aggregateEvidenceRows(flat, true), nil
}

// ListForAdminUser returns documents authorized for one town member (users.id = memberID)
// inside WithTenantTx, merged with linked typed evidence records.
// Returns ErrSubjectNotFound when memberID is missing or in another town.
func (s *Service) ListForAdminUser(ctx context.Context, tenantID, memberID uuid.UUID, includeSuperseded ...bool) ([]EvidenceItem, error) {
	incSup := len(includeSuperseded) > 0 && includeSuperseded[0]
	var (
		rows   []gen.ListAdminUserDocumentEvidenceRow
		evRows []gen.ListEvidenceForAdminUserRow
	)
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		u, e := q.GetUserByID(ctx, memberID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrSubjectNotFound
		}
		if e != nil {
			return e
		}
		identPG := pgtype.UUID{Bytes: u.IdentityID, Valid: true}
		rows, e = q.ListAdminUserDocumentEvidence(ctx, gen.ListAdminUserDocumentEvidenceParams{
			MemberID:   u.ID,
			IdentityID: identPG,
		})
		if e != nil {
			return e
		}
		evRows, e = q.ListEvidenceForAdminUser(ctx, gen.ListEvidenceForAdminUserParams{
			IncludeSuperseded: incSup,
			MemberID:          u.ID,
			IdentityID:        identPG,
		})
		return e
	})
	if err != nil {
		return nil, err
	}
	flat := make([]evidenceRow, 0, len(rows))
	for _, r := range rows {
		flat = append(flat, evidenceRow{
			ID:                        r.ID,
			OriginalFilename:          r.OriginalFilename,
			ContentType:               r.ContentType,
			SizeBytes:                 r.SizeBytes,
			ExpiryDate:                r.ExpiryDate,
			FinalizedAt:               r.FinalizedAt,
			CreatedAt:                 r.CreatedAt,
			RemovedAt:                 r.RemovedAt,
			SourceKind:                r.SourceKind,
			SourceLabel:               r.SourceLabel,
			SourceRecordID:            r.SourceRecordID,
			PolicyID:                  r.PolicyID,
			PolicyInsuredName:         r.PolicyInsuredName,
			PolicyProvider:            r.PolicyProvider,
			PolicyNumber:              r.PolicyNumber,
			PolicyEffectiveDate:       r.PolicyEffectiveDate,
			PolicyExpiryDate:          r.PolicyExpiryDate,
			PolicyLiabilityLimitCents: r.PolicyLiabilityLimitCents,
			PolicyVesselName:          r.PolicyVesselName,
			PolicyHullID:              r.PolicyHullID,
			PolicyAgentName:           r.PolicyAgentName,
			PolicyAgentPhone:          r.PolicyAgentPhone,
			PolicyAgentEmail:          r.PolicyAgentEmail,
		})
	}
	items := aggregateEvidenceRows(flat, false)
	records := make([]EvidenceRecord, 0, len(evRows))
	for _, r := range evRows {
		records = append(records, toEvidenceRecordFromAdminUserRow(r))
	}
	attachTypedEvidence(items, records)
	return items, nil
}

// ListForAdminVessel returns documents authorized for one vessel used in this town
// (tenant_vessel_usage), merged with linked typed evidence records.
// Returns ErrSubjectNotFound when the vessel is missing or unused here.
func (s *Service) ListForAdminVessel(ctx context.Context, tenantID, vesselID uuid.UUID, includeSuperseded ...bool) ([]EvidenceItem, error) {
	incSup := len(includeSuperseded) > 0 && includeSuperseded[0]
	var (
		rows   []gen.ListAdminVesselDocumentEvidenceRow
		evRows []gen.ListEvidenceForAdminVesselRow
	)
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		used, e := q.VesselUsedAtTenant(ctx, pgtype.UUID{Bytes: vesselID, Valid: true})
		if e != nil {
			return e
		}
		if !used {
			return ErrSubjectNotFound
		}
		if _, e := q.GetVessel(ctx, vesselID); errors.Is(e, pgx.ErrNoRows) {
			return ErrSubjectNotFound
		} else if e != nil {
			return e
		}
		rows, e = q.ListAdminVesselDocumentEvidence(ctx, vesselID)
		if e != nil {
			return e
		}
		evRows, e = q.ListEvidenceForAdminVessel(ctx, gen.ListEvidenceForAdminVesselParams{
			IncludeSuperseded: incSup,
			VesselID:          vesselID,
		})
		return e
	})
	if err != nil {
		return nil, err
	}
	flat := make([]evidenceRow, 0, len(rows))
	for _, r := range rows {
		flat = append(flat, evidenceRow{
			ID:                        r.ID,
			OriginalFilename:          r.OriginalFilename,
			ContentType:               r.ContentType,
			SizeBytes:                 r.SizeBytes,
			ExpiryDate:                r.ExpiryDate,
			FinalizedAt:               r.FinalizedAt,
			CreatedAt:                 r.CreatedAt,
			RemovedAt:                 r.RemovedAt,
			SourceKind:                r.SourceKind,
			SourceLabel:               r.SourceLabel,
			SourceRecordID:            pgtype.UUID{Bytes: r.SourceRecordID, Valid: true},
			PolicyID:                  r.PolicyID,
			PolicyInsuredName:         r.PolicyInsuredName,
			PolicyProvider:            r.PolicyProvider,
			PolicyNumber:              r.PolicyNumber,
			PolicyEffectiveDate:       r.PolicyEffectiveDate,
			PolicyExpiryDate:          r.PolicyExpiryDate,
			PolicyLiabilityLimitCents: r.PolicyLiabilityLimitCents,
			PolicyVesselName:          r.PolicyVesselName,
			PolicyHullID:              r.PolicyHullID,
			PolicyAgentName:           r.PolicyAgentName,
			PolicyAgentPhone:          r.PolicyAgentPhone,
			PolicyAgentEmail:          r.PolicyAgentEmail,
		})
	}
	items := aggregateEvidenceRows(flat, false)
	records := make([]EvidenceRecord, 0, len(evRows))
	for _, r := range evRows {
		records = append(records, toEvidenceRecordFromAdminVesselRow(r))
	}
	attachTypedEvidence(items, records)
	return items, nil
}

// Delete soft-deletes a document the caller owns, refused once finalized (part of an approved
// record) or already removed. Keeps the stored object intact so the owner can restore it later.
// ErrNotFound (unknown or already removed), ErrNotOwner (someone else's), ErrFinalized (locked).
func (s *Service) Delete(ctx context.Context, id, identityID uuid.UUID) error {
	doc, err := s.store.Queries().GetDocument(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	if doc.IdentityID != identityID {
		return ErrNotOwner
	}
	if doc.RemovedAt.Valid {
		return ErrNotFound
	}
	if doc.FinalizedAt.Valid {
		return ErrFinalized
	}
	return s.store.WithTx(ctx, func(q *gen.Queries) error {
		n, e := q.DeleteDocumentOwned(ctx, gen.DeleteDocumentOwnedParams{ID: id, IdentityID: identityID})
		if e != nil {
			return e
		}
		if n == 0 {
			cur, ge := q.GetDocument(ctx, id)
			if ge == nil && cur.FinalizedAt.Valid {
				return ErrFinalized // raced into finalized
			}
			return ErrNotFound
		}
		return nil
	})
}

// PurgeUpload permanently removes an unfinalized, unarchived upload and its stored object.
// Used only to roll back a failed staff-upload request before returning 500.
func (s *Service) PurgeUpload(ctx context.Context, id, identityID uuid.UUID) error {
	doc, err := s.store.Queries().GetDocument(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	if doc.IdentityID != identityID {
		return ErrNotOwner
	}
	var deleted bool
	if err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		n, e := q.HardDeleteDocumentOwned(ctx, gen.HardDeleteDocumentOwnedParams{ID: id, IdentityID: identityID})
		deleted = n > 0
		return e
	}); err != nil {
		return err
	}
	if deleted {
		_ = s.blob.Delete(ctx, doc.StorageKey)
	}
	return nil
}

// Restore clears removed_at on an archived document owned by identityID.
func (s *Service) Restore(ctx context.Context, id, identityID uuid.UUID) (Document, error) {
	doc, err := s.store.Queries().GetDocument(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, ErrNotFound
	} else if err != nil {
		return Document{}, err
	}
	if doc.IdentityID != identityID {
		return Document{}, ErrNotOwner
	}
	if !doc.RemovedAt.Valid {
		return Document{}, ErrNotFound
	}
	var restored gen.Document
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		row, e := q.RestoreDocumentOwned(ctx, gen.RestoreDocumentOwnedParams{ID: id, IdentityID: identityID})
		restored = row
		return e
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, ErrNotFound
	}
	if err != nil {
		return Document{}, err
	}
	return toDocument(restored), nil
}

// Finalize locks the given documents from deletion (called at grant for the docs an approved
// application relied on). Idempotent; no-op on an empty list. Runs inside the caller's tx via q.
func Finalize(ctx context.Context, q *gen.Queries, ids []uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}
	return q.FinalizeDocuments(ctx, ids)
}

type evidenceRow struct {
	ID                        uuid.UUID
	OriginalFilename          string
	ContentType               string
	SizeBytes                 int64
	ExpiryDate                pgtype.Date
	FinalizedAt               pgtype.Timestamptz
	CreatedAt                 pgtype.Timestamptz
	RemovedAt                 pgtype.Timestamptz
	SourceKind                string
	SourceLabel               string
	SourceRecordID            pgtype.UUID
	PolicyID                  pgtype.UUID
	PolicyInsuredName         *string
	PolicyProvider            *string
	PolicyNumber              *string
	PolicyEffectiveDate       pgtype.Date
	PolicyExpiryDate          pgtype.Date
	PolicyLiabilityLimitCents *int64
	PolicyVesselName          *string
	PolicyHullID              *string
	PolicyAgentName           *string
	PolicyAgentPhone          *string
	PolicyAgentEmail          *string
}

func aggregateEvidenceRows(rows []evidenceRow, dropUploadIfReferenced bool) []EvidenceItem {
	out := make([]EvidenceItem, 0)
	byID := map[uuid.UUID]int{}
	seenSrc := map[uuid.UUID]map[string]bool{}

	for _, r := range rows {
		idx, exists := byID[r.ID]
		if !exists {
			item := EvidenceItem{
				ID:                r.ID,
				Filename:          r.OriginalFilename,
				ContentType:       r.ContentType,
				SizeBytes:         r.SizeBytes,
				CreatedAt:         r.CreatedAt.Time,
				Sources:           []EvidenceSource{},
				VerificationState: VerificationUnverified,
				Evidence:          []EvidenceRecord{},
			}
			if r.ExpiryDate.Valid {
				s := r.ExpiryDate.Time.Format("2006-01-02")
				item.ExpiryDate = &s
			}
			if r.FinalizedAt.Valid {
				t := r.FinalizedAt.Time
				item.FinalizedAt = &t
			}
			if r.RemovedAt.Valid {
				t := r.RemovedAt.Time
				item.RemovedAt = &t
			}
			idx = len(out)
			out = append(out, item)
			byID[r.ID] = idx
			seenSrc[r.ID] = map[string]bool{}
		}

		var recID *uuid.UUID
		recKey := ""
		if r.SourceRecordID.Valid {
			u := uuid.UUID(r.SourceRecordID.Bytes)
			recID = &u
			recKey = u.String()
		}
		srcKey := r.SourceKind + "|" + recKey + "|" + r.SourceLabel
		if !seenSrc[r.ID][srcKey] {
			seenSrc[r.ID][srcKey] = true
			out[idx].Sources = append(out[idx].Sources, EvidenceSource{
				Kind:     r.SourceKind,
				Label:    r.SourceLabel,
				RecordID: recID,
			})
		}

		if out[idx].InsurancePolicy == nil && r.PolicyID.Valid {
			pol := &EvidenceInsurance{
				ID:                  uuid.UUID(r.PolicyID.Bytes),
				InsuredName:         derefString(r.PolicyInsuredName),
				Provider:            derefString(r.PolicyProvider),
				PolicyNumber:        derefString(r.PolicyNumber),
				LiabilityLimitCents: r.PolicyLiabilityLimitCents,
				VesselName:          derefString(r.PolicyVesselName),
				HullID:              derefString(r.PolicyHullID),
				AgentName:           derefString(r.PolicyAgentName),
				AgentPhone:          derefString(r.PolicyAgentPhone),
				AgentEmail:          derefString(r.PolicyAgentEmail),
			}
			if r.PolicyEffectiveDate.Valid {
				s := r.PolicyEffectiveDate.Time.Format("2006-01-02")
				pol.EffectiveDate = &s
			}
			if r.PolicyExpiryDate.Valid {
				s := r.PolicyExpiryDate.Time.Format("2006-01-02")
				pol.ExpiryDate = &s
			}
			out[idx].InsurancePolicy = pol
		}
	}

	if dropUploadIfReferenced {
		for i := range out {
			hasRecordRef := false
			for _, src := range out[i].Sources {
				if src.Kind != "upload" {
					hasRecordRef = true
					break
				}
			}
			if hasRecordRef {
				filtered := make([]EvidenceSource, 0, len(out[i].Sources))
				for _, src := range out[i].Sources {
					if src.Kind != "upload" {
						filtered = append(filtered, src)
					}
				}
				out[i].Sources = filtered
			}
		}
	}
	return out
}

// attachTypedEvidence merges scoped evidence_records onto deduplicated document projections
// by document_id, falling back to insurance_policy_id and policy_document_id, and derives
// each item's VerificationState from active linked records.
func attachTypedEvidence(items []EvidenceItem, records []EvidenceRecord) {
	byDocID := make(map[uuid.UUID]int, len(items))
	byPolicyID := make(map[uuid.UUID]int, len(items))
	seenEv := make([]map[uuid.UUID]bool, len(items))
	for i := range items {
		items[i].VerificationState = VerificationUnverified
		if items[i].Evidence == nil {
			items[i].Evidence = []EvidenceRecord{}
		}
		byDocID[items[i].ID] = i
		if items[i].InsurancePolicy != nil {
			byPolicyID[items[i].InsurancePolicy.ID] = i
		}
		seenEv[i] = map[uuid.UUID]bool{}
	}
	for _, ev := range records {
		idx := -1
		if ev.DocumentID != nil {
			if i, ok := byDocID[*ev.DocumentID]; ok {
				idx = i
			}
		}
		if idx < 0 && ev.InsurancePolicyID != nil {
			if i, ok := byPolicyID[*ev.InsurancePolicyID]; ok {
				idx = i
			}
		}
		if idx < 0 && ev.PolicyDocumentID != nil {
			if i, ok := byDocID[*ev.PolicyDocumentID]; ok {
				idx = i
			}
		}
		if idx < 0 || seenEv[idx][ev.ID] {
			continue
		}
		seenEv[idx][ev.ID] = true
		items[idx].Evidence = append(items[idx].Evidence, ev)
		if ev.SupersededAt == nil && ev.VerificationState == VerificationChecked {
			items[idx].VerificationState = VerificationChecked
		}
	}
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// --- helpers ---

func toDocument(d gen.Document) Document {
	out := Document{
		ID: d.ID, IdentityID: d.IdentityID, StorageKey: d.StorageKey, OriginalFilename: d.OriginalFilename,
		ContentType: d.ContentType, SizeBytes: d.SizeBytes, CreatedAt: d.CreatedAt.Time,
	}
	if d.TenantID.Valid {
		tid := uuid.UUID(d.TenantID.Bytes)
		out.TenantID = &tid
	}
	if d.ExpiryDate.Valid {
		s := d.ExpiryDate.Time.Format("2006-01-02")
		out.ExpiryDate = &s
	}
	if d.FinalizedAt.Valid {
		t := d.FinalizedAt.Time
		out.FinalizedAt = &t
	}
	if d.RemovedAt.Valid {
		t := d.RemovedAt.Time
		out.RemovedAt = &t
	}
	return out
}

func pgUUID(p *uuid.UUID) pgtype.UUID {
	if p == nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *p, Valid: true}
}

func pgDate(s string) pgtype.Date {
	s = strings.TrimSpace(s)
	if s == "" {
		return pgtype.Date{}
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return pgtype.Date{}
	}
	return pgtype.Date{Time: t, Valid: true}
}
