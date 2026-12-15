package profile

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/phone"
)

// PhoneKey is the profile field that holds the phone. Its value is the phone of the account
// (identities.phone), not a second copy in profile_values (issue #15).
const PhoneKey = "phone"

// ErrPhone means the phone the person typed is not a phone number. It names the field.
var ErrPhone = fmt.Errorf("Phone: %w", phone.ErrInvalid)

// SyncPhone makes the account phone the one home of the profile "phone" value. Call it with the
// merged profile and the incoming values, inside the transaction that saves the profile.
//
// A non-blank incoming phone must normalize to E.164 (else ErrPhone). A phone in E.164 goes to
// identities.phone and out of the stored map. A legacy text value that does not read as a phone
// stays in the stored map until a valid number replaces it. It returns the merged map for the
// caller (phone in E.164) and the map to store in profile_values.
func SyncPhone(ctx context.Context, q *gen.Queries, identityID uuid.UUID, merged, incoming map[string]any) (full, stored map[string]any, err error) {
	full = maps.Clone(merged)
	if full == nil {
		full = map[string]any{}
	}
	if in, ok := incoming[PhoneKey].(string); ok && strings.TrimSpace(in) != "" {
		e164, e := phone.Normalize(in)
		if e != nil {
			return nil, nil, ErrPhone
		}
		full[PhoneKey] = e164
	}
	stored = maps.Clone(full)
	if v, ok := full[PhoneKey].(string); ok {
		if e164, e := phone.Normalize(v); e == nil && e164 == v {
			if e := q.SetIdentityPhone(ctx, gen.SetIdentityPhoneParams{ID: identityID, Phone: &e164}); e != nil {
				return nil, nil, e
			}
			delete(stored, PhoneKey)
		}
	}
	return full, stored, nil
}
