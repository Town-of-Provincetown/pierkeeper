package spatial

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/images"
)

const (
	PatonStatusUnchecked  = "unchecked"
	PatonStatusOnStation  = "on_station"
	PatonStatusOffStation = "off_station"
	PatonStatusMissing    = "missing"
	PatonStatusDamaged    = "damaged"

	MaxPatonPhotoBytes = 20 << 20
	MaxPatonCaptionLen = 300
)

var (
	ErrPatonNotFound         = errors.New("paton not found")
	ErrPatonCheckNotFound    = errors.New("paton check not found")
	ErrPatonPhotoNotFound    = errors.New("paton check photo not found")
	ErrInvalidPaton          = errors.New("invalid paton")
	ErrPatonPhotoTooLarge    = errors.New("paton photo too large")
	ErrPatonPhotoUnsupported = errors.New("unsupported paton photo type")
	ErrPatonNoStore          = errors.New("photo storage is not configured")

	validPatonCheckStatuses = []string{
		PatonStatusOnStation,
		PatonStatusOffStation,
		PatonStatusMissing,
		PatonStatusDamaged,
	}
	allowedPatonPhotoTypes = map[string]bool{
		"image/jpeg": true,
		"image/png":  true,
		"image/webp": true,
	}
)

// Paton is a Private Aid to Navigation with the 9 core CG-2554 fields and latest station status.
type Paton struct {
	ID                     uuid.UUID  `json:"id"`
	TenantID               uuid.UUID  `json:"tenantId"`
	AidName                string     `json:"aidName"`
	LLNROrLocalID          string     `json:"llnrOrLocalId"`
	Waterway               string     `json:"waterway"`
	PermittedPointJSON     string     `json:"permittedPoint"`
	PermittedLng           float64    `json:"permittedLng"`
	PermittedLat           float64    `json:"permittedLat"`
	StructureType          string     `json:"structureType"`
	ColorAndDaymark        string     `json:"colorAndDaymark"`
	CharacteristicOrSignal string     `json:"characteristicOrSignal"`
	SeasonalDates          string     `json:"seasonalDates"`
	OwnerContact           string     `json:"ownerContact"`
	LatestStatus           string     `json:"latestStatus"`
	LatestCheckedAt        *time.Time `json:"latestCheckedAt,omitempty"`
	LatestDistanceM        *float64   `json:"latestDistanceM,omitempty"`
	CheckCount             int        `json:"checkCount"`
	CreatedAt              time.Time  `json:"createdAt"`
	UpdatedAt              time.Time  `json:"updatedAt"`
	RemovedAt              *time.Time `json:"removedAt,omitempty"`
}

// PatonInput holds the 9 core CG-2554 fields to create or update a PATON.
type PatonInput struct {
	AidName                string `json:"aidName"`
	LLNROrLocalID          string `json:"llnrOrLocalId"`
	Waterway               string `json:"waterway"`
	PermittedPointJSON     string `json:"permittedPoint"`
	StructureType          string `json:"structureType"`
	ColorAndDaymark        string `json:"colorAndDaymark"`
	CharacteristicOrSignal string `json:"characteristicOrSignal"`
	SeasonalDates          string `json:"seasonalDates"`
	OwnerContact           string `json:"ownerContact"`
}

// PatonCheckPhoto is one verification photo attached to a PATON field check.
type PatonCheckPhoto struct {
	ID              uuid.UUID `json:"id"`
	PatonID         uuid.UUID `json:"patonId"`
	CheckID         uuid.UUID `json:"checkId"`
	StorageKey      string    `json:"storageKey"`
	ThumbStorageKey string    `json:"thumbStorageKey"`
	ContentType     string    `json:"contentType"`
	SizeBytes       int64     `json:"sizeBytes"`
	Width           int32     `json:"width"`
	Height          int32     `json:"height"`
	Caption         string    `json:"caption"`
	UploadedByName  string     `json:"uploadedByName,omitempty"`
	CreatedAt       time.Time  `json:"createdAt"`
	RemovedAt       *time.Time `json:"removedAt,omitempty"`
}

// PatonCheck is one field verification record on a PATON.
type PatonCheck struct {
	ID                uuid.UUID         `json:"id"`
	PatonID           uuid.UUID         `json:"patonId"`
	ObservedPointJSON string            `json:"observedPoint"`
	ObservedLng       float64           `json:"observedLng"`
	ObservedLat       float64           `json:"observedLat"`
	DistanceM         float64           `json:"distanceM"`
	CheckedAt         time.Time         `json:"checkedAt"`
	Status            string            `json:"status"`
	Notes             string            `json:"notes"`
	CheckedByName     string            `json:"checkedByName,omitempty"`
	Photos            []PatonCheckPhoto `json:"photos"`
	CreatedAt         time.Time         `json:"createdAt"`
}

// PatonCheckInput holds validated fields for recording a PATON field check.
type PatonCheckInput struct {
	ObservedPointJSON string     `json:"observedPoint"`
	CheckedAt         *time.Time `json:"checkedAt,omitempty"`
	Status            string     `json:"status"`
	Notes             string     `json:"notes"`
}

// PatonDetail combines a PATON record with its verification history.
type PatonDetail struct {
	Paton  Paton        `json:"paton"`
	Checks []PatonCheck `json:"checks"`
}

// PatonCG2554Report holds the Coast Guard CG-2554 summary for printing.
type PatonCG2554Report struct {
	MunicipalityName string      `json:"municipalityName"`
	Paton            Paton       `json:"paton"`
	PermittedDMS     string      `json:"permittedDms"`
	LatestCheck      *PatonCheck `json:"latestCheck,omitempty"`
	GeneratedAt      time.Time   `json:"generatedAt"`
}

func invalidPatonField(field, msg string) *FieldError {
	return &FieldError{Field: field, Message: msg, Cause: ErrInvalidPaton}
}

func validatePatonInput(in PatonInput) (PatonInput, error) {
	in.AidName = strings.TrimSpace(in.AidName)
	if in.AidName == "" {
		return in, invalidPatonField("aidName", "Enter an aid name.")
	}
	if utf8.RuneCountInString(in.AidName) > 200 {
		return in, invalidPatonField("aidName", "Keep the aid name under 200 characters.")
	}
	in.LLNROrLocalID = strings.TrimSpace(in.LLNROrLocalID)
	if utf8.RuneCountInString(in.LLNROrLocalID) > 120 {
		return in, invalidPatonField("llnrOrLocalId", "Keep the LLNR or local ID under 120 characters.")
	}
	in.Waterway = strings.TrimSpace(in.Waterway)
	if utf8.RuneCountInString(in.Waterway) > 200 {
		return in, invalidPatonField("waterway", "Keep the waterway under 200 characters.")
	}
	cleanPoint, err := validateGeoJSONPoint(in.PermittedPointJSON)
	if err != nil {
		return in, invalidPatonField("permittedPoint", "Enter a valid WGS84 GeoJSON point for the permitted station.")
	}
	in.PermittedPointJSON = cleanPoint
	in.StructureType = strings.TrimSpace(in.StructureType)
	if utf8.RuneCountInString(in.StructureType) > 120 {
		return in, invalidPatonField("structureType", "Keep the structure type under 120 characters.")
	}
	in.ColorAndDaymark = strings.TrimSpace(in.ColorAndDaymark)
	if utf8.RuneCountInString(in.ColorAndDaymark) > 200 {
		return in, invalidPatonField("colorAndDaymark", "Keep the color and daymark under 200 characters.")
	}
	in.CharacteristicOrSignal = strings.TrimSpace(in.CharacteristicOrSignal)
	if utf8.RuneCountInString(in.CharacteristicOrSignal) > 200 {
		return in, invalidPatonField("characteristicOrSignal", "Keep the signal characteristic under 200 characters.")
	}
	in.SeasonalDates = strings.TrimSpace(in.SeasonalDates)
	if utf8.RuneCountInString(in.SeasonalDates) > 120 {
		return in, invalidPatonField("seasonalDates", "Keep the seasonal dates under 120 characters.")
	}
	in.OwnerContact = strings.TrimSpace(in.OwnerContact)
	if utf8.RuneCountInString(in.OwnerContact) > 300 {
		return in, invalidPatonField("ownerContact", "Keep the owner contact under 300 characters.")
	}
	return in, nil
}

func validatePatonCheckInput(in PatonCheckInput) (PatonCheckInput, time.Time, error) {
	cleanPoint, err := validateGeoJSONPoint(in.ObservedPointJSON)
	if err != nil {
		return in, time.Time{}, invalidPatonField("observedPoint", "Enter a valid WGS84 GPS point for the check.")
	}
	in.ObservedPointJSON = cleanPoint
	in.Status = strings.TrimSpace(in.Status)
	if !slices.Contains(validPatonCheckStatuses, in.Status) {
		return in, time.Time{}, invalidPatonField("status", "Choose a valid station status: on_station, off_station, missing, or damaged.")
	}
	in.Notes = strings.TrimSpace(in.Notes)
	if utf8.RuneCountInString(in.Notes) > 2000 {
		return in, time.Time{}, invalidPatonField("notes", "Keep notes under 2000 characters.")
	}
	checkedAt := time.Now().UTC()
	if in.CheckedAt != nil && !in.CheckedAt.IsZero() {
		checkedAt = in.CheckedAt.UTC()
	}
	return in, checkedAt, nil
}

func cleanPatonPhotoContentType(ct string) string {
	ct = strings.ToLower(strings.TrimSpace(ct))
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	return ct
}

func patonFromListRow(r gen.ListPatonsRow) Paton {
	var dist *float64
	if r.LatestCheckedAt.Valid {
		d := r.LatestDistanceM
		dist = &d
	}
	return Paton{
		ID:                     r.ID,
		TenantID:               r.TenantID,
		AidName:                r.AidName,
		LLNROrLocalID:          r.LlnrOrLocalID,
		Waterway:               r.Waterway,
		PermittedPointJSON:     r.PermittedPointJson,
		PermittedLng:           r.PermittedLng,
		PermittedLat:           r.PermittedLat,
		StructureType:          r.StructureType,
		ColorAndDaymark:        r.ColorAndDaymark,
		CharacteristicOrSignal: r.CharacteristicOrSignal,
		SeasonalDates:          r.SeasonalDates,
		OwnerContact:           r.OwnerContact,
		LatestStatus:           r.LatestStatus,
		LatestCheckedAt:        pgTimestamptzToPtr(r.LatestCheckedAt),
		LatestDistanceM:        dist,
		CheckCount:             int(r.CheckCount),
		CreatedAt:              r.CreatedAt.Time,
		UpdatedAt:              r.UpdatedAt.Time,
	}
}

func patonFromArchivedListRow(r gen.ListArchivedPatonsRow) Paton {
	var dist *float64
	if r.LatestCheckedAt.Valid {
		d := r.LatestDistanceM
		dist = &d
	}
	return Paton{
		ID:                     r.ID,
		TenantID:               r.TenantID,
		AidName:                r.AidName,
		LLNROrLocalID:          r.LlnrOrLocalID,
		Waterway:               r.Waterway,
		PermittedPointJSON:     r.PermittedPointJson,
		PermittedLng:           r.PermittedLng,
		PermittedLat:           r.PermittedLat,
		StructureType:          r.StructureType,
		ColorAndDaymark:        r.ColorAndDaymark,
		CharacteristicOrSignal: r.CharacteristicOrSignal,
		SeasonalDates:          r.SeasonalDates,
		OwnerContact:           r.OwnerContact,
		LatestStatus:           r.LatestStatus,
		LatestCheckedAt:        pgTimestamptzToPtr(r.LatestCheckedAt),
		LatestDistanceM:        dist,
		CheckCount:             int(r.CheckCount),
		CreatedAt:              r.CreatedAt.Time,
		UpdatedAt:              r.UpdatedAt.Time,
		RemovedAt:              pgTimestamptzToPtr(r.RemovedAt),
	}
}

func patonFromGetRow(r gen.GetPatonRow) Paton {
	var dist *float64
	if r.LatestCheckedAt.Valid {
		d := r.LatestDistanceM
		dist = &d
	}
	return Paton{
		ID:                     r.ID,
		TenantID:               r.TenantID,
		AidName:                r.AidName,
		LLNROrLocalID:          r.LlnrOrLocalID,
		Waterway:               r.Waterway,
		PermittedPointJSON:     r.PermittedPointJson,
		PermittedLng:           r.PermittedLng,
		PermittedLat:           r.PermittedLat,
		StructureType:          r.StructureType,
		ColorAndDaymark:        r.ColorAndDaymark,
		CharacteristicOrSignal: r.CharacteristicOrSignal,
		SeasonalDates:          r.SeasonalDates,
		OwnerContact:           r.OwnerContact,
		LatestStatus:           r.LatestStatus,
		LatestCheckedAt:        pgTimestamptzToPtr(r.LatestCheckedAt),
		LatestDistanceM:        dist,
		CheckCount:             int(r.CheckCount),
		CreatedAt:              r.CreatedAt.Time,
		UpdatedAt:              r.UpdatedAt.Time,
	}
}

func patonFromCreateRow(r gen.CreatePatonRow) Paton {
	return Paton{
		ID:                     r.ID,
		TenantID:               r.TenantID,
		AidName:                r.AidName,
		LLNROrLocalID:          r.LlnrOrLocalID,
		Waterway:               r.Waterway,
		PermittedPointJSON:     r.PermittedPointJson,
		PermittedLng:           r.PermittedLng,
		PermittedLat:           r.PermittedLat,
		StructureType:          r.StructureType,
		ColorAndDaymark:        r.ColorAndDaymark,
		CharacteristicOrSignal: r.CharacteristicOrSignal,
		SeasonalDates:          r.SeasonalDates,
		OwnerContact:           r.OwnerContact,
		LatestStatus:           PatonStatusUnchecked,
		CheckCount:             0,
		CreatedAt:              r.CreatedAt.Time,
		UpdatedAt:              r.UpdatedAt.Time,
	}
}

func patonPhotoFromRow(r gen.ListPatonCheckPhotosForPatonRow) PatonCheckPhoto {
	return PatonCheckPhoto{
		ID:              r.ID,
		PatonID:         r.PatonID,
		CheckID:         r.CheckID,
		StorageKey:      r.StorageKey,
		ThumbStorageKey: r.ThumbStorageKey,
		ContentType:     r.ContentType,
		SizeBytes:       r.SizeBytes,
		Width:           r.Width,
		Height:          r.Height,
		Caption:         r.Caption,
		UploadedByName:  r.UploadedByName,
		CreatedAt:       r.CreatedAt.Time,
	}
}

func patonPhotoFromArchivedRow(r gen.ListArchivedPatonCheckPhotosForPatonRow) PatonCheckPhoto {
	return PatonCheckPhoto{
		ID:              r.ID,
		PatonID:         r.PatonID,
		CheckID:         r.CheckID,
		StorageKey:      r.StorageKey,
		ThumbStorageKey: r.ThumbStorageKey,
		ContentType:     r.ContentType,
		SizeBytes:       r.SizeBytes,
		Width:           r.Width,
		Height:          r.Height,
		Caption:         r.Caption,
		UploadedByName:  r.UploadedByName,
		CreatedAt:       r.CreatedAt.Time,
		RemovedAt:       pgTimestamptzToPtr(r.RemovedAt),
	}
}

func patonPhotoFromGen(r gen.PatonCheckPhoto, uploadedByName string) PatonCheckPhoto {
	return PatonCheckPhoto{
		ID:              r.ID,
		PatonID:         r.PatonID,
		CheckID:         r.CheckID,
		StorageKey:      r.StorageKey,
		ThumbStorageKey: r.ThumbStorageKey,
		ContentType:     r.ContentType,
		SizeBytes:       r.SizeBytes,
		Width:           r.Width,
		Height:          r.Height,
		Caption:         r.Caption,
		UploadedByName:  uploadedByName,
		CreatedAt:       r.CreatedAt.Time,
	}
}

// ListPatons returns all active PATON records for the tenant.
func (s *Service) ListPatons(ctx context.Context, tid uuid.UUID) ([]Paton, error) {
	var out []Paton
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListPatons(ctx)
		if e != nil {
			return e
		}
		out = make([]Paton, 0, len(rows))
		for _, r := range rows {
			out = append(out, patonFromListRow(r))
		}
		return nil
	})
	return out, err
}

// ListArchivedPatons returns soft-deleted PATON records for the tenant.
func (s *Service) ListArchivedPatons(ctx context.Context, tid uuid.UUID) ([]Paton, error) {
	var out []Paton
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListArchivedPatons(ctx)
		if e != nil {
			return e
		}
		out = make([]Paton, 0, len(rows))
		for _, r := range rows {
			out = append(out, patonFromArchivedListRow(r))
		}
		return nil
	})
	return out, err
}

// GetPatonDetail returns one PATON record and all field checks with photos.
func (s *Service) GetPatonDetail(ctx context.Context, tid, patonID uuid.UUID) (PatonDetail, error) {
	var out PatonDetail
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		row, e := q.GetPaton(ctx, patonID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrPatonNotFound
		}
		if e != nil {
			return e
		}
		out.Paton = patonFromGetRow(row)

		checks, e := q.ListPatonChecks(ctx, patonID)
		if e != nil {
			return e
		}
		photos, e := q.ListPatonCheckPhotosForPaton(ctx, patonID)
		if e != nil {
			return e
		}
		byCheck := make(map[uuid.UUID][]PatonCheckPhoto)
		for _, ph := range photos {
			byCheck[ph.CheckID] = append(byCheck[ph.CheckID], patonPhotoFromRow(ph))
		}
		out.Checks = make([]PatonCheck, 0, len(checks))
		for _, c := range checks {
			chkPhotos := byCheck[c.ID]
			if chkPhotos == nil {
				chkPhotos = []PatonCheckPhoto{}
			}
			out.Checks = append(out.Checks, PatonCheck{
				ID:                c.ID,
				PatonID:           c.PatonID,
				ObservedPointJSON: c.ObservedPointJson,
				ObservedLng:       c.ObservedLng,
				ObservedLat:       c.ObservedLat,
				DistanceM:         c.DistanceM,
				CheckedAt:         c.CheckedAt.Time,
				Status:            c.Status,
				Notes:             c.Notes,
				CheckedByName:     c.CheckedByName,
				Photos:            chkPhotos,
				CreatedAt:         c.CreatedAt.Time,
			})
		}
		return nil
	})
	return out, err
}

// CreatePaton validates and stores a new PATON, recording audit and feed events.
func (s *Service) CreatePaton(ctx context.Context, tid uuid.UUID, actor *auth.Identity, raw PatonInput) (Paton, error) {
	if !isAdminForTenant(actor, tid) {
		return Paton{}, ErrForbidden
	}
	in, err := validatePatonInput(raw)
	if err != nil {
		return Paton{}, err
	}
	var out Paton
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		actorUserID, e := resolveActorUserPGUUID(ctx, q, actor, tid)
		if e != nil {
			return e
		}
		actorIdentID := actorIdentityPGUUID(actor)
		row, e := q.CreatePaton(ctx, gen.CreatePatonParams{
			TenantID:               tid,
			AidName:                in.AidName,
			LlnrOrLocalID:          in.LLNROrLocalID,
			Waterway:               in.Waterway,
			PermittedPoint:         in.PermittedPointJSON,
			StructureType:          in.StructureType,
			ColorAndDaymark:        in.ColorAndDaymark,
			CharacteristicOrSignal: in.CharacteristicOrSignal,
			SeasonalDates:          in.SeasonalDates,
			OwnerContact:           in.OwnerContact,
			CreatedByUserID:        actorUserID,
			CreatedByIdentityID:    actorIdentID,
		})
		if e != nil {
			return e
		}
		out = patonFromCreateRow(row)
		detail := map[string]any{
			"patonId":       out.ID,
			"aidName":       out.AidName,
			"llnrOrLocalId": out.LLNROrLocalID,
			"waterway":      out.Waterway,
		}
		if e := writeSpatialAudit(ctx, q, tid, actorUserID, actorIdentID, actorEmail(actor), pgtype.UUID{}, "paton.created", detail); e != nil {
			return e
		}
		return feed.RecordActing(ctx, q, tid, feed.Event{
			Kind:   "paton.created",
			Link:   "/console/patons/" + out.ID.String(),
			Detail: detail,
		}, func(name string) string { return name + " added PATON " + out.AidName })
	})
	return out, err
}

// UpdatePaton validates and updates an existing PATON, recording audit and feed events.
func (s *Service) UpdatePaton(ctx context.Context, tid, patonID uuid.UUID, actor *auth.Identity, raw PatonInput) (Paton, error) {
	if !isAdminForTenant(actor, tid) {
		return Paton{}, ErrForbidden
	}
	in, err := validatePatonInput(raw)
	if err != nil {
		return Paton{}, err
	}
	var out Paton
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		updated, e := q.UpdatePaton(ctx, gen.UpdatePatonParams{
			ID:                     patonID,
			AidName:                in.AidName,
			LlnrOrLocalID:          in.LLNROrLocalID,
			Waterway:               in.Waterway,
			PermittedPoint:         in.PermittedPointJSON,
			StructureType:          in.StructureType,
			ColorAndDaymark:        in.ColorAndDaymark,
			CharacteristicOrSignal: in.CharacteristicOrSignal,
			SeasonalDates:          in.SeasonalDates,
			OwnerContact:           in.OwnerContact,
		})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrPatonNotFound
		}
		if e != nil {
			return e
		}
		full, e := q.GetPaton(ctx, updated.ID)
		if e != nil {
			return e
		}
		out = patonFromGetRow(full)

		actorUserID, e := resolveActorUserPGUUID(ctx, q, actor, tid)
		if e != nil {
			return e
		}
		actorIdentID := actorIdentityPGUUID(actor)
		detail := map[string]any{
			"patonId":       out.ID,
			"aidName":       out.AidName,
			"llnrOrLocalId": out.LLNROrLocalID,
		}
		if e := writeSpatialAudit(ctx, q, tid, actorUserID, actorIdentID, actorEmail(actor), pgtype.UUID{}, "paton.updated", detail); e != nil {
			return e
		}
		return feed.RecordActing(ctx, q, tid, feed.Event{
			Kind:   "paton.updated",
			Link:   "/console/patons/" + out.ID.String(),
			Detail: detail,
		}, func(name string) string { return name + " updated PATON " + out.AidName })
	})
	return out, err
}

// DeletePaton soft-deletes a PATON while preserving its check history and stored photo blobs.
func (s *Service) DeletePaton(ctx context.Context, tid, patonID uuid.UUID, actor *auth.Identity) error {
	if !isAdminForTenant(actor, tid) {
		return ErrForbidden
	}
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		deleted, e := q.DeletePaton(ctx, patonID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrPatonNotFound
		}
		if e != nil {
			return e
		}
		actorUserID, e := resolveActorUserPGUUID(ctx, q, actor, tid)
		if e != nil {
			return e
		}
		actorIdentID := actorIdentityPGUUID(actor)
		detail := map[string]any{
			"patonId": deleted.ID,
			"aidName": deleted.AidName,
		}
		if e := writeSpatialAudit(ctx, q, tid, actorUserID, actorIdentID, actorEmail(actor), pgtype.UUID{}, "paton.deleted", detail); e != nil {
			return e
		}
		return feed.RecordActing(ctx, q, tid, feed.Event{
			Kind:   "paton.deleted",
			Link:   "/console/patons",
			Detail: detail,
		}, func(name string) string { return name + " deleted PATON " + deleted.AidName })
	})
}

// RestorePaton restores a soft-deleted PATON and its preserved checks and photos.
func (s *Service) RestorePaton(ctx context.Context, tid, patonID uuid.UUID, actor *auth.Identity) (Paton, error) {
	if !isAdminForTenant(actor, tid) {
		return Paton{}, ErrForbidden
	}
	var out Paton
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		restored, e := q.RestorePaton(ctx, patonID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrPatonNotFound
		}
		if e != nil {
			return e
		}
		full, e := q.GetPaton(ctx, restored.ID)
		if e != nil {
			return e
		}
		out = patonFromGetRow(full)

		actorUserID, e := resolveActorUserPGUUID(ctx, q, actor, tid)
		if e != nil {
			return e
		}
		actorIdentID := actorIdentityPGUUID(actor)
		detail := map[string]any{
			"patonId": out.ID,
			"aidName": out.AidName,
		}
		if e := writeSpatialAudit(ctx, q, tid, actorUserID, actorIdentID, actorEmail(actor), pgtype.UUID{}, "paton.restored", detail); e != nil {
			return e
		}
		return feed.RecordActing(ctx, q, tid, feed.Event{
			Kind:   "paton.restored",
			Link:   "/console/patons/" + out.ID.String(),
			Detail: detail,
		}, func(name string) string { return name + " restored PATON " + out.AidName })
	})
	return out, err
}

// RecordPatonCheck records a field verification check on a PATON, computing distance_m
// from patons.permitted_point without ever altering patons.permitted_point.
func (s *Service) RecordPatonCheck(ctx context.Context, tid, patonID uuid.UUID, actor *auth.Identity, raw PatonCheckInput) (PatonCheck, error) {
	if !isAdminForTenant(actor, tid) {
		return PatonCheck{}, ErrForbidden
	}
	in, checkedAt, err := validatePatonCheckInput(raw)
	if err != nil {
		return PatonCheck{}, err
	}
	var out PatonCheck
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		locked, e := q.LockPatonForUpdate(ctx, patonID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrPatonNotFound
		}
		if e != nil {
			return e
		}
		actorUserID, e := resolveActorUserPGUUID(ctx, q, actor, tid)
		if e != nil {
			return e
		}
		actorIdentID := actorIdentityPGUUID(actor)

		row, e := q.InsertPatonCheck(ctx, gen.InsertPatonCheckParams{
			TenantID:            tid,
			PatonID:             patonID,
			ObservedPoint:       in.ObservedPointJSON,
			CheckedAt:           pgtype.Timestamptz{Time: checkedAt, Valid: true},
			Status:              in.Status,
			Notes:               in.Notes,
			CheckedByUserID:     actorUserID,
			CheckedByIdentityID: actorIdentID,
		})
		if e != nil {
			return e
		}
		out = PatonCheck{
			ID:                row.ID,
			PatonID:           row.PatonID,
			ObservedPointJSON: row.ObservedPointJson,
			ObservedLng:       row.ObservedLng,
			ObservedLat:       row.ObservedLat,
			DistanceM:         row.DistanceM,
			CheckedAt:         row.CheckedAt.Time,
			Status:            row.Status,
			Notes:             row.Notes,
			CheckedByName:     actorDisplayLabel(actor),
			Photos:            []PatonCheckPhoto{},
			CreatedAt:         row.CreatedAt.Time,
		}
		detail := map[string]any{
			"patonId":   patonID,
			"checkId":   out.ID,
			"aidName":   locked.AidName,
			"status":    out.Status,
			"distanceM": math.Round(out.DistanceM*10) / 10,
		}
		if e := writeSpatialAudit(ctx, q, tid, actorUserID, actorIdentID, actorEmail(actor), pgtype.UUID{}, "paton.check_recorded", detail); e != nil {
			return e
		}
		return feed.RecordActing(ctx, q, tid, feed.Event{
			Kind:   "paton.check_recorded",
			Texts:  []string{out.Notes},
			Link:   "/console/patons/" + patonID.String(),
			Detail: detail,
		}, func(name string) string {
			return fmt.Sprintf("%s checked PATON %s (%s)", name, locked.AidName, patonStatusSentence(out.Status))
		})
	})
	return out, err
}

// UploadPatonCheckPhoto validates, thumbnails, stores, and attaches a photo to a PATON field check.
func (s *Service) UploadPatonCheckPhoto(
	ctx context.Context,
	tid, patonID, checkID uuid.UUID,
	actor *auth.Identity,
	contentType string,
	data []byte,
	caption string,
) (PatonCheckPhoto, error) {
	if !isAdminForTenant(actor, tid) {
		return PatonCheckPhoto{}, ErrForbidden
	}
	if s.blob == nil {
		return PatonCheckPhoto{}, ErrPatonNoStore
	}
	if int64(len(data)) > MaxPatonPhotoBytes {
		return PatonCheckPhoto{}, ErrPatonPhotoTooLarge
	}
	ct := cleanPatonPhotoContentType(contentType)
	if !allowedPatonPhotoTypes[ct] {
		return PatonCheckPhoto{}, ErrPatonPhotoUnsupported
	}
	caption = strings.TrimSpace(caption)
	if utf8.RuneCountInString(caption) > MaxPatonCaptionLen {
		return PatonCheckPhoto{}, invalidPatonField("caption", "Keep the photo caption under 300 characters.")
	}
	th, err := images.Thumbnail(data, ct)
	if err != nil {
		if errors.Is(err, images.ErrTooManyPixels) {
			return PatonCheckPhoto{}, invalidPatonField("file", "That photo has too many pixels. Use a smaller image.")
		}
		return PatonCheckPhoto{}, ErrPatonPhotoUnsupported
	}

	photoID := uuid.New()
	key := fmt.Sprintf("paton-photos/%s/%s/%s", tid.String(), checkID.String(), photoID.String())
	tkey := key + ".thumb.jpg"

	if err := s.blob.Put(ctx, key, bytes.NewReader(data), int64(len(data))); err != nil {
		return PatonCheckPhoto{}, err
	}
	if err := s.blob.Put(ctx, tkey, bytes.NewReader(th.JPEG), int64(len(th.JPEG))); err != nil {
		_ = s.blob.Delete(ctx, key)
		return PatonCheckPhoto{}, err
	}

	var out PatonCheckPhoto
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		// Share-lock the parent PATON row so concurrent DeletePaton cannot commit
		// before InsertPatonCheckPhoto writes the new blob reference.
		if _, e := q.LockPatonForShare(ctx, patonID); e != nil {
			if errors.Is(e, pgx.ErrNoRows) {
				return ErrPatonCheckNotFound
			}
			return e
		}
		if _, e := q.GetPatonCheck(ctx, gen.GetPatonCheckParams{ID: checkID, PatonID: patonID}); e != nil {
			if errors.Is(e, pgx.ErrNoRows) {
				return ErrPatonCheckNotFound
			}
			return e
		}
		actorUserID, e := resolveActorUserPGUUID(ctx, q, actor, tid)
		if e != nil {
			return e
		}
		actorIdentID := actorIdentityPGUUID(actor)
		row, e := q.InsertPatonCheckPhoto(ctx, gen.InsertPatonCheckPhotoParams{
			TenantID:           tid,
			PatonID:            patonID,
			CheckID:            checkID,
			UploaderIdentityID: actorIdentID,
			UploaderUserID:     actorUserID,
			StorageKey:         key,
			ThumbStorageKey:    tkey,
			ContentType:        ct,
			SizeBytes:          int64(len(data)),
			Width:              int32(th.Width),
			Height:             int32(th.Height),
			Caption:            caption,
		})
		if e != nil {
			return e
		}
		out = patonPhotoFromGen(row, actorDisplayLabel(actor))
		return writeSpatialAudit(ctx, q, tid, actorUserID, actorIdentID, actorEmail(actor), pgtype.UUID{}, "paton.photo_added", map[string]any{
			"patonId": patonID,
			"checkId": checkID,
			"photoId": out.ID,
		})
	})
	if err != nil {
		_ = s.blob.Delete(ctx, key)
		_ = s.blob.Delete(ctx, tkey)
		return PatonCheckPhoto{}, err
	}
	return out, nil
}

// ListPatonPhotos lists active or archived verification photos for an active PATON.
func (s *Service) ListPatonPhotos(ctx context.Context, tid, patonID uuid.UUID, archived bool) ([]PatonCheckPhoto, error) {
	var out []PatonCheckPhoto
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, e := q.GetPaton(ctx, patonID); e != nil {
			if errors.Is(e, pgx.ErrNoRows) {
				return ErrPatonNotFound
			}
			return e
		}
		if archived {
			rows, e := q.ListArchivedPatonCheckPhotosForPaton(ctx, patonID)
			if e != nil {
				return e
			}
			out = make([]PatonCheckPhoto, 0, len(rows))
			for _, r := range rows {
				out = append(out, patonPhotoFromArchivedRow(r))
			}
			return nil
		}
		rows, e := q.ListPatonCheckPhotosForPaton(ctx, patonID)
		if e != nil {
			return e
		}
		out = make([]PatonCheckPhoto, 0, len(rows))
		for _, r := range rows {
			out = append(out, patonPhotoFromRow(r))
		}
		return nil
	})
	return out, err
}

// OpenPatonCheckPhoto opens the stored original or thumbnail stream for a check photo.
// When includeArchived is false, soft-deleted photos return ErrPatonPhotoNotFound.
func (s *Service) OpenPatonCheckPhoto(
	ctx context.Context,
	tid, patonID, checkID, photoID uuid.UUID,
	thumb bool,
	includeArchived bool,
) (io.ReadCloser, string, error) {
	if s.blob == nil {
		return nil, "", ErrPatonNoStore
	}
	var key, ct string
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var storageKey, thumbKey, contentType string
		if includeArchived {
			row, e := q.GetArchivedPatonCheckPhoto(ctx, gen.GetArchivedPatonCheckPhotoParams{
				ID:      photoID,
				CheckID: checkID,
				PatonID: patonID,
			})
			if errors.Is(e, pgx.ErrNoRows) {
				return ErrPatonPhotoNotFound
			}
			if e != nil {
				return e
			}
			storageKey, thumbKey, contentType = row.StorageKey, row.ThumbStorageKey, row.ContentType
		} else {
			row, e := q.GetPatonCheckPhoto(ctx, gen.GetPatonCheckPhotoParams{
				ID:      photoID,
				CheckID: checkID,
				PatonID: patonID,
			})
			if errors.Is(e, pgx.ErrNoRows) {
				return ErrPatonPhotoNotFound
			}
			if e != nil {
				return e
			}
			storageKey, thumbKey, contentType = row.StorageKey, row.ThumbStorageKey, row.ContentType
		}
		if thumb {
			key = thumbKey
			ct = "image/jpeg"
		} else {
			key = storageKey
			ct = contentType
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	rc, err := s.blob.Get(ctx, key)
	if err != nil {
		return nil, "", err
	}
	return rc, ct, nil
}

// DeletePatonCheckPhoto soft-deletes a verification photo while keeping its stored blobs.
func (s *Service) DeletePatonCheckPhoto(
	ctx context.Context,
	tid, patonID, checkID, photoID uuid.UUID,
	actor *auth.Identity,
) error {
	if !isAdminForTenant(actor, tid) {
		return ErrForbidden
	}
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		_, e := q.DeletePatonCheckPhoto(ctx, gen.DeletePatonCheckPhotoParams{
			ID:      photoID,
			CheckID: checkID,
			PatonID: patonID,
		})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrPatonPhotoNotFound
		}
		if e != nil {
			return e
		}
		actorUserID, e := resolveActorUserPGUUID(ctx, q, actor, tid)
		if e != nil {
			return e
		}
		actorIdentID := actorIdentityPGUUID(actor)
		detail := map[string]any{
			"patonId": patonID,
			"checkId": checkID,
			"photoId": photoID,
		}
		if e := writeSpatialAudit(ctx, q, tid, actorUserID, actorIdentID, actorEmail(actor), pgtype.UUID{}, "paton.photo_deleted", detail); e != nil {
			return e
		}
		return feed.RecordActing(ctx, q, tid, feed.Event{
			Kind:   "paton.photo_deleted",
			Link:   "/console/patons/" + patonID.String(),
			Detail: detail,
		}, func(name string) string { return name + " deleted a PATON verification photo" })
	})
}

// RestorePatonCheckPhoto restores a soft-deleted verification photo on an active PATON.
func (s *Service) RestorePatonCheckPhoto(
	ctx context.Context,
	tid, patonID, checkID, photoID uuid.UUID,
	actor *auth.Identity,
) (PatonCheckPhoto, error) {
	if !isAdminForTenant(actor, tid) {
		return PatonCheckPhoto{}, ErrForbidden
	}
	var out PatonCheckPhoto
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		row, e := q.RestorePatonCheckPhoto(ctx, gen.RestorePatonCheckPhotoParams{
			ID:      photoID,
			CheckID: checkID,
			PatonID: patonID,
		})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrPatonPhotoNotFound
		}
		if e != nil {
			return e
		}
		out = patonPhotoFromGen(row, "")
		actorUserID, e := resolveActorUserPGUUID(ctx, q, actor, tid)
		if e != nil {
			return e
		}
		actorIdentID := actorIdentityPGUUID(actor)
		detail := map[string]any{
			"patonId": patonID,
			"checkId": checkID,
			"photoId": photoID,
		}
		if e := writeSpatialAudit(ctx, q, tid, actorUserID, actorIdentID, actorEmail(actor), pgtype.UUID{}, "paton.photo_restored", detail); e != nil {
			return e
		}
		return feed.RecordActing(ctx, q, tid, feed.Event{
			Kind:   "paton.photo_restored",
			Link:   "/console/patons/" + patonID.String(),
			Detail: detail,
		}, func(name string) string { return name + " restored a PATON verification photo" })
	})
	return out, err
}

// GetPatonCG2554 returns the structured CG-2554 report payload for a PATON.
func (s *Service) GetPatonCG2554(ctx context.Context, tid, patonID uuid.UUID, municipalityName string) (PatonCG2554Report, error) {
	detail, err := s.GetPatonDetail(ctx, tid, patonID)
	if err != nil {
		return PatonCG2554Report{}, err
	}
	var latest *PatonCheck
	if len(detail.Checks) > 0 {
		c := detail.Checks[0]
		latest = &c
	}
	return PatonCG2554Report{
		MunicipalityName: municipalityName,
		Paton:            detail.Paton,
		PermittedDMS:     FormatDMS(detail.Paton.PermittedLat, detail.Paton.PermittedLng),
		LatestCheck:      latest,
		GeneratedAt:      time.Now().UTC(),
	}, nil
}

// FormatDMS formats decimal latitude and longitude as Coast Guard degrees-minutes-seconds.
func FormatDMS(lat, lng float64) string {
	return formatCoordDMS(lat, "N", "S", 2) + ", " + formatCoordDMS(lng, "E", "W", 3)
}

func formatCoordDMS(deg float64, posHemi, negHemi string, degWidth int) string {
	hemi := posHemi
	if deg < 0 {
		hemi = negHemi
		deg = -deg
	}
	totalSeconds := math.Round(deg * 36000) / 10
	d := int(totalSeconds / 3600)
	rem := totalSeconds - float64(d*3600)
	m := int(rem / 60)
	s := rem - float64(m*60)
	return fmt.Sprintf("%0*d°%02d'%04.1f\"%s", degWidth, d, m, s, hemi)
}

func patonStatusSentence(status string) string {
	switch status {
	case PatonStatusOnStation:
		return "on station"
	case PatonStatusOffStation:
		return "off station"
	case PatonStatusMissing:
		return "missing"
	case PatonStatusDamaged:
		return "damaged"
	default:
		return status
	}
}

func actorDisplayLabel(actor *auth.Identity) string {
	if actor == nil {
		return ""
	}
	if name := strings.TrimSpace(actor.RealDisplayName()); name != "" {
		return name
	}
	return actor.RealEmail()
}
