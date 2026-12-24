package rehearsal

import "testing"

func TestLimitIsTen(t *testing.T) {
	if Limit != 10 {
		t.Fatalf("Limit = %d, want 10", Limit)
	}
}
