package storage

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
)

// TestFSStoreRoundTrip covers the filesystem store: Put streams bytes under a flattened key, Get
// reads them back, Delete removes (and is a no-op when absent).
func TestFSStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, err := newFSStore(t.TempDir())
	if err != nil {
		t.Fatalf("newFSStore: %v", err)
	}

	const key = "sonar/tenant-123/abc.tif"
	const want = "raster-bytes"
	if err := s.Put(ctx, key, strings.NewReader(want), int64(len(want))); err != nil {
		t.Fatalf("Put: %v", err)
	}

	rc, err := s.Get(ctx, key)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	got, err := io.ReadAll(rc)
	rc.Close()
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(got) != want {
		t.Fatalf("round-trip = %q, want %q", got, want)
	}

	if err := s.Delete(ctx, key); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Get(ctx, key); err == nil {
		t.Fatal("Get after Delete: want error, got nil")
	}
	// Deleting an absent object is a no-op.
	if err := s.Delete(ctx, key); err != nil {
		t.Fatalf("Delete (absent): want nil, got %v", err)
	}
}

// TestNewSelectsFilesystemWhenNoBucket verifies New falls back to the filesystem store when no S3
// bucket is configured.
func TestNewSelectsFilesystemWhenNoBucket(t *testing.T) {
	s, err := New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, ok := s.(*fsStore); !ok {
		t.Fatalf("New without S3Bucket = %T, want *fsStore", s)
	}
}
