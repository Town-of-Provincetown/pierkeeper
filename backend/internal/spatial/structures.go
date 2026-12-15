package spatial

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

const (
	// ElevationMinM and ElevationMaxM bound structure elevations in meters relative to water.
	ElevationMinM = -50.0
	ElevationMaxM = 200.0
)

var (
	// ErrStructureNotFound reports a missing waterfront structure for the current tenant.
	ErrStructureNotFound = errors.New("waterfront structure not found")
	// ErrInvalidStructure is wrapped by *FieldError for 400 responses.
	ErrInvalidStructure = errors.New("invalid waterfront structure")
	// ErrInvalidMooring is wrapped by *FieldError for 400 mooring validation responses.
	ErrInvalidMooring = errors.New("invalid mooring")

	validStructureKinds = []string{
		"pier_deck",
		"finger_pier",
		"floating_dock",
		"wave_attenuator",
		"building",
		"other",
	}
	hexColorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	crs84Names = []string{"urn:ogc:def:crs:OGC:1.3:CRS84", "urn:ogc:def:crs:OGC::CRS84", "OGC:CRS84"}
)

// FieldError names the offending input field and why the request was refused.
type FieldError struct {
	Field   string
	Message string
	Cause   error
}

func (e *FieldError) Error() string { return e.Message }
func (e *FieldError) Unwrap() error {
	if e.Cause != nil {
		return e.Cause
	}
	return ErrInvalidStructure
}

func invalidField(field, msg string) *FieldError {
	return &FieldError{Field: field, Message: msg, Cause: ErrInvalidStructure}
}

func invalidMooringField(field, msg string) *FieldError {
	return &FieldError{Field: field, Message: msg, Cause: ErrInvalidMooring}
}

// Actor identifies the admin performing a mutation, for the audit log.
type Actor struct {
	UserID     *uuid.UUID
	IdentityID *uuid.UUID
	Email      string
}

// WaterfrontStructure is a physical waterfront structure part stored for a municipality.
type WaterfrontStructure struct {
	ID             uuid.UUID `json:"id"`
	Name           string    `json:"name"`
	StructureGroup string    `json:"structureGroup"`
	Kind           string    `json:"kind"`
	GeomJSON       string    `json:"geom"`
	BaseElevationM float64    `json:"baseElevationM"`
	TopElevationM  float64    `json:"topElevationM"`
	Color          string     `json:"color"`
	RemovedAt      *time.Time `json:"removedAt,omitempty"`
}

// StructureInput holds validated inputs to create or update a waterfront structure.
type StructureInput struct {
	Name           string
	StructureGroup string
	Kind           string
	GeomJSON       string
	BaseElevationM float64
	TopElevationM  float64
	Color          string
}

func validateStructureFields(in StructureInput) (StructureInput, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return in, invalidField("name", "Enter a structure name.")
	}
	in.StructureGroup = strings.TrimSpace(in.StructureGroup)
	if !slices.Contains(validStructureKinds, in.Kind) {
		return in, invalidField("kind", "Choose a valid structure kind.")
	}
	if math.IsNaN(in.BaseElevationM) || math.IsInf(in.BaseElevationM, 0) ||
		in.BaseElevationM < ElevationMinM || in.BaseElevationM > ElevationMaxM {
		return in, invalidField("baseElevationM", "Base elevation must be between -50 m and 200 m.")
	}
	if math.IsNaN(in.TopElevationM) || math.IsInf(in.TopElevationM, 0) ||
		in.TopElevationM < ElevationMinM || in.TopElevationM > ElevationMaxM {
		return in, invalidField("topElevationM", "Top elevation must be between -50 m and 200 m.")
	}
	if in.TopElevationM <= in.BaseElevationM {
		return in, invalidField("topElevationM", "Top elevation must be higher than base elevation.")
	}
	in.Color = strings.TrimSpace(in.Color)
	if in.Color != "" && !hexColorRe.MatchString(in.Color) {
		return in, invalidField("color", "Use a 6-digit hex color like #64748b.")
	}
	return in, nil
}

func stripCRS84(geojson string) (out string, hasCRS bool, err error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(geojson), &m); err != nil {
		return "", false, invalidField("geom", "The shape is not valid GeoJSON.")
	}
	raw, ok := m["crs"]
	if !ok || string(raw) == "null" {
		return geojson, false, nil
	}
	var crs struct {
		Properties struct {
			Name string `json:"name"`
		} `json:"properties"`
	}
	_ = json.Unmarshal(raw, &crs)
	if !slices.Contains(crs84Names, strings.TrimSpace(crs.Properties.Name)) {
		return geojson, true, nil
	}
	delete(m, "crs")
	b, err := json.Marshal(m)
	if err != nil {
		return "", false, err
	}
	return string(b), false, nil
}

func normalizeStructureGeom(ctx context.Context, q *gen.Queries, geojson string) (string, error) {
	var g struct {
		Type        string          `json:"type"`
		Coordinates json.RawMessage `json:"coordinates"`
	}
	if err := json.Unmarshal([]byte(geojson), &g); err != nil {
		return "", invalidField("geom", "The shape is not valid GeoJSON.")
	}
	var coords []any
	if !slices.Contains([]string{"Polygon", "MultiPolygon"}, g.Type) ||
		json.Unmarshal(g.Coordinates, &coords) != nil || len(coords) == 0 {
		return "", invalidField("geom", "The shape must be a Polygon or MultiPolygon.")
	}
	cleaned, hasCRS, err := stripCRS84(geojson)
	if err != nil {
		return "", err
	}
	if err := q.SavepointGeomCheck(ctx); err != nil {
		return "", err
	}
	row, err := q.CheckGeoJSON(ctx, cleaned)
	if err != nil {
		if pgerr.IsPgError(err) {
			if rb := q.RollbackGeomCheck(ctx); rb != nil {
				return "", rb
			}
			_ = q.ReleaseGeomCheck(ctx)
			return "", invalidField("geom", "The shape could not be read. Draw it again.")
		}
		return "", err
	}
	if err := q.ReleaseGeomCheck(ctx); err != nil {
		return "", err
	}
	switch {
	case !slices.Contains([]string{"POLYGON", "MULTIPOLYGON"}, row.GeomType):
		return "", invalidField("geom", "The shape must be a Polygon or MultiPolygon.")
	case hasCRS && row.SourceSrid == 0:
		return "", invalidField("geom", "The shape uses an unknown coordinate system. Export it in WGS84 (EPSG:4326).")
	case row.IsEmpty:
		return "", invalidField("geom", "The shape is empty. Draw it again.")
	case !row.IsValid:
		return "", invalidField("geom", "The shape is not valid: its edges cross or it has too few corners.")
	case row.Xmin < -180 || row.Xmax > 180 || row.Ymin < -90 || row.Ymax > 90:
		return "", invalidField("geom", "The shape is outside WGS84 bounds (longitude -180 to 180, latitude -90 to 90).")
	}
	return row.Geojson4326, nil
}

func auditStructureMutation(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor Actor, action string, detail map[string]any) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	return q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
		TenantID:        tid,
		ActorUserID:     pgUUID(actor.UserID),
		ActorIdentityID: pgUUID(actor.IdentityID),
		ActorEmail:      actor.Email,
		Action:          action,
		Detail:          b,
	})
}

// ListStructures returns all waterfront structures for the tenant.
func (s *Service) ListStructures(ctx context.Context, tid uuid.UUID) ([]WaterfrontStructure, error) {
	var out []WaterfrontStructure
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListWaterfrontStructures(ctx)
		if e != nil {
			return e
		}
		out = make([]WaterfrontStructure, 0, len(rows))
		for _, r := range rows {
			out = append(out, WaterfrontStructure{
				ID:             r.ID,
				Name:           r.Name,
				StructureGroup: r.StructureGroup,
				Kind:           r.Kind,
				GeomJSON:       r.GeomJson,
				BaseElevationM: r.BaseElevationM,
				TopElevationM:  r.TopElevationM,
				Color:          r.Color,
			})
		}
		return nil
	})
	return out, err
}

// ListArchivedStructures returns soft-deleted waterfront structures for the tenant.
func (s *Service) ListArchivedStructures(ctx context.Context, tid uuid.UUID) ([]WaterfrontStructure, error) {
	var out []WaterfrontStructure
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListArchivedWaterfrontStructures(ctx)
		if e != nil {
			return e
		}
		out = make([]WaterfrontStructure, 0, len(rows))
		for _, r := range rows {
			out = append(out, WaterfrontStructure{
				ID:             r.ID,
				Name:           r.Name,
				StructureGroup: r.StructureGroup,
				Kind:           r.Kind,
				GeomJSON:       r.GeomJson,
				BaseElevationM: r.BaseElevationM,
				TopElevationM:  r.TopElevationM,
				Color:          r.Color,
				RemovedAt:      pgTimestamptzToPtr(r.RemovedAt),
			})
		}
		return nil
	})
	return out, err
}

// CreateStructure validates and stores a waterfront structure part, recording audit and feed events.
func (s *Service) CreateStructure(ctx context.Context, tid uuid.UUID, actor Actor, raw StructureInput) (WaterfrontStructure, error) {
	in, err := validateStructureFields(raw)
	if err != nil {
		return WaterfrontStructure{}, err
	}
	var out WaterfrontStructure
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		geom4326, e := normalizeStructureGeom(ctx, q, in.GeomJSON)
		if e != nil {
			return e
		}
		r, e := q.InsertWaterfrontStructure(ctx, gen.InsertWaterfrontStructureParams{
			TenantID:       tid,
			Name:           in.Name,
			StructureGroup: in.StructureGroup,
			Kind:           in.Kind,
			Geom:           geom4326,
			BaseElevationM: in.BaseElevationM,
			TopElevationM:  in.TopElevationM,
			Color:          in.Color,
		})
		if e != nil {
			return e
		}
		out = WaterfrontStructure{
			ID:             r.ID,
			Name:           r.Name,
			StructureGroup: r.StructureGroup,
			Kind:           r.Kind,
			GeomJSON:       r.GeomJson,
			BaseElevationM: r.BaseElevationM,
			TopElevationM:  r.TopElevationM,
			Color:          r.Color,
		}
		detail := map[string]any{
			"structureId":    r.ID,
			"name":           r.Name,
			"structureGroup": r.StructureGroup,
			"kind":           r.Kind,
		}
		if e := auditStructureMutation(ctx, q, tid, actor, "waterfront_structure.created", detail); e != nil {
			return e
		}
		return recordHarbor(ctx, q, tid, "added the structure"+named(r.Name), detail)
	})
	return out, err
}

// UpdateStructure validates and updates an existing waterfront structure part.
func (s *Service) UpdateStructure(ctx context.Context, tid, id uuid.UUID, actor Actor, raw StructureInput) (WaterfrontStructure, error) {
	in, err := validateStructureFields(raw)
	if err != nil {
		return WaterfrontStructure{}, err
	}
	var out WaterfrontStructure
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		geom4326, e := normalizeStructureGeom(ctx, q, in.GeomJSON)
		if e != nil {
			return e
		}
		r, e := q.UpdateWaterfrontStructure(ctx, gen.UpdateWaterfrontStructureParams{
			ID:             id,
			Name:           in.Name,
			StructureGroup: in.StructureGroup,
			Kind:           in.Kind,
			Geom:           geom4326,
			BaseElevationM: in.BaseElevationM,
			TopElevationM:  in.TopElevationM,
			Color:          in.Color,
		})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrStructureNotFound
		} else if e != nil {
			return e
		}
		out = WaterfrontStructure{
			ID:             r.ID,
			Name:           r.Name,
			StructureGroup: r.StructureGroup,
			Kind:           r.Kind,
			GeomJSON:       r.GeomJson,
			BaseElevationM: r.BaseElevationM,
			TopElevationM:  r.TopElevationM,
			Color:          r.Color,
		}
		detail := map[string]any{
			"structureId":    r.ID,
			"name":           r.Name,
			"structureGroup": r.StructureGroup,
			"kind":           r.Kind,
		}
		if e := auditStructureMutation(ctx, q, tid, actor, "waterfront_structure.updated", detail); e != nil {
			return e
		}
		return recordHarbor(ctx, q, tid, "changed the structure"+named(r.Name), detail)
	})
	return out, err
}

// DeleteStructure deletes a waterfront structure part for the tenant.
func (s *Service) DeleteStructure(ctx context.Context, tid, id uuid.UUID, actor Actor) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		r, e := q.DeleteWaterfrontStructure(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrStructureNotFound
		} else if e != nil {
			return e
		}
		detail := map[string]any{
			"structureId":    r.ID,
			"name":           r.Name,
			"structureGroup": r.StructureGroup,
			"kind":           r.Kind,
		}
		if e := auditStructureMutation(ctx, q, tid, actor, "waterfront_structure.deleted", detail); e != nil {
			return e
		}
		return recordHarbor(ctx, q, tid, "deleted the structure"+named(r.Name), detail)
	})
}

// RestoreStructure restores a soft-deleted waterfront structure part for the tenant.
func (s *Service) RestoreStructure(ctx context.Context, tid, id uuid.UUID, actor Actor) (WaterfrontStructure, error) {
	var out WaterfrontStructure
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		r, e := q.RestoreWaterfrontStructure(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrStructureNotFound
		} else if e != nil {
			return e
		}
		out = WaterfrontStructure{
			ID:             r.ID,
			Name:           r.Name,
			StructureGroup: r.StructureGroup,
			Kind:           r.Kind,
			GeomJSON:       r.GeomJson,
			BaseElevationM: r.BaseElevationM,
			TopElevationM:  r.TopElevationM,
			Color:          r.Color,
		}
		detail := map[string]any{
			"structureId":    r.ID,
			"name":           r.Name,
			"structureGroup": r.StructureGroup,
			"kind":           r.Kind,
		}
		if e := auditStructureMutation(ctx, q, tid, actor, "waterfront_structure.restored", detail); e != nil {
			return e
		}
		return recordHarbor(ctx, q, tid, "restored the structure"+named(r.Name), detail)
	})
	return out, err
}
