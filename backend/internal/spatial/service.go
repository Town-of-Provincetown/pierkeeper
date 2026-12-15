// Package spatial holds the harbor geospatial domain: the authoritative
// mooring-placement validation engine, the /map assembly (with the server-side
// ownership-visibility policy), and admin CRUD.
package spatial

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

type Service struct {
	store           *db.Store
	blob            storage.Store
	servicerChecker ServicerAssignmentChecker
}

func NewService(store *db.Store) *Service { return &Service{store: store} }

// SetBlob configures object storage for PATON field-check verification photos.
func (s *Service) SetBlob(blob storage.Store) { s.blob = blob }

// SetServicerChecker injects the Mooring Servicer assignment checker (#44 seam).
func (s *Service) SetServicerChecker(checker ServicerAssignmentChecker) *Service {
	s.servicerChecker = checker
	return s
}

// ---------- validation ----------

type ValidationResult struct {
	Valid   bool     `json:"valid"`
	Reasons []string `json:"reasons"`
	// Message and Field describe why placement was refused when Valid is false.
	Message *string `json:"message,omitempty"`
	Field   *string `json:"field,omitempty"`
	// MooringFieldID is the field that contains the point (resolved server-side), or nil
	// when the point is outside every field. Carried so the apply flow can store it on the
	// application without a second round-trip.
	MooringFieldID *uuid.UUID `json:"-"`
	// RadiusM is the candidate's swing-circle radius (meters) when a chosen vessel or LOA
	// resolved one, else nil. Computed from the LOA + the harbor's allowance, and threaded
	// into the two-sided placement check.
	RadiusM *float64 `json:"radiusM,omitempty"`
	// MinDepthM is the conservative low-water depth (meters) of the SHALLOWEST water the
	// candidate's swing circle sweeps (low_water_offset − max elevation over the circle), or
	// nil when there's no depth survey / no radius / the circle sweeps no surveyed cells.
	MinDepthM *float64 `json:"minDepthM,omitempty"`
}

// ValidateOptions carries optional sizing and exclusion overrides for ValidatePlacement.
type ValidateOptions struct {
	VesselID         *uuid.UUID
	ActingIdentityID *uuid.UUID
	VesselLoaFt      *float64
	DraftFt          *float64
	RadiusM          *float64
	ExcludeMooringID *uuid.UUID
}

// Validate runs the authoritative server-side placement check for the tenant: a point
// is valid iff inside some mooring field, outside every restricted area, and not within
// any existing mooring's reserved radius (meters). The mooring field is the placement
// gate (it replaced the harbor boundary). Runs under RLS.
func (s *Service) Validate(ctx context.Context, tenantID uuid.UUID, pointGeoJSON string, vesselID *uuid.UUID, actingIdentityID *uuid.UUID, vesselLoaFt *float64) (ValidationResult, error) {
	return s.ValidatePlacement(ctx, tenantID, pointGeoJSON, ValidateOptions{
		VesselID:         vesselID,
		ActingIdentityID: actingIdentityID,
		VesselLoaFt:      vesselLoaFt,
	})
}

// ValidatePlacement runs the placement check with optional LOA, draft override, explicit
// swing radius override, and self-mooring exclusion (for dragging an existing mooring).
func (s *Service) ValidatePlacement(ctx context.Context, tenantID uuid.UUID, pointGeoJSON string, opts ValidateOptions) (ValidationResult, error) {
	res := ValidationResult{Reasons: []string{}}
	cleanPoint, err := validateGeoJSONPoint(pointGeoJSON)
	if err != nil {
		return res, invalidMooringField("point", "Choose a valid map point.")
	}
	if opts.VesselLoaFt != nil {
		loa := *opts.VesselLoaFt
		if math.IsNaN(loa) || math.IsInf(loa, 0) || loa <= 0 || loa > MaxVesselLoaFt {
			return res, invalidMooringField("vesselLoaFt", "Vessel length must be greater than 0 and at most 1000 ft.")
		}
	}
	if opts.DraftFt != nil {
		d := *opts.DraftFt
		if math.IsNaN(d) || math.IsInf(d, 0) || d < 0 || d > MaxVesselDraftFt {
			return res, invalidMooringField("draftFt", "Vessel draft must be 0 or more and at most 100 ft.")
		}
	}
	if opts.RadiusM != nil {
		r := *opts.RadiusM
		if math.IsNaN(r) || math.IsInf(r, 0) || r < 0 || r > MaxReservedRadiusM {
			return res, invalidMooringField("radiusM", "Reserved radius must be 0 or more and at most 1000 m.")
		}
	}
	if opts.ExcludeMooringID != nil && *opts.ExcludeMooringID == uuid.Nil {
		return res, invalidMooringField("excludeMooringId", "Choose a valid mooring.")
	}
	err = s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		allowance := DefaultSwingAllowanceM
		if opts.VesselID != nil || opts.VesselLoaFt != nil {
			if st, se := q.GetHarborSettings(ctx, tenantID); se == nil {
				allowance = st.MooringSwingAllowanceM
			} else if !errors.Is(se, pgx.ErrNoRows) {
				return se
			}
		}
		// Resolve the candidate swing radius from the active holder-scoped vessel's LOA,
		// falling back to explicit radiusM / vesselLoaFt when no active vessel resolved.
		rc := 0.0
		draftM := 0.0
		vesselResolved := false
		if opts.VesselID != nil && opts.ActingIdentityID != nil {
			v, e := q.GetVesselForIdentity(ctx, gen.GetVesselForIdentityParams{ID: *opts.VesselID, IdentityID: pgtype.UUID{Bytes: *opts.ActingIdentityID, Valid: true}})
			if e == nil {
				vesselResolved = true
				rc = SwingRadiusM(v.LengthFt, allowance)
				res.RadiusM = &rc
				// Resolve the vessel's draft (meters) for the too-shallow depth check.
				draftM = DraftMetersFromFieldValues(v.FieldValues)
				if draftM == 0 && opts.DraftFt != nil {
					draftM = *opts.DraftFt * feetToMeters
				}
			} else if !errors.Is(e, pgx.ErrNoRows) {
				return e
			}
		}
		if !vesselResolved {
			if opts.RadiusM != nil && *opts.RadiusM > 0 {
				rc = *opts.RadiusM
				res.RadiusM = &rc
			} else if opts.VesselLoaFt != nil {
				rc = SwingRadiusM(*opts.VesselLoaFt, allowance)
				res.RadiusM = &rc
			}
			if opts.DraftFt != nil {
				draftM = *opts.DraftFt * feetToMeters
			} else if opts.VesselLoaFt != nil {
				draftM = DefaultDraftMetersFromLoaFt(*opts.VesselLoaFt)
			}
		}
		row, e := q.ValidateMooringPoint(ctx, gen.ValidateMooringPointParams{
			Point:            cleanPoint,
			CandidateRadius:  rc,
			CandidateDraftM:  draftM,
			ExcludeMooringID: pgUUID(opts.ExcludeMooringID),
		})
		if e != nil {
			return e
		}
		res.Reasons = ReasonsFor(row.InMooringField, row.InRestricted, row.TooClose, row.TooShallow)
		res.MinDepthM = row.MinDepthM
		res.Valid = len(res.Reasons) == 0
		if !res.Valid {
			msg := PlacementMessage(res.Reasons)
			fld := "point"
			res.Message = &msg
			res.Field = &fld
		}
		// Resolve the containing field (oldest wins). Only needed when inside a field.
		if row.InMooringField {
			fid, fe := q.FieldContainingPoint(ctx, cleanPoint)
			if errors.Is(fe, pgx.ErrNoRows) {
				return nil
			} else if fe != nil {
				return fe
			}
			res.MooringFieldID = &fid
		}
		return nil
	})
	return res, err
}

// DepthAtPoint returns the surveyed depth-below-MLLW (meters) at a single 4326 lng/lat for the
// live hover readout, or nil when there is no survey or the point is outside coverage. Runs
// under RLS. The point is marshaled to GeoJSON to match the query's text input.
func (s *Service) DepthAtPoint(ctx context.Context, tenantID uuid.UUID, lng, lat float64) (*float64, error) {
	var depth *float64
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		pt, _ := json.Marshal(map[string]any{"type": "Point", "coordinates": []float64{lng, lat}})
		row, e := q.DepthAtPoint(ctx, string(pt))
		if errors.Is(e, pgx.ErrNoRows) {
			return nil // no survey
		} else if e != nil {
			return e
		}
		// off-coverage/NODATA → NULL → nil
		depth = row
		return nil
	})
	return depth, err
}

// ReasonsFor maps the placement-validation booleans to reason codes. Shared by the
// validate endpoint and the apply flow so the codes live in exactly one place. The first
// boolean is "inside a mooring field" (the placement gate); the last is "too shallow for
// the candidate's draft" (depth, safety-critical).
func ReasonsFor(inMooringField, inRestricted, tooClose, tooShallow bool) []string {
	reasons := []string{}
	if !inMooringField {
		reasons = append(reasons, "outside_mooring_field")
	}
	if inRestricted {
		reasons = append(reasons, "in_restricted_area")
	}
	if tooClose {
		reasons = append(reasons, "too_close_to_mooring")
	}
	if tooShallow {
		reasons = append(reasons, "too_shallow")
	}
	return reasons
}

// PlacementMessage formats placement-validation reason codes into one readable sentence.
func PlacementMessage(reasons []string) string {
	if len(reasons) == 0 {
		return ""
	}
	if len(reasons) == 1 && reasons[0] == "no_available_spot" {
		return "No open spot is available for this permit."
	}
	parts := make([]string, 0, len(reasons))
	for _, r := range reasons {
		switch r {
		case "outside_mooring_field":
			parts = append(parts, "outside the mooring fields")
		case "in_restricted_area":
			parts = append(parts, "in a restricted area")
		case "too_close_to_mooring":
			parts = append(parts, "too close to another mooring")
		case "too_shallow":
			parts = append(parts, "too shallow for this boat")
		case "no_available_spot":
			parts = append(parts, "no open spot is available")
		default:
			parts = append(parts, strings.ReplaceAll(r, "_", " "))
		}
	}
	return "That location is not allowed: " + strings.Join(parts, ", ") + "."
}

// ---------- /map assembly ----------

type MapSettings struct {
	CenterLng              *float64 `json:"centerLng"`
	CenterLat              *float64 `json:"centerLat"`
	DefaultZoom            float64  `json:"defaultZoom"`
	DefaultReservedRadiusM float64  `json:"defaultReservedRadiusM"`
	OwnershipVisibility    string   `json:"ownershipVisibility"`
	MooringSwingAllowanceM float64  `json:"mooringSwingAllowanceM"`
	// DepthSafetyMarginM is the under-keel safety margin (m) added to a vessel's draft for
	// the too-shallow check (default DefaultDepthSafetyMarginM).
	DepthSafetyMarginM float64 `json:"depthSafetyMarginM"`
	// DepthUnit is the per-municipality depth DISPLAY unit ("ft" default | "m"); depth is
	// always stored/computed in meters — this is presentation only.
	DepthUnit string `json:"depthUnit"`
	// HasDepthSurvey reports whether the tenant has an active bathymetry survey driving the
	// depth term; DepthCoverage carries its extent as GeoJSON when present (else null).
	HasDepthSurvey bool            `json:"hasDepthSurvey"`
	HasSonarSurvey bool            `json:"hasSonarSurvey"`
	DepthCoverage  json.RawMessage `json:"depthCoverage,omitempty"`
	// DepthRange is the active survey's MLLW-relative depth range (positive-down meters),
	// driving the depth-tile legend; nil when no survey.
	DepthRange *DepthRange `json:"depthRange,omitempty"`
	// Public harbor summary fields displayed on the Tideline town sheet (#344).
	Description string `json:"description,omitempty"`
	Season      string `json:"season,omitempty"`
	VHFChannel  string `json:"vhfChannel,omitempty"`
}

// DepthRange is the shallow→deep span (meters, positive-down below MLLW) of the active survey.
type DepthRange struct {
	MinM float64 `json:"minM"`
	MaxM float64 `json:"maxM"`
}

// PermitArea is an active area-mode permit type and its designated map geometry.
type PermitArea struct {
	ID       uuid.UUID       `json:"id"`
	Name     string          `json:"name"`
	Slug     string          `json:"slug"`
	AreaGeom json.RawMessage `json:"areaGeom"`
}

type MapData struct {
	Settings        MapSettings       `json:"settings"`
	Harbors         FeatureCollection `json:"harbors"`        // named harbor boundary polygons
	ApprovedWaters  json.RawMessage   `json:"approvedWaters"` // GeoJSON geometry or null (union − restricted)
	RestrictedAreas FeatureCollection `json:"restrictedAreas"`
	Moorings        FeatureCollection `json:"moorings"`
	MooringFields   FeatureCollection `json:"mooringFields"`
	// Display-only survey vector layers imported from a GIS survey (NOT placement gates):
	// eelgrass beds (LineStrings) + mooring blocks (Points), each with popup properties.
	Eelgrass      FeatureCollection `json:"eelgrass"`
	MooringBlocks FeatureCollection `json:"mooringBlocks"`
	// 3D waterfront structures (display-only polygons with base/top elevations).
	Structures FeatureCollection `json:"structures"`
	// Private aids to navigation (PATON) markers with latest check status.
	Patons FeatureCollection `json:"patons"`
	// Active area-mode permit types with their designated map shapes.
	PermitAreas []PermitArea `json:"permitAreas"`
	// Applications currently waiting or offered across the municipality's waitlists.
	WaitlistCount int `json:"waitlistCount"`
}

// GetMap assembles the full harbor render payload for the tenant. asAdmin controls
// whether mooring owner identity is exposed (admins always); otherwise the tenant's
// ownership_visibility policy applies (enforced here, server-side).
func (s *Service) GetMap(ctx context.Context, tenantID uuid.UUID, asAdmin bool) (MapData, error) {
	out := MapData{Harbors: newFC(), RestrictedAreas: newFC(), Moorings: newFC(), MooringFields: newFC(), Eelgrass: newFC(), MooringBlocks: newFC(), Structures: newFC(), Patons: newFC(), PermitAreas: []PermitArea{}}
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		// settings (defaults when no row)
		out.Settings = MapSettings{DefaultZoom: 14, DefaultReservedRadiusM: 15, OwnershipVisibility: "occupancy_only", MooringSwingAllowanceM: DefaultSwingAllowanceM, DepthSafetyMarginM: DefaultDepthSafetyMarginM, DepthUnit: DefaultDepthUnit}
		if st, e := q.GetHarborSettings(ctx, tenantID); e == nil {
			out.Settings = MapSettings{
				CenterLng: st.CenterLng, CenterLat: st.CenterLat, DefaultZoom: st.DefaultZoom,
				DefaultReservedRadiusM: st.DefaultReservedRadiusM, OwnershipVisibility: st.OwnershipVisibility,
				MooringSwingAllowanceM: st.MooringSwingAllowanceM, DepthSafetyMarginM: st.DepthSafetyMarginM,
				DepthUnit: depthUnitOr(st.DepthUnit),
				Description: st.Description, Season: st.Season, VHFChannel: st.VhfChannel,
			}
		} else if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		policy := out.Settings.OwnershipVisibility

		// depth survey presence + coverage extent (drives the too-shallow term + the rendered
		// coverage layer). No survey → hasDepthSurvey stays false, depthCoverage stays null.
		if ds, e := q.GetDepthSurveyForTenant(ctx, tenantID); e == nil {
			out.Settings.HasDepthSurvey = true
			if ds.ExtentJson != "" {
				out.Settings.DepthCoverage = json.RawMessage(ds.ExtentJson)
			}
			if ds.MinDepthM != nil && ds.MaxDepthM != nil {
				out.Settings.DepthRange = &DepthRange{MinM: *ds.MinDepthM, MaxM: *ds.MaxDepthM}
			}
		} else if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}

		// sonar survey presence (drives the display-only imagery toggle; no coverage layer)
		if _, e := q.GetSonarSurveyForTenant(ctx, tenantID); e == nil {
			out.Settings.HasSonarSurvey = true
		} else if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}

		// harbors (named boundary polygons) + approved waters (union − restricted)
		hs, e := q.ListHarbors(ctx)
		if e != nil {
			return e
		}
		for _, h := range hs {
			out.Harbors.Features = append(out.Harbors.Features,
				feat(h.GeomJson, map[string]any{"id": h.ID.String(), "name": h.Name}))
		}
		if aw, e := q.GetApprovedWatersGeoJSON(ctx); e == nil && aw != "" {
			out.ApprovedWaters = json.RawMessage(aw)
		} else if e != nil {
			return e
		}

		// restricted areas + mooring fields
		ras, e := q.ListRestrictedAreas(ctx)
		if e != nil {
			return e
		}
		for _, r := range ras {
			out.RestrictedAreas.Features = append(out.RestrictedAreas.Features,
				feat(r.GeomJson, map[string]any{"id": r.ID.String(), "name": r.Name}))
		}
		cbs, e := q.ListMooringFields(ctx)
		if e != nil {
			return e
		}
		var fieldWaitCounts map[uuid.UUID]int32
		if asAdmin {
			wrows, we := q.CountWaitingByMooringField(ctx)
			if we != nil {
				return we
			}
			fieldWaitCounts = make(map[uuid.UUID]int32, len(wrows))
			for _, wr := range wrows {
				if wr.MooringFieldID.Valid {
					fieldWaitCounts[uuid.UUID(wr.MooringFieldID.Bytes)] = wr.WaitingCount
				}
			}
		}
		for _, c := range cbs {
			props := map[string]any{
				"id":           c.ID.String(),
				"name":         c.Name,
				"waitlistOpen": c.WaitlistOpen,
			}
			if asAdmin {
				props["waitingCount"] = int(fieldWaitCounts[c.ID])
			}
			out.MooringFields.Features = append(out.MooringFields.Features,
				feat(c.GeomJson, props))
		}

		// moorings (owner info gated by policy). Both admin (ListMoorings) and visitor
		// (ListPublicMoorings) reads keep expired, removed, and derelict moorings visible.
		ms, e := listMooringsForMap(ctx, q, asAdmin)
		if e != nil {
			return e
		}
		for _, m := range ms {
			props := ownerProps(asAdmin, policy, m.Status, m.PhysicalState, m.OwnerName, pgUUIDToStr(m.OwnerUserID))
			props["id"] = m.ID.String()
			props["label"] = m.Label
			if m.ReservedRadiusM != nil {
				props["reservedRadiusM"] = *m.ReservedRadiusM
			}
			if asAdmin || policy != "fully_hidden" {
				if m.UseClass != nil {
					props["useClass"] = *m.UseClass
				}
				if m.Season != nil {
					props["season"] = *m.Season
				}
				if m.RatedCapacityFt != nil {
					props["ratedCapacityFt"] = *m.RatedCapacityFt
				}
				if m.TransientUse != nil {
					props["transientUse"] = *m.TransientUse
				}
				if m.MeasuredDepthM != nil {
					props["measuredDepthM"] = *m.MeasuredDepthM
				}
				if m.ShallowestSwingDepthM != nil {
					props["shallowestSwingDepthM"] = *m.ShallowestSwingDepthM
				}
			}
			if asAdmin && len(m.FieldValues) > 0 {
				props["fieldValues"] = m.FieldValues
			}
			// Vessel + permit info is public for assigned moorings (everyone sees it when
			// they click a mooring). Owner email stays admin-only.
			if m.Status == "assigned" {
				if m.VesselName != "" {
					props["vesselName"] = m.VesselName
				}
				if m.VesselType != "" {
					props["vesselType"] = m.VesselType
				}
				if m.VesselLoaFt != nil {
					props["vesselLoaFt"] = *m.VesselLoaFt
				}
				if m.HolderName != "" {
					props["holderName"] = m.HolderName
				}
				if m.PermitNumber != "" {
					props["permitNumber"] = m.PermitNumber
				}
			}
			if asAdmin && m.OwnerEmail != nil {
				props["ownerEmail"] = *m.OwnerEmail
			}
			out.Moorings.Features = append(out.Moorings.Features, feat(m.GeomJson, props))
		}

		// Survey display layers (eelgrass beds + mooring blocks): display-only, with popup
		// properties decoded from the stored jsonb. Mirror the restricted/mooring-field loops.
		eg, e := q.ListSurveyFeaturesByKind(ctx, "eelgrass")
		if e != nil {
			return e
		}
		for _, r := range eg {
			props := decodeProps(r.Properties)
			props["id"] = r.ID.String()
			out.Eelgrass.Features = append(out.Eelgrass.Features, feat(r.GeomJson, props))
		}
		mb, e := q.ListSurveyFeaturesByKind(ctx, "mooring_block")
		if e != nil {
			return e
		}
		for _, r := range mb {
			props := decodeProps(r.Properties)
			props["id"] = r.ID.String()
			out.MooringBlocks.Features = append(out.MooringBlocks.Features, feat(r.GeomJson, props))
		}
		sts, e := q.ListWaterfrontStructures(ctx)
		if e != nil {
			return e
		}
		for _, st := range sts {
			out.Structures.Features = append(out.Structures.Features, feat(st.GeomJson, map[string]any{
				"id":             st.ID.String(),
				"name":           st.Name,
				"structureGroup": st.StructureGroup,
				"kind":           st.Kind,
				"baseElevationM": st.BaseElevationM,
				"topElevationM":  st.TopElevationM,
				"color":          st.Color,
			}))
		}
		patonRows, e := q.ListPatons(ctx)
		if e != nil {
			return e
		}
		for _, p := range patonRows {
			props := map[string]any{
				"id":                     p.ID.String(),
				"aidName":                p.AidName,
				"llnrOrLocalId":          p.LlnrOrLocalID,
				"waterway":               p.Waterway,
				"structureType":          p.StructureType,
				"colorAndDaymark":        p.ColorAndDaymark,
				"characteristicOrSignal": p.CharacteristicOrSignal,
				"seasonalDates":          p.SeasonalDates,
				"latestStatus":           p.LatestStatus,
				"checkCount":             p.CheckCount,
			}
			if p.LatestCheckedAt.Valid {
				props["latestCheckedAt"] = p.LatestCheckedAt.Time.UTC().Format(time.RFC3339)
				props["latestDistanceM"] = p.LatestDistanceM
			}
			if asAdmin && p.OwnerContact != "" {
				props["ownerContact"] = p.OwnerContact
			}
			out.Patons.Features = append(out.Patons.Features, feat(p.PermittedPointJson, props))
		}
		areaRows, e := q.ListPermitAreasForMap(ctx)
		if e != nil {
			return e
		}
		for _, pa := range areaRows {
			out.PermitAreas = append(out.PermitAreas, PermitArea{
				ID:       pa.ID,
				Name:     pa.Name,
				Slug:     pa.Slug,
				AreaGeom: json.RawMessage(pa.AreaGeomJson),
			})
		}
		wc, e := q.CountWaitlistedApplications(ctx)
		if e != nil {
			return e
		}
		out.WaitlistCount = int(wc)
		return nil
	})
	return out, err
}

// mapMooring is the common shape the /map mooring loop consumes, so the admin (ListMoorings)
// and public (ListPublicMoorings) reads converge.
type mapMooring struct {
	ID              uuid.UUID
	GeomJson        string
	ReservedRadiusM *float64
	Status          string
	Tenure          string
	PhysicalState   string
	OwnerUserID     pgtype.UUID
	Label           string
	PermitNumber    string
	HolderName      string
	VesselName      string
	VesselType      string
	VesselLoaFt     *float64
	UseClass        *string
	Season          *string
	RatedCapacityFt       *float64
	TransientUse          *bool
	MeasuredDepthM        *float64
	ShallowestSwingDepthM *float64
	FieldValues           map[string]any
	OwnerName             *string
	OwnerEmail            *string
}

// listMooringsForMap reads the tenant's moorings for the /map payload. Both ListMoorings and
// ListPublicMoorings select the same columns and keep expired, removed, and derelict moorings visible.
func listMooringsForMap(ctx context.Context, q *gen.Queries, asAdmin bool) ([]mapMooring, error) {
	if asAdmin {
		rows, e := q.ListMoorings(ctx)
		if e != nil {
			return nil, e
		}
		out := make([]mapMooring, len(rows))
		for i, m := range rows {
			out[i] = mapMooring{
				ID: m.ID, GeomJson: m.GeomJson, ReservedRadiusM: m.ReservedRadiusM, Status: m.DerivedTenure, Tenure: m.DerivedTenure,
				PhysicalState: m.PhysicalState, OwnerUserID: m.OwnerUserID, Label: m.Label,
				PermitNumber: m.PermitNumber, HolderName: m.HolderName, VesselName: m.VesselName,
				VesselType: m.VesselType, VesselLoaFt: m.VesselLoaFt, UseClass: m.UseClass,
				Season: m.Season, RatedCapacityFt: m.RatedCapacityFt, TransientUse: m.TransientUse,
				MeasuredDepthM: m.MeasuredDepthM, ShallowestSwingDepthM: m.ShallowestSwingDepthM,
				FieldValues: decodeProps(m.FieldValues), OwnerName: m.OwnerName, OwnerEmail: m.OwnerEmail,
			}
		}
		return out, nil
	}
	rows, e := q.ListPublicMoorings(ctx)
	if e != nil {
		return nil, e
	}
	out := make([]mapMooring, len(rows))
	for i, m := range rows {
		out[i] = mapMooring{
			ID: m.ID, GeomJson: m.GeomJson, ReservedRadiusM: m.ReservedRadiusM, Status: m.DerivedTenure, Tenure: m.DerivedTenure,
			PhysicalState: m.PhysicalState, OwnerUserID: m.OwnerUserID, Label: m.Label,
			PermitNumber: m.PermitNumber, HolderName: m.HolderName, VesselName: m.VesselName,
			VesselType: m.VesselType, VesselLoaFt: m.VesselLoaFt, UseClass: m.UseClass,
			Season: m.Season, RatedCapacityFt: m.RatedCapacityFt, TransientUse: m.TransientUse,
			MeasuredDepthM: m.MeasuredDepthM, ShallowestSwingDepthM: m.ShallowestSwingDepthM,
			FieldValues: decodeProps(m.FieldValues), OwnerName: m.OwnerName, OwnerEmail: m.OwnerEmail,
		}
	}
	return out, nil
}

// AsMap renders MapData into the loosely-typed structure the generated API response
// expects (geometry/collections as JSON objects).
func (d MapData) AsMap() map[string]any { return asMap(d) }

// ---------- admin CRUD ----------

type Area struct {
	ID           uuid.UUID  `json:"id"`
	Name         string     `json:"name"`
	GeomJSON     string     `json:"geom"`
	WaitlistOpen *bool      `json:"waitlistOpen,omitempty"`
	RemovedAt    *time.Time `json:"removedAt,omitempty"`
}

var (
	// ValidMooringPhysicalStates lists the allowed physical_state values on moorings.
	ValidMooringPhysicalStates = []string{
		"unknown", "planned", "set_in_service", "out_of_water", "damaged", "derelict", "removed",
	}
	// ValidMooringStatuses lists the allowed permit-tenure status values on moorings.
	ValidMooringStatuses = []string{
		"available", "applied_for", "assigned", "inactive", "expired_reserved", "expired", "removed", "derelict",
	}
)

type Mooring struct {
	ID              uuid.UUID      `json:"id"`
	GeomJSON        string         `json:"geom"`
	ReservedRadiusM *float64       `json:"reservedRadiusM"`
	Status          string         `json:"status"`
	Tenure          string         `json:"tenure"`
	PhysicalState   string         `json:"physicalState"`
	OwnerUserID     *string        `json:"ownerUserId"`
	Label           string         `json:"label"`
	UseClass        *string        `json:"useClass,omitempty"`
	Season          *string        `json:"season,omitempty"`
	RatedCapacityFt *float64       `json:"ratedCapacityFt,omitempty"`
	TransientUse          *bool          `json:"transientUse,omitempty"`
	MeasuredDepthM        *float64       `json:"measuredDepthM,omitempty"`
	ShallowestSwingDepthM *float64       `json:"shallowestSwingDepthM,omitempty"`
	FieldValues           map[string]any `json:"fieldValues"`
	RemovedAt             *time.Time     `json:"removedAt,omitempty"`
}

// MooringFieldsInput holds the optional physical state, hybrid columns, and custom fields
// accepted when creating or updating a mooring. Clear* flags explicitly reset nullable
// hybrid columns to NULL on update while keeping false and 0 distinct from NULL.
type MooringFieldsInput struct {
	PhysicalState              *string
	UseClass                   *string
	Season                     *string
	RatedCapacityFt            *float64
	TransientUse               *bool
	MeasuredDepthM             *float64
	ShallowestSwingDepthM      *float64
	FieldValues                *map[string]any
	ClearUseClass              bool
	ClearSeason                bool
	ClearRatedCapacityFt       bool
	ClearTransientUse          bool
	ClearMeasuredDepthM        bool
	ClearShallowestSwingDepthM bool
	ClearReservedRadiusM bool
}

type PickerUser struct {
	ID          uuid.UUID `json:"id"`
	Email       string    `json:"email"`
	DisplayName *string   `json:"displayName"`
}

// GetDepthSafetyMargin returns the tenant's current under-keel safety margin (m), or
// DefaultDepthSafetyMarginM when no settings row exists. Used by the settings PUT to
// preserve a tuned margin when the input omits it (a full-overwrite upsert otherwise zeroes
// the NOT NULL column).
func (s *Service) GetDepthSafetyMargin(ctx context.Context, tid uuid.UUID) (float64, error) {
	margin := DefaultDepthSafetyMarginM
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		st, e := q.GetHarborSettings(ctx, tid)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		} else if e != nil {
			return e
		}
		margin = st.DepthSafetyMarginM
		return nil
	})
	return margin, err
}

// GetDepthUnit returns the tenant's depth display unit ("ft"/"m"), defaulting to feet when no
// settings row exists. Used by the settings PUT to keep the existing unit when omitted (the
// upsert is a full overwrite — mirrors GetDepthSafetyMargin).
func (s *Service) GetDepthUnit(ctx context.Context, tid uuid.UUID) (string, error) {
	unit := DefaultDepthUnit
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		st, e := q.GetHarborSettings(ctx, tid)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		} else if e != nil {
			return e
		}
		unit = depthUnitOr(st.DepthUnit)
		return nil
	})
	return unit, err
}

// PublicDetails holds the public summary fields shown on the Tideline town sheet.
type PublicDetails struct {
	Description string
	Season      string
	VHFChannel  string
}

// GetPublicDetails returns the tenant's public harbor summary fields, or empty strings when no row exists.
func (s *Service) GetPublicDetails(ctx context.Context, tid uuid.UUID) (PublicDetails, error) {
	var out PublicDetails
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		st, e := q.GetHarborSettings(ctx, tid)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		} else if e != nil {
			return e
		}
		out = PublicDetails{
			Description: st.Description,
			Season:      st.Season,
			VHFChannel:  st.VhfChannel,
		}
		return nil
	})
	return out, err
}

func (s *Service) UpsertSettings(ctx context.Context, tid uuid.UUID, radius float64, visibility string, centerLng, centerLat *float64, zoom float64, allowanceM, marginM float64, depthUnit string, details PublicDetails) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if e := q.UpsertHarborSettings(ctx, gen.UpsertHarborSettingsParams{
			TenantID: tid, DefaultReservedRadiusM: radius, OwnershipVisibility: visibility,
			CenterLng: centerLng, CenterLat: centerLat, DefaultZoom: zoom,
			MooringSwingAllowanceM: allowanceM, DepthSafetyMarginM: marginM, DepthUnit: depthUnitOr(depthUnit),
			Description: details.Description, Season: details.Season, VhfChannel: details.VHFChannel,
		}); e != nil {
			return e
		}
		return recordHarbor(ctx, q, tid, "changed the harbor settings", map[string]any{
			"defaultReservedRadiusM": radius, "ownershipVisibility": visibility, "swingAllowanceM": allowanceM,
			"depthSafetyMarginM": marginM, "depthUnit": depthUnitOr(depthUnit),
			"description": details.Description, "season": details.Season, "vhfChannel": details.VHFChannel})
	})
}

// Harbor is a named boundary area within a municipality.
type Harbor struct {
	ID        uuid.UUID  `json:"id"`
	Name      string     `json:"name"`
	GeomJSON  string     `json:"geom"`
	RemovedAt *time.Time `json:"removedAt,omitempty"`
}

func pgTimestamptzPtr(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

func auditSpatialCtx(ctx context.Context, q *gen.Queries, tid uuid.UUID, action string, detail map[string]any) error {
	var userID, identID *uuid.UUID
	var email string
	if id, ok := auth.IdentityFrom(ctx); ok && id != nil {
		email = id.RealEmail()
		if rid := id.RealIdentityID(); rid != uuid.Nil {
			identID = &rid
		}
		if uid := id.RealUserID(); uid != uuid.Nil {
			userID = &uid
		}
	}
	if identID == nil {
		identID = feed.CtxIdentityID(ctx)
	}
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	return q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
		TenantID:        tid,
		ActorUserID:     pgUUID(userID),
		ActorIdentityID: pgUUID(identID),
		ActorEmail:      email,
		Action:          action,
		Detail:          b,
	})
}

func deleteLabelVerb(kind, name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "deleted a " + kind
	}
	return "deleted the " + kind + " " + trimmed
}

func restoreLabelVerb(kind, name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "restored a " + kind
	}
	return "restored the " + kind + " " + trimmed
}

func (s *Service) ListHarbors(ctx context.Context, tid uuid.UUID) ([]Harbor, error) {
	var out []Harbor
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListHarbors(ctx)
		for _, r := range rows {
			out = append(out, Harbor{ID: r.ID, Name: r.Name, GeomJSON: r.GeomJson})
		}
		return e
	})
	return out, err
}

func (s *Service) ListArchivedHarbors(ctx context.Context, tid uuid.UUID) ([]Harbor, error) {
	var out []Harbor
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListArchivedHarbors(ctx)
		for _, r := range rows {
			out = append(out, Harbor{ID: r.ID, Name: r.Name, GeomJSON: r.GeomJson, RemovedAt: pgTimestamptzPtr(r.RemovedAt)})
		}
		return e
	})
	return out, err
}

func (s *Service) CreateHarbor(ctx context.Context, tid uuid.UUID, name, geomJSON string) (Harbor, error) {
	var out Harbor
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		r, e := q.CreateHarbor(ctx, gen.CreateHarborParams{TenantID: tid, Name: name, Geom: geomJSON})
		if e != nil {
			return e
		}
		out = Harbor{ID: r.ID, Name: r.Name, GeomJSON: r.GeomJson}
		return recordHarbor(ctx, q, tid, "added the harbor"+named(r.Name), map[string]any{"harborId": r.ID})
	})
	return out, err
}

// UpdateHarbor patches a harbor's name and/or boundary (nil = unchanged).
func (s *Service) UpdateHarbor(ctx context.Context, tid, id uuid.UUID, name, geomJSON *string) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		n, e := q.UpdateHarbor(ctx, gen.UpdateHarborParams{ID: id, Name: name, Geom: geomJSON})
		if e != nil {
			return e
		}
		if n == 0 {
			return ErrHarborNotFound
		}
		return recordHarbor(ctx, q, tid, "changed the harbor"+named(strOr(name)), map[string]any{"harborId": id, "boundary": geomJSON != nil})
	})
}

func (s *Service) DeleteHarbor(ctx context.Context, tid, id uuid.UUID) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		r, e := q.DeleteHarbor(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrHarborNotFound
		}
		if e != nil {
			return e
		}
		if e := auditSpatialCtx(ctx, q, tid, "harbor.delete", map[string]any{"harborId": r.ID, "name": r.Name}); e != nil {
			return e
		}
		return recordHarbor(ctx, q, tid, deleteLabelVerb("harbor", r.Name), map[string]any{"harborId": r.ID, "name": r.Name})
	})
}

func (s *Service) RestoreHarbor(ctx context.Context, tid, id uuid.UUID, newName *string) (Harbor, error) {
	if newName != nil {
		trimmed := strings.TrimSpace(*newName)
		if trimmed == "" {
			return Harbor{}, invalidField("name", "Enter a harbor name.")
		}
		newName = &trimmed
	}
	var out Harbor
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		cur, e := q.GetHarborForRestore(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrHarborNotFound
		}
		if e != nil {
			return e
		}
		effectiveName := cur.Name
		if newName != nil {
			effectiveName = *newName
		}
		if strings.TrimSpace(effectiveName) != "" {
			exists, e := q.ActiveHarborNameExists(ctx, gen.ActiveHarborNameExistsParams{ID: id, Name: effectiveName})
			if e != nil {
				return e
			}
			if exists {
				return invalidField("name", fmt.Sprintf("An active harbor named %q already exists. Enter a new name to restore this one.", strings.TrimSpace(effectiveName)))
			}
		}
		r, e := q.RestoreHarbor(ctx, gen.RestoreHarborParams{ID: id, Name: newName})
		if e != nil {
			return e
		}
		out = Harbor{ID: r.ID, Name: r.Name, GeomJSON: r.GeomJson}
		if e := auditSpatialCtx(ctx, q, tid, "harbor.restore", map[string]any{"harborId": r.ID, "name": r.Name}); e != nil {
			return e
		}
		return recordHarbor(ctx, q, tid, restoreLabelVerb("harbor", r.Name), map[string]any{"harborId": r.ID, "name": r.Name})
	})
	return out, err
}

func (s *Service) ListRestrictedAreas(ctx context.Context, tid uuid.UUID) ([]Area, error) {
	var out []Area
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListRestrictedAreas(ctx)
		for _, r := range rows {
			out = append(out, Area{ID: r.ID, Name: r.Name, GeomJSON: r.GeomJson})
		}
		return e
	})
	return out, err
}

func (s *Service) ListArchivedRestrictedAreas(ctx context.Context, tid uuid.UUID) ([]Area, error) {
	var out []Area
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListArchivedRestrictedAreas(ctx)
		for _, r := range rows {
			out = append(out, Area{ID: r.ID, Name: r.Name, GeomJSON: r.GeomJson, RemovedAt: pgTimestamptzPtr(r.RemovedAt)})
		}
		return e
	})
	return out, err
}

func (s *Service) CreateRestrictedArea(ctx context.Context, tid uuid.UUID, name, geomJSON string) (Area, error) {
	var a Area
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		r, e := q.CreateRestrictedArea(ctx, gen.CreateRestrictedAreaParams{TenantID: tid, Name: name, Geom: geomJSON})
		if e != nil {
			return e
		}
		a = Area{ID: r.ID, Name: r.Name, GeomJSON: r.GeomJson}
		return recordHarbor(ctx, q, tid, "added the restricted area"+named(r.Name), map[string]any{"areaId": r.ID})
	})
	return a, err
}

// UpdateRestrictedArea is a partial update: nil fields are left unchanged (COALESCE),
// so a rename can send only the name without disturbing the geometry.
func (s *Service) UpdateRestrictedArea(ctx context.Context, tid, id uuid.UUID, name, geomJSON *string) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		n, e := q.UpdateRestrictedArea(ctx, gen.UpdateRestrictedAreaParams{ID: id, Name: name, Geom: geomJSON})
		if e != nil {
			return e
		}
		if n == 0 {
			return ErrRestrictedAreaNotFound
		}
		return recordHarbor(ctx, q, tid, "changed the restricted area"+named(strOr(name)), map[string]any{"areaId": id, "shape": geomJSON != nil})
	})
}

func (s *Service) DeleteRestrictedArea(ctx context.Context, tid, id uuid.UUID) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		r, e := q.DeleteRestrictedArea(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrRestrictedAreaNotFound
		}
		if e != nil {
			return e
		}
		if e := auditSpatialCtx(ctx, q, tid, "restricted_area.delete", map[string]any{"areaId": r.ID, "name": r.Name}); e != nil {
			return e
		}
		return recordHarbor(ctx, q, tid, deleteLabelVerb("restricted area", r.Name), map[string]any{"areaId": r.ID, "name": r.Name})
	})
}

func (s *Service) RestoreRestrictedArea(ctx context.Context, tid, id uuid.UUID, newName *string) (Area, error) {
	if newName != nil {
		trimmed := strings.TrimSpace(*newName)
		if trimmed == "" {
			return Area{}, invalidField("name", "Enter a restricted area name.")
		}
		newName = &trimmed
	}
	var out Area
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		cur, e := q.GetRestrictedAreaForRestore(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrRestrictedAreaNotFound
		}
		if e != nil {
			return e
		}
		effectiveName := cur.Name
		if newName != nil {
			effectiveName = *newName
		}
		if strings.TrimSpace(effectiveName) != "" {
			exists, e := q.ActiveRestrictedAreaNameExists(ctx, gen.ActiveRestrictedAreaNameExistsParams{ID: id, Name: effectiveName})
			if e != nil {
				return e
			}
			if exists {
				return invalidField("name", fmt.Sprintf("An active restricted area named %q already exists. Enter a new name to restore this one.", strings.TrimSpace(effectiveName)))
			}
		}
		r, e := q.RestoreRestrictedArea(ctx, gen.RestoreRestrictedAreaParams{ID: id, Name: newName})
		if e != nil {
			return e
		}
		out = Area{ID: r.ID, Name: r.Name, GeomJSON: r.GeomJson}
		if e := auditSpatialCtx(ctx, q, tid, "restricted_area.restore", map[string]any{"areaId": r.ID, "name": r.Name}); e != nil {
			return e
		}
		return recordHarbor(ctx, q, tid, restoreLabelVerb("restricted area", r.Name), map[string]any{"areaId": r.ID, "name": r.Name})
	})
	return out, err
}

func (s *Service) ListMooringFields(ctx context.Context, tid uuid.UUID) ([]Area, error) {
	var out []Area
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListMooringFields(ctx)
		for _, r := range rows {
			w := r.WaitlistOpen
			out = append(out, Area{ID: r.ID, Name: r.Name, GeomJSON: r.GeomJson, WaitlistOpen: &w})
		}
		return e
	})
	return out, err
}

func (s *Service) ListArchivedMooringFields(ctx context.Context, tid uuid.UUID) ([]Area, error) {
	var out []Area
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListArchivedMooringFields(ctx)
		for _, r := range rows {
			w := r.WaitlistOpen
			out = append(out, Area{ID: r.ID, Name: r.Name, GeomJSON: r.GeomJson, WaitlistOpen: &w, RemovedAt: pgTimestamptzPtr(r.RemovedAt)})
		}
		return e
	})
	return out, err
}

func (s *Service) CreateMooringField(ctx context.Context, tid uuid.UUID, name, geomJSON string, waitlistOpen bool) (Area, error) {
	var a Area
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		r, e := q.CreateMooringField(ctx, gen.CreateMooringFieldParams{
			TenantID:     tid,
			Name:         name,
			Geom:         geomJSON,
			WaitlistOpen: waitlistOpen,
		})
		if e != nil {
			return e
		}
		w := r.WaitlistOpen
		a = Area{ID: r.ID, Name: r.Name, GeomJSON: r.GeomJson, WaitlistOpen: &w}
		return recordHarbor(ctx, q, tid, "added the mooring field"+named(r.Name), map[string]any{"fieldId": r.ID, "waitlistOpen": r.WaitlistOpen})
	})
	return a, err
}

// UpdateMooringField is a partial update: nil fields are left unchanged (COALESCE).
func (s *Service) UpdateMooringField(ctx context.Context, tid, id uuid.UUID, name, geomJSON *string, waitlistOpen *bool) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		n, e := q.UpdateMooringField(ctx, gen.UpdateMooringFieldParams{
			ID:           id,
			Name:         name,
			Geom:         geomJSON,
			WaitlistOpen: waitlistOpen,
		})
		if e != nil {
			return e
		}
		if n == 0 {
			return ErrMooringFieldNotFound
		}
		detail := map[string]any{"fieldId": id, "shape": geomJSON != nil}
		if waitlistOpen != nil {
			detail["waitlistOpen"] = *waitlistOpen
		}
		return recordHarbor(ctx, q, tid, "changed the mooring field"+named(strOr(name)), detail)
	})
}

func (s *Service) DeleteMooringField(ctx context.Context, tid, id uuid.UUID) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		r, e := q.DeleteMooringField(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrMooringFieldNotFound
		}
		if e != nil {
			return e
		}
		if e := auditSpatialCtx(ctx, q, tid, "mooring_field.delete", map[string]any{"fieldId": r.ID, "name": r.Name}); e != nil {
			return e
		}
		return recordHarbor(ctx, q, tid, deleteLabelVerb("mooring field", r.Name), map[string]any{"fieldId": r.ID, "name": r.Name})
	})
}

func (s *Service) RestoreMooringField(ctx context.Context, tid, id uuid.UUID, newName *string) (Area, error) {
	if newName != nil {
		trimmed := strings.TrimSpace(*newName)
		if trimmed == "" {
			return Area{}, invalidField("name", "Enter a mooring field name.")
		}
		newName = &trimmed
	}
	var out Area
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		cur, e := q.GetMooringFieldForRestore(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrMooringFieldNotFound
		}
		if e != nil {
			return e
		}
		effectiveName := cur.Name
		if newName != nil {
			effectiveName = *newName
		}
		if strings.TrimSpace(effectiveName) != "" {
			exists, e := q.ActiveMooringFieldNameExists(ctx, gen.ActiveMooringFieldNameExistsParams{ID: id, Name: effectiveName})
			if e != nil {
				return e
			}
			if exists {
				return invalidField("name", fmt.Sprintf("An active mooring field named %q already exists. Enter a new name to restore this one.", strings.TrimSpace(effectiveName)))
			}
		}
		r, e := q.RestoreMooringField(ctx, gen.RestoreMooringFieldParams{ID: id, Name: newName})
		if e != nil {
			return e
		}
		w := r.WaitlistOpen
		out = Area{ID: r.ID, Name: r.Name, GeomJSON: r.GeomJson, WaitlistOpen: &w}
		if e := auditSpatialCtx(ctx, q, tid, "mooring_field.restore", map[string]any{"fieldId": r.ID, "name": r.Name}); e != nil {
			return e
		}
		return recordHarbor(ctx, q, tid, restoreLabelVerb("mooring field", r.Name), map[string]any{"fieldId": r.ID, "name": r.Name})
	})
	return out, err
}

func validateMooringCoreWrite(status *string, radius *float64, extra MooringFieldsInput) (MooringFieldsInput, error) {
	if status != nil && !slices.Contains(ValidMooringStatuses, *status) {
		return extra, invalidMooringField("status", "Choose a valid mooring status.")
	}
	if extra.ClearReservedRadiusM {
		radius = nil
	} else if radius != nil && (math.IsNaN(*radius) || math.IsInf(*radius, 0) || *radius < 0) {
		return extra, invalidMooringField("reservedRadiusM", "Reserved radius must be 0 or more.")
	}
	if extra.PhysicalState != nil {
		ps := strings.TrimSpace(*extra.PhysicalState)
		if !slices.Contains(ValidMooringPhysicalStates, ps) {
			return extra, invalidMooringField("physicalState", "Choose a valid physical state.")
		}
		extra.PhysicalState = &ps
	}
	if extra.ClearUseClass {
		extra.UseClass = nil
	} else if extra.UseClass != nil {
		v := strings.TrimSpace(*extra.UseClass)
		if utf8.RuneCountInString(v) > 120 {
			return extra, invalidMooringField("useClass", "Keep the use class under 120 characters.")
		}
		extra.UseClass = &v
	}
	if extra.ClearSeason {
		extra.Season = nil
	} else if extra.Season != nil {
		v := strings.TrimSpace(*extra.Season)
		if utf8.RuneCountInString(v) > 120 {
			return extra, invalidMooringField("season", "Keep the season under 120 characters.")
		}
		extra.Season = &v
	}
	if extra.ClearRatedCapacityFt {
		extra.RatedCapacityFt = nil
	} else if extra.RatedCapacityFt != nil {
		c := *extra.RatedCapacityFt
		if math.IsNaN(c) || math.IsInf(c, 0) || c < 0 || c > 9999.99 {
			return extra, invalidMooringField("ratedCapacityFt", "Rated capacity must be between 0 and 9999.99 ft.")
		}
	}
	if extra.ClearTransientUse {
		extra.TransientUse = nil
	}
	if extra.ClearMeasuredDepthM {
		extra.MeasuredDepthM = nil
	} else if extra.MeasuredDepthM != nil {
		d := *extra.MeasuredDepthM
		if math.IsNaN(d) || math.IsInf(d, 0) || d < 0 {
			return extra, invalidMooringField("measuredDepthM", "Measured depth must be 0 or more.")
		}
	}
	if extra.ClearShallowestSwingDepthM {
		extra.ShallowestSwingDepthM = nil
	} else if extra.ShallowestSwingDepthM != nil {
		d := *extra.ShallowestSwingDepthM
		if math.IsNaN(d) || math.IsInf(d, 0) || d < 0 {
			return extra, invalidMooringField("shallowestSwingDepthM", "Shallowest swing depth must be 0 or more.")
		}
	}
	return extra, nil
}

var (
	// ErrHarborNotFound reports a missing or archived harbor for the current tenant.
	ErrHarborNotFound = errors.New("harbor not found")
	// ErrRestrictedAreaNotFound reports a missing or archived restricted area for the current tenant.
	ErrRestrictedAreaNotFound = errors.New("restricted area not found")
	// ErrMooringFieldNotFound reports a missing or archived mooring field for the current tenant.
	ErrMooringFieldNotFound = errors.New("mooring field not found")
	// ErrMooringNotFound reports a missing or archived mooring for the current tenant.
	ErrMooringNotFound = errors.New("mooring not found")
)

func (s *Service) ListMoorings(ctx context.Context, tid uuid.UUID) ([]Mooring, error) {
	var out []Mooring
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListMoorings(ctx)
		for _, m := range rows {
			out = append(out, Mooring{
				ID: m.ID, GeomJSON: m.GeomJson, ReservedRadiusM: m.ReservedRadiusM,
				Status: m.DerivedTenure, Tenure: m.DerivedTenure, PhysicalState: m.PhysicalState, OwnerUserID: pgUUIDToStr(m.OwnerUserID), Label: m.Label,
				UseClass: m.UseClass, Season: m.Season, RatedCapacityFt: m.RatedCapacityFt,
				TransientUse: m.TransientUse, MeasuredDepthM: m.MeasuredDepthM, ShallowestSwingDepthM: m.ShallowestSwingDepthM, FieldValues: decodeProps(m.FieldValues),
			})
		}
		return e
	})
	return out, err
}

func (s *Service) ListArchivedMoorings(ctx context.Context, tid uuid.UUID) ([]Mooring, error) {
	var out []Mooring
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListArchivedMoorings(ctx)
		for _, m := range rows {
			out = append(out, Mooring{
				ID: m.ID, GeomJSON: m.GeomJson, ReservedRadiusM: m.ReservedRadiusM,
				Status: m.DerivedTenure, Tenure: m.DerivedTenure, PhysicalState: m.PhysicalState, OwnerUserID: pgUUIDToStr(m.OwnerUserID), Label: m.Label,
				UseClass: m.UseClass, Season: m.Season, RatedCapacityFt: m.RatedCapacityFt,
				TransientUse: m.TransientUse, MeasuredDepthM: m.MeasuredDepthM, ShallowestSwingDepthM: m.ShallowestSwingDepthM, FieldValues: decodeProps(m.FieldValues),
				RemovedAt: pgTimestamptzPtr(m.RemovedAt),
			})
		}
		return e
	})
	return out, err
}

// GetMooring reads one mooring record for the current tenant, or returns ErrMooringNotFound.
func (s *Service) GetMooring(ctx context.Context, tid, id uuid.UUID) (Mooring, error) {
	var out Mooring
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		m, e := q.GetMooring(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrMooringNotFound
		}
		if e != nil {
			return e
		}
		out = Mooring{
			ID: m.ID, GeomJSON: m.GeomJson, ReservedRadiusM: m.ReservedRadiusM,
			Status: m.DerivedTenure, Tenure: m.DerivedTenure, PhysicalState: m.PhysicalState, OwnerUserID: pgUUIDToStr(m.OwnerUserID), Label: m.Label,
			UseClass: m.UseClass, Season: m.Season, RatedCapacityFt: m.RatedCapacityFt,
			TransientUse: m.TransientUse, MeasuredDepthM: m.MeasuredDepthM, ShallowestSwingDepthM: m.ShallowestSwingDepthM, FieldValues: decodeProps(m.FieldValues),
		}
		return nil
	})
	return out, err
}

// sampleMooringSurveyDepths samples the active depth survey at the mooring pin and across
// its swing circle. It returns covered=false when no active survey covers the point.
func sampleMooringSurveyDepths(ctx context.Context, q *gen.Queries, tid uuid.UUID, geomJSON string, radius *float64) (bool, *float64, *float64, error) {
	pinDepth, err := q.DepthAtPoint(ctx, geomJSON)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && pinDepth == nil) {
		return false, nil, nil, nil
	}
	if err != nil {
		return false, nil, nil, err
	}
	effRadius := 15.0
	if radius != nil && *radius > 0 {
		effRadius = *radius
	} else if st, se := q.GetHarborSettings(ctx, tid); se == nil && st.DefaultReservedRadiusM > 0 {
		effRadius = st.DefaultReservedRadiusM
	}
	vrow, err := q.ValidateMooringPoint(ctx, gen.ValidateMooringPointParams{
		Point:           geomJSON,
		CandidateRadius: effRadius,
	})
	if err != nil {
		return false, nil, nil, err
	}
	return true, pinDepth, vrow.MinDepthM, nil
}

func (s *Service) CreateMooring(ctx context.Context, tid uuid.UUID, geomJSON string, radius *float64, status string, ownerID *uuid.UUID, label string, extra MooringFieldsInput) (Mooring, error) {
	if _, err := validateMooringCoreWrite(&status, radius, extra); err != nil {
		return Mooring{}, err
	}
	var m Mooring
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		defRows, e := q.ListMooringFieldDefinitions(ctx, false)
		if e != nil {
			return e
		}
		defs := make([]MooringFieldDefinition, 0, len(defRows))
		for _, dr := range defRows {
			defs = append(defs, mooringFieldDefFromRow(dr))
		}
		clean, fvBytes, e := ValidateMooringRecord(tid, defs, &status, radius, extra, true)
		if e != nil {
			return e
		}
		if covered, pinDepth, swingDepth, se := sampleMooringSurveyDepths(ctx, q, tid, geomJSON, radius); se != nil {
			return se
		} else if covered {
			clean.MeasuredDepthM = pinDepth
			clean.ShallowestSwingDepthM = swingDepth
		}
		physicalState := "unknown"
		if clean.PhysicalState != nil {
			physicalState = *clean.PhysicalState
		}
		if fvBytes == nil {
			fvBytes = []byte("{}")
		}
		r, e := q.CreateMooring(ctx, gen.CreateMooringParams{
			TenantID: tid, Geom: geomJSON, ReservedRadiusM: radius, Status: status,
			PhysicalState: physicalState, OwnerUserID: pgUUID(ownerID), Label: label,
			UseClass: clean.UseClass, Season: clean.Season, RatedCapacityFt: clean.RatedCapacityFt,
			TransientUse: clean.TransientUse, MeasuredDepthM: clean.MeasuredDepthM, ShallowestSwingDepthM: clean.ShallowestSwingDepthM, FieldValues: fvBytes,
		})
		if e != nil {
			return e
		}
		m = Mooring{
			ID: r.ID, GeomJSON: r.GeomJson, ReservedRadiusM: r.ReservedRadiusM,
			Status: r.Status, Tenure: r.Status, PhysicalState: r.PhysicalState, OwnerUserID: pgUUIDToStr(r.OwnerUserID), Label: r.Label,
			UseClass: r.UseClass, Season: r.Season, RatedCapacityFt: r.RatedCapacityFt,
			TransientUse: r.TransientUse, MeasuredDepthM: r.MeasuredDepthM, ShallowestSwingDepthM: r.ShallowestSwingDepthM, FieldValues: decodeProps(r.FieldValues),
		}
		return recordHarbor(ctx, q, tid, "added the mooring"+named(r.Label), map[string]any{"mooringId": r.ID, "status": r.Status, "physicalState": r.PhysicalState})
	})
	return m, err
}

// UpdateMooring is a partial update: nil fields are left unchanged (COALESCE), so a
// rename can send only the label. Direct status updates are rejected because tenure derives
// from permits and tenure history.
func (s *Service) UpdateMooring(ctx context.Context, tid, id uuid.UUID, geomJSON *string, radius *float64, status *string, ownerID *uuid.UUID, label *string, extra MooringFieldsInput) error {
	if status != nil {
		return invalidMooringField("status", "Mooring status is derived from permits and cannot be edited directly. Update physicalState instead.")
	}
	if _, err := validateMooringCoreWrite(nil, radius, extra); err != nil {
		return err
	}
	if extra.ClearReservedRadiusM {
		radius = nil
	}
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var defs []MooringFieldDefinition
		if extra.FieldValues != nil {
			defRows, e := q.ListMooringFieldDefinitions(ctx, false)
			if e != nil {
				return e
			}
			defs = make([]MooringFieldDefinition, 0, len(defRows))
			for _, dr := range defRows {
				defs = append(defs, mooringFieldDefFromRow(dr))
			}
		}
		clean, fvBytes, e := ValidateMooringRecord(tid, defs, nil, radius, extra, extra.FieldValues != nil)
		if e != nil {
			return e
		}
		if geomJSON != nil || radius != nil || extra.ClearReservedRadiusM {
			cur, ce := q.GetMooring(ctx, id)
			if errors.Is(ce, pgx.ErrNoRows) {
				return ErrMooringNotFound
			}
			if ce != nil {
				return ce
			}
			effGeom := cur.GeomJson
			if geomJSON != nil {
				effGeom = *geomJSON
			}
			effRadius := cur.ReservedRadiusM
			if extra.ClearReservedRadiusM {
				effRadius = nil
			} else if radius != nil {
				effRadius = radius
			}
			if covered, pinDepth, swingDepth, se := sampleMooringSurveyDepths(ctx, q, tid, effGeom, effRadius); se != nil {
				return se
			} else if covered {
				clean.MeasuredDepthM = pinDepth
				clean.ClearMeasuredDepthM = pinDepth == nil
				clean.ShallowestSwingDepthM = swingDepth
				clean.ClearShallowestSwingDepthM = swingDepth == nil
			}
		}
		n, e := q.UpdateMooring(ctx, gen.UpdateMooringParams{
			ID: id, Geom: geomJSON, ReservedRadiusM: radius, ClearReservedRadiusM: clean.ClearReservedRadiusM,
			PhysicalState: clean.PhysicalState, OwnerUserID: pgUUID(ownerID), Label: label,
			UseClass: clean.UseClass, Season: clean.Season, RatedCapacityFt: clean.RatedCapacityFt,
			TransientUse: clean.TransientUse, MeasuredDepthM: clean.MeasuredDepthM, ShallowestSwingDepthM: clean.ShallowestSwingDepthM, FieldValues: fvBytes,
			ClearUseClass: clean.ClearUseClass, ClearSeason: clean.ClearSeason,
			ClearRatedCapacityFt: clean.ClearRatedCapacityFt, ClearTransientUse: clean.ClearTransientUse,
			ClearMeasuredDepthM: clean.ClearMeasuredDepthM, ClearShallowestSwingDepthM: clean.ClearShallowestSwingDepthM,
		})
		if e != nil {
			return e
		}
		if n == 0 {
			return ErrMooringNotFound
		}
		d := map[string]any{"mooringId": id, "moved": geomJSON != nil}
		if clean.PhysicalState != nil {
			d["physicalState"] = *clean.PhysicalState
		}
		if clean.ClearUseClass {
			d["clearUseClass"] = true
		} else if clean.UseClass != nil {
			d["useClass"] = *clean.UseClass
		}
		if clean.ClearSeason {
			d["clearSeason"] = true
		} else if clean.Season != nil {
			d["season"] = *clean.Season
		}
		if clean.ClearRatedCapacityFt {
			d["clearRatedCapacityFt"] = true
		} else if clean.RatedCapacityFt != nil {
			d["ratedCapacityFt"] = *clean.RatedCapacityFt
		}
		if clean.ClearTransientUse {
			d["clearTransientUse"] = true
		} else if clean.TransientUse != nil {
			d["transientUse"] = *clean.TransientUse
		}
		if clean.ClearMeasuredDepthM {
			d["clearMeasuredDepthM"] = true
		} else if clean.MeasuredDepthM != nil {
			d["measuredDepthM"] = *clean.MeasuredDepthM
		}
		if clean.ClearShallowestSwingDepthM {
			d["clearShallowestSwingDepthM"] = true
		} else if clean.ShallowestSwingDepthM != nil {
			d["shallowestSwingDepthM"] = *clean.ShallowestSwingDepthM
		}
		if clean.ClearReservedRadiusM {
			d["clearReservedRadiusM"] = true
		}
		if extra.FieldValues != nil {
			d["fieldValuesUpdated"] = true
		}
		if e := auditSpatialCtx(ctx, q, tid, "mooring.update", d); e != nil {
			return e
		}
		return recordHarborForMooring(ctx, q, tid, id, "changed the mooring"+named(strOr(label)), d)
	})
}

// CountMoorings returns the number of active moorings for the tenant (used to suggest the
// next default mooring label, e.g. "Mooring N", when one is created without a label).
func (s *Service) CountMoorings(ctx context.Context, tid uuid.UUID) (int64, error) {
	var n int64
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		c, e := q.CountMoorings(ctx)
		n = c
		return e
	})
	return n, err
}

func (s *Service) DeleteMooring(ctx context.Context, tid, id uuid.UUID) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		r, e := q.DeleteMooring(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrMooringNotFound
		}
		if e != nil {
			return e
		}
		if e := auditSpatialCtx(ctx, q, tid, "mooring.delete", map[string]any{"mooringId": r.ID, "label": r.Label}); e != nil {
			return e
		}
		return recordHarborForMooring(ctx, q, tid, r.ID, deleteLabelVerb("mooring", r.Label), map[string]any{"mooringId": r.ID, "label": r.Label})
	})
}

func (s *Service) RestoreMooring(ctx context.Context, tid, id uuid.UUID, newLabel *string) (Mooring, error) {
	if newLabel != nil {
		trimmed := strings.TrimSpace(*newLabel)
		if trimmed == "" {
			return Mooring{}, invalidMooringField("label", "Enter a mooring label.")
		}
		newLabel = &trimmed
	}
	var out Mooring
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		cur, e := q.GetMooringForRestore(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrMooringNotFound
		}
		if e != nil {
			return e
		}
		effectiveLabel := cur.Label
		if newLabel != nil {
			effectiveLabel = *newLabel
		}
		if strings.TrimSpace(effectiveLabel) != "" {
			exists, e := q.ActiveMooringLabelExists(ctx, gen.ActiveMooringLabelExistsParams{ID: id, Label: effectiveLabel})
			if e != nil {
				return e
			}
			if exists {
				return invalidMooringField("label", fmt.Sprintf("An active mooring labeled %q already exists. Enter a new label to restore this one.", strings.TrimSpace(effectiveLabel)))
			}
		}
		r, e := q.RestoreMooring(ctx, gen.RestoreMooringParams{ID: id, Label: newLabel})
		if e != nil {
			return e
		}
		gm, e := q.GetMooring(ctx, r.ID)
		if e != nil {
			return e
		}
		out = Mooring{
			ID: gm.ID, GeomJSON: gm.GeomJson, ReservedRadiusM: gm.ReservedRadiusM,
			Status: gm.DerivedTenure, Tenure: gm.DerivedTenure, PhysicalState: gm.PhysicalState, OwnerUserID: pgUUIDToStr(gm.OwnerUserID), Label: gm.Label,
			UseClass: gm.UseClass, Season: gm.Season, RatedCapacityFt: gm.RatedCapacityFt,
			TransientUse: gm.TransientUse, MeasuredDepthM: gm.MeasuredDepthM, ShallowestSwingDepthM: gm.ShallowestSwingDepthM, FieldValues: decodeProps(gm.FieldValues),
		}
		if e := auditSpatialCtx(ctx, q, tid, "mooring.restore", map[string]any{"mooringId": r.ID, "label": r.Label}); e != nil {
			return e
		}
		return recordHarborForMooring(ctx, q, tid, r.ID, restoreLabelVerb("mooring", r.Label), map[string]any{"mooringId": r.ID, "label": r.Label})
	})
	return out, err
}

func (s *Service) ListUsersForPicker(ctx context.Context, tid uuid.UUID) ([]PickerUser, error) {
	var out []PickerUser
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListTenantUsersForPicker(ctx)
		for _, u := range rows {
			out = append(out, PickerUser{ID: u.ID, Email: u.Email, DisplayName: u.DisplayName})
		}
		return e
	})
	return out, err
}

// ---------- depth surveys ----------

// ErrBadSurvey is returned when an uploaded bathymetry raster is unusable: it has no SRID
// (srid 0) or its CRS is geographic rather than projected/metric (depth math is in meters,
// so the survey must be in a metric CRS).
var ErrBadSurvey = errors.New("bad depth survey")

// ErrDepthSurveyNotFound reports a missing or non-archived depth survey.
var ErrDepthSurveyNotFound = errors.New("depth survey not found")

// DepthSurvey is the metadata of a tenant's bathymetry survey. Depths are MLLW-relative
// meters (positive-down): depth = low_water_offset_m − elevation, where the raster stores
// NAVD88 elevations (negative-down). MinDepthM (shallowest, from the max elevation) and
// MaxDepthM (deepest, from the min elevation) are derived at ingest.
type DepthSurvey struct {
	ID              uuid.UUID  `json:"id"`
	Name            string     `json:"name"`
	SourceSrid      int        `json:"sourceSrid"`
	VerticalDatum   string     `json:"verticalDatum"`
	LowWaterOffsetM float64    `json:"lowWaterOffsetM"`
	PixelSizeM      float64    `json:"pixelSizeM"`
	MinDepthM       float64    `json:"minDepthM"`
	MaxDepthM       float64    `json:"maxDepthM"`
	ExtentGeoJSON   string     `json:"extentGeoJson"`
	CreatedAt       time.Time  `json:"createdAt"`
	RemovedAt       *time.Time `json:"removedAt,omitempty"`
}

// IngestDepthSurvey ingests an uploaded bathymetry GeoTIFF (raw bytes) into the depth tables,
// entirely in the DB (GDAL lives in the DB). It reads metadata + a valid-pixel summary via
// ST_FromGDALRaster, validates the CRS is projected/metric (else ErrBadSurvey), derives the
// MLLW-relative depth range from low_water_offset_m and the elevation extremes, replaces the
// tenant's prior survey, and tiles the raster into depth_raster_tiles. All in one tenant tx.
func (s *Service) IngestDepthSurvey(ctx context.Context, tenantID uuid.UUID, data []byte, name, verticalDatum string, lowWaterOffsetM float64) (DepthSurvey, error) {
	var out DepthSurvey
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		if e := q.SetDepthIngestTimeout(ctx); e != nil {
			return e
		}

		// 1. Metadata + CRS validation.
		meta, e := q.GdalRasterMeta(ctx, data)
		if e != nil {
			return e
		}
		if meta.Srid == 0 {
			return ErrBadSurvey
		}
		metric, e := s.sridIsMetric(ctx, int(meta.Srid))
		if e != nil {
			return e
		}
		if !metric {
			return ErrBadSurvey
		}

		// 2. Elevation summary → MLLW-relative depth range.
		ss, e := q.GdalRasterSummary(ctx, data)
		if e != nil {
			return e
		}
		minDepth := lowWaterOffsetM - ss.MaxElev // shallowest, from the max elevation
		maxDepth := lowWaterOffsetM - ss.MinElev // deepest, from the min elevation
		pixel := meta.PixelSize

		extent, e := q.GdalRasterExtentGeoJSON(ctx, data)
		if e != nil {
			return e
		}

		// 3–4. Replace the tenant's prior survey, insert the new one.
		if e := q.DeleteDepthSurveysForTenant(ctx, tenantID); e != nil {
			return e
		}
		row, e := q.InsertDepthSurvey(ctx, gen.InsertDepthSurveyParams{
			TenantID: tenantID, Name: name, SourceSrid: meta.Srid, VerticalDatum: verticalDatum,
			LowWaterOffsetM: lowWaterOffsetM, PixelSizeM: &pixel, MinDepthM: &minDepth, MaxDepthM: &maxDepth,
			Extent: extent,
		})
		if e != nil {
			return e
		}

		// 5. Tile the raster under the new survey.
		if e := q.TileDepthSurvey(ctx, gen.TileDepthSurveyParams{TenantID: tenantID, SurveyID: row.ID, Data: data}); e != nil {
			return e
		}

		out = DepthSurvey{
			ID: row.ID, Name: name, SourceSrid: int(meta.Srid), VerticalDatum: verticalDatum,
			LowWaterOffsetM: lowWaterOffsetM, PixelSizeM: pixel, MinDepthM: minDepth, MaxDepthM: maxDepth,
			ExtentGeoJSON: extent, CreatedAt: row.CreatedAt.Time,
		}
		return recordSurvey(ctx, q, tenantID, "uploaded the depth survey"+named(name),
			map[string]any{"survey": "depth", "surveyId": row.ID, "verticalDatum": verticalDatum})
	})
	return out, err
}

// GetDepthSurvey returns the tenant's active survey (exists=false when none).
func (s *Service) GetDepthSurvey(ctx context.Context, tenantID uuid.UUID) (DepthSurvey, bool, error) {
	var out DepthSurvey
	exists := false
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		r, e := q.GetDepthSurveyForTenant(ctx, tenantID)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		} else if e != nil {
			return e
		}
		exists = true
		out = DepthSurvey{
			ID: r.ID, Name: r.Name, SourceSrid: int(r.SourceSrid), VerticalDatum: r.VerticalDatum,
			LowWaterOffsetM: r.LowWaterOffsetM, ExtentGeoJSON: r.ExtentJson, CreatedAt: r.CreatedAt.Time,
		}
		if r.PixelSizeM != nil {
			out.PixelSizeM = *r.PixelSizeM
		}
		if r.MinDepthM != nil {
			out.MinDepthM = *r.MinDepthM
		}
		if r.MaxDepthM != nil {
			out.MaxDepthM = *r.MaxDepthM
		}
		return nil
	})
	return out, exists, err
}

// DeleteDepthSurvey soft-deletes the tenant's active survey (preserving its raster tiles).
func (s *Service) DeleteDepthSurvey(ctx context.Context, tenantID uuid.UUID) error {
	return s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		if e := q.DeleteDepthSurveysForTenant(ctx, tenantID); e != nil {
			return e
		}
		return recordSurvey(ctx, q, tenantID, "removed the depth survey", map[string]any{"survey": "depth"})
	})
}

// ListArchivedDepthSurveys returns soft-deleted depth surveys for the tenant.
func (s *Service) ListArchivedDepthSurveys(ctx context.Context, tenantID uuid.UUID) ([]DepthSurvey, error) {
	var out []DepthSurvey
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		rows, e := q.ListArchivedDepthSurveys(ctx, tenantID)
		if e != nil {
			return e
		}
		out = make([]DepthSurvey, 0, len(rows))
		for _, r := range rows {
			ds := DepthSurvey{
				ID: r.ID, Name: r.Name, SourceSrid: int(r.SourceSrid), VerticalDatum: r.VerticalDatum,
				LowWaterOffsetM: r.LowWaterOffsetM, ExtentGeoJSON: r.ExtentJson, CreatedAt: r.CreatedAt.Time,
				RemovedAt: pgTimestamptzToPtr(r.RemovedAt),
			}
			if r.PixelSizeM != nil {
				ds.PixelSizeM = *r.PixelSizeM
			}
			if r.MinDepthM != nil {
				ds.MinDepthM = *r.MinDepthM
			}
			if r.MaxDepthM != nil {
				ds.MaxDepthM = *r.MaxDepthM
			}
			out = append(out, ds)
		}
		return nil
	})
	return out, err
}

// RestoreDepthSurvey restores a soft-deleted depth survey, archiving any currently active survey.
func (s *Service) RestoreDepthSurvey(ctx context.Context, tenantID, surveyID uuid.UUID) (DepthSurvey, error) {
	var out DepthSurvey
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		r, e := q.RestoreDepthSurvey(ctx, gen.RestoreDepthSurveyParams{
			ID:       surveyID,
			TenantID: tenantID,
		})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrDepthSurveyNotFound
		}
		if e != nil {
			return e
		}
		if e := q.SoftDeleteOtherDepthSurveysForTenant(ctx, gen.SoftDeleteOtherDepthSurveysForTenantParams{
			TenantID: tenantID,
			ID:       r.ID,
		}); e != nil {
			return e
		}
		out = DepthSurvey{
			ID: r.ID, Name: r.Name, SourceSrid: int(r.SourceSrid), VerticalDatum: r.VerticalDatum,
			LowWaterOffsetM: r.LowWaterOffsetM, ExtentGeoJSON: r.ExtentJson, CreatedAt: r.CreatedAt.Time,
		}
		if r.PixelSizeM != nil {
			out.PixelSizeM = *r.PixelSizeM
		}
		if r.MinDepthM != nil {
			out.MinDepthM = *r.MinDepthM
		}
		if r.MaxDepthM != nil {
			out.MaxDepthM = *r.MaxDepthM
		}
		return recordSurvey(ctx, q, tenantID, "restored the depth survey"+named(r.Name),
			map[string]any{"survey": "depth", "surveyId": r.ID})
	})
	return out, err
}

// depthElevationDumpSQL resamples the tenant's depth raster onto a buffered 264×264 web-mercator
// grid aligned to the z/x/y tile (the 256 tile + 4 px each side, so the Go hillshade kernel has
// neighbours at the tile edges) and dumps band-1 NAVD88 elevations as a double precision[][].
// This is GEOSPATIAL ONLY — all styling (the non-linear color ramp, hillshade, intertidal
// crosshatch) happens in Go (compositeDepthTile). It runs raw (not sqlc) because sqlc can't
// model the 2-D ST_DumpValues array, the same reason sridIsMetric reads raw. The ref raster is
// sentinel-filled ($5) with NO nodata value and nodata2expr writes the sentinel, so uncovered/
// nodata cells come back as the sentinel (not NULL) and the scan is a clean [][]float64.
const depthElevationDumpSQL = `
WITH bounds AS (
  SELECT ST_XMin(e) xmin, ST_YMin(e) ymin, ST_XMax(e) xmax, ST_YMax(e) ymax,
         (ST_XMax(e)-ST_XMin(e))/256.0 px, (ST_YMax(e)-ST_YMin(e))/256.0 py
  FROM (SELECT ST_TileEnvelope($1::int, $2::int, $3::int) e) t
),
expanded AS (
  SELECT xmin - 4*px AS gxmin, ymax + 4*py AS gymax, px, py,
         ST_MakeEnvelope(xmin-4*px, ymin-4*py, xmax+4*px, ymax+4*py, 3857) AS e3857
  FROM bounds
),
ref AS (
  SELECT ST_AddBand(
           ST_MakeEmptyRaster(264, 264, gxmin, gymax, px, -py, 0, 0, 3857),
           '32BF'::text, $5::float8, NULL) AS rast
  FROM expanded
),
env_native AS (
  SELECT ST_Transform((SELECT e3857 FROM expanded), $4::int) AS en
),
clipped AS (
  SELECT ST_Union(ST_Clip(t.rast, (SELECT en FROM env_native))) AS rast
  FROM depth_raster_tiles t
  WHERE t.survey_id = $6::uuid
    AND ST_Intersects(t.rast, (SELECT en FROM env_native))
  HAVING ST_Union(ST_Clip(t.rast, (SELECT en FROM env_native))) IS NOT NULL
),
aligned AS (
  SELECT ST_Resample(ST_Transform((SELECT rast FROM clipped), 3857), (SELECT rast FROM ref)) AS rast
),
merged AS (
  SELECT ST_MapAlgebra((SELECT rast FROM ref), 1, (SELECT rast FROM aligned), 1,
                       '[rast2]'::text, '32BF'::text, 'FIRST'::text,
                       '[rast1]'::text, '[rast1]'::text, $5::float8) AS rast
)
SELECT ST_DumpValues((SELECT rast FROM merged), 1, false)
`

// RenderDepthTile renders one color-by-depth XYZ PNG tile (z/x/y, web-mercator) for the
// tenant's bathymetry survey. hasContent is false (png nil) when the tenant has no survey OR
// the tile is outside coverage — the caller serves a 204. The DB only clips/reprojects/resamples
// and dumps the elevation grid; the color ramp, hillshade, and intertidal crosshatch are all
// composited in Go (compositeDepthTile).
func (s *Service) RenderDepthTile(ctx context.Context, tenantID uuid.UUID, z, x, y int) (pngOut []byte, hasContent bool, err error) {
	err = s.store.WithTenantTxRaw(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		q := gen.New(tx)
		ds, e := q.GetDepthSurveyForTenant(ctx, tenantID)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil // no survey → no content
		} else if e != nil {
			return e
		}

		// Cheap guard: skip the dump/composite when no tiles intersect the exact tile envelope.
		has, e := q.DepthTileHasContent(ctx, gen.DepthTileHasContentParams{
			Z: int32(z), X: int32(x), Y: int32(y), Srid: ds.SourceSrid, SurveyID: ds.ID,
		})
		if e != nil {
			return e
		}
		if !has {
			return nil // outside coverage → no content
		}

		var vals [][]float64
		if e := tx.QueryRow(ctx, depthElevationDumpSQL, z, x, y, ds.SourceSrid, depthNoData, ds.ID).Scan(&vals); e != nil {
			return e
		}

		maxDepth := depthD25 // deep-band extent; a shallow/range-less survey collapses the >25 ft band
		if ds.MaxDepthM != nil {
			maxDepth = *ds.MaxDepthM
		}
		img, ok := compositeDepthTile(vals, ds.LowWaterOffsetM, maxDepth, tileCenterLatRad(z, y), tileCellSize3857M(z))
		if !ok {
			return nil
		}
		var buf bytes.Buffer
		if e := png.Encode(&buf, img); e != nil {
			return e
		}
		pngOut = buf.Bytes()
		hasContent = true
		return nil
	})
	return pngOut, hasContent, err
}

// sridIsMetric reports whether the SRID is a projected/metric CRS. spatial_ref_sys is global
// PostGIS reference data (not tenant-scoped), and sqlc can't model the extension-created table,
// so this runs as a plain pooled read rather than a generated query.
func (s *Service) sridIsMetric(ctx context.Context, srid int) (bool, error) {
	var metric bool
	err := s.store.Pool().QueryRow(ctx,
		`SELECT (srtext NOT ILIKE '%longlat%' AND proj4text NOT ILIKE '%+proj=longlat%')
		 FROM spatial_ref_sys WHERE srid = $1`, srid).Scan(&metric)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return metric, err
}

// ---------- helpers ----------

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
