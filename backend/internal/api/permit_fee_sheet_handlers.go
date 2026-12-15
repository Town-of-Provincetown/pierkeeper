package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/permits"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

func feeSheetActor(ctx context.Context) permits.FeeSheetActor {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return permits.FeeSheetActor{}
	}
	a := permits.FeeSheetActor{Email: id.RealEmail()}
	if rid := id.RealIdentityID(); rid != uuid.Nil {
		a.IdentityID = &rid
	}
	if uid := id.RealUserID(); uid != uuid.Nil {
		a.UserID = &uid
	}
	return a
}

// handleFeeSheetTemplate streams the CSV template for permit-type fee-sheet imports.
func (s *Server) handleFeeSheetTemplate(w http.ResponseWriter, r *http.Request) {
	if _, ok := adminTenant(r.Context()); !ok {
		writeAPIError(w, http.StatusNotFound, "Municipality not found.")
		return
	}
	csv.WriteDownloadHeaders(w, "permit-types-fee-sheet-template.csv")
	w.WriteHeader(http.StatusOK)
	if err := permits.WriteFeeSheetTemplateCSV(w); err != nil {
		slog.ErrorContext(r.Context(), "permits: write fee sheet template failed",
			"req", middleware.GetReqID(r.Context()), "err", err)
	}
}

// DownloadPermitTypeFeeSheetTemplate satisfies StrictServerInterface; router mounts handleFeeSheetTemplate.
func (s *Server) DownloadPermitTypeFeeSheetTemplate(_ context.Context, _ DownloadPermitTypeFeeSheetTemplateRequestObject) (DownloadPermitTypeFeeSheetTemplateResponseObject, error) {
	return DownloadPermitTypeFeeSheetTemplate404Response{}, nil
}

// handleFeeSheetPreview reads a multipart fee sheet (CSV, XLSX, PDF, or photo) and returns matched preview rows.
func (s *Server) handleFeeSheetPreview(w http.ResponseWriter, r *http.Request) {
	tid, ok := adminTenant(r.Context())
	if !ok {
		writeAPIError(w, http.StatusNotFound, "Municipality not found.")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, permits.FeeSheetMaxUploadBytes+(1<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		writeAPIErrorField(w, http.StatusBadRequest, "Upload the fee sheet using multipart form data.", "file")
		return
	}

	var filename string
	var buf []byte
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			if tooLarge(err) {
				writeAPIErrorField(w, http.StatusBadRequest, "The fee sheet file is too large (10 MB at most).", "file")
				return
			}
			writeAPIErrorField(w, http.StatusBadRequest, "Could not read the uploaded fee sheet.", "file")
			return
		}
		if part.FormName() != "file" {
			part.Close()
			continue
		}
		filename = part.FileName()
		b, e := io.ReadAll(io.LimitReader(part, permits.FeeSheetMaxUploadBytes+1))
		part.Close()
		if e != nil {
			if tooLarge(e) {
				writeAPIErrorField(w, http.StatusBadRequest, "The fee sheet file is too large (10 MB at most).", "file")
				return
			}
			writeAPIErrorField(w, http.StatusBadRequest, "Could not read the uploaded file.", "file")
			return
		}
		buf = b
	}

	if int64(len(buf)) > permits.FeeSheetMaxUploadBytes {
		writeAPIErrorField(w, http.StatusBadRequest, "The fee sheet file is too large (10 MB at most).", "file")
		return
	}
	if len(buf) == 0 {
		writeAPIErrorField(w, http.StatusBadRequest, "Choose a fee sheet file to upload.", "file")
		return
	}

	prev, err := s.permits.PreviewFeeSheet(r.Context(), tid, s.feeSheetExtractor, filename, buf)
	if errors.Is(err, permits.ErrFeeSheetExtractorUnconfigured) {
		writeAPIErrorField(w, http.StatusServiceUnavailable,
			"Reading PDFs and photos is not set up on this site. Upload a CSV or Excel (.xlsx) file instead.", "file")
		return
	}
	if fe, ok := errors.AsType[*permits.FeeSheetError](err); ok {
		writeAPIErrorField(w, http.StatusBadRequest, fe.Message, fe.Field)
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "permits: fee sheet preview failed",
			"req", middleware.GetReqID(r.Context()), "err", err)
		writeAPIError(w, http.StatusInternalServerError, "Something went wrong on our end. The harbormaster's team has been notified.")
		return
	}

	writeJSON(w, http.StatusOK, feeSheetPreviewToAPI(prev))
}

// PreviewPermitTypeFeeSheet satisfies StrictServerInterface; router mounts handleFeeSheetPreview.
func (s *Server) PreviewPermitTypeFeeSheet(_ context.Context, _ PreviewPermitTypeFeeSheetRequestObject) (PreviewPermitTypeFeeSheetResponseObject, error) {
	return PreviewPermitTypeFeeSheet503JSONResponse{
		Message: "Reading PDFs and photos is not set up on this site. Upload a CSV or Excel (.xlsx) file instead.",
		Field:   fieldPtr("file"),
	}, nil
}

// CommitPermitTypeFeeSheet validates and commits all confirmed fee-sheet rows in one transaction.
func (s *Server) CommitPermitTypeFeeSheet(ctx context.Context, req CommitPermitTypeFeeSheetRequestObject) (CommitPermitTypeFeeSheetResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return CommitPermitTypeFeeSheet404Response{}, nil
	}
	if t, okT := tenancy.FromContext(ctx); okT && !t.AllowsPermits() {
		return CommitPermitTypeFeeSheet403JSONResponse{Message: "Permits are not enabled for this Authority.", Field: fieldPtr("permits")}, nil
	}
	if req.Body == nil {
		return CommitPermitTypeFeeSheet400JSONResponse{Message: msgNoBody.Message, Field: fieldPtr("rows")}, nil
	}

	rows := make([]permits.FeeSheetCommitRow, 0, len(req.Body.Rows))
	for _, r := range req.Body.Rows {
		in := permits.FeeSheetCommitRow{
			Name:                     r.Name,
			Slug:                     strOr(r.Slug),
			Description:              r.Description,
			StandardConditions:       r.StandardConditions,
			PriceCents:         r.PriceCents,
			PricingMode:        string(r.PricingMode),
			MinimumChargeCents: intOr(r.MinimumChargeCents),
			RequiresVessel:     r.RequiresVessel != nil && *r.RequiresVessel,
			BillingPeriod:      string(r.BillingPeriod),
			ExpirationMode:     string(r.ExpirationMode),
			ExpirationIntervalMonths: intOr(r.ExpirationIntervalMonths),
			Renewable:          r.Renewable != nil && *r.Renewable,
			RenewalGraceDays:   intOr(r.RenewalGraceDays),
			Active:             r.Active == nil || *r.Active,
			GLCodeID:           r.GlCodeId,
			SpatialMode:        string(r.SpatialMode),
			InventoryRootID:    r.InventoryRootId,
			Action:             string(r.Action),
			TargetPermitTypeID: r.TargetPermitTypeId,
			UpdateConfirmed:    r.UpdateConfirmed != nil && *r.UpdateConfirmed,
		}
		if r.RequiredFields != nil {
			flds := make([]permits.FieldInput, 0, len(*r.RequiredFields))
			for _, f := range *r.RequiredFields {
				opts := []string{}
				if f.Options != nil {
					opts = *f.Options
				}
				cfg := map[string]any{}
				if f.Config != nil {
					cfg = *f.Config
				}
				reqLevel := ""
				if f.Requirement != nil {
					reqLevel = string(*f.Requirement)
				}
				flds = append(flds, permits.FieldInput{
					Label:       f.Label,
					Type:        string(f.Type),
					Requirement: reqLevel,
					Options:     opts,
					Config:      cfg,
					HMAssigned:  f.HmAssigned != nil && *f.HmAssigned,
				})
			}
			in.RequiredFields = &flds
		}
		rows = append(rows, in)
	}

	res, err := s.permits.CommitFeeSheet(ctx, tid, feeSheetActor(ctx), rows)
	if fe, ok := errors.AsType[*permits.FeeSheetError](err); ok {
		return CommitPermitTypeFeeSheet400JSONResponse{Message: fe.Message, Field: fieldPtr(fe.Field)}, nil
	}
	if errors.Is(err, permits.ErrDuplicateSlug) {
		return CommitPermitTypeFeeSheet409JSONResponse{Message: "A permit type with that link/slug already exists."}, nil
	}
	if err != nil {
		return nil, err
	}

	outTypes := make([]PermitType, 0, len(res.PermitTypes))
	for _, pt := range res.PermitTypes {
		outTypes = append(outTypes, permitTypeToAPI(pt))
	}
	return CommitPermitTypeFeeSheet200JSONResponse{
		Created:     res.Created,
		Updated:     res.Updated,
		PermitTypes: outTypes,
	}, nil
}

func feeSheetPreviewToAPI(p permits.FeeSheetPreview) FeeSheetPreviewResponse {
	warnings := p.Warnings
	if warnings == nil {
		warnings = []string{}
	}
	rows := make([]FeeSheetPreviewRow, 0, len(p.Rows))
	for _, r := range p.Rows {
		rowWarns := r.Warnings
		if rowWarns == nil {
			rowWarns = []string{}
		}
		reqFields := make([]PermitField, 0, len(r.RequiredFields))
		for _, f := range r.RequiredFields {
			reqLevel := PermitFieldRequirement(f.Requirement)
			opts := f.Options
			if opts == nil {
				opts = []string{}
			}
			cfg := f.Config
			if cfg == nil {
				cfg = map[string]any{}
			}
			hm := f.HMAssigned
			reqFields = append(reqFields, PermitField{
				Label:       f.Label,
				Type:        PermitFieldType(f.Type),
				Requirement: &reqLevel,
				Options:     &opts,
				Config:      &cfg,
				HmAssigned:  &hm,
			})
		}
		rows = append(rows, FeeSheetPreviewRow{
			RowIndex:                     r.RowIndex,
			SourceLine:                   r.SourceLine,
			Name:                         r.Name,
			Slug:                         r.Slug,
			Description:                  r.Description,
			StandardConditions:           r.StandardConditions,
			PriceCents:                   r.PriceCents,
			PricingMode:                  FeeSheetPreviewRowPricingMode(r.PricingMode),
			MinimumChargeCents:           r.MinimumChargeCents,
			RequiresVessel:               r.RequiresVessel,
			BillingPeriod:                FeeSheetPreviewRowBillingPeriod(r.BillingPeriod),
			ExpirationMode:             FeeSheetPreviewRowExpirationMode(r.ExpirationMode),
			ExpirationIntervalMonths:     r.ExpirationIntervalMonths,
			Renewable:                    r.Renewable,
			RenewalGraceDays:             r.RenewalGraceDays,
			Active:                       r.Active,
			GlCodeHint:                   r.GLCodeHint,
			SuggestedGlCodeId:            r.SuggestedGLCodeID,
			SuggestedGlCode:              r.SuggestedGLCode,
			SpatialModeHint:              r.SpatialModeHint,
			SuggestedSpatialMode:         FeeSheetPreviewRowSuggestedSpatialMode(r.SuggestedSpatialMode),
			SuggestedInventoryRootId:     r.SuggestedInventoryRootID,
			SuggestedInventoryRootName:   r.SuggestedInventoryRootName,
			Action:                       FeeSheetPreviewRowAction(r.Action),
			MatchedPermitTypeId:          r.MatchedPermitTypeID,
			MatchedPermitTypeName:        r.MatchedPermitTypeName,
			MatchedPermitTypeSlug:        r.MatchedPermitTypeSlug,
			MatchedPermitTypeSpatialMode: r.MatchedPermitTypeSpatialMode,
			RequiredFields:               reqFields,
			Warnings:                     rowWarns,
			NeedsConfirmation:            r.NeedsConfirmation,
		})
	}
	return FeeSheetPreviewResponse{
		SourceFormat: FeeSheetPreviewResponseSourceFormat(p.SourceFormat),
		Filename:     p.Filename,
		Warnings:     warnings,
		Rows:         rows,
	}
}
