package storage

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
)

// TestNoDeleteKeepsObjects covers the PR-environment wrapper: New with
// StorageDeleteDisabled returns a Store whose Delete does nothing, while Put and Get still
// go through. A preview shares staging's bucket and must never delete from it.
func TestNoDeleteKeepsObjects(t *testing.T) {
	ctx := context.Background()
	s, err := New(config.Config{StagingDir: t.TempDir(), StorageDeleteDisabled: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, ok := s.(noDeleteStore); !ok {
		t.Fatalf("New with StorageDeleteDisabled = %T, want noDeleteStore", s)
	}
	const key = "vessel-photos/v1/p1.jpg"
	if err := s.Put(ctx, key, strings.NewReader("photo"), 5); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.Delete(ctx, key); err != nil {
		t.Fatalf("Delete: want nil, got %v", err)
	}
	rc, err := s.Get(ctx, key)
	if err != nil {
		t.Fatalf("Get after a disabled Delete: %v", err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if string(got) != "photo" {
		t.Fatalf("object after a disabled Delete = %q, want %q", got, "photo")
	}
}

// TestNewWithoutFlagDeletes: without the flag, New does not wrap the store, and Delete
// removes the object.
func TestNewWithoutFlagDeletes(t *testing.T) {
	ctx := context.Background()
	s, err := New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, ok := s.(noDeleteStore); ok {
		t.Fatal("New without StorageDeleteDisabled wrapped the store")
	}
	const key = "k"
	if err := s.Put(ctx, key, strings.NewReader("x"), 1); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.Delete(ctx, key); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Get(ctx, key); err == nil {
		t.Fatal("Get after Delete: want an error")
	}
}
