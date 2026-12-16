package messaging

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// ErrStaleAudience reports that the resolved recipients or exclusions changed since preview.
var ErrStaleAudience = errors.New("audience changed since preview")

// Exclusions counts selected records and people excluded from delivery without disclosing
// private contact details or cross-town record existence.
type Exclusions struct {
	UnknownHolder  int
	Blocked        int
	MissingContact int
	Unavailable    int
}

// Total returns the sum of all exclusion counts.
func (e Exclusions) Total() int {
	return e.UnknownHolder + e.Blocked + e.MissingContact + e.Unavailable
}

// Resolution holds the complete resolved audience, channel counts, exclusions, and digest.
type Resolution struct {
	Audience       Audience
	Recipients     []Recipient
	WithEmail      int
	WithInApp      int
	WithPhone      int
	EmailOnlyCount int
	SelectedCount  int
	Exclusions     Exclusions
	Fingerprint    string
}

// RelatedPersonLink is a currently active, authorized dated relationship from #206.
type RelatedPersonLink struct {
	RecordID uuid.UUID // vessel ID or mooring ID
	UserID   uuid.UUID // town users.id in the current tenant
	Role     string    // "manager" | "associate"
}

// RelatedPeopleResolver resolves active authorized Manager/Associate town users for a batch
// of vessels or moorings inside the caller's WithTenantTx.
type RelatedPeopleResolver interface {
	ResolveActiveRelatedUsers(ctx context.Context, q *gen.Queries, tid uuid.UUID, recordKind string, recordIDs []uuid.UUID) ([]RelatedPersonLink, error)
}

func recipientSortKey(r Recipient) string {
	switch {
	case r.Name != "":
		return strings.ToLower(r.Name)
	case r.Email != "":
		return strings.ToLower(r.Email)
	case r.Phone != "":
		return strings.ToLower(r.Phone)
	default:
		return ""
	}
}

func sortRecipients(people []Recipient) {
	slices.SortFunc(people, func(a, b Recipient) int {
		if c := strings.Compare(recipientSortKey(a), recipientSortKey(b)); c != 0 {
			return c
		}
		return strings.Compare(a.UserID.String(), b.UserID.String())
	})
}

func sortedUUIDKeys(m map[uuid.UUID]struct{}) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	slices.SortFunc(out, func(a, b uuid.UUID) int {
		return strings.Compare(a.String(), b.String())
	})
	return out
}

func computeFingerprint(recipients []Recipient, ex Exclusions) string {
	sorted := make([]Recipient, len(recipients))
	copy(sorted, recipients)
	slices.SortFunc(sorted, func(a, b Recipient) int {
		return strings.Compare(a.UserID.String(), b.UserID.String())
	})
	h := sha256.New()
	fmt.Fprintf(h, "v1|ex:%d,%d,%d,%d|n:%d|",
		ex.UnknownHolder, ex.Blocked, ex.MissingContact, ex.Unavailable, len(sorted))
	for _, r := range sorted {
		fmt.Fprintf(h, "%s:%t:%t:%t;", r.UserID.String(), r.Unclaimed, r.Email != "", r.Phone != "")
	}
	return hex.EncodeToString(h.Sum(nil))
}

func populateResolutionCounts(res *Resolution) {
	for _, r := range res.Recipients {
		if r.Email != "" {
			res.WithEmail++
		}
		if !r.Unclaimed {
			res.WithInApp++
			if r.Phone != "" {
				res.WithPhone++
			}
		} else if r.Email != "" {
			res.EmailOnlyCount++
		}
	}
	res.Fingerprint = computeFingerprint(res.Recipients, res.Exclusions)
}

func hasAnyDeliverable(people []Recipient, channels []string) bool {
	for _, p := range people {
		for _, c := range channels {
			if status, _ := initialStatus(c, p); status != "skipped" {
				return true
			}
		}
	}
	return false
}

// resolveAudienceTx resolves a normalized Audience inside the caller's WithTenantTx.
// PreviewAudience and Send both call this method so preview and send use the exact same rules.
func (s *Service) resolveAudienceTx(ctx context.Context, q *gen.Queries, tid uuid.UUID, a Audience) (Resolution, error) {
	if a.HasRecordSelection() {
		return s.resolveSelectedRecordsTx(ctx, q, tid, a)
	}
	rows, err := q.ResolveAudience(ctx, a.params())
	if err != nil {
		return Resolution{}, err
	}
	people := make([]Recipient, 0, len(rows))
	for _, r := range rows {
		people = append(people, Recipient{
			UserID:    r.ID,
			Email:     r.Email,
			Name:      r.Name,
			Phone:     r.Phone,
			Role:      r.Role,
			Unclaimed: r.Unclaimed,
		})
	}
	res := Resolution{
		Audience:   a,
		Recipients: people,
	}
	populateResolutionCounts(&res)
	return res, nil
}

func (s *Service) resolveSelectedRecordsTx(ctx context.Context, q *gen.Queries, tid uuid.UUID, a Audience) (Resolution, error) {
	res := Resolution{
		Audience:      a,
		SelectedCount: len(a.SelectedIDs),
	}
	switch a.RecordKind {
	case RecordKindPeople:
		people, err := resolveSelectedPeople(ctx, q, a.SelectedIDs, &res.Exclusions)
		if err != nil {
			return Resolution{}, err
		}
		res.Recipients = people
	case RecordKindPermits:
		candidates, err := resolveSelectedPermits(ctx, q, a.SelectedIDs, &res.Exclusions)
		if err != nil {
			return Resolution{}, err
		}
		people, err := hydrateCandidateUsers(ctx, q, candidates, &res.Exclusions)
		if err != nil {
			return Resolution{}, err
		}
		res.Recipients = people
	case RecordKindWaitlists:
		candidates, err := resolveSelectedWaitlists(ctx, q, a.SelectedIDs, &res.Exclusions)
		if err != nil {
			return Resolution{}, err
		}
		people, err := hydrateCandidateUsers(ctx, q, candidates, &res.Exclusions)
		if err != nil {
			return Resolution{}, err
		}
		res.Recipients = people
	case RecordKindInventory:
		candidates, err := resolveSelectedInventory(ctx, q, a.SelectedIDs, &res.Exclusions)
		if err != nil {
			return Resolution{}, err
		}
		people, err := hydrateCandidateUsers(ctx, q, candidates, &res.Exclusions)
		if err != nil {
			return Resolution{}, err
		}
		res.Recipients = people
	case RecordKindVessels:
		candidates, err := s.resolveSelectedVessels(ctx, q, tid, a.SelectedIDs, &res.Exclusions)
		if err != nil {
			return Resolution{}, err
		}
		people, err := hydrateCandidateUsers(ctx, q, candidates, &res.Exclusions)
		if err != nil {
			return Resolution{}, err
		}
		res.Recipients = people
	case RecordKindMoorings:
		candidates, err := s.resolveSelectedMoorings(ctx, q, tid, a.SelectedIDs, &res.Exclusions)
		if err != nil {
			return Resolution{}, err
		}
		people, err := hydrateCandidateUsers(ctx, q, candidates, &res.Exclusions)
		if err != nil {
			return Resolution{}, err
		}
		res.Recipients = people
	case RecordKindAreas:
		candidates, err := s.resolveSelectedAreas(ctx, q, tid, a.SelectedIDs, &res.Exclusions)
		if err != nil {
			return Resolution{}, err
		}
		people, err := hydrateCandidateUsers(ctx, q, candidates, &res.Exclusions)
		if err != nil {
			return Resolution{}, err
		}
		res.Recipients = people
	default:
		return Resolution{}, &AudienceError{Field: "recordKind", Message: fmt.Sprintf("%q is not a known record directory.", a.RecordKind)}
	}
	populateResolutionCounts(&res)
	return res, nil
}

func classifyResolvedUsers(ids []uuid.UUID, rows []gen.ResolveUsersByIDsRow, ex *Exclusions) []Recipient {
	byID := make(map[uuid.UUID]gen.ResolveUsersByIDsRow, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	out := make([]Recipient, 0, len(rows))
	for _, id := range ids {
		r, ok := byID[id]
		if !ok {
			ex.Unavailable++
			continue
		}
		if !r.Active {
			ex.Blocked++
			continue
		}
		if r.Unclaimed && r.Email == "" {
			ex.MissingContact++
			continue
		}
		out = append(out, Recipient{
			UserID:    r.ID,
			Email:     r.Email,
			Name:      r.Name,
			Phone:     r.Phone,
			Role:      r.Role,
			Unclaimed: r.Unclaimed,
		})
	}
	sortRecipients(out)
	return out
}

func resolveSelectedPeople(ctx context.Context, q *gen.Queries, selectedIDs []uuid.UUID, ex *Exclusions) ([]Recipient, error) {
	rows, err := q.ResolveUsersByIDs(ctx, selectedIDs)
	if err != nil {
		return nil, err
	}
	return classifyResolvedUsers(selectedIDs, rows, ex), nil
}

func hydrateCandidateUsers(ctx context.Context, q *gen.Queries, candidateSet map[uuid.UUID]struct{}, ex *Exclusions) ([]Recipient, error) {
	if len(candidateSet) == 0 {
		return []Recipient{}, nil
	}
	ids := sortedUUIDKeys(candidateSet)
	rows, err := q.ResolveUsersByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	return classifyResolvedUsers(ids, rows, ex), nil
}

func resolveSelectedPermits(ctx context.Context, q *gen.Queries, selectedIDs []uuid.UUID, ex *Exclusions) (map[uuid.UUID]struct{}, error) {
	rows, err := q.ResolveSelectedPermitTargets(ctx, selectedIDs)
	if err != nil {
		return nil, err
	}
	byTarget := make(map[uuid.UUID]uuid.UUID, len(rows))
	for _, r := range rows {
		byTarget[r.TargetID] = r.HolderUserID
	}
	candidates := make(map[uuid.UUID]struct{}, len(rows))
	for _, id := range selectedIDs {
		uid, ok := byTarget[id]
		if !ok {
			ex.Unavailable++
			continue
		}
		candidates[uid] = struct{}{}
	}
	return candidates, nil
}

func resolveSelectedWaitlists(ctx context.Context, q *gen.Queries, selectedIDs []uuid.UUID, ex *Exclusions) (map[uuid.UUID]struct{}, error) {
	rows, err := q.ResolveSelectedWaitlistTargets(ctx, selectedIDs)
	if err != nil {
		return nil, err
	}
	byTarget := make(map[uuid.UUID]gen.ResolveSelectedWaitlistTargetsRow, len(rows))
	for _, r := range rows {
		byTarget[r.TargetID] = r
	}
	candidates := make(map[uuid.UUID]struct{}, len(rows))
	for _, id := range selectedIDs {
		row, ok := byTarget[id]
		if !ok {
			ex.Unavailable++
			continue
		}
		if !row.Eligible {
			ex.Blocked++
			continue
		}
		candidates[row.HolderUserID] = struct{}{}
	}
	return candidates, nil
}

func resolveSelectedInventory(ctx context.Context, q *gen.Queries, selectedIDs []uuid.UUID, ex *Exclusions) (map[uuid.UUID]struct{}, error) {
	nodes, err := q.ResolveSelectedInventoryNodes(ctx, selectedIDs)
	if err != nil {
		return nil, err
	}
	byID := make(map[uuid.UUID]gen.ResolveSelectedInventoryNodesRow, len(nodes))
	for _, n := range nodes {
		byID[n.NodeID] = n
	}
	eligibleUnits := make([]uuid.UUID, 0, len(nodes))
	for _, id := range selectedIDs {
		n, ok := byID[id]
		if !ok {
			ex.Unavailable++
			continue
		}
		if !n.Eligible {
			ex.Blocked++
			continue
		}
		eligibleUnits = append(eligibleUnits, id)
	}
	candidates := map[uuid.UUID]struct{}{}
	if len(eligibleUnits) == 0 {
		return candidates, nil
	}
	holders, err := q.ListActivePermitHoldersForInventoryUnits(ctx, eligibleUnits)
	if err != nil {
		return nil, err
	}
	byUnit := make(map[uuid.UUID][]uuid.UUID, len(eligibleUnits))
	for _, h := range holders {
		if !h.UnitID.Valid {
			continue
		}
		unitID := uuid.UUID(h.UnitID.Bytes)
		byUnit[unitID] = append(byUnit[unitID], h.HolderUserID)
	}
	for _, unitID := range eligibleUnits {
		uids := byUnit[unitID]
		if len(uids) == 0 {
			ex.UnknownHolder++
			continue
		}
		for _, uid := range uids {
			candidates[uid] = struct{}{}
		}
	}
	return candidates, nil
}

func (s *Service) resolveSelectedVessels(ctx context.Context, q *gen.Queries, tid uuid.UUID, selectedIDs []uuid.UUID, ex *Exclusions) (map[uuid.UUID]struct{}, error) {
	rows, err := q.ResolveSelectedVessels(ctx, selectedIDs)
	if err != nil {
		return nil, err
	}
	byID := make(map[uuid.UUID]gen.ResolveSelectedVesselsRow, len(rows))
	for _, r := range rows {
		byID[r.VesselID] = r
	}
	activeVesselIDs := make([]uuid.UUID, 0, len(rows))
	for _, id := range selectedIDs {
		v, ok := byID[id]
		if !ok {
			ex.Unavailable++
			continue
		}
		if v.Removed {
			ex.Blocked++
			continue
		}
		activeVesselIDs = append(activeVesselIDs, id)
	}
	candidates := map[uuid.UUID]struct{}{}
	if len(activeVesselIDs) == 0 {
		return candidates, nil
	}
	relatedByVessel := map[uuid.UUID][]uuid.UUID{}
	if s.related != nil {
		links, err := s.related.ResolveActiveRelatedUsers(ctx, q, tid, RecordKindVessels, activeVesselIDs)
		if err != nil {
			return nil, err
		}
		for _, l := range links {
			if l.UserID != uuid.Nil {
				relatedByVessel[l.RecordID] = append(relatedByVessel[l.RecordID], l.UserID)
			}
		}
	}
	for _, vid := range activeVesselIDs {
		v := byID[vid]
		foundAny := false
		if v.OwnerUserID.Valid {
			candidates[uuid.UUID(v.OwnerUserID.Bytes)] = struct{}{}
			foundAny = true
		}
		for _, uid := range relatedByVessel[vid] {
			candidates[uid] = struct{}{}
			foundAny = true
		}
		if !foundAny {
			if !v.HasOwnerIdentity {
				ex.UnknownHolder++
			} else {
				ex.Unavailable++
			}
		}
	}
	return candidates, nil
}

func (s *Service) resolveSelectedMoorings(ctx context.Context, q *gen.Queries, tid uuid.UUID, selectedIDs []uuid.UUID, ex *Exclusions) (map[uuid.UUID]struct{}, error) {
	rows, err := q.ResolveSelectedMoorings(ctx, selectedIDs)
	if err != nil {
		return nil, err
	}
	byID := make(map[uuid.UUID]gen.ResolveSelectedMooringsRow, len(rows))
	for _, r := range rows {
		byID[r.MooringID] = r
	}
	activeMooringIDs := make([]uuid.UUID, 0, len(rows))
	for _, id := range selectedIDs {
		m, ok := byID[id]
		if !ok {
			ex.Unavailable++
			continue
		}
		if m.Removed {
			ex.Blocked++
			continue
		}
		activeMooringIDs = append(activeMooringIDs, id)
	}
	candidates := map[uuid.UUID]struct{}{}
	if len(activeMooringIDs) == 0 {
		return candidates, nil
	}
	holders, err := q.ListCurrentMooringHolders(ctx, activeMooringIDs)
	if err != nil {
		return nil, err
	}
	holdersByMooring := make(map[uuid.UUID][]uuid.UUID, len(activeMooringIDs))
	for _, h := range holders {
		holdersByMooring[h.MooringID] = append(holdersByMooring[h.MooringID], h.HolderUserID)
	}
	if s.related != nil {
		links, err := s.related.ResolveActiveRelatedUsers(ctx, q, tid, RecordKindMoorings, activeMooringIDs)
		if err != nil {
			return nil, err
		}
		for _, l := range links {
			if l.UserID != uuid.Nil {
				holdersByMooring[l.RecordID] = append(holdersByMooring[l.RecordID], l.UserID)
			}
		}
	}
	for _, mid := range activeMooringIDs {
		uids := holdersByMooring[mid]
		if len(uids) == 0 {
			ex.UnknownHolder++
			continue
		}
		for _, uid := range uids {
			candidates[uid] = struct{}{}
		}
	}
	return candidates, nil
}

type areaVesselState struct {
	hasOwnerIdent bool
	ownerUserID   uuid.UUID
}

func (s *Service) resolveSelectedAreas(ctx context.Context, q *gen.Queries, tid uuid.UUID, selectedIDs []uuid.UUID, ex *Exclusions) (map[uuid.UUID]struct{}, error) {
	rows, err := q.ResolveSelectedAreas(ctx, selectedIDs)
	if err != nil {
		return nil, err
	}
	byID := make(map[uuid.UUID]gen.ResolveSelectedAreasRow, len(rows))
	for _, r := range rows {
		byID[r.AreaID] = r
	}
	activeAreaIDs := make([]uuid.UUID, 0, len(rows))
	for _, id := range selectedIDs {
		a, ok := byID[id]
		if !ok {
			ex.Unavailable++
			continue
		}
		if a.Archived {
			ex.Blocked++
			continue
		}
		if !a.HasGeometry {
			ex.UnknownHolder++
			continue
		}
		activeAreaIDs = append(activeAreaIDs, id)
	}
	candidates := map[uuid.UUID]struct{}{}
	if len(activeAreaIDs) == 0 {
		return candidates, nil
	}
	targets, err := q.ListAreaSpatialTargets(ctx, activeAreaIDs)
	if err != nil {
		return nil, err
	}
	areaHasOutcome := make(map[uuid.UUID]bool, len(activeAreaIDs))
	mooringAreas := map[uuid.UUID]map[uuid.UUID]struct{}{}
	vesselAreas := map[uuid.UUID]map[uuid.UUID]struct{}{}
	vesselInfo := map[uuid.UUID]areaVesselState{}
	for _, t := range targets {
		switch t.TargetKind {
		case "holder":
			if t.UserID != uuid.Nil {
				candidates[t.UserID] = struct{}{}
				areaHasOutcome[t.AreaID] = true
			}
		case "mooring":
			if t.MooringID != uuid.Nil {
				if mooringAreas[t.MooringID] == nil {
					mooringAreas[t.MooringID] = map[uuid.UUID]struct{}{}
				}
				mooringAreas[t.MooringID][t.AreaID] = struct{}{}
			}
		case "vessel":
			if t.VesselID != uuid.Nil {
				if vesselAreas[t.VesselID] == nil {
					vesselAreas[t.VesselID] = map[uuid.UUID]struct{}{}
				}
				vesselAreas[t.VesselID][t.AreaID] = struct{}{}
				vesselInfo[t.VesselID] = areaVesselState{
					hasOwnerIdent: t.HasOwnerIdentity,
					ownerUserID:   t.UserID,
				}
				areaHasOutcome[t.AreaID] = true
			}
		}
	}
	relatedVesselUsers := map[uuid.UUID][]uuid.UUID{}
	if s.related != nil {
		if len(mooringAreas) > 0 {
			mSet := make(map[uuid.UUID]struct{}, len(mooringAreas))
			for mid := range mooringAreas {
				mSet[mid] = struct{}{}
			}
			mLinks, err := s.related.ResolveActiveRelatedUsers(ctx, q, tid, RecordKindMoorings, sortedUUIDKeys(mSet))
			if err != nil {
				return nil, err
			}
			for _, l := range mLinks {
				if l.UserID == uuid.Nil {
					continue
				}
				candidates[l.UserID] = struct{}{}
				for aid := range mooringAreas[l.RecordID] {
					areaHasOutcome[aid] = true
				}
			}
		}
		if len(vesselAreas) > 0 {
			vSet := make(map[uuid.UUID]struct{}, len(vesselAreas))
			for vid := range vesselAreas {
				vSet[vid] = struct{}{}
			}
			vLinks, err := s.related.ResolveActiveRelatedUsers(ctx, q, tid, RecordKindVessels, sortedUUIDKeys(vSet))
			if err != nil {
				return nil, err
			}
			for _, l := range vLinks {
				if l.UserID == uuid.Nil {
					continue
				}
				relatedVesselUsers[l.RecordID] = append(relatedVesselUsers[l.RecordID], l.UserID)
				candidates[l.UserID] = struct{}{}
				for aid := range vesselAreas[l.RecordID] {
					areaHasOutcome[aid] = true
				}
			}
		}
	}
	for vid, info := range vesselInfo {
		if info.ownerUserID != uuid.Nil {
			candidates[info.ownerUserID] = struct{}{}
			continue
		}
		if len(relatedVesselUsers[vid]) > 0 {
			continue
		}
		if !info.hasOwnerIdent {
			ex.UnknownHolder++
		} else {
			ex.Unavailable++
		}
	}
	for _, aid := range activeAreaIDs {
		if !areaHasOutcome[aid] {
			ex.UnknownHolder++
		}
	}
	return candidates, nil
}
