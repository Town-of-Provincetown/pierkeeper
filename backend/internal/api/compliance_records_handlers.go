package api

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/compliance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// Providers and devices of the compliance section (#266, step 2).

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func providerOut(p gen.ComplianceProvider) ComplianceProvider {
	out := ComplianceProvider{Id: p.ID, Name: p.Name, Purpose: p.Purpose, DataShared: p.DataShared, Certifications: p.Certifications,
		TermsAccepted: p.TermsState == "accepted", TermsNotes: p.TermsNotes, IncidentTerms: p.IncidentTerms, Actions: p.Actions,
		Links: []ComplianceLink{}, ReviewedOn: pgDayStr(p.ReviewedOn.Valid, p.ReviewedOn.Time), NextReviewOn: pgDayStr(p.NextReviewOn.Valid, p.NextReviewOn.Time)}
	_ = json.Unmarshal(p.Links, &out.Links)
	return out
}

// providerIn reads the body; a date it cannot read is a refusal.
func providerIn(b ComplianceProviderInput) (compliance.ProviderInput, error) {
	in := compliance.ProviderInput{Name: b.Name, Purpose: str(b.Purpose), DataShared: str(b.DataShared), Certifications: str(b.Certifications),
		TermsAccepted: b.TermsAccepted, TermsNotes: str(b.TermsNotes), IncidentTerms: str(b.IncidentTerms), Actions: str(b.Actions)}
	for _, l := range b.Links {
		in.Links = append(in.Links, compliance.Link{Label: l.Label, URL: l.Url})
	}
	var err error
	if in.ReviewedOn, err = optDay("reviewedOn", b.ReviewedOn); err != nil {
		return in, err
	}
	in.NextReviewOn, err = optDay("nextReviewOn", b.NextReviewOn)
	return in, err
}

func (s *Server) ListComplianceProviders(ctx context.Context, _ ListComplianceProvidersRequestObject) (ListComplianceProvidersResponseObject, error) {
	if _, ok := s.complianceActor(ctx); !ok {
		return ListComplianceProviders403Response{}, nil
	}
	rows, err := s.compliance.ListProviders(ctx)
	if err != nil {
		return nil, err
	}
	out := make(ListComplianceProviders200JSONResponse, 0, len(rows))
	for _, p := range rows {
		out = append(out, providerOut(p))
	}
	return out, nil
}

func (s *Server) AddComplianceProvider(ctx context.Context, req AddComplianceProviderRequestObject) (AddComplianceProviderResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok || req.Body == nil {
		return AddComplianceProvider403Response{}, nil
	}
	in, err := providerIn(*req.Body)
	var row gen.ComplianceProvider
	if err == nil {
		row, err = s.compliance.CreateProvider(ctx, actor, in)
	}
	if r, ok := refusal(err); ok {
		if r.Status == 409 {
			return AddComplianceProvider409JSONResponse(errBody(r)), nil
		}
		return AddComplianceProvider400JSONResponse(errBody(r)), nil
	} else if err != nil {
		return nil, err
	}
	return AddComplianceProvider200JSONResponse(providerOut(row)), nil
}

func (s *Server) UpdateComplianceProvider(ctx context.Context, req UpdateComplianceProviderRequestObject) (UpdateComplianceProviderResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok || req.Body == nil {
		return UpdateComplianceProvider403Response{}, nil
	}
	in, err := providerIn(*req.Body)
	var row gen.ComplianceProvider
	if err == nil {
		row, err = s.compliance.UpdateProvider(ctx, actor, req.Id, in)
	}
	if errors.Is(err, compliance.ErrNotFound) {
		return UpdateComplianceProvider404Response{}, nil
	} else if r, ok := refusal(err); ok {
		return UpdateComplianceProvider400JSONResponse(errBody(r)), nil
	} else if err != nil {
		return nil, err
	}
	return UpdateComplianceProvider200JSONResponse(providerOut(row)), nil
}

func deviceOut(d gen.ComplianceDevice, ownerName, ownerEmail string) ComplianceDevice {
	out := ComplianceDevice{Id: d.ID, Name: d.Name, OperatingSystem: d.OperatingSystem, DiskEncrypted: d.DiskEncrypted,
		AutomaticUpdates: d.AutomaticUpdates, FirewallOn: d.FirewallOn, MalwareProtection: d.MalwareProtection, Notes: d.Notes,
		CheckedOn: d.CheckedOn.Time.Format("2006-01-02"), NextCheckOn: d.NextCheckOn.Time.Format("2006-01-02"),
		OwnerName: ownerName, OwnerEmail: ownerEmail}
	if d.OwnerIdentityID.Valid {
		id := uuid.UUID(d.OwnerIdentityID.Bytes)
		out.OwnerId = &id
	}
	return out
}

func deviceIn(b ComplianceDeviceInput) (compliance.DeviceInput, error) {
	owner := b.OwnerId
	in := compliance.DeviceInput{OwnerID: &owner, Name: b.Name, OperatingSystem: str(b.OperatingSystem), Notes: str(b.Notes),
		DiskEncrypted: b.DiskEncrypted, AutomaticUpdates: b.AutomaticUpdates, FirewallOn: b.FirewallOn, MalwareProtection: b.MalwareProtection}
	var err error
	if in.CheckedOn, err = compliance.ParseDay("checkedOn", b.CheckedOn); err != nil {
		return in, err
	}
	in.NextCheckOn, err = compliance.ParseDay("nextCheckOn", b.NextCheckOn)
	return in, err
}

// deviceRow reads the saved device back with its owner's name, as the list shows it.
func (s *Server) deviceRow(ctx context.Context, d gen.ComplianceDevice) (ComplianceDevice, error) {
	rows, err := s.compliance.ListDevices(ctx)
	if err != nil {
		return ComplianceDevice{}, err
	}
	for _, r := range rows {
		if r.ID == d.ID {
			return deviceOut(d, compliance.PersonName(&r.OwnerName, r.OwnerEmail, ""), r.OwnerEmail), nil
		}
	}
	return deviceOut(d, "", ""), nil
}

func (s *Server) ListComplianceDevices(ctx context.Context, _ ListComplianceDevicesRequestObject) (ListComplianceDevicesResponseObject, error) {
	if _, ok := s.complianceActor(ctx); !ok {
		return ListComplianceDevices403Response{}, nil
	}
	rows, err := s.compliance.ListDevices(ctx)
	if err != nil {
		return nil, err
	}
	out := make(ListComplianceDevices200JSONResponse, 0, len(rows))
	for _, r := range rows {
		d := gen.ComplianceDevice{ID: r.ID, OwnerIdentityID: r.OwnerIdentityID, Name: r.Name, OperatingSystem: r.OperatingSystem,
			DiskEncrypted: r.DiskEncrypted, AutomaticUpdates: r.AutomaticUpdates, FirewallOn: r.FirewallOn,
			MalwareProtection: r.MalwareProtection, Notes: r.Notes, CheckedOn: r.CheckedOn, NextCheckOn: r.NextCheckOn}
		out = append(out, deviceOut(d, compliance.PersonName(&r.OwnerName, r.OwnerEmail, ""), r.OwnerEmail))
	}
	return out, nil
}

func (s *Server) AddComplianceDevice(ctx context.Context, req AddComplianceDeviceRequestObject) (AddComplianceDeviceResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok || req.Body == nil {
		return AddComplianceDevice403Response{}, nil
	}
	in, err := deviceIn(*req.Body)
	var row gen.ComplianceDevice
	if err == nil {
		row, err = s.compliance.CreateDevice(ctx, actor, in)
	}
	if r, ok := refusal(err); ok {
		return AddComplianceDevice400JSONResponse(errBody(r)), nil
	} else if err != nil {
		return nil, err
	}
	out, err := s.deviceRow(ctx, row)
	if err != nil {
		return nil, err
	}
	return AddComplianceDevice200JSONResponse(out), nil
}

func (s *Server) UpdateComplianceDevice(ctx context.Context, req UpdateComplianceDeviceRequestObject) (UpdateComplianceDeviceResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok || req.Body == nil {
		return UpdateComplianceDevice403Response{}, nil
	}
	in, err := deviceIn(*req.Body)
	var row gen.ComplianceDevice
	if err == nil {
		row, err = s.compliance.UpdateDevice(ctx, actor, req.Id, in)
	}
	if errors.Is(err, compliance.ErrNotFound) {
		return UpdateComplianceDevice404Response{}, nil
	} else if r, ok := refusal(err); ok {
		return UpdateComplianceDevice400JSONResponse(errBody(r)), nil
	} else if err != nil {
		return nil, err
	}
	out, err := s.deviceRow(ctx, row)
	if err != nil {
		return nil, err
	}
	return UpdateComplianceDevice200JSONResponse(out), nil
}

func (s *Server) DeleteComplianceDevice(ctx context.Context, req DeleteComplianceDeviceRequestObject) (DeleteComplianceDeviceResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok {
		return DeleteComplianceDevice403Response{}, nil
	}
	err := s.compliance.DeleteDevice(ctx, actor, req.Id)
	if errors.Is(err, compliance.ErrNotFound) {
		return DeleteComplianceDevice404Response{}, nil
	} else if err != nil {
		return nil, err
	}
	return DeleteComplianceDevice204Response{}, nil
}
