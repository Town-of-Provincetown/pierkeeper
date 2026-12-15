// Package storage abstracts durable staging for large async uploads (the sonar mosaic). The
// upload handler streams the file to a Store and returns immediately; the background ingest
// worker reads it back. Two implementations: a local filesystem store (dev/tests, or a
// single-instance deployment with a volume) and an S3-compatible store (the Railway bucket).
package storage

import (
	"context"
	"errors"
	"io"
	"log"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
)

// ObjectInfo holds size, entity tag, and modification time for one stored object.
type ObjectInfo struct {
	Size    int64
	ETag    string
	ModTime time.Time
}

type Store interface {
	// Put streams r (size bytes; -1 if unknown) to the object named key.
	Put(ctx context.Context, key string, r io.Reader, size int64) error
	// Get opens the object for reading. The caller must Close it.
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	// Delete removes the object (no error if absent).
	Delete(ctx context.Context, key string) error
}

// RangeStore extends Store with object metadata lookup and inclusive byte-range reads.
type RangeStore interface {
	Store
	// Stat returns object metadata for key.
	Stat(ctx context.Context, key string) (ObjectInfo, error)
	// GetRange opens the inclusive byte range [start, end] of key. The caller must Close it.
	GetRange(ctx context.Context, key string, start, end int64) (io.ReadCloser, error)
}

var errRangeUnsupported = errors.New("storage: store does not support range reads")

// New picks the S3-compatible store when a bucket is configured, else the filesystem store.
// With cfg.StorageDeleteDisabled, Delete on the returned Store does nothing (see NoDelete).
func New(cfg config.Config) (Store, error) {
	var s Store
	var err error
	if cfg.S3Bucket != "" {
		s, err = newS3Store(cfg)
	} else {
		s, err = newFSStore(cfg.StagingDir)
	}
	if err != nil {
		return nil, err
	}
	if cfg.StorageDeleteDisabled {
		return NoDelete(s), nil
	}
	return s, nil
}

// NoDelete wraps a Store so that Delete is a no-op that logs the key. Put and Get go
// through. A PR review environment uses it, because it shares staging's bucket.
func NoDelete(s Store) Store { return noDeleteStore{s} }

type noDeleteStore struct{ Store }

func (noDeleteStore) Delete(_ context.Context, key string) error {
	log.Printf("storage: delete of %q skipped (deletes are off in this environment)", key)
	return nil
}

func (n noDeleteStore) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	if rs, ok := n.Store.(RangeStore); ok {
		return rs.Stat(ctx, key)
	}
	return ObjectInfo{}, errRangeUnsupported
}

func (n noDeleteStore) GetRange(ctx context.Context, key string, start, end int64) (io.ReadCloser, error) {
	if rs, ok := n.Store.(RangeStore); ok {
		return rs.GetRange(ctx, key, start, end)
	}
	return nil, errRangeUnsupported
}
