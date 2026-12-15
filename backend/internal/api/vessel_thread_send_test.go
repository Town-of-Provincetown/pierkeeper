package api

import (
	"testing"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

// A thread says up front when no one can receive a message, so the page does not offer a send
// that the server then refuses.
func TestVesselThreadSaysWhenNoOneCanReceive(t *testing.T) {
	cases := []struct {
		name   string
		thread vessels.VesselThread
		send   bool
		reason string
	}{
		{"an owner who can receive", vessels.VesselThread{}, true, ""},
		{"no known owner", vessels.VesselThread{OwnerUnknown: true}, false, msgOwnerUnknown},
		{"the owner removed the vessel", vessels.VesselThread{RemovedAt: new(time.Now())}, false, msgVesselRemoved},
	}
	for _, c := range cases {
		out := vesselThreadToAPI(c.thread)
		got := ""
		if out.CannotSendReason != nil {
			got = *out.CannotSendReason
		}
		if out.CanSend != c.send || got != c.reason {
			t.Errorf("%s: canSend %v, reason %q; want %v, %q", c.name, out.CanSend, got, c.send, c.reason)
		}
	}
}
