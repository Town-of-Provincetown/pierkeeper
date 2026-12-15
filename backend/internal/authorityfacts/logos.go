package authorityfacts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/images"
)

var (
	ErrLogoNotFound  = errors.New("authority logo not found")
	ErrNoLogoStorage = errors.New("authority logo storage is not configured")
)

// LogoDecision values for Console review/removal.
const (
	LogoDecisionApprove = "approve"
	LogoDecisionReject  = "reject"
	LogoDecisionRemove  = "remove"
)

// AuthorityLogoRecord represents a stored Authority logo with computed serving URLs.
type AuthorityLogoRecord struct {
	Row        gen.AuthorityLogo
	Slug       string
	PublicURL  string
	PreviewURL string
}

// AuthorityLogoStateResult holds the active approved and pending proposed logos for one Authority.
type AuthorityLogoStateResult struct {
	Approved *AuthorityLogoRecord
	Proposed *AuthorityLogoRecord
}

// LogoVersionTag returns the short immutable cache-busting tag derived from sha256.
func LogoVersionTag(sha256Hex string) string {
	if len(sha256Hex) >= 12 {
		return sha256Hex[:12]
	}
	return sha256Hex
}

// LogoPublicURL returns the stable public serving URL for an approved Authority logo.
func LogoPublicURL(slug, sha256Hex string) string {
	return "/api/v1/authorities/" + url.PathEscape(slug) + "/logo?v=" + LogoVersionTag(sha256Hex)
}

// LogoPreviewURL returns the super-admin Console preview URL for a logo record.
func LogoPreviewURL(slug string, id uuid.UUID) string {
	return "/api/v1/admin/authorities/" + url.PathEscape(slug) + "/logos/" + id.String() + "/file"
}

func makeLogoRecord(slug string, row gen.AuthorityLogo) *AuthorityLogoRecord {
	pub := ""
	if row.State == "approved" {
		pub = LogoPublicURL(slug, row.Sha256)
	}
	return &AuthorityLogoRecord{
		Row:        row,
		Slug:       slug,
		PublicURL:  pub,
		PreviewURL: LogoPreviewURL(slug, row.ID),
	}
}

func loadLogoState(ctx context.Context, q *gen.Queries, slug, townGeoid string) (AuthorityLogoStateResult, error) {
	var out AuthorityLogoStateResult
	app, err := q.GetApprovedAuthorityLogoByTown(ctx, townGeoid)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return AuthorityLogoStateResult{}, err
	}
	if err == nil {
		out.Approved = makeLogoRecord(slug, app)
	}
	prop, err := q.GetProposedAuthorityLogoByTown(ctx, townGeoid)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return AuthorityLogoStateResult{}, err
	}
	if err == nil {
		out.Proposed = makeLogoRecord(slug, prop)
	}
	return out, nil
}

// ClassifyAndValidateLogoSource validates an external research agent's sourceUrl and optional
// linkedFromUrl against the #425 official/state/allowlisted-vendor domain rules.
func ClassifyAndValidateLogoSource(officialDomain, sourceURL string, linkedFromURL *string) (string, string, *string, error) {
	cleanURL, err := ValidateHTTPURL("sourceUrl", sourceURL)
	if err != nil {
		return "", "", nil, err
	}

	var cleanLinked *string
	if linkedFromURL != nil {
		trimmed := strings.TrimSpace(*linkedFromURL)
		if trimmed != "" {
			u, err := ValidateHTTPURL("linkedFromUrl", trimmed)
			if err != nil {
				return "", "", nil, err
			}
			cleanLinked = &u
		}
	}

	sourceHost, err := urlHostname(cleanURL)
	if err != nil || sourceHost == "" {
		return "", "", nil, bad("sourceUrl", "Enter an http or https URL with a domain name.")
	}

	if officialDomain != "" && hostMatchesDomain(sourceHost, officialDomain) {
		return cleanURL, SourceOfficial, cleanLinked, nil
	}
	if matchesAnyDomain(sourceHost, stateAndFederalDomains) {
		return cleanURL, SourceState, cleanLinked, nil
	}
	if matchesAnyDomain(sourceHost, vendorPortalDomains) {
		if cleanLinked == nil {
			return "", "", nil, bad("linkedFromUrl", fmt.Sprintf("Vendor portal %q requires linkedFromUrl on the official or state domain.", sourceHost))
		}
		linkedHost, err := urlHostname(*cleanLinked)
		if err != nil || linkedHost == "" {
			return "", "", nil, bad("linkedFromUrl", "linkedFromUrl must be a valid http or https URL.")
		}
		if (officialDomain != "" && hostMatchesDomain(linkedHost, officialDomain)) || matchesAnyDomain(linkedHost, stateAndFederalDomains) {
			return cleanURL, SourceVendorPortal, cleanLinked, nil
		}
		return "", "", nil, bad("linkedFromUrl", fmt.Sprintf("linkedFromUrl host %q must be on the official town domain or an allowed state/federal domain.", linkedHost))
	}

	if officialDomain == "" {
		return "", "", nil, bad("sourceUrl", fmt.Sprintf("Source host %q is not an allowed state/federal domain and this town has no official website yet.", sourceHost))
	}
	return "", "", nil, bad("sourceUrl", fmt.Sprintf("Source host %q is not the official domain (%s), an allowed state/federal domain, or an allowlisted vendor portal.", sourceHost, officialDomain))
}

func (s *Service) deleteBlobBestEffort(ctx context.Context, key string) {
	if s.blob == nil || key == "" {
		return
	}
	if err := s.blob.Delete(context.WithoutCancel(ctx), key); err != nil {
		slog.ErrorContext(ctx, "authorityfacts: delete logo object", "key", key, "err", err)
	}
}

// ProposeAuthorityLogo validates, sanitizes, and stores a research-agent logo upload in proposed state.
func (s *Service) ProposeAuthorityLogo(ctx context.Context, actor Actor, slug string, fileBytes []byte, sourceURL string, linkedFromURL *string) (*AuthorityLogoRecord, error) {
	if s.blob == nil {
		return nil, ErrNoLogoStorage
	}
	cleanSlug := strings.TrimSpace(slug)
	if cleanSlug == "" {
		return nil, ErrTownNotFound
	}

	q := s.store.Queries()
	town, err := q.GetAuthorityTownBySlug(ctx, cleanSlug)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTownNotFound
	}
	if err != nil {
		return nil, err
	}
	if town.IsCustomer {
		return nil, conflict("slug", "This Authority already uses PierKeeper directly and does not accept research submissions.")
	}

	approvedState := FactStateApproved
	approvedFacts, err := q.ListAuthorityFactsByTown(ctx, gen.ListAuthorityFactsByTownParams{
		TownGeoid: town.Geoid,
		State:     &approvedState,
	})
	if err != nil {
		return nil, err
	}
	officialDomain := resolveOfficialDomain(approvedFacts, town.Website)
	cleanSourceURL, sourceKind, cleanLinked, err := ClassifyAndValidateLogoSource(officialDomain, sourceURL, linkedFromURL)
	if err != nil {
		return nil, err
	}

	validated, err := images.ValidateAndSanitizeLogo(fileBytes)
	if err != nil {
		var ve *images.LogoValidationError
		if errors.As(err, &ve) {
			return nil, bad("file", ve.Message)
		}
		return nil, err
	}

	logoID := uuid.New()
	key := "authority-logos/" + town.Geoid + "/" + logoID.String() + validated.Ext
	if err := s.blob.Put(ctx, key, bytes.NewReader(validated.Data), int64(len(validated.Data))); err != nil {
		return nil, fmt.Errorf("authorityfacts: store proposed logo: %w", err)
	}

	var stored gen.AuthorityLogo
	var supersededKey string
	err = s.store.WithTx(ctx, func(txq *gen.Queries) error {
		curTown, err := txq.GetAuthorityTownBySlug(ctx, cleanSlug)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTownNotFound
		}
		if err != nil {
			return err
		}
		if curTown.IsCustomer {
			return conflict("slug", "This Authority already uses PierKeeper directly and does not accept research submissions.")
		}
		if err := txq.LockAuthorityLogoSlot(ctx, curTown.Geoid); err != nil {
			return err
		}
		priorProp, err := txq.LockProposedAuthorityLogoByTown(ctx, curTown.Geoid)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil {
			if _, err := txq.TransitionAuthorityLogoState(ctx, gen.TransitionAuthorityLogoStateParams{
				ID:          priorProp.ID,
				State:       "superseded",
				SetReviewer: false,
			}); err != nil {
				return err
			}
			supersededKey = priorProp.StorageKey
		}

		w := int32(validated.Width)  // #nosec G115 -- validated pixel bounds
		h := int32(validated.Height) // #nosec G115 -- validated pixel bounds
		row, err := txq.InsertAuthorityLogo(ctx, gen.InsertAuthorityLogoParams{
			ID:                 logoID,
			TownGeoid:          curTown.Geoid,
			State:              "proposed",
			StorageKey:         key,
			ContentType:        validated.ContentType,
			ByteSize:           int64(len(validated.Data)),
			Sha256:             validated.SHA256,
			Width:              &w,
			Height:             &h,
			SourceUrl:          &cleanSourceURL,
			SourceKind:         &sourceKind,
			LinkedFromUrl:      cleanLinked,
			ProposerApiKeyID:   pgUUID(actor.KeyID),
			ProposerIdentityID: pgUUID(actor.ID),
			ProposerName:       actor.Name,
		})
		if err != nil {
			return err
		}
		if err := audit(ctx, txq, actor, "research.logo.propose", map[string]any{
			"logoId":      row.ID,
			"townGeoid":   curTown.Geoid,
			"slug":        curTown.SuggestedSlug,
			"contentType": row.ContentType,
			"byteSize":    row.ByteSize,
			"sha256":      row.Sha256,
			"sourceUrl":   cleanSourceURL,
			"sourceKind":  sourceKind,
		}); err != nil {
			return err
		}
		stored = row
		return nil
	})
	if err != nil {
		s.deleteBlobBestEffort(ctx, key)
		return nil, err
	}
	if supersededKey != "" {
		s.deleteBlobBestEffort(ctx, supersededKey)
	}
	return makeLogoRecord(town.SuggestedSlug, stored), nil
}

// GetAuthorityLogoState returns the current approved and pending proposed logos for an Authority.
func (s *Service) GetAuthorityLogoState(ctx context.Context, slug string) (AuthorityLogoStateResult, error) {
	q := s.store.Queries()
	resolved, err := resolveConsoleAuthority(ctx, q, slug)
	if err != nil {
		return AuthorityLogoStateResult{}, err
	}
	if resolved.townGeoid == nil {
		return AuthorityLogoStateResult{}, nil
	}
	return loadLogoState(ctx, q, resolved.slug, *resolved.townGeoid)
}

// UploadAuthorityLogo validates, sanitizes, and immediately publishes a logo uploaded by a super-admin.
func (s *Service) UploadAuthorityLogo(ctx context.Context, actor Actor, slug string, fileBytes []byte) (AuthorityLogoStateResult, error) {
	if s.blob == nil {
		return AuthorityLogoStateResult{}, ErrNoLogoStorage
	}
	resolvedPre, err := resolveConsoleAuthority(ctx, s.store.Queries(), slug)
	if err != nil {
		return AuthorityLogoStateResult{}, err
	}
	if resolvedPre.townGeoid == nil {
		return AuthorityLogoStateResult{}, conflict("slug", "Link this Authority to a town before uploading a logo.")
	}

	validated, err := images.ValidateAndSanitizeLogo(fileBytes)
	if err != nil {
		var ve *images.LogoValidationError
		if errors.As(err, &ve) {
			return AuthorityLogoStateResult{}, bad("file", ve.Message)
		}
		return AuthorityLogoStateResult{}, err
	}

	logoID := uuid.New()
	key := "authority-logos/" + *resolvedPre.townGeoid + "/" + logoID.String() + validated.Ext
	if err := s.blob.Put(ctx, key, bytes.NewReader(validated.Data), int64(len(validated.Data))); err != nil {
		return AuthorityLogoStateResult{}, fmt.Errorf("authorityfacts: store approved logo: %w", err)
	}

	var out AuthorityLogoStateResult
	var supersededKey string
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		resolved, err := resolveConsoleAuthority(ctx, q, slug)
		if err != nil {
			return err
		}
		if resolved.townGeoid == nil {
			return conflict("slug", "Link this Authority to a town before uploading a logo.")
		}
		geoid := *resolved.townGeoid
		if err := q.LockAuthorityLogoSlot(ctx, geoid); err != nil {
			return err
		}

		priorApp, err := q.LockApprovedAuthorityLogoByTown(ctx, geoid)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil {
			if _, err := q.TransitionAuthorityLogoState(ctx, gen.TransitionAuthorityLogoStateParams{
				ID:          priorApp.ID,
				State:       "superseded",
				SetReviewer: false,
			}); err != nil {
				return err
			}
			supersededKey = priorApp.StorageKey
		}

		now := time.Now().UTC()
		w := int32(validated.Width)  // #nosec G115 -- validated pixel bounds
		h := int32(validated.Height) // #nosec G115 -- validated pixel bounds
		row, err := q.InsertAuthorityLogo(ctx, gen.InsertAuthorityLogoParams{
			ID:                 logoID,
			TownGeoid:          geoid,
			State:              "approved",
			StorageKey:         key,
			ContentType:        validated.ContentType,
			ByteSize:           int64(len(validated.Data)),
			Sha256:             validated.SHA256,
			Width:              &w,
			Height:             &h,
			ProposerIdentityID: pgUUID(actor.ID),
			ProposerName:       actor.Name,
			ReviewerIdentityID: pgUUID(actor.ID),
			ReviewerName:       actor.Name,
			ReviewedAt:         pgtype.Timestamptz{Time: now, Valid: true},
		})
		if err != nil {
			return err
		}

		pubURL := LogoPublicURL(resolved.slug, row.Sha256)
		if resolved.tenantID != nil {
			if err := q.SetTenantLogoURL(ctx, gen.SetTenantLogoURLParams{
				ID:      *resolved.tenantID,
				LogoUrl: &pubURL,
			}); err != nil {
				return err
			}
		}

		detail := map[string]any{
			"logoId":      row.ID,
			"townGeoid":   geoid,
			"slug":        resolved.slug,
			"contentType": row.ContentType,
			"byteSize":    row.ByteSize,
			"sha256":      row.Sha256,
			"url":         pubURL,
		}
		if err := auditConsoleMutation(ctx, q, actor, resolved, "authority_logo.upload", "authority.logo_updated",
			"uploaded the Authority logo", detail); err != nil {
			return err
		}
		out, err = loadLogoState(ctx, q, resolved.slug, geoid)
		return err
	})
	if err != nil {
		s.deleteBlobBestEffort(ctx, key)
		return AuthorityLogoStateResult{}, err
	}
	if supersededKey != "" {
		s.deleteBlobBestEffort(ctx, supersededKey)
	}
	return out, nil
}

// DecideAuthorityLogo approves or rejects a pending proposed logo, or removes the approved logo.
func (s *Service) DecideAuthorityLogo(ctx context.Context, actor Actor, slug, decision string, rejectionReason *string) (AuthorityLogoStateResult, error) {
	cleanDecision := strings.TrimSpace(decision)
	if cleanDecision != LogoDecisionApprove && cleanDecision != LogoDecisionReject && cleanDecision != LogoDecisionRemove {
		return AuthorityLogoStateResult{}, bad("decision", "Choose approve, reject, or remove.")
	}
	cleanReason := trimPtr(rejectionReason)

	var out AuthorityLogoStateResult
	var deleteKeys []string
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		resolved, err := resolveConsoleAuthority(ctx, q, slug)
		if err != nil {
			return err
		}
		if resolved.townGeoid == nil {
			return conflict("slug", "Link this Authority to a town first.")
		}
		geoid := *resolved.townGeoid
		if err := q.LockAuthorityLogoSlot(ctx, geoid); err != nil {
			return err
		}

		switch cleanDecision {
		case LogoDecisionApprove:
			prop, err := q.LockProposedAuthorityLogoByTown(ctx, geoid)
			if errors.Is(err, pgx.ErrNoRows) {
				return conflict("decision", "There is no pending logo to approve.")
			}
			if err != nil {
				return err
			}
			priorApp, err := q.LockApprovedAuthorityLogoByTown(ctx, geoid)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if err == nil {
				if _, err := q.TransitionAuthorityLogoState(ctx, gen.TransitionAuthorityLogoStateParams{
					ID:          priorApp.ID,
					State:       "superseded",
					SetReviewer: false,
				}); err != nil {
					return err
				}
				deleteKeys = append(deleteKeys, priorApp.StorageKey)
			}
			approved, err := q.TransitionAuthorityLogoState(ctx, gen.TransitionAuthorityLogoStateParams{
				ID:                 prop.ID,
				State:              "approved",
				ReviewerIdentityID: pgUUID(actor.ID),
				SetReviewer:        true,
				ReviewerName:       actor.Name,
			})
			if err != nil {
				return err
			}
			pubURL := LogoPublicURL(resolved.slug, approved.Sha256)
			if resolved.tenantID != nil {
				if err := q.SetTenantLogoURL(ctx, gen.SetTenantLogoURLParams{
					ID:      *resolved.tenantID,
					LogoUrl: &pubURL,
				}); err != nil {
					return err
				}
			}
			detail := map[string]any{
				"logoId":    approved.ID,
				"townGeoid": geoid,
				"slug":      resolved.slug,
				"sha256":    approved.Sha256,
				"url":       pubURL,
			}
			if err := auditConsoleMutation(ctx, q, actor, resolved, "authority_logo.approve", "authority.logo_updated",
				"approved the Authority logo", detail); err != nil {
				return err
			}

		case LogoDecisionReject:
			prop, err := q.LockProposedAuthorityLogoByTown(ctx, geoid)
			if errors.Is(err, pgx.ErrNoRows) {
				return conflict("decision", "There is no pending logo to reject.")
			}
			if err != nil {
				return err
			}
			rejected, err := q.TransitionAuthorityLogoState(ctx, gen.TransitionAuthorityLogoStateParams{
				ID:                 prop.ID,
				State:              "rejected",
				RejectionReason:    cleanReason,
				ReviewerIdentityID: pgUUID(actor.ID),
				SetReviewer:        true,
				ReviewerName:       actor.Name,
			})
			if err != nil {
				return err
			}
			deleteKeys = append(deleteKeys, rejected.StorageKey)
			detail := map[string]any{
				"logoId":    rejected.ID,
				"townGeoid": geoid,
				"slug":      resolved.slug,
				"reason":    cleanReason,
			}
			if err := auditConsoleMutation(ctx, q, actor, resolved, "authority_logo.reject", "authority.logo_removed",
				"rejected the proposed Authority logo", detail); err != nil {
				return err
			}

		case LogoDecisionRemove:
			app, err := q.LockApprovedAuthorityLogoByTown(ctx, geoid)
			if errors.Is(err, pgx.ErrNoRows) {
				if resolved.tenant != nil && resolved.tenant.LogoUrl != nil {
					if err := q.SetTenantLogoURL(ctx, gen.SetTenantLogoURLParams{
						ID:      resolved.tenant.ID,
						LogoUrl: nil,
					}); err != nil {
						return err
					}
					detail := map[string]any{
						"townGeoid": geoid,
						"slug":      resolved.slug,
					}
					if err := auditConsoleMutation(ctx, q, actor, resolved, "authority_logo.remove", "authority.logo_removed",
						"removed the Authority logo", detail); err != nil {
						return err
					}
					out, err = loadLogoState(ctx, q, resolved.slug, geoid)
					return err
				}
				return ErrLogoNotFound
			}
			if err != nil {
				return err
			}
			removed, err := q.TransitionAuthorityLogoState(ctx, gen.TransitionAuthorityLogoStateParams{
				ID:                 app.ID,
				State:              "removed",
				ReviewerIdentityID: pgUUID(actor.ID),
				SetReviewer:        true,
				ReviewerName:       actor.Name,
			})
			if err != nil {
				return err
			}
			deleteKeys = append(deleteKeys, removed.StorageKey)
			if resolved.tenantID != nil {
				if err := q.SetTenantLogoURL(ctx, gen.SetTenantLogoURLParams{
					ID:      *resolved.tenantID,
					LogoUrl: nil,
				}); err != nil {
					return err
				}
			}
			detail := map[string]any{
				"logoId":    removed.ID,
				"townGeoid": geoid,
				"slug":      resolved.slug,
			}
			if err := auditConsoleMutation(ctx, q, actor, resolved, "authority_logo.remove", "authority.logo_removed",
				"removed the Authority logo", detail); err != nil {
				return err
			}
		}

		out, err = loadLogoState(ctx, q, resolved.slug, geoid)
		return err
	})
	if err != nil {
		return AuthorityLogoStateResult{}, err
	}
	for _, k := range deleteKeys {
		s.deleteBlobBestEffort(ctx, k)
	}
	return out, nil
}

// OpenApprovedLogoForPublicBySlug opens the approved logo stream for public serving by Authority slug.
// Returns ErrLogoNotFound when absent or only proposed/rejected, and ErrTownNotFound when unknown or hidden unlinked.
func (s *Service) OpenApprovedLogoForPublicBySlug(ctx context.Context, slug string) (gen.AuthorityLogo, io.ReadCloser, error) {
	if s.blob == nil {
		return gen.AuthorityLogo{}, nil, ErrNoLogoStorage
	}
	q := s.store.Queries()
	resolved, err := resolveConsoleAuthority(ctx, q, slug)
	if err != nil {
		return gen.AuthorityLogo{}, nil, err
	}
	if resolved.townGeoid == nil {
		return gen.AuthorityLogo{}, nil, ErrLogoNotFound
	}
	if resolved.town != nil && resolved.town.Hidden && resolved.tenant == nil {
		return gen.AuthorityLogo{}, nil, ErrTownNotFound
	}
	row, err := q.GetApprovedAuthorityLogoByTown(ctx, *resolved.townGeoid)
	if errors.Is(err, pgx.ErrNoRows) {
		return gen.AuthorityLogo{}, nil, ErrLogoNotFound
	}
	if err != nil {
		return gen.AuthorityLogo{}, nil, err
	}
	rc, err := s.blob.Get(ctx, row.StorageKey)
	if err != nil {
		return gen.AuthorityLogo{}, nil, err
	}
	return row, rc, nil
}

// OpenApprovedLogoForPublicByGeoid opens the approved logo stream for public serving by 10-digit Census geoid.
func (s *Service) OpenApprovedLogoForPublicByGeoid(ctx context.Context, geoid string) (gen.AuthorityLogo, io.ReadCloser, error) {
	if s.blob == nil {
		return gen.AuthorityLogo{}, nil, ErrNoLogoStorage
	}
	cleanGeoid, err := ValidateTownGeoid(geoid)
	if err != nil {
		return gen.AuthorityLogo{}, nil, err
	}
	q := s.store.Queries()
	town, err := q.GetPublicTownForFacts(ctx, cleanGeoid)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && town.Hidden && !town.IsCustomer) {
		return gen.AuthorityLogo{}, nil, ErrTownNotFound
	}
	if err != nil {
		return gen.AuthorityLogo{}, nil, err
	}
	row, err := q.GetApprovedAuthorityLogoByTown(ctx, cleanGeoid)
	if errors.Is(err, pgx.ErrNoRows) {
		return gen.AuthorityLogo{}, nil, ErrLogoNotFound
	}
	if err != nil {
		return gen.AuthorityLogo{}, nil, err
	}
	rc, err := s.blob.Get(ctx, row.StorageKey)
	if err != nil {
		return gen.AuthorityLogo{}, nil, err
	}
	return row, rc, nil
}

// OpenLogoFileForConsole opens an approved or proposed logo stream for authenticated super-admin preview.
func (s *Service) OpenLogoFileForConsole(ctx context.Context, slug string, logoID uuid.UUID) (gen.AuthorityLogo, io.ReadCloser, error) {
	if s.blob == nil {
		return gen.AuthorityLogo{}, nil, ErrNoLogoStorage
	}
	q := s.store.Queries()
	resolved, err := resolveConsoleAuthority(ctx, q, slug)
	if err != nil {
		return gen.AuthorityLogo{}, nil, err
	}
	if resolved.townGeoid == nil {
		return gen.AuthorityLogo{}, nil, ErrLogoNotFound
	}
	row, err := q.GetAuthorityLogoByID(ctx, gen.GetAuthorityLogoByIDParams{
		ID:        logoID,
		TownGeoid: *resolved.townGeoid,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return gen.AuthorityLogo{}, nil, ErrLogoNotFound
	}
	if err != nil {
		return gen.AuthorityLogo{}, nil, err
	}
	if row.State != "approved" && row.State != "proposed" {
		return gen.AuthorityLogo{}, nil, ErrLogoNotFound
	}
	rc, err := s.blob.Get(ctx, row.StorageKey)
	if err != nil {
		return gen.AuthorityLogo{}, nil, err
	}
	return row, rc, nil
}
