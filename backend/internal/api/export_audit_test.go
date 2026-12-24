package api

import "testing"

// checkExportsRecorded proves that every export wrote one audit row and one Logbook row (#26).
// The caller counts the rows before and after a run of at least one export.
func checkExportsRecorded(t *testing.T, audit, feed int64) {
	t.Helper()
	if audit < 1 || audit != feed {
		t.Fatalf("each export writes one audit row and one Logbook row: got %d audit rows and %d Logbook rows", audit, feed)
	}
}
