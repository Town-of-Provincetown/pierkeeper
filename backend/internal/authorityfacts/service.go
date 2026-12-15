package authorityfacts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

// Service manages the authority field registry and typed authority facts.
// All tables are platform-level (no tenant_id, no RLS) and run through store.Queries()
// and store.WithTx.
type Service struct {
	store *db.Store
	blob  storage.Store
}

// NewService creates an authority facts service.
func NewService(store *db.Store) *Service {
	return &Service{store: store}
}

// SetBlob configures object storage for Authority logos.
func (s *Service) SetBlob(b storage.Store) {
	s.blob = b
}

// ListFields lists field definitions matching the optional filters.
func (s *Service) ListFields(ctx context.Context, f ListFieldsFilter) ([]gen.AuthorityField, error) {
	if f.State != nil && !slices.Contains(FieldStates, *f.State) {
		return nil, bad("state", "Choose proposed, approved, or rejected.")
	}
	if f.GroupKey != nil && !slices.Contains(GroupKeys, *f.GroupKey) {
		return nil, bad("groupKey", "Choose a valid field group.")
	}
	return s.store.Queries().ListAuthorityFields(ctx, gen.ListAuthorityFieldsParams{
		State:      f.State,
		GroupKey:   f.GroupKey,
		OnlyPublic: f.OnlyPublic,
	})
}

// GetField returns one field definition by key.
func (s *Service) GetField(ctx context.Context, key string) (gen.AuthorityField, error) {
	fld, err := s.store.Queries().GetAuthorityField(ctx, strings.TrimSpace(key))
	if errors.Is(err, pgx.ErrNoRows) {
		return gen.AuthorityField{}, ErrFieldNotFound
	}
	return fld, err
}

// ProposeField adds a new field definition in the proposed state.
func (s *Service) ProposeField(ctx context.Context, actor Actor, in ProposeFieldInput) (gen.AuthorityField, error) {
	if err := ValidateFieldInput(&in); err != nil {
		return gen.AuthorityField{}, err
	}
	var out gen.AuthorityField
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		fld, err := q.InsertAuthorityField(ctx, gen.InsertAuthorityFieldParams{
			Key:                in.Key,
			Label:              in.Label,
			GroupKey:           in.GroupKey,
			ValueType:          in.ValueType,
			Unit:               in.Unit,
			IsPublic:           in.IsPublic,
			Comparable:         in.Comparable,
			SortOrder:          in.SortOrder,
			ProposerIdentityID: pgUUID(actor.ID),
			ProposerName:       actor.Name,
		})
		if pgerr.IsUniqueViolation(err) {
			return ErrFieldExists
		}
		if err != nil {
			return err
		}
		if err := audit(ctx, q, actor, "authority_field.propose", map[string]any{
			"key":       fld.Key,
			"groupKey":  fld.GroupKey,
			"valueType": fld.ValueType,
		}); err != nil {
			return err
		}
		out = fld
		return nil
	})
	return out, err
}

// ApproveField transitions a proposed field definition to approved.
func (s *Service) ApproveField(ctx context.Context, actor Actor, key string) (gen.AuthorityField, error) {
	cleanKey := strings.TrimSpace(key)
	var out gen.AuthorityField
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		cur, err := q.LockAuthorityField(ctx, cleanKey)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrFieldNotFound
		}
		if err != nil {
			return err
		}
		if !CanTransitionFieldState(cur.State, FieldStateApproved) {
			return ErrInvalidTransition
		}
		fld, err := q.ApproveAuthorityField(ctx, gen.ApproveAuthorityFieldParams{
			Key:                cur.Key,
			ReviewerIdentityID: pgUUID(actor.ID),
			ReviewerName:       actor.Name,
		})
		if err != nil {
			return err
		}
		if err := audit(ctx, q, actor, "authority_field.approve", map[string]any{
			"key":  fld.Key,
			"from": cur.State,
			"to":   fld.State,
		}); err != nil {
			return err
		}
		out = fld
		return nil
	})
	return out, err
}

// RejectField transitions a proposed field definition to rejected (terminal).
func (s *Service) RejectField(ctx context.Context, actor Actor, key string, reason *string) (gen.AuthorityField, error) {
	cleanKey := strings.TrimSpace(key)
	cleanReason := trimPtr(reason)
	var out gen.AuthorityField
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		cur, err := q.LockAuthorityField(ctx, cleanKey)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrFieldNotFound
		}
		if err != nil {
			return err
		}
		if !CanTransitionFieldState(cur.State, FieldStateRejected) {
			return ErrInvalidTransition
		}
		fld, err := q.RejectAuthorityField(ctx, gen.RejectAuthorityFieldParams{
			Key:                cur.Key,
			RejectionReason:    cleanReason,
			ReviewerIdentityID: pgUUID(actor.ID),
			ReviewerName:       actor.Name,
		})
		if err != nil {
			return err
		}
		if err := audit(ctx, q, actor, "authority_field.reject", map[string]any{
			"key":    fld.Key,
			"from":   cur.State,
			"to":     fld.State,
			"reason": cleanReason,
		}); err != nil {
			return err
		}
		out = fld
		return nil
	})
	return out, err
}

// ProposeFact validates value, qualifiers, source, and personal-data rules, and stores
// a new fact in the proposed state.
func (s *Service) ProposeFact(ctx context.Context, actor Actor, in ProposeFactInput) (gen.AuthorityFact, error) {
	geoid, err := ValidateTownGeoid(in.TownGeoid)
	if err != nil {
		return gen.AuthorityFact{}, err
	}
	fieldKey := strings.TrimSpace(in.FieldKey)
	if fieldKey == "" {
		return gen.AuthorityFact{}, bad("fieldKey", "Choose a field key.")
	}
	cleanURL, cleanLinked, cleanQuote, err := ValidateSource(in.SourceURL, in.SourceKind, in.LinkedFromURL, in.Quote, in.Confidence)
	if err != nil {
		return gen.AuthorityFact{}, err
	}
	_, qualJSON, qualKey, err := ParseAndCanonicalizeQualifiers(in.Qualifiers)
	if err != nil {
		return gen.AuthorityFact{}, err
	}

	readAt := time.Now().UTC()
	if in.ReadAt != nil {
		readAt = in.ReadAt.UTC()
	}

	var out gen.AuthorityFact
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		exists, err := q.AuthorityTownExists(ctx, geoid)
		if err != nil {
			return err
		}
		if !exists {
			return ErrTownNotFound
		}
		fld, err := q.GetAuthorityField(ctx, fieldKey)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrFieldNotFound
		}
		if err != nil {
			return err
		}
		cleanVal, err := ValidateValue(fld.Key, fld.ValueType, in.Value)
		if err != nil {
			return err
		}
		fact, err := q.InsertAuthorityFact(ctx, gen.InsertAuthorityFactParams{
			TownGeoid:          geoid,
			FieldKey:           fld.Key,
			Value:              cleanVal,
			Qualifiers:         qualJSON,
			QualifierKey:       qualKey,
			DisplayOrder:       in.DisplayOrder,
			SourceUrl:          cleanURL,
			SourceKind:         strings.TrimSpace(in.SourceKind),
			LinkedFromUrl:      cleanLinked,
			Quote:              cleanQuote,
			ReadAt:             pgtype.Timestamptz{Time: readAt, Valid: true},
			LastConfirmedAt:    pgTimestamptz(in.LastConfirmedAt),
			Confidence:         in.Confidence,
			State:              FactStateProposed,
			AutoApproved:       false,
			EditedByReviewer:   false,
			ProposerIdentityID: pgUUID(actor.ID),
			ProposerName:       actor.Name,
		})
		if err != nil {
			return err
		}
		if err := audit(ctx, q, actor, "authority_fact.propose", map[string]any{
			"factId":       fact.ID,
			"townGeoid":    fact.TownGeoid,
			"fieldKey":     fact.FieldKey,
			"qualifierKey": fact.QualifierKey,
		}); err != nil {
			return err
		}
		out = fact
		return nil
	})
	return out, err
}

// ApproveFact transitions a proposed fact to approved inside one transaction.
// It refuses approval when the field is not approved, and marks any prior approved fact
// in the same (town_geoid, field_key, qualifier_key) slot as superseded.
func (s *Service) ApproveFact(ctx context.Context, actor Actor, factID uuid.UUID, in ApproveFactInput) (gen.AuthorityFact, error) {
	var out gen.AuthorityFact
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		cur, err := q.LockAuthorityFact(ctx, factID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrFactNotFound
		}
		if err != nil {
			return err
		}
		if !CanTransitionFactState(cur.State, FactStateApproved) {
			return ErrInvalidTransition
		}

		fld, err := q.LockAuthorityField(ctx, cur.FieldKey)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrFieldNotFound
		}
		if err != nil {
			return err
		}
		if fld.State != FieldStateApproved {
			return ErrFieldNotApproved
		}

		edited := false

		rawVal := json.RawMessage(cur.Value)
		if len(bytes.TrimSpace(in.Value)) > 0 {
			rawVal = in.Value
		}
		cleanVal, err := ValidateValue(fld.Key, fld.ValueType, rawVal)
		if err != nil {
			return err
		}
		if len(bytes.TrimSpace(in.Value)) > 0 && !jsonEqual(cleanVal, cur.Value) {
			edited = true
		}

		qualJSON := cur.Qualifiers
		qualKey := cur.QualifierKey
		if len(bytes.TrimSpace(in.Qualifiers)) > 0 {
			_, nextQualJSON, nextQualKey, err := ParseAndCanonicalizeQualifiers(in.Qualifiers)
			if err != nil {
				return err
			}
			if nextQualKey != cur.QualifierKey || !jsonEqual(nextQualJSON, cur.Qualifiers) {
				edited = true
			}
			qualJSON = nextQualJSON
			qualKey = nextQualKey
		}

		displayOrder := cur.DisplayOrder
		if in.DisplayOrder != nil && *in.DisplayOrder != cur.DisplayOrder {
			displayOrder = *in.DisplayOrder
			edited = true
		}

		sourceURL := cur.SourceUrl
		if in.SourceURL != nil && *in.SourceURL != cur.SourceUrl {
			sourceURL = *in.SourceURL
			edited = true
		}
		sourceKind := cur.SourceKind
		if in.SourceKind != nil && *in.SourceKind != cur.SourceKind {
			sourceKind = *in.SourceKind
			edited = true
		}
		linkedFrom := cur.LinkedFromUrl
		if in.LinkedFromURL != nil {
			if trimPtr(in.LinkedFromURL) != trimPtr(cur.LinkedFromUrl) {
				edited = true
			}
			linkedFrom = in.LinkedFromURL
		}
		quote := cur.Quote
		if in.Quote != nil && *in.Quote != cur.Quote {
			quote = *in.Quote
			edited = true
		}
		confidence := cur.Confidence
		if in.Confidence != nil {
			if cur.Confidence == nil || *in.Confidence != *cur.Confidence {
				edited = true
			}
			confidence = in.Confidence
		}

		cleanURL, cleanLinked, cleanQuote, err := ValidateSource(sourceURL, sourceKind, linkedFrom, quote, confidence)
		if err != nil {
			return err
		}

		// Serialize concurrent approvals targeting the same (town_geoid, field_key, qualifier_key) slot.
		if err := q.LockAuthorityFactSlot(ctx, gen.LockAuthorityFactSlotParams{
			TownGeoid:    cur.TownGeoid,
			FieldKey:     cur.FieldKey,
			QualifierKey: qualKey,
		}); err != nil {
			return err
		}

		var supersededID *uuid.UUID
		prior, err := q.LockApprovedAuthorityFactInSlot(ctx, gen.LockApprovedAuthorityFactInSlotParams{
			TownGeoid:    cur.TownGeoid,
			FieldKey:     cur.FieldKey,
			QualifierKey: qualKey,
		})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil && prior.ID != cur.ID {
			if _, err := q.SupersedeAuthorityFact(ctx, gen.SupersedeAuthorityFactParams{
				ID:                 prior.ID,
				SupersededByFactID: pgUUID(cur.ID),
			}); err != nil {
				return err
			}
			pid := prior.ID
			supersededID = &pid
		}

		approved, err := q.ApproveAuthorityFact(ctx, gen.ApproveAuthorityFactParams{
			ID:                 cur.ID,
			Value:              cleanVal,
			Qualifiers:         qualJSON,
			QualifierKey:       qualKey,
			DisplayOrder:       displayOrder,
			SourceUrl:          cleanURL,
			SourceKind:         strings.TrimSpace(sourceKind),
			LinkedFromUrl:      cleanLinked,
			Quote:              cleanQuote,
			Confidence:         confidence,
			AutoApproved:       in.AutoApproved,
			EditedByReviewer:   edited,
			ReviewerIdentityID: pgUUID(actor.ID),
			ReviewerName:       actor.Name,
		})
		if err != nil {
			return err
		}

		detail := map[string]any{
			"factId":           approved.ID,
			"townGeoid":        approved.TownGeoid,
			"fieldKey":         approved.FieldKey,
			"qualifierKey":     approved.QualifierKey,
			"autoApproved":     approved.AutoApproved,
			"editedByReviewer": approved.EditedByReviewer,
		}
		if supersededID != nil {
			detail["supersededFactId"] = *supersededID
		}
		if err := audit(ctx, q, actor, "authority_fact.approve", detail); err != nil {
			return err
		}
		out = approved
		return nil
	})
	return out, err
}

// RejectFact transitions a proposed or approved fact to rejected (terminal).
func (s *Service) RejectFact(ctx context.Context, actor Actor, factID uuid.UUID, reason *string) (gen.AuthorityFact, error) {
	cleanReason := trimPtr(reason)
	var out gen.AuthorityFact
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		cur, err := q.LockAuthorityFact(ctx, factID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrFactNotFound
		}
		if err != nil {
			return err
		}
		if !CanTransitionFactState(cur.State, FactStateRejected) {
			return ErrInvalidTransition
		}
		rejected, err := q.RejectAuthorityFact(ctx, gen.RejectAuthorityFactParams{
			ID:                 cur.ID,
			RejectionReason:    cleanReason,
			ReviewerIdentityID: pgUUID(actor.ID),
			ReviewerName:       actor.Name,
		})
		if err != nil {
			return err
		}
		if err := audit(ctx, q, actor, "authority_fact.reject", map[string]any{
			"factId":    rejected.ID,
			"townGeoid": rejected.TownGeoid,
			"fieldKey":  rejected.FieldKey,
			"from":      cur.State,
			"to":        rejected.State,
			"reason":    cleanReason,
		}); err != nil {
			return err
		}
		out = rejected
		return nil
	})
	return out, err
}

// UpdateDisplayOrder updates a fact's display_order within its group.
func (s *Service) UpdateDisplayOrder(ctx context.Context, actor Actor, factID uuid.UUID, displayOrder int32) (gen.AuthorityFact, error) {
	var out gen.AuthorityFact
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		cur, err := q.LockAuthorityFact(ctx, factID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrFactNotFound
		}
		if err != nil {
			return err
		}
		updated, err := q.UpdateAuthorityFactDisplayOrder(ctx, gen.UpdateAuthorityFactDisplayOrderParams{
			ID:           cur.ID,
			DisplayOrder: displayOrder,
		})
		if err != nil {
			return err
		}
		if err := audit(ctx, q, actor, "authority_fact.reorder", map[string]any{
			"factId":       updated.ID,
			"townGeoid":    updated.TownGeoid,
			"fieldKey":     updated.FieldKey,
			"displayOrder": updated.DisplayOrder,
		}); err != nil {
			return err
		}
		out = updated
		return nil
	})
	return out, err
}

// ConfirmFact refreshes last_confirmed_at (and optionally read_at) on a fact.
func (s *Service) ConfirmFact(ctx context.Context, actor Actor, factID uuid.UUID, readAt *time.Time) (gen.AuthorityFact, error) {
	var out gen.AuthorityFact
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		cur, err := q.LockAuthorityFact(ctx, factID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrFactNotFound
		}
		if err != nil {
			return err
		}
		updated, err := q.ConfirmAuthorityFact(ctx, gen.ConfirmAuthorityFactParams{
			ID:     cur.ID,
			ReadAt: pgTimestamptz(readAt),
		})
		if err != nil {
			return err
		}
		if err := audit(ctx, q, actor, "authority_fact.confirm", map[string]any{
			"factId":    updated.ID,
			"townGeoid": updated.TownGeoid,
			"fieldKey":  updated.FieldKey,
		}); err != nil {
			return err
		}
		out = updated
		return nil
	})
	return out, err
}

// GetFact returns one fact with its field definition and town name/state.
func (s *Service) GetFact(ctx context.Context, factID uuid.UUID) (gen.GetAuthorityFactRow, error) {
	row, err := s.store.Queries().GetAuthorityFact(ctx, factID)
	if errors.Is(err, pgx.ErrNoRows) {
		return gen.GetAuthorityFactRow{}, ErrFactNotFound
	}
	return row, err
}

// ListTownFacts lists facts for a single town (customer or non-customer).
func (s *Service) ListTownFacts(ctx context.Context, townGeoid string, f ListTownFactsFilter) ([]gen.ListAuthorityFactsByTownRow, error) {
	geoid, err := ValidateTownGeoid(townGeoid)
	if err != nil {
		return nil, err
	}
	if f.State != nil && !slices.Contains(FactStates, *f.State) {
		return nil, bad("state", "Choose proposed, approved, rejected, or superseded.")
	}
	if f.GroupKey != nil && !slices.Contains(GroupKeys, *f.GroupKey) {
		return nil, bad("groupKey", "Choose a valid field group.")
	}
	return s.store.Queries().ListAuthorityFactsByTown(ctx, gen.ListAuthorityFactsByTownParams{
		TownGeoid:  geoid,
		State:      f.State,
		GroupKey:   f.GroupKey,
		FieldKey:   trimPtr(f.FieldKey),
		OnlyPublic: f.OnlyPublic,
	})
}

// ListFacts lists facts across towns with optional filters.
func (s *Service) ListFacts(ctx context.Context, f ListFactsFilter) ([]gen.ListAuthorityFactsRow, error) {
	var geoid *string
	if f.TownGeoid != nil && strings.TrimSpace(*f.TownGeoid) != "" {
		g, err := ValidateTownGeoid(*f.TownGeoid)
		if err != nil {
			return nil, err
		}
		geoid = &g
	}
	if f.State != nil && !slices.Contains(FactStates, *f.State) {
		return nil, bad("state", "Choose proposed, approved, rejected, or superseded.")
	}
	if f.GroupKey != nil && !slices.Contains(GroupKeys, *f.GroupKey) {
		return nil, bad("groupKey", "Choose a valid field group.")
	}
	return s.store.Queries().ListAuthorityFacts(ctx, gen.ListAuthorityFactsParams{
		TownGeoid: geoid,
		FieldKey:  trimPtr(f.FieldKey),
		GroupKey:  f.GroupKey,
		State:     f.State,
	})
}

// CompareFieldByReferenceVessel compares approved rate facts for fieldKey across towns
// against ref, returning matching priced options and the lowest price in integer cents.
func (s *Service) CompareFieldByReferenceVessel(ctx context.Context, fieldKey string, townState *string, ref ReferenceVessel, opts ...SeasonalOptions) (ComparisonResult, error) {
	cleanKey := strings.TrimSpace(fieldKey)
	fld, err := s.GetField(ctx, cleanKey)
	if err != nil {
		return ComparisonResult{}, err
	}
	if fld.ValueType != TypeRate {
		return ComparisonResult{}, bad("fieldKey", "Reference-vessel comparison requires a rate field.")
	}
	rows, err := s.store.Queries().ListApprovedAuthorityFactsByField(ctx, gen.ListApprovedAuthorityFactsByFieldParams{
		FieldKey:  fld.Key,
		TownState: trimPtr(townState),
	})
	if err != nil {
		return ComparisonResult{}, err
	}
	return MatchRateCandidates(candidatesFromApprovedRows(rows), ref, opts...)
}

func audit(ctx context.Context, q *gen.Queries, a Actor, action string, detail map[string]any) error {
	if a.KeyID != uuid.Nil {
		detail["apiKey"] = a.KeyID
	}
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	return q.InsertPlatformAudit(ctx, gen.InsertPlatformAuditParams{
		ActorAdminID: pgUUID(a.ID),
		ActorEmail:   a.Name,
		Action:       action,
		Detail:       b,
	})
}

func pgUUID(id uuid.UUID) pgtype.UUID {
	if id == uuid.Nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: id, Valid: true}
}

func pgTimestamptz(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

func trimPtr(s *string) *string {
	if s == nil {
		return nil
	}
	t := strings.TrimSpace(*s)
	if t == "" {
		return nil
	}
	return &t
}

func jsonEqual(a, b []byte) bool {
	va, errA := decodeJSONValue(a)
	vb, errB := decodeJSONValue(b)
	if errA != nil || errB != nil {
		return bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b))
	}
	return reflect.DeepEqual(va, vb)
}

func decodeJSONValue(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return normalizeJSONNumbers(v), nil
}

func normalizeJSONNumbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		if f, err := x.Float64(); err == nil {
			return f
		}
		return x.String()
	case map[string]any:
		for k, val := range x {
			x[k] = normalizeJSONNumbers(val)
		}
		return x
	case []any:
		for i, val := range x {
			x[i] = normalizeJSONNumbers(val)
		}
		return x
	default:
		return v
	}
}
