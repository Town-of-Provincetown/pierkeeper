package api

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/compliance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// Training, offboarding, and incidents and drills of the compliance section (#266, step 3).

func (s *Server) trainingOut(ctx context.Context) (ComplianceTraining, error) {
	rows, err := s.compliance.Training(ctx)
	if err != nil {
		return ComplianceTraining{}, err
	}
	out := ComplianceTraining{BriefingVersion: compliance.BriefingVersion, People: make([]ComplianceTrainingPerson, 0, len(rows))}
	for _, r := range rows {
		p := ComplianceTrainingPerson{Id: r.PersonID, Name: r.Name, Email: r.Email, State: ComplianceTrainingPersonState(r.State)}
		if r.ConfirmedOn != nil {
			on, due, v := r.ConfirmedOn.Format("2006-01-02"), r.DueOn.Format("2006-01-02"), r.Version
			p.ConfirmedOn, p.DueOn, p.BriefingVersion = &on, &due, &v
		}
		out.People = append(out.People, p)
	}
	return out, nil
}

func (s *Server) GetComplianceTraining(ctx context.Context, _ GetComplianceTrainingRequestObject) (GetComplianceTrainingResponseObject, error) {
	if _, ok := s.complianceActor(ctx); !ok {
		return GetComplianceTraining403Response{}, nil
	}
	out, err := s.trainingOut(ctx)
	if err != nil {
		return nil, err
	}
	return GetComplianceTraining200JSONResponse(out), nil
}

func (s *Server) ConfirmComplianceTraining(ctx context.Context, req ConfirmComplianceTrainingRequestObject) (ConfirmComplianceTrainingResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok || req.Body == nil {
		return ConfirmComplianceTraining403Response{}, nil
	}
	err := s.compliance.ConfirmTraining(ctx, actor, req.Body.BriefingVersion)
	if r, ok := refusal(err); ok {
		return ConfirmComplianceTraining400JSONResponse(errBody(r)), nil
	} else if err != nil {
		return nil, err
	}
	out, err := s.trainingOut(ctx)
	if err != nil {
		return nil, err
	}
	return ConfirmComplianceTraining200JSONResponse(out), nil
}

// ---------- offboarding ----------

func offboardingOut(o gen.ComplianceOffboarding) ComplianceOffboarding {
	out := ComplianceOffboarding{Id: o.ID, PersonName: o.PersonName, PersonEmail: o.PersonEmail, Notes: o.Notes,
		StartedOn: o.StartedOn.Time.Format("2006-01-02"), CompletedOn: pgDayStr(o.CompletedOn.Valid, o.CompletedOn.Time),
		RecordedByEmail: o.RecordedByEmail, Steps: map[string]ComplianceOffboardingSteps{}}
	_ = json.Unmarshal(o.Steps, &out.Steps)
	return out
}

func (s *Server) ListComplianceOffboarding(ctx context.Context, _ ListComplianceOffboardingRequestObject) (ListComplianceOffboardingResponseObject, error) {
	if _, ok := s.complianceActor(ctx); !ok {
		return ListComplianceOffboarding403Response{}, nil
	}
	rows, err := s.compliance.ListOffboarding(ctx)
	if err != nil {
		return nil, err
	}
	out := ComplianceOffboardingList{Steps: []ComplianceReviewQuestion{}, Records: make([]ComplianceOffboarding, 0, len(rows))}
	for _, st := range compliance.OffboardingSteps {
		out.Steps = append(out.Steps, ComplianceReviewQuestion{Key: st.Key, Text: st.Text})
	}
	for _, o := range rows {
		out.Records = append(out.Records, offboardingOut(o))
	}
	return ListComplianceOffboarding200JSONResponse(out), nil
}

func (s *Server) StartComplianceOffboarding(ctx context.Context, req StartComplianceOffboardingRequestObject) (StartComplianceOffboardingResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok || req.Body == nil {
		return StartComplianceOffboarding403Response{}, nil
	}
	b := req.Body
	started, err := compliance.ParseDay("startedOn", b.StartedOn)
	var row gen.ComplianceOffboarding
	if err == nil {
		row, err = s.compliance.StartOffboarding(ctx, actor, compliance.OffboardingInput{PersonName: b.PersonName,
			PersonEmail: str(b.PersonEmail), Notes: str(b.Notes), StartedOn: started})
	}
	if r, ok := refusal(err); ok {
		return StartComplianceOffboarding400JSONResponse(errBody(r)), nil
	} else if err != nil {
		return nil, err
	}
	return StartComplianceOffboarding200JSONResponse(offboardingOut(row)), nil
}

func (s *Server) UpdateComplianceOffboarding(ctx context.Context, req UpdateComplianceOffboardingRequestObject) (UpdateComplianceOffboardingResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok || req.Body == nil {
		return UpdateComplianceOffboarding403Response{}, nil
	}
	steps := map[string]string{}
	for k, v := range req.Body.Steps {
		steps[k] = string(v)
	}
	row, err := s.compliance.UpdateOffboarding(ctx, actor, req.Id, steps, str(req.Body.Notes))
	if errors.Is(err, compliance.ErrNotFound) {
		return UpdateComplianceOffboarding404Response{}, nil
	} else if r, ok := refusal(err); ok {
		return UpdateComplianceOffboarding400JSONResponse(errBody(r)), nil
	} else if err != nil {
		return nil, err
	}
	return UpdateComplianceOffboarding200JSONResponse(offboardingOut(row)), nil
}

// ---------- incidents and drills ----------

func incidentOut(i gen.ComplianceIncident) ComplianceIncident {
	return ComplianceIncident{Id: i.ID, Kind: ComplianceIncidentKind(i.Kind), OccurredOn: i.OccurredOn.Time.Format("2006-01-02"),
		Title: i.Title, Summary: i.Summary, Participants: i.Participants, Actions: i.Actions,
		PersonalInfoInvolved: i.PersonalInfoInvolved, Notices: i.Notices, FollowUp: i.FollowUp, RecordedByEmail: i.RecordedByEmail}
}

func (s *Server) ListComplianceIncidents(ctx context.Context, _ ListComplianceIncidentsRequestObject) (ListComplianceIncidentsResponseObject, error) {
	if _, ok := s.complianceActor(ctx); !ok {
		return ListComplianceIncidents403Response{}, nil
	}
	rows, err := s.compliance.ListIncidents(ctx)
	if err != nil {
		return nil, err
	}
	out := make(ListComplianceIncidents200JSONResponse, 0, len(rows))
	for _, i := range rows {
		out = append(out, incidentOut(i))
	}
	return out, nil
}

func (s *Server) RecordComplianceIncident(ctx context.Context, req RecordComplianceIncidentRequestObject) (RecordComplianceIncidentResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok || req.Body == nil {
		return RecordComplianceIncident403Response{}, nil
	}
	b := req.Body
	on, err := compliance.ParseDay("occurredOn", b.OccurredOn)
	var row gen.ComplianceIncident
	if err == nil {
		row, err = s.compliance.RecordIncident(ctx, actor, compliance.IncidentInput{Kind: string(b.Kind), OccurredOn: on, Title: b.Title,
			Summary: str(b.Summary), Participants: str(b.Participants), Actions: str(b.Actions), Notices: str(b.Notices),
			FollowUp: str(b.FollowUp), PersonalInfoInvolved: b.PersonalInfoInvolved})
	}
	if r, ok := refusal(err); ok {
		return RecordComplianceIncident400JSONResponse(errBody(r)), nil
	} else if err != nil {
		return nil, err
	}
	return RecordComplianceIncident200JSONResponse(incidentOut(row)), nil
}
