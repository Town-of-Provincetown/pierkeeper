package vessels

import (
	"context"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

// InlinePhotosForTest runs the email's photo read now (the send-time visibility check, the
// rendition and its fallback), so a test can check it without a race.
func (s *Service) InlinePhotosForTest(ctx context.Context, vesselID uuid.UUID, ids []uuid.UUID) []auth.InlineImage {
	return s.inlinePhotos(ctx, vesselID, ids)
}

// EmailKeyForTest is the storage key of a photo's email rendition.
func EmailKeyForTest(vesselID, photoID uuid.UUID) string {
	key, _ := photoKeys(vesselID, photoID)
	return emailKey(key)
}
