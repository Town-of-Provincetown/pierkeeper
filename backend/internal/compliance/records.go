package compliance

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// Providers (201 CMR 17.03(2)(f)) and devices (17.04(5)-(7)) of the security program (#266).

const maxText = 5000

func checkText(field, v string, max int) error {
	if len([]rune(v)) > max {
		return bad(field, "Use at most "+itoa(max)+" characters.")
	}
	return nil
}

// checkReview: a review date is not in the future, and the next one comes after it, within a year.
func (s *Service) checkReview(doneField string, done *time.Time, nextField string, next *time.Time) error {
	if done != nil && done.After(s.Today()) {
		return bad(doneField, "The date cannot be in the future.")
	}
	if done != nil && next != nil {
		if !next.After(*done) {
			return bad(nextField, "The next date must be after the last one.")
		}
		if next.After(done.AddDate(1, 0, 0)) {
			return bad(nextField, "Check it again at least once a year.")
		}
	}
	return nil
}

func isUniqueViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

// ---------- providers ----------

// Link is a labeled https link on a provider (its terms, its reports).
type Link struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// ProviderInput is a provider entry.
type ProviderInput struct {
	Name, Purpose, DataShared, Certifications, TermsNotes, IncidentTerms, Actions string
	TermsAccepted                                                                 bool
	Links                                                                         []Link
	ReviewedOn, NextReviewOn                                                      *time.Time
}

// validProvider checks an entry and returns its links as JSON. withName: a new entry (the
// name of a saved entry does not change).
func (s *Service) validProvider(in *ProviderInput, withName bool) ([]byte, error) {
	if withName {
		in.Name = strings.TrimSpace(in.Name)
		if in.Name == "" {
			return nil, bad("name", "Enter the provider's name.")
		}
		if err := checkText("name", in.Name, 100); err != nil {
			return nil, err
		}
	}
	for field, v := range map[string]*string{"purpose": &in.Purpose, "dataShared": &in.DataShared, "certifications": &in.Certifications,
		"termsNotes": &in.TermsNotes, "incidentTerms": &in.IncidentTerms, "actions": &in.Actions} {
		*v = strings.TrimSpace(*v)
		if err := checkText(field, *v, maxText); err != nil {
			return nil, err
		}
	}
	if len(in.Links) > 12 {
		return nil, bad("links", "Use at most 12 links.")
	}
	for i, l := range in.Links {
		l.Label, l.URL = strings.TrimSpace(l.Label), strings.TrimSpace(l.URL)
		u, err := url.Parse(l.URL)
		if l.Label == "" || len([]rune(l.Label)) > 60 {
			return nil, bad("links", "Give each link a label of at most 60 characters.")
		}
		if err != nil || u.Scheme != "https" || u.Host == "" || len(l.URL) > 500 {
			return nil, bad("links", "Each link must be a full https:// address.")
		}
		in.Links[i] = l
	}
	if in.Links == nil {
		in.Links = []Link{}
	}
	if err := s.checkReview("reviewedOn", in.ReviewedOn, "nextReviewOn", in.NextReviewOn); err != nil {
		return nil, err
	}
	return json.Marshal(in.Links)
}

func termsState(accepted bool) string {
	if accepted {
		return "accepted"
	}
	return "action_needed"
}

func (s *Service) ListProviders(ctx context.Context) ([]gen.ComplianceProvider, error) {
	return s.store.Queries().ListComplianceProviders(ctx)
}

func (s *Service) CreateProvider(ctx context.Context, actor Actor, in ProviderInput) (gen.ComplianceProvider, error) {
	links, err := s.validProvider(&in, true)
	if err != nil {
		return gen.ComplianceProvider{}, err
	}
	var row gen.ComplianceProvider
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		var err error
		row, err = q.InsertComplianceProvider(ctx, gen.InsertComplianceProviderParams{
			Name: in.Name, Purpose: in.Purpose, DataShared: in.DataShared, Certifications: in.Certifications,
			TermsState: termsState(in.TermsAccepted), TermsNotes: in.TermsNotes, IncidentTerms: in.IncidentTerms,
			Actions: in.Actions, Links: links, ReviewedOn: pgDay(in.ReviewedOn), NextReviewOn: pgDay(in.NextReviewOn),
		})
		if isUniqueViolation(err) {
			return conflict("A provider with this name exists already.")
		} else if err != nil {
			return err
		}
		return audit(ctx, q, actor, "compliance.provider.add", map[string]any{"providerId": row.ID, "name": in.Name})
	})
	return row, err
}

// UpdateProvider saves an entry. The name stays: it identifies the provider in the audit trail.
func (s *Service) UpdateProvider(ctx context.Context, actor Actor, id uuid.UUID, in ProviderInput) (gen.ComplianceProvider, error) {
	links, err := s.validProvider(&in, false)
	if err != nil {
		return gen.ComplianceProvider{}, err
	}
	var row gen.ComplianceProvider
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		var err error
		row, err = q.UpdateComplianceProvider(ctx, gen.UpdateComplianceProviderParams{
			ID: id, Purpose: in.Purpose, DataShared: in.DataShared, Certifications: in.Certifications,
			TermsState: termsState(in.TermsAccepted), TermsNotes: in.TermsNotes, IncidentTerms: in.IncidentTerms,
			Actions: in.Actions, Links: links, ReviewedOn: pgDay(in.ReviewedOn), NextReviewOn: pgDay(in.NextReviewOn),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		return audit(ctx, q, actor, "compliance.provider.update", map[string]any{"providerId": id, "name": row.Name,
			"termsState": row.TermsState, "nextReviewOn": dayString(in.NextReviewOn)})
	})
	return row, err
}

// ---------- devices ----------

// DeviceInput is the check of one computer that can reach personal information.
type DeviceInput struct {
	OwnerID                                                        *uuid.UUID
	Name, OperatingSystem, Notes                                   string
	DiskEncrypted, AutomaticUpdates, FirewallOn, MalwareProtection bool
	CheckedOn, NextCheckOn                                         time.Time
}

func (s *Service) validDevice(ctx context.Context, q *gen.Queries, in *DeviceInput) error {
	in.Name, in.OperatingSystem, in.Notes = strings.TrimSpace(in.Name), strings.TrimSpace(in.OperatingSystem), strings.TrimSpace(in.Notes)
	if in.Name == "" {
		return bad("name", "Enter a name for the computer, for example \"Arel's MacBook\".")
	}
	if err := checkText("name", in.Name, 100); err != nil {
		return err
	}
	if err := checkText("operatingSystem", in.OperatingSystem, 100); err != nil {
		return err
	}
	if err := checkText("notes", in.Notes, maxText); err != nil {
		return err
	}
	if in.OwnerID == nil {
		return bad("ownerId", "Choose the super user who uses this computer.")
	}
	supers, err := q.ListActiveSuperUsers(ctx)
	if err != nil {
		return err
	}
	for _, p := range supers {
		if p.ID == *in.OwnerID {
			return s.checkReview("checkedOn", &in.CheckedOn, "nextCheckOn", &in.NextCheckOn)
		}
	}
	return bad("ownerId", "Choose an active super user.")
}

func (s *Service) ListDevices(ctx context.Context) ([]gen.ListComplianceDevicesRow, error) {
	return s.store.Queries().ListComplianceDevices(ctx)
}

func (s *Service) CreateDevice(ctx context.Context, actor Actor, in DeviceInput) (gen.ComplianceDevice, error) {
	var row gen.ComplianceDevice
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		if err := s.validDevice(ctx, q, &in); err != nil {
			return err
		}
		var err error
		row, err = q.InsertComplianceDevice(ctx, gen.InsertComplianceDeviceParams{
			OwnerIdentityID: pgID(in.OwnerID), Name: in.Name, OperatingSystem: in.OperatingSystem,
			DiskEncrypted: in.DiskEncrypted, AutomaticUpdates: in.AutomaticUpdates, FirewallOn: in.FirewallOn,
			MalwareProtection: in.MalwareProtection, Notes: in.Notes, CheckedOn: pgDay(&in.CheckedOn), NextCheckOn: pgDay(&in.NextCheckOn),
		})
		if err != nil {
			return err
		}
		return audit(ctx, q, actor, "compliance.device.add", deviceDetail(row.ID, in))
	})
	return row, err
}

func (s *Service) UpdateDevice(ctx context.Context, actor Actor, id uuid.UUID, in DeviceInput) (gen.ComplianceDevice, error) {
	var row gen.ComplianceDevice
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		if err := s.validDevice(ctx, q, &in); err != nil {
			return err
		}
		var err error
		row, err = q.UpdateComplianceDevice(ctx, gen.UpdateComplianceDeviceParams{
			ID: id, OwnerIdentityID: pgID(in.OwnerID), Name: in.Name, OperatingSystem: in.OperatingSystem,
			DiskEncrypted: in.DiskEncrypted, AutomaticUpdates: in.AutomaticUpdates, FirewallOn: in.FirewallOn,
			MalwareProtection: in.MalwareProtection, Notes: in.Notes, CheckedOn: pgDay(&in.CheckedOn), NextCheckOn: pgDay(&in.NextCheckOn),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		return audit(ctx, q, actor, "compliance.device.update", deviceDetail(id, in))
	})
	return row, err
}

func (s *Service) DeleteDevice(ctx context.Context, actor Actor, id uuid.UUID) error {
	return s.store.WithTx(ctx, func(q *gen.Queries) error {
		n, err := q.DeleteComplianceDevice(ctx, id)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return audit(ctx, q, actor, "compliance.device.delete", map[string]any{"deviceId": id})
	})
}

func deviceDetail(id uuid.UUID, in DeviceInput) map[string]any {
	return map[string]any{"deviceId": id, "name": in.Name, "diskEncrypted": in.DiskEncrypted, "automaticUpdates": in.AutomaticUpdates,
		"firewallOn": in.FirewallOn, "malwareProtection": in.MalwareProtection, "checkedOn": dayString(&in.CheckedOn)}
}
