package api

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestPublicWaitlistProjection(t *testing.T) {
	draft := 4.25
	count := int32(2)
	row := gen.ListPublicWaitlistRow{
		Position:              3,
		VesselLoaFt:           28.5,
		VesselDraftFt:         &draft,
		VesselName:            "Sea Breeze",
		ApplicantName:         "Ada Mariner",
		RejectedMooringOffers: &count,
		WaitlistedAt:          pgtype.Timestamptz{Time: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Valid: true},
		PublicWaitlistDetails: []byte(`{"suppressed":false,"redactedFields":[],"firstName":"Ada","lastName":"Mariner","town":"Example Town","vesselWeightLb":9000,"email":"private@example.test","street":"Secret street"}`),
	}
	entry, ok := projectPublicWaitlist(row)
	if !ok {
		t.Fatal("valid entry suppressed")
	}
	raw, _ := json.Marshal(entry)
	var fields map[string]any
	_ = json.Unmarshal(raw, &fields)
	expected := map[string]any{
		"position":       float64(3),
		"applicantName":  "Ada Mariner",
		"vesselName":     "Sea Breeze",
		"vesselLengthFt": 28.5,
		"waitingSince":   "2026-01-02T03:04:05Z",
		"firstName":      "Ada",
		"lastName":       "Mariner",
		"town":           "Example Town",
		"vesselDraftFt":  4.25,
		"vesselWeightLb": float64(9000),
		"deferrals":      float64(2),
		"waitlistedAt":   "2026-01-02T03:04:05Z",
	}
	if !reflect.DeepEqual(fields, expected) {
		t.Fatalf("projection: %s", raw)
	}

	// Default details (suppressed: false, redactedFields: []) project identity display name and vessel name.
	row.PublicWaitlistDetails = []byte(`{"suppressed":false,"redactedFields":[]}`)
	entry, ok = projectPublicWaitlist(row)
	if !ok || entry.ApplicantName == nil || *entry.ApplicantName != "Ada Mariner" || entry.VesselName == nil || *entry.VesselName != "Sea Breeze" || entry.WaitingSince == nil || *entry.WaitingSince != "2026-01-02T03:04:05Z" {
		t.Fatalf("default projection mismatch: %+v", entry)
	}

	// Redacting only firstName when verified firstName+lastName exist leaves lastName as applicantName.
	row.PublicWaitlistDetails = []byte(`{"suppressed":false,"redactedFields":["firstName"],"firstName":"Ada","lastName":"Mariner"}`)
	entry, ok = projectPublicWaitlist(row)
	if !ok || entry.FirstName != nil || entry.ApplicantName == nil || *entry.ApplicantName != "Mariner" {
		t.Fatalf("partial name redaction mismatch: %+v", entry)
	}

	// Redacting firstName+lastName when using display_name clears applicantName too.
	row.PublicWaitlistDetails = []byte(`{"suppressed":false,"redactedFields":["firstName","lastName"]}`)
	entry, ok = projectPublicWaitlist(row)
	if !ok || entry.ApplicantName != nil {
		t.Fatalf("expected applicantName nil when both firstName and lastName redacted: %+v", entry)
	}

	// Redacting every field hides all personal and vessel fields while keeping position.
	row.PublicWaitlistDetails = []byte(`{"suppressed":false,"redactedFields":["applicantName","vesselName","firstName","lastName","town","vesselLengthFt","vesselDraftFt","vesselWeightLb","waitingSince","waitlistedAt","deferrals"]}`)
	entry, ok = projectPublicWaitlist(row)
	if !ok {
		t.Fatal("redaction suppressed row")
	}
	raw, _ = json.Marshal(entry)
	fields = map[string]any{}
	_ = json.Unmarshal(raw, &fields)
	for key, value := range fields {
		if key != "position" && value != nil {
			t.Errorf("%s leaked: %v", key, value)
		}
	}

	// Empty values stay nil (not invented).
	row.PublicWaitlistDetails = []byte(`{"suppressed":false,"redactedFields":[]}`)
	row.VesselLoaFt = 0
	row.VesselName = ""
	row.ApplicantName = ""
	row.RejectedMooringOffers = nil
	row.WaitlistedAt = pgtype.Timestamptz{}
	entry, ok = projectPublicWaitlist(row)
	if !ok || entry.Deferrals != nil || entry.ApplicantName != nil || entry.VesselName != nil || entry.VesselLengthFt != nil || entry.WaitingSince != nil {
		t.Fatalf("unknown fields invented: %+v", entry)
	}

	for _, rawPolicy := range []string{`{}`, `null`, `{"suppressed":true}`, `{"suppressed":false,"redactedFields":["typo"]}`, `broken`} {
		row.PublicWaitlistDetails = []byte(rawPolicy)
		if _, ok := projectPublicWaitlist(row); ok {
			t.Errorf("unsafe policy accepted: %s", rawPolicy)
		}
	}
}

func TestPublicWaitlistDisabledWithoutDatabase(t *testing.T) {
	s := &Server{}
	result, err := s.GetPublicWaitlist(context.Background(), GetPublicWaitlistRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := result.(GetPublicWaitlist404Response); !ok {
		t.Fatalf("%T", result)
	}
}
