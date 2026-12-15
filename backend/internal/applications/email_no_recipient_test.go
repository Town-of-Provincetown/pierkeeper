package applications

import (
	"context"
	"errors"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
	"github.com/google/uuid"
)

type countingMailer struct{ sent int }

func (c *countingMailer) Send(_ context.Context, _ auth.Email) (string, error) {
	c.sent++
	return "id", nil
}

// A person may have no email. An applicant email for that person is skipped: no send, no
// email_messages row (the store is nil here, so any database access would panic).
func TestSendMessageSkipsAPersonWithNoEmail(t *testing.T) {
	m := &countingMailer{}
	s := &Service{mailer: m}
	id, err := s.sendMessageInline(context.Background(), uuid.New(), "  ", "Subject",
		email.Message{Heading: "Hi", Body: []string{"x"}}, emailMeta{Kind: "test"}, true, nil)
	if !errors.Is(err, auth.ErrNoRecipient) || id != "" {
		t.Fatalf("want ErrNoRecipient and no id, got %q %v", id, err)
	}
	if m.sent != 0 {
		t.Fatalf("the mailer was called %d times", m.sent)
	}
}

// The vessel message email refuses an owner with no email before it reads anything else. The
// caller logs the refusal and the action goes on.
func TestVesselMessageEmailRefusesAnOwnerWithNoEmail(t *testing.T) {
	m := &countingMailer{}
	s := &Service{mailer: m}
	err := s.SendVesselMessageEmail(context.Background(), uuid.New(), vessels.VesselMessageEmail{Kind: vessels.EmailKindMessage})
	if err == nil {
		t.Fatal("want an error for an owner with no email")
	}
	if m.sent != 0 {
		t.Fatalf("the mailer was called %d times", m.sent)
	}
}
