package feed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/recordname"
)

// Event is one interaction to record. Kind must be in the catalog (Kinds). A missing name is
// filled from the membership when its user id is known. OccurredAt nil = now.
type Event struct {
	Kind            string
	ActorKind       string // resident | staff | system
	ActorUserID     *uuid.UUID
	ActorIdentityID *uuid.UUID
	ActorName       string
	SubjectUserID   *uuid.UUID
	SubjectName     string
	VesselID        *uuid.UUID
	VesselName      string
	MooringID       *uuid.UUID
	ApplicationID   *uuid.UUID
	PermitID        *uuid.UUID
	InvoiceID       *uuid.UUID
	LogEntryID      *uuid.UUID   // the staff log entry this row shows
	Subjects        []SubjectTag // explicit subject tags validated inside Guard
	Texts           []string     // staff texts of the action: each person and vessel that they name with "@" becomes a subject
	Summary         string       // the sentence, plain text
	Link            string       // the ADMIN path to open
	Detail          map[string]any
	OccurredAt      *time.Time
}

func (e Event) hasDirectSubjectColumn() bool {
	return e.SubjectUserID != nil || e.VesselID != nil || e.MooringID != nil ||
		e.ApplicationID != nil || e.PermitID != nil || e.InvoiceID != nil
}

// SystemName is the actor name of an automatic action.
const SystemName = "System"

// ErrUnknownKind is returned for a kind that is not in the catalog.
var ErrUnknownKind = errors.New("feed: unknown kind")

// Record writes one feed row in the CALLER's transaction (q must be a tenant transaction for
// tid). The row commits with the action. A feed write NEVER fails the action: the insert runs
// inside a savepoint (Guard), and a failure (also an unknown kind, a bad actor kind or an
// empty summary) is logged, reported to the drop hook and dropped. Record always returns nil;
// the error result stays so that the call sites read as one chain.
func Record(ctx context.Context, q *gen.Queries, tid uuid.UUID, e Event) error {
	if err := validate(e); err != nil {
		drop(e.Kind, err)
		return nil
	}
	return Guard(ctx, q, e.Kind, func() error { return insert(ctx, q, tid, e) })
}

// validate checks the kind, the actor kind and the summary.
func validate(e Event) error {
	if _, ok := Kinds[e.Kind]; !ok {
		return fmt.Errorf("%w: %q", ErrUnknownKind, e.Kind)
	}
	switch e.ActorKind {
	case ActorResident, ActorStaff, ActorSystem:
	default:
		return fmt.Errorf("feed: bad actor kind %q for %s", e.ActorKind, e.Kind)
	}
	if strings.TrimSpace(e.Summary) == "" {
		return fmt.Errorf("feed: %s has no summary", e.Kind)
	}
	for _, tag := range e.Subjects {
		if err := validateSubjectTag(tag); err != nil {
			return err
		}
	}
	return nil
}

// insert fills the missing names and writes the row. It returns the error; Guard drops it.
func insert(ctx context.Context, q *gen.Queries, tid uuid.UUID, e Event) error {
	k := Kinds[e.Kind]
	if e.ActorKind == ActorSystem && e.ActorName == "" {
		e.ActorName = SystemName
	}
	if e.ActorKind != ActorSystem && e.ActorIdentityID == nil {
		e.ActorIdentityID = CtxIdentityID(ctx)
	}
	var err error
	if e.ActorName, err = fillName(ctx, q, e.ActorUserID, e.ActorName); err != nil {
		return err
	}
	if e.SubjectName, err = fillName(ctx, q, e.SubjectUserID, e.SubjectName); err != nil {
		return err
	}
	if e.ActorKind != ActorSystem {
		if a, ok := ActorFrom(ctx); ok && a.ImpersonatorIdentityID != nil {
			e = applyImpersonation(a, e)
		}
	}
	mentions, err := recordname.InTexts(ctx, q, validTexts(e.Texts)...)
	if err != nil {
		return fmt.Errorf("feed: mentions of %s: %w", e.Kind, err)
	}
	if len(mentions) > 0 {
		names := make([]string, 0, len(mentions))
		e.Subjects = slices.Clone(e.Subjects)
		for _, m := range mentions {
			names = append(names, m.Name)
			e.Subjects = append(e.Subjects, SubjectTag{Kind: SubjectKind(m.Kind), ID: m.ID})
		}
		// The sentence tells why the row is in the Logbook of that person or vessel.
		e.Summary += " (mentions " + strings.Join(names, ", ") + ")"
	}
	detail := []byte("{}")
	if len(e.Detail) > 0 {
		if detail, err = json.Marshal(e.Detail); err != nil {
			return fmt.Errorf("feed: detail of %s: %w", e.Kind, err)
		}
	}
	var at pgtype.Timestamptz
	if e.OccurredAt != nil {
		at = pgtype.Timestamptz{Time: *e.OccurredAt, Valid: true}
	}
	// Postgres refuses text that is not valid UTF-8 (SQLSTATE 22021).
	activityID, err := q.InsertActivity(ctx, gen.InsertActivityParams{
		TenantID: tid, OccurredAt: at, Kind: e.Kind, Category: k.Category, Prominence: k.Prominence,
		ActorKind: e.ActorKind, ActorUserID: pgID(e.ActorUserID), ActorIdentityID: pgID(e.ActorIdentityID), ActorName: validText(e.ActorName),
		SubjectUserID: pgID(e.SubjectUserID), SubjectName: validText(e.SubjectName),
		VesselID: pgID(e.VesselID), VesselName: validText(e.VesselName),
		MooringID:     pgID(e.MooringID),
		ApplicationID: pgID(e.ApplicationID), PermitID: pgID(e.PermitID), InvoiceID: pgID(e.InvoiceID), LogEntryID: pgID(e.LogEntryID),
		Summary: validText(e.Summary), Link: validText(e.Link), Detail: detail,
	})
	if err != nil {
		return fmt.Errorf("feed: record %s: %w", e.Kind, err)
	}
	if e.hasDirectSubjectColumn() {
		if _, err := q.BackfillActivitySubjectTags(ctx, &activityID); err != nil {
			return fmt.Errorf("feed: mirror subject tags %s: %w", e.Kind, err)
		}
	}
	if len(e.Subjects) > 0 {
		if err := WriteSubjectTags(ctx, q, tid, activityID, e.Subjects); err != nil {
			return err
		}
	}
	return nil
}

// validText replaces each byte that is not valid UTF-8 with the replacement character and
// removes NUL bytes (Postgres text cannot hold them).
func validText(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "")
}

func validTexts(texts []string) []string {
	out := make([]string, len(texts))
	for i, t := range texts {
		out[i] = validText(t)
	}
	return out
}

type lockConflictsKey struct{}

// WithLockConflictsReturned returns ctx for a transaction that starts again after a lock conflict.
// Guard then returns the conflict. If it dropped the feed write, the transaction would commit
// without it and not start again.
func WithLockConflictsReturned(ctx context.Context) context.Context {
	return context.WithValue(ctx, lockConflictsKey{}, true)
}

// Guard runs fn (the reads and the insert of a feed row) inside a savepoint of the caller's
// transaction. When fn fails, Guard rolls back to the savepoint, so the transaction stays
// usable, logs the failure, reports it to the drop hook and returns nil. So a feed write can
// never block or roll back the action it records. Guards can nest. kind names the row in the
// log. The one exception is a lock conflict in a context from WithLockConflictsReturned.
func Guard(ctx context.Context, q *gen.Queries, kind string, fn func() error) error {
	if err := q.FeedSavepoint(ctx); err != nil {
		drop(kind, fmt.Errorf("feed: savepoint: %w", err))
		return nil
	}
	if err := fn(); err != nil {
		if rerr := q.FeedRollbackToSavepoint(ctx); rerr != nil {
			err = fmt.Errorf("%w (and the rollback to the savepoint failed: %v)", err, rerr)
		}
		if ctx.Value(lockConflictsKey{}) != nil && pgerr.IsLockConflict(err) {
			return err
		}
		drop(kind, err)
		return nil
	}
	if err := q.FeedReleaseSavepoint(ctx); err != nil {
		drop(kind, fmt.Errorf("feed: release savepoint: %w", err))
	}
	return nil
}

// dropHook, when set, is told about every dropped row. Tests set it so that a dropped row
// fails the test (internal/testutil).
var dropHook atomic.Pointer[func(kind string, err error)]

// OnDrop sets the function that is told about every dropped feed row, and returns the one it
// replaces (nil when none). nil removes the hook.
func OnDrop(fn func(kind string, err error)) func(kind string, err error) {
	var old *func(kind string, err error)
	if fn == nil {
		old = dropHook.Swap(nil)
	} else {
		old = dropHook.Swap(&fn)
	}
	if old == nil {
		return nil
	}
	return *old
}

// drop logs a feed row that was not written and tells the hook.
func drop(kind string, err error) {
	slog.Error("feed: row dropped", "kind", kind, "err", err)
	if h := dropHook.Load(); h != nil {
		(*h)(kind, err)
	}
}

// fillName returns name, or the member's name now when name is empty and id is known.
// An id that is not a member of this municipality keeps the empty name.
func fillName(ctx context.Context, q *gen.Queries, id *uuid.UUID, name string) (string, error) {
	if name != "" || id == nil {
		return name, nil
	}
	n, err := q.FeedMemberName(ctx, *id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("feed: member name: %w", err)
	}
	return n, nil
}

// Actor gives the actor fields for a signed-in person: staff when they are an admin here,
// else a resident. A platform super user with no grant in the town is a resident. The id is
// the town record (nil when there is none). The name is the display name, else the email.
// The handlers pass the fields of auth.Identity (feed does not import auth).
func Actor(role string, membershipID uuid.UUID, displayName, email string) (kind string, id *uuid.UUID, name string) {
	kind = ActorResident
	if role == "admin" {
		kind = ActorStaff
	}
	if membershipID != uuid.Nil {
		m := membershipID
		id = &m
	}
	name = displayName
	if name == "" {
		name = email
	}
	return kind, id, name
}

func pgID(id *uuid.UUID) pgtype.UUID {
	if id == nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *id, Valid: true}
}

func applyImpersonation(a RequestActor, e Event) Event {
	impName := Or(a.ImpersonatorName, "Superuser")
	targetName := Or(a.ImpersonatedName, e.SubjectName)
	if targetName == "" && e.ActorName != "" && e.ActorName != impName && !strings.HasPrefix(e.ActorName, impName+" on behalf of ") {
		targetName = e.ActorName
	}
	behalfTarget := Or(targetName, "Customer")
	if e.SubjectUserID == nil {
		switch {
		case e.ActorKind == ActorResident && a.ID != nil:
			e.SubjectUserID = a.ID
			e.SubjectName = Or(e.SubjectName, behalfTarget)
		case e.ActorKind == ActorResident && e.ActorUserID != nil:
			e.SubjectUserID = e.ActorUserID
			e.SubjectName = Or(e.SubjectName, behalfTarget)
		}
	}
	e.ActorIdentityID = a.ImpersonatorIdentityID
	e.ActorUserID = nil
	e.ActorName = impName
	e.Summary = rewriteImpersonationSummary(e.Summary, behalfTarget, impName+" on behalf of "+behalfTarget)
	if e.Detail == nil {
		e.Detail = map[string]any{}
	} else {
		e.Detail = maps.Clone(e.Detail)
	}
	e.Detail["impersonatorIdentityId"] = a.ImpersonatorIdentityID.String()
	e.Detail["impersonatorName"] = impName
	if a.ImpersonatedIdentityID != nil && *a.ImpersonatedIdentityID != uuid.Nil {
		e.Detail["impersonatedIdentityId"] = a.ImpersonatedIdentityID.String()
	}
	e.Detail["impersonatedName"] = behalfTarget
	if a.ID != nil {
		e.Detail["impersonatedUserId"] = a.ID.String()
	} else if e.SubjectUserID != nil {
		e.Detail["impersonatedUserId"] = e.SubjectUserID.String()
	}
	return e
}

func rewriteImpersonationSummary(summary, targetName, behalf string) string {
	if strings.Contains(summary, behalf) {
		return summary
	}
	if targetName != "" {
		if strings.HasPrefix(summary, targetName+" ") {
			return behalf + summary[len(targetName):]
		}
		capTarget := capitalizeFirstRune(targetName)
		if capTarget != targetName && strings.HasPrefix(summary, capTarget+" ") {
			return behalf + summary[len(capTarget):]
		}
	}
	return behalf + ": " + summary
}

func capitalizeFirstRune(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if size == 0 || r == utf8.RuneError {
		return s
	}
	return string(unicode.ToUpper(r)) + s[size:]
}
