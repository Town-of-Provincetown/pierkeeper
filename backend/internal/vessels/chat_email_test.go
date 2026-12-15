package vessels_test

import (
	"context"
	"errors"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
	"github.com/google/uuid"
	"testing"
)

type deliveryNotifier struct {
	calls int
	fail  bool
}

func (n *deliveryNotifier) SendVesselMessageEmail(context.Context, uuid.UUID, vessels.VesselMessageEmail) error {
	n.calls++
	if n.fail {
		return errors.New("provider refused the email")
	}
	return nil
}
func (n *deliveryNotifier) NotifyAdminsVesselReply(context.Context, uuid.UUID, vessels.VesselReplyNotice) error {
	return nil
}

func TestVesselMessageEmailChoices(t *testing.T) {
	ctx, store, pool, tid, owner, _ := setup(t)
	svc := vessels.NewService(store)
	vid, err := svc.Create(ctx, owner, tid, vessels.VesselWrite{VesselTypeID: typeIDBySlug(ctx, t, store, tid, "kayak"), Name: "Email choices", LengthFt: 12})
	if err != nil {
		t.Fatal(err)
	}
	useVessel(ctx, t, pool, tid, owner, vid, 1)
	admin := seedAdmin(ctx, t, pool, tid, "email@staff.test")
	actor := vessels.Actor{UserID: &admin, Email: "email@staff.test"}
	notifier := &deliveryNotifier{}
	svc.SetChatNotifier(notifier)
	yes, no := true, false
	cases := []struct {
		name   string
		choice *bool
		fail   bool
		count  int
		status string
	}{
		{"legacy defaults", nil, false, 1, "sent"},
		{"in app only", &no, false, 1, ""},
		{"email enabled", &yes, false, 2, "sent"},
		{"provider failure", &yes, true, 3, "failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			notifier.fail = tc.fail
			msg, err := svc.SendFromStaffWithEmail(ctx, tid, actor, vid, tc.name, nil, true, tc.choice)
			if err != nil {
				t.Fatal(err)
			}
			svc.WaitChatEmails()
			if notifier.calls != tc.count {
				t.Fatalf("email calls=%d, want %d", notifier.calls, tc.count)
			}
			thread, err := svc.Thread(ctx, tid, vessels.ChatStaff(&admin), vid)
			if err != nil {
				t.Fatal(err)
			}
			if !thread.AwaitingOwner || !thread.EmailAvailable {
				t.Fatalf("thread state=%+v", thread)
			}
			var found bool
			for _, saved := range thread.Messages {
				if saved.ID != msg.ID {
					continue
				}
				found = true
				if saved.EmailRequested == nil || *saved.EmailRequested != (tc.choice == nil || *tc.choice) {
					t.Fatalf("recorded choice=%v", saved.EmailRequested)
				}
				if tc.status == "" && saved.EmailStatus != nil {
					t.Fatalf("in-app message acquired email evidence: %v", *saved.EmailStatus)
				}
				if tc.status != "" && (saved.EmailStatus == nil || *saved.EmailStatus != tc.status) {
					t.Fatalf("email status=%v, want %s", saved.EmailStatus, tc.status)
				}
			}
			if !found {
				t.Fatal("saved message missing")
			}
		})
	}
	svc.SetChatNotifier(nil)
	if _, err := svc.SendFromStaffWithEmail(ctx, tid, actor, vid, "Unsupported", nil, false, &yes); !errors.Is(err, vessels.ErrEmailUnavailable) {
		t.Fatalf("unavailable email=%v", err)
	}
	legacy, err := svc.SendFromStaff(ctx, tid, actor, vid, "No notifier", nil, false)
	if err != nil || legacy.EmailStatus == nil || *legacy.EmailStatus != "unavailable" {
		t.Fatalf("legacy without notifier=%+v, %v", legacy, err)
	}
	if _, err := svc.SendFromStaffWithEmail(ctx, uuid.New(), actor, vid, "Foreign municipality", nil, false, &no); !errors.Is(err, vessels.ErrNotFound) {
		t.Fatalf("foreign municipality=%v", err)
	}
	var threadID uuid.UUID
	if err := pool.QueryRow(ctx, "SELECT id FROM vessel_threads WHERE tenant_id=$1 AND vessel_id=$2", tid, vid).Scan(&threadID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO vessel_messages(tenant_id,thread_id,author_role,body) VALUES($1,$2,'staff','Historical message')", tid, threadID); err != nil {
		t.Fatal(err)
	}
	thread, err := svc.Thread(ctx, tid, vessels.ChatOwner(owner), vid)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range thread.Messages {
		if m.Body == "Historical message" && (m.EmailRequested != nil || m.EmailStatus != nil) {
			t.Fatal("historical email evidence was invented")
		}
	}
}
