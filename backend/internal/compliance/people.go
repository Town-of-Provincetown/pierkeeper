package compliance

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// Training (17.04(8)), offboarding (17.03(2)(e)), incidents and drills (17.03(2)(j)) of the
// security program (#266, step 3).

// BriefingVersion names the security briefing in web/src/compliance/briefing.ts. Change both
// together when the text changes; a confirmation records the version that was read.
const BriefingVersion = "2026-11"

// TrainingRow is a super user's last confirmation of the briefing.
type TrainingRow struct {
	PersonID    uuid.UUID
	Name, Email string
	ConfirmedOn *time.Time
	Version     string
	DueOn       *time.Time // nil: never confirmed (due now)
	State       State
}

func (s *Service) Training(ctx context.Context) ([]TrainingRow, error) {
	rows, err := s.store.Queries().LatestComplianceTraining(ctx)
	if err != nil {
		return nil, err
	}
	today := s.Today()
	out := make([]TrainingRow, 0, len(rows))
	for _, r := range rows {
		tr := TrainingRow{PersonID: r.IdentityID, Name: PersonName(&r.DisplayName, r.Email, ""), Email: r.Email, Version: r.BriefingVersion}
		if r.ConfirmedAt.Valid {
			y, m, d := r.ConfirmedAt.Time.In(newYork).Date()
			on := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
			tr.ConfirmedOn = &on
			tr.DueOn = yearAfter(&on)
		}
		tr.State = stateFor(today, tr.DueOn)
		out = append(out, tr)
	}
	return out, nil
}

// ConfirmTraining records that the actor read the briefing. version must be the current one,
// so a page opened before the text changed cannot confirm the new text.
func (s *Service) ConfirmTraining(ctx context.Context, actor Actor, version string) error {
	if version != BriefingVersion {
		return bad("briefingVersion", "The briefing has changed. Reload the page and read the new version.")
	}
	return s.store.WithTx(ctx, func(q *gen.Queries) error {
		if _, err := q.InsertComplianceTraining(ctx, gen.InsertComplianceTrainingParams{IdentityID: actor.ID, BriefingVersion: version}); err != nil {
			return err
		}
		return audit(ctx, q, actor, "compliance.training.confirm", map[string]any{"briefingVersion": version})
	})
}

// ---------- offboarding ----------

// OffboardingSteps are the places where a person's access must end (docs/security/wisp.md,
// "Access and credentials"), in the order to do them.
var OffboardingSteps = []ReviewQuestion{
	{"app_account", "Deactivate their PierKeeper account (Super users page), or confirm that they have none."},
	{"super_user", "Remove the super user role, if they had it."},
	{"railway", "Remove them from the Railway project and workspace."},
	{"github", "Remove them from the GitHub organization and the repository."},
	{"postmark", "Remove them from the Postmark account."},
	{"stripe", "Remove them from the Stripe account."},
	{"anthropic", "Remove them from the Anthropic console."},
	{"secrets", "Rotate every shared secret or API key they knew."},
	{"devices", "Get back or erase company devices, exports and downloaded documents."},
}

// Step states.
const (
	StepOpen          = "open"
	StepDone          = "done"
	StepNotApplicable = "not_applicable"
)

// OffboardingInput starts a record.
type OffboardingInput struct {
	PersonName, PersonEmail, Notes string
	StartedOn                      time.Time
}

func (s *Service) ListOffboarding(ctx context.Context) ([]gen.ComplianceOffboarding, error) {
	return s.store.Queries().ListComplianceOffboarding(ctx)
}

// StartOffboarding opens a record with every step open.
func (s *Service) StartOffboarding(ctx context.Context, actor Actor, in OffboardingInput) (gen.ComplianceOffboarding, error) {
	in.PersonName, in.PersonEmail, in.Notes = strings.TrimSpace(in.PersonName), strings.TrimSpace(in.PersonEmail), strings.TrimSpace(in.Notes)
	switch {
	case in.PersonName == "":
		return gen.ComplianceOffboarding{}, bad("personName", "Enter the name of the person who leaves.")
	case len([]rune(in.PersonName)) > 100:
		return gen.ComplianceOffboarding{}, bad("personName", "Use at most 100 characters.")
	case len(in.PersonEmail) > 200:
		return gen.ComplianceOffboarding{}, bad("personEmail", "Use at most 200 characters.")
	case len([]rune(in.Notes)) > maxText:
		return gen.ComplianceOffboarding{}, bad("notes", "Use at most 5000 characters.")
	case in.StartedOn.After(s.Today()):
		return gen.ComplianceOffboarding{}, bad("startedOn", "The date cannot be in the future.")
	}
	steps := map[string]string{}
	for _, st := range OffboardingSteps {
		steps[st.Key] = StepOpen
	}
	b, err := json.Marshal(steps)
	if err != nil {
		return gen.ComplianceOffboarding{}, err
	}
	var row gen.ComplianceOffboarding
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		var err error
		row, err = q.InsertComplianceOffboarding(ctx, gen.InsertComplianceOffboardingParams{
			PersonName: in.PersonName, PersonEmail: in.PersonEmail, Steps: b, Notes: in.Notes,
			StartedOn: pgDay(&in.StartedOn), RecordedByEmail: actor.Email,
		})
		if err != nil {
			return err
		}
		return audit(ctx, q, actor, "compliance.offboarding.start", map[string]any{"offboardingId": row.ID, "person": in.PersonName})
	})
	return row, err
}

// UpdateOffboarding saves the steps and notes. The record is complete (today) when no step is
// open, and open again when a step is reopened.
func (s *Service) UpdateOffboarding(ctx context.Context, actor Actor, id uuid.UUID, steps map[string]string, notes string) (gen.ComplianceOffboarding, error) {
	notes = strings.TrimSpace(notes)
	if len([]rune(notes)) > maxText {
		return gen.ComplianceOffboarding{}, bad("notes", "Use at most 5000 characters.")
	}
	clean := map[string]string{}
	complete := true
	for _, st := range OffboardingSteps {
		v, ok := steps[st.Key]
		if !ok {
			v = StepOpen
		}
		if v != StepOpen && v != StepDone && v != StepNotApplicable {
			return gen.ComplianceOffboarding{}, bad("steps", "Each step is open, done or not applicable.")
		}
		complete = complete && v != StepOpen
		clean[st.Key] = v
	}
	for k := range steps {
		if _, ok := clean[k]; !ok {
			return gen.ComplianceOffboarding{}, bad("steps", "Unknown step: "+k)
		}
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return gen.ComplianceOffboarding{}, err
	}
	var completedOn *time.Time
	if complete {
		today := s.Today()
		completedOn = &today
	}
	var row gen.ComplianceOffboarding
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		var err error
		row, err = q.UpdateComplianceOffboarding(ctx, gen.UpdateComplianceOffboardingParams{ID: id, Steps: b, Notes: notes, CompletedOn: pgDay(completedOn)})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		return audit(ctx, q, actor, "compliance.offboarding.update", map[string]any{"offboardingId": id, "complete": complete})
	})
	return row, err
}

// ---------- incidents and drills ----------

// IncidentInput is a drill or a real incident (docs/security/incident-response.md).
type IncidentInput struct {
	Kind                                                     string // drill | incident
	OccurredOn                                               time.Time
	Title, Summary, Participants, Actions, Notices, FollowUp string
	PersonalInfoInvolved                                     bool
}

func (s *Service) ListIncidents(ctx context.Context) ([]gen.ComplianceIncident, error) {
	return s.store.Queries().ListComplianceIncidents(ctx)
}

func (s *Service) RecordIncident(ctx context.Context, actor Actor, in IncidentInput) (gen.ComplianceIncident, error) {
	if in.Kind != "drill" && in.Kind != "incident" {
		return gen.ComplianceIncident{}, bad("kind", "Choose a drill or a real incident.")
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return gen.ComplianceIncident{}, bad("title", "Enter a short title.")
	}
	if err := checkText("title", in.Title, 200); err != nil {
		return gen.ComplianceIncident{}, err
	}
	for field, v := range map[string]*string{"summary": &in.Summary, "participants": &in.Participants, "actions": &in.Actions,
		"notices": &in.Notices, "followUp": &in.FollowUp} {
		*v = strings.TrimSpace(*v)
		if err := checkText(field, *v, maxText); err != nil {
			return gen.ComplianceIncident{}, err
		}
	}
	if in.OccurredOn.After(s.Today()) {
		return gen.ComplianceIncident{}, bad("occurredOn", "The date cannot be in the future.")
	}
	var row gen.ComplianceIncident
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		var err error
		row, err = q.InsertComplianceIncident(ctx, gen.InsertComplianceIncidentParams{
			Kind: in.Kind, OccurredOn: pgDay(&in.OccurredOn), Title: in.Title, Summary: in.Summary, Participants: in.Participants,
			Actions: in.Actions, PersonalInfoInvolved: in.PersonalInfoInvolved, Notices: in.Notices, FollowUp: in.FollowUp,
			RecordedByEmail: actor.Email,
		})
		if err != nil {
			return err
		}
		return audit(ctx, q, actor, "compliance."+in.Kind+".record", map[string]any{"incidentId": row.ID, "title": in.Title})
	})
	return row, err
}
