package api

import (
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
	"testing"
)

func TestVesselDeliveryMetadata(t *testing.T) {
	requested, status := true, "sent"
	actual := vesselMessageToAPI(vessels.VesselMessage{EmailRequested: &requested, EmailStatus: &status})
	if actual.EmailRequested == nil || !*actual.EmailRequested || actual.EmailStatus == nil || *actual.EmailStatus != VesselMessageEmailStatusSent {
		t.Fatalf("delivery evidence lost: %+v", actual)
	}
	historical := vesselMessageToAPI(vessels.VesselMessage{})
	if historical.EmailRequested != nil || historical.EmailStatus != nil {
		t.Fatal("invented historical delivery evidence")
	}
	code, _, field, ok := chatRefusal(vessels.ErrEmailUnavailable)
	if !ok || code != 400 || field != "notifyEmail" {
		t.Fatalf("refusal=%d %s %v", code, field, ok)
	}
	available := vesselThreadToAPI(vessels.VesselThread{EmailAvailable: true})
	if available.EmailAvailable == nil || !*available.EmailAvailable {
		t.Fatal("email capability missing")
	}
}
