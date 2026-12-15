package tracker

// The tracker, part 3 (#304): the files that super users attach to an item or to a comment.
// The file goes in the storage bucket under "tracker/", apart from the municipality files. The
// row in tracker_attachments, the audit row and the history line go in one transaction.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

// AttachmentMaxBytes is the largest file (25 MB, the same limit as the other uploads).
const AttachmentMaxBytes = 25 << 20

// MaxFilename is the longest name of a file that the tracker keeps.
const MaxFilename = 255

// attachmentTypes are the file types the tracker accepts. The server finds the type in the
// bytes (http.DetectContentType), never in the word of the browser.
var attachmentTypes = map[string]bool{
	"application/pdf": true, "image/png": true, "image/jpeg": true, "text/plain; charset=utf-8": true,
}

// ErrNoStorage: the tracker has no storage bucket (a test server built without it).
var ErrNoStorage = errors.New("tracker: no file storage")

// SetBlob lets the tracker keep files. Without it, an upload fails with ErrNoStorage.
func (s *Service) SetBlob(b storage.Store) { s.blob = b }

// AttachmentInput is one file to attach. CommentID nil: a file of the item.
type AttachmentInput struct {
	CommentID *uuid.UUID
	Filename  string
	File      []byte
}

// CleanFilename keeps the last part of a path, without control characters or quotes, and at
// most MaxFilename characters. An empty name becomes "file".
func CleanFilename(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if r := []rune(name); len(r) > MaxFilename {
		name = string(r[:MaxFilename])
	}
	if name == "" || name == "." || name == ".." {
		return "file"
	}
	return name
}

// AddAttachment checks the file, stores it in the bucket, then writes its row, the audit row
// and the history line. It gives the item with its files.
func (s *Service) AddAttachment(ctx context.Context, a Actor, number int32, in AttachmentInput) (Item, error) {
	switch {
	case len(in.File) == 0:
		return Item{}, bad("file", "Choose a file. The file is empty.")
	case len(in.File) > AttachmentMaxBytes:
		return Item{}, bad("file", "The file is larger than 25 MB.")
	}
	ctype := http.DetectContentType(in.File)
	if !attachmentTypes[ctype] {
		return Item{}, bad("file", "Attach a PDF, a PNG or JPEG image, or a text file. This file is a different type.")
	}
	if s.blob == nil {
		return Item{}, ErrNoStorage
	}
	filename := CleanFilename(in.Filename)
	// Check the item and the comment before the upload, so a wrong number stores nothing.
	q := s.store.Queries()
	itemID, err := q.GetTrackerItemIDByNumber(ctx, number)
	if errors.Is(err, pgx.ErrNoRows) {
		return Item{}, ErrNotFound
	} else if err != nil {
		return Item{}, err
	}
	if in.CommentID != nil {
		ok, err := q.TrackerCommentOnItem(ctx, gen.TrackerCommentOnItemParams{ID: *in.CommentID, ItemID: itemID})
		if err != nil {
			return Item{}, err
		}
		if !ok {
			return Item{}, ErrNotFound
		}
	}
	key := "tracker/" + uuid.NewString()
	if err := s.blob.Put(ctx, key, bytes.NewReader(in.File), int64(len(in.File))); err != nil {
		return Item{}, fmt.Errorf("tracker: store file: %w", err)
	}
	var out Item
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		cur, err := q.LockTrackerItemByNumber(ctx, number)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		row, err := q.InsertTrackerAttachment(ctx, gen.InsertTrackerAttachmentParams{
			ItemID: cur.ID, CommentID: pgID(in.CommentID), StorageKey: key, Filename: filename, ContentType: ctype,
			SizeBytes: int64(len(in.File)), UploaderIdentityID: pgID(nonNil(a.ID)), UploaderName: a.Email,
		})
		if err != nil {
			return err
		}
		if err := q.TouchTrackerItem(ctx, cur.ID); err != nil {
			return err
		}
		detail := map[string]any{"item": cur.ID, "number": cur.Number, "attachment": row.ID, "filename": filename,
			"contentType": ctype, "sizeBytes": row.SizeBytes}
		if in.CommentID != nil {
			detail["comment"] = *in.CommentID
		}
		if err := audit(ctx, q, a, "tracker.attachment.add", detail); err != nil {
			return err
		}
		if err := event(ctx, q, a, cur.ID, "file_added", []Change{{Field: "file", To: filename}}); err != nil {
			return err
		}
		out, err = s.read(ctx, q, number)
		return err
	})
	if err != nil {
		// The row failed: do not keep its file.
		if derr := s.blob.Delete(context.WithoutCancel(ctx), key); derr != nil {
			slog.ErrorContext(ctx, "tracker: delete of an unused file", "key", key, "err", derr)
		}
		return Item{}, err
	}
	return out, nil
}

// OpenAttachment opens a file of an item. ErrNotFound when the item or the file is absent.
func (s *Service) OpenAttachment(ctx context.Context, number int32, id uuid.UUID) (gen.TrackerAttachment, io.ReadCloser, error) {
	q := s.store.Queries()
	itemID, err := q.GetTrackerItemIDByNumber(ctx, number)
	if errors.Is(err, pgx.ErrNoRows) {
		return gen.TrackerAttachment{}, nil, ErrNotFound
	} else if err != nil {
		return gen.TrackerAttachment{}, nil, err
	}
	row, err := q.GetTrackerAttachment(ctx, gen.GetTrackerAttachmentParams{ID: id, ItemID: itemID})
	if errors.Is(err, pgx.ErrNoRows) {
		return row, nil, ErrNotFound
	} else if err != nil {
		return row, nil, err
	}
	if s.blob == nil {
		return row, nil, ErrNoStorage
	}
	rc, err := s.blob.Get(ctx, row.StorageKey)
	if err != nil {
		return row, nil, fmt.Errorf("tracker: read file: %w", err)
	}
	return row, rc, nil
}

// RemoveAttachment removes a file: the row, the audit row and the history line, then the file
// in the bucket. It gives the item without the file.
func (s *Service) RemoveAttachment(ctx context.Context, a Actor, number int32, id uuid.UUID) (Item, error) {
	var out Item
	var key string
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		cur, err := q.LockTrackerItemByNumber(ctx, number)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		row, err := q.DeleteTrackerAttachment(ctx, gen.DeleteTrackerAttachmentParams{ID: id, ItemID: cur.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		key = row.StorageKey
		if err := q.TouchTrackerItem(ctx, cur.ID); err != nil {
			return err
		}
		detail := map[string]any{"item": cur.ID, "number": cur.Number, "attachment": row.ID, "filename": row.Filename}
		if c := idOf(row.CommentID); c != nil {
			detail["comment"] = *c
		}
		if err := audit(ctx, q, a, "tracker.attachment.remove", detail); err != nil {
			return err
		}
		if err := event(ctx, q, a, cur.ID, "file_removed", []Change{{Field: "file", From: row.Filename}}); err != nil {
			return err
		}
		out, err = s.read(ctx, q, number)
		return err
	})
	if err != nil {
		return Item{}, err
	}
	if s.blob != nil {
		if err := s.blob.Delete(ctx, key); err != nil {
			slog.ErrorContext(ctx, "tracker: file not deleted from the bucket", "key", key, "err", err)
		}
	}
	return out, nil
}
