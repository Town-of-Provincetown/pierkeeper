package slug

import "testing"

// Rehearsal: this test fails on purpose, to show that GitHub refuses the merge.
func TestRehearsalFailsOnPurpose(t *testing.T) {
	t.Fatal("this test fails on purpose")
}
