package applications

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

const constraintActiveMooringTenure = "idx_mooring_tenure_active_mooring"

func utcDateTimestamp(t time.Time) pgtype.Timestamptz {
	u := t.UTC()
	return pgtype.Timestamptz{
		Time:  time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC),
		Valid: true,
	}
}

func resolveTenureActor(ctx context.Context, q *gen.Queries, actorUserID uuid.UUID) (pgtype.UUID, pgtype.UUID, error) {
	if a, ok := feed.ActorFrom(ctx); ok && a.ImpersonatorIdentityID != nil && *a.ImpersonatorIdentityID != uuid.Nil {
		impID := *a.ImpersonatorIdentityID
		return pgtype.UUID{}, pgUUID(&impID), nil
	}
	var userPtr *uuid.UUID
	if actorUserID != uuid.Nil {
		m, err := feed.MemberHere(ctx, q, &actorUserID)
		if err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, err
		}
		userPtr = m
	}
	identPtr := feed.CtxIdentityID(ctx)
	if identPtr == nil && userPtr != nil {
		id, err := holderIdentityID(ctx, q, *userPtr)
		if err == nil && id != uuid.Nil {
			identPtr = &id
		} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return pgtype.UUID{}, pgtype.UUID{}, err
		}
	}
	return pgUUID(userPtr), pgUUID(identPtr), nil
}

func recordMooringTenureGrant(
	ctx context.Context,
	q *gen.Queries,
	tenantID, mooringID, holderUserID, permitID uuid.UUID,
	appID *uuid.UUID,
	vesselID pgtype.UUID,
	startedAt, recordedAt time.Time,
	sourceKind string,
	actorUserID uuid.UUID,
) error {
	recUser, recIdent, err := resolveTenureActor(ctx, q, actorUserID)
	if err != nil {
		return err
	}
	_, err = q.CreateMooringTenure(ctx, gen.CreateMooringTenureParams{
		TenantID:             tenantID,
		MooringID:            mooringID,
		HolderUserID:         holderUserID,
		PermitID:             pgUUID(&permitID),
		ApplicationID:        pgUUID(appID),
		VesselID:             vesselID,
		StartedAt:            utcDateTimestamp(startedAt),
		RecordedAt:           pgtype.Timestamptz{Time: recordedAt.UTC(), Valid: true},
		SourceKind:           sourceKind,
		Notes:                "",
		RecordedByUserID:     recUser,
		RecordedByIdentityID: recIdent,
	})
	if err != nil {
		if pgerr.IsConstraint(err, constraintActiveMooringTenure) {
			return fmt.Errorf("%w: %w", ErrIllegalTransition, err)
		}
		return err
	}
	return nil
}

func closeMooringTenureForPermit(
	ctx context.Context,
	q *gen.Queries,
	mooringID, permitID uuid.UUID,
	endedAt, endedRecordedAt time.Time,
	endReason string,
	actorUserID uuid.UUID,
) error {
	endUser, endIdent, err := resolveTenureActor(ctx, q, actorUserID)
	if err != nil {
		return err
	}
	_, err = q.CloseActiveMooringTenureForPermit(ctx, gen.CloseActiveMooringTenureForPermitParams{
		EndedAt:           pgtype.Timestamptz{Time: endedAt.UTC(), Valid: true},
		EndedRecordedAt:   pgtype.Timestamptz{Time: endedRecordedAt.UTC(), Valid: true},
		EndReason:         &endReason,
		EndedByUserID:     endUser,
		EndedByIdentityID: endIdent,
		Notes:             "",
		MooringID:         mooringID,
		PermitID:          pgUUID(&permitID),
	})
	return err
}
