package messaging

import (
	"context"

	"github.com/google/uuid"
)

// NotifyHolderMooringMessageForTest runs send-time re-verification and delivery synchronously
// so tests can deterministically exercise post-commit mutations (photo deletion, holder handoff).
func (s *Service) NotifyHolderMooringMessageForTest(
	ctx context.Context,
	tid, mooringID, threadID, messageID, holderUserID uuid.UUID,
	authorName, body string,
	asksReply bool,
	photoIDs []uuid.UUID,
) {
	s.notifyHolderMooringMessage(ctx, tid, pendingMooringEmail{
		mooringID:    mooringID,
		threadID:     threadID,
		messageID:    messageID,
		holderUserID: holderUserID,
		authorName:   authorName,
		body:         body,
		asksReply:    asksReply,
		photoIDs:     photoIDs,
	})
}
