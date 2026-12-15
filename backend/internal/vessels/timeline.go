package vessels

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// The vessel timeline: ONE list both sides see, composed on the server. It holds the
// conversation (messages with their photos), the photos added outside a message (grouped by
// uploader and day), and the vessel's applications and permits here. ONE rule decides what
// each side sees: timelineVisibleTo.

const (
	TimelineMessage     = "message"
	TimelinePhotos      = "photos"
	TimelineApplication = "application"
	TimelinePermit      = "permit"
)

// TimelineEntry is one line of the timeline. Kind decides which fields are set.
type TimelineEntry struct {
	At   time.Time
	Kind string // message | photos | application | permit

	Message *VesselMessage // message

	Photos       []Photo // photos (and the photos of a message, in Message.Photos)
	PhotosSource string  // photos: owner | harbormaster
	UploadedBy   string  // photos: the uploader's name (staff view), else ""

	Event         string // application | permit: applied | granted | renewed | revoked | expired
	Title         string // application | permit: the sentence
	Link          string // application | permit: the viewer's own record URL
	ApplicationID *uuid.UUID
	PermitID      *uuid.UUID
	PermitNumber  string
	TypeName      string
	Reference     string
}

// timelineVisibleTo applies THE rule to one entry for a viewer: the photos the viewer may
// not see are removed (photoVisibleTo), and an entry with nothing left is hidden. Pure.
func timelineVisibleTo(v Viewer, e TimelineEntry) (TimelineEntry, bool) {
	keep := func(ps []Photo) []Photo {
		var out []Photo
		for _, p := range ps {
			if photoVisibleTo(v, p) {
				out = append(out, p)
			}
		}
		return out
	}
	switch e.Kind {
	case TimelineMessage:
		if e.Message == nil {
			return e, false
		}
		m := *e.Message
		m.Photos = keep(m.Photos)
		if strings.TrimSpace(m.Body) == "" && len(m.Photos) == 0 {
			return e, false
		}
		e.Message = &m
	case TimelinePhotos:
		e.Photos = keep(e.Photos)
		if len(e.Photos) == 0 {
			return e, false
		}
	}
	return e, true
}

// permitPhrase is "a Mooring permit" or "a Kayak rack permit". Pure.
func permitPhrase(typeName string) string {
	t := strings.TrimSpace(typeName)
	if t == "" {
		return "a permit"
	}
	if !strings.HasSuffix(strings.ToLower(t), "permit") {
		t += " permit"
	}
	return "a " + t
}

// recordEntry turns one record row into a timeline entry. staff picks the record URL. Pure.
func recordEntry(r gen.ListVesselTimelineRecordsRow, staff bool) TimelineEntry {
	appID := r.ApplicationID
	ref := strconv.Itoa(r.ApplicationCreatedAt.Time.Year()) + "-" + leftPad4(int(r.ApplicationNumber))
	e := TimelineEntry{
		At: r.At.Time, Event: r.Kind, ApplicationID: &appID, PermitID: fromPgUUID(r.PermitID),
		PermitNumber: r.PermitNumber, TypeName: r.TypeName, Reference: ref,
	}
	key := appID.String()
	if r.PermitNumber != "" {
		key = r.PermitNumber
	}
	if staff {
		e.Link = "/admin/permits/" + key
	} else {
		e.Link = "/permits/" + key
	}
	permit := "the permit"
	if r.PermitNumber != "" {
		permit = "permit " + r.PermitNumber
	}
	switch r.Kind {
	case "applied":
		e.Kind = TimelineApplication
		e.Title = "Applied for " + permitPhrase(r.TypeName) + " (" + ref + ")"
	case "granted":
		e.Kind = TimelinePermit
		if r.PermitNumber != "" {
			e.Title = "Granted, permit " + r.PermitNumber
		} else {
			e.Title = "Granted, permit number pending"
		}
	case "renewed":
		e.Kind = TimelinePermit
		e.Title = "Renewed " + permit
	case "revoked":
		e.Kind = TimelinePermit
		e.Title = "Revoked " + permit
	case "expired":
		e.Kind = TimelinePermit
		e.Title = strings.ToUpper(permit[:1]) + permit[1:] + " expired"
	default:
		e.Kind = TimelineApplication
		e.Title = "Application " + ref + ": " + strings.ReplaceAll(r.Kind, "_", " ")
	}
	return e
}

func leftPad4(n int) string {
	s := strconv.Itoa(n)
	for len(s) < 4 {
		s = "0" + s
	}
	return s
}

// groupPhotos groups the photos added outside a message by source, uploader and day (UTC),
// one entry per group, dated at the group's first photo. photos are any order. Pure.
func groupPhotos(photos []Photo) []TimelineEntry {
	sorted := append([]Photo(nil), photos...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].CreatedAt.Before(sorted[j].CreatedAt) })
	idx := map[string]int{}
	var out []TimelineEntry
	for _, p := range sorted {
		by := ""
		if p.UploadedByName != nil {
			by = *p.UploadedByName
		}
		tenant := ""
		if p.TenantID != nil {
			tenant = p.TenantID.String()
		}
		key := p.Source + "|" + tenant + "|" + by + "|" + p.CreatedAt.UTC().Format("2006-01-02")
		if i, ok := idx[key]; ok {
			out[i].Photos = append(out[i].Photos, p)
			continue
		}
		idx[key] = len(out)
		out = append(out, TimelineEntry{At: p.CreatedAt, Kind: TimelinePhotos, Photos: []Photo{p}, PhotosSource: p.Source, UploadedBy: by})
	}
	return out
}

// Timeline composes the vessel's timeline here for the viewer, oldest first. The owner: the
// vessel is theirs and not removed; staff: the usage-link.
func (s *Service) Timeline(ctx context.Context, tid uuid.UUID, viewer ChatViewer, vesselID uuid.UUID) ([]TimelineEntry, error) {
	if !viewer.staff {
		if _, err := s.Get(ctx, viewer.IdentityID, vesselID); err != nil {
			return nil, err
		}
	}
	var entries []TimelineEntry
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		tv, e := s.chatVessel(ctx, q, viewer, vesselID)
		if e != nil {
			return e
		}
		th, e := s.threadTx(ctx, q, tid, viewer, tv)
		if e != nil {
			return e
		}
		// Every photo linked to a message, visible or not, belongs to the message.
		inMessage := th.linkedPhotos
		for i := range th.Messages {
			m := th.Messages[i]
			entries = append(entries, TimelineEntry{At: m.CreatedAt, Kind: TimelineMessage, Message: &m})
		}
		var loose []Photo
		if viewer.staff {
			rows, e := q.ListVesselPhotosForTenant(ctx, gen.ListVesselPhotosForTenantParams{VesselID: vesselID, TenantID: pgUUID(tid)})
			if e != nil {
				return e
			}
			for _, r := range rows {
				if !inMessage[r.ID] {
					loose = append(loose, tenantPhotoFromRow(r, tv.HeroPhotoID))
				}
			}
		} else {
			rows, e := q.ListVesselPhotosForOwner(ctx, vesselID)
			if e != nil {
				return e
			}
			for _, r := range rows {
				// The owner's own photos and THIS municipality's shared photos; another
				// municipality's shared photos belong to that municipality's timeline.
				here := r.Source == SourceOwner || (r.TenantID.Valid && uuid.UUID(r.TenantID.Bytes) == tid)
				if here && !inMessage[r.ID] {
					loose = append(loose, ownerPhotoFromRow(r, tv.HeroPhotoID))
				}
			}
		}
		entries = append(entries, groupPhotos(loose)...)
		recs, e := q.ListVesselTimelineRecords(ctx, pgUUID(vesselID))
		if e != nil {
			return e
		}
		for _, r := range recs {
			entries = append(entries, recordEntry(r, viewer.staff))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	pv := viewer.photoViewer(tid)
	out := make([]TimelineEntry, 0, len(entries))
	for _, e := range entries {
		if v, ok := timelineVisibleTo(pv, e); ok {
			out = append(out, v)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}
