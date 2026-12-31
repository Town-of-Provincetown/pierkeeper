package applications

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

// The vessel conversation emails (vessels.ChatNotifier). vessels.Service calls them AFTER
// its commit, with the photos already read and resized; a failure is logged there and never
// fails the message.

var _ vessels.ChatNotifier = (*Service)(nil)

// vesselMessageSubject is the subject of the owner's email. Pure.
func vesselMessageSubject(town string, in vessels.VesselMessageEmail) string {
	switch {
	case in.Kind == vessels.EmailKindPhotosShared && in.PhotoCount == 1:
		return town + " harbormaster shared a photo of " + in.VesselName
	case in.Kind == vessels.EmailKindPhotosShared:
		return town + " harbormaster shared photos of " + in.VesselName
	case in.AsksReply:
		return town + " harbormaster asked about " + in.VesselName
	}
	return town + " harbormaster: a message about " + in.VesselName
}

// vesselMessageHeading is the email's heading. Pure.
func vesselMessageHeading(in vessels.VesselMessageEmail) string {
	switch {
	case in.Kind == vessels.EmailKindPhotosShared:
		return "New photos of " + in.VesselName
	case in.AsksReply:
		return "A question about " + in.VesselName
	}
	return "A message about " + in.VesselName
}

// vesselMessageBody is the email's paragraphs: who wrote, the message, and how to answer. The
// photos follow it in the email (inline); a count of the ones not shown in place ends the
// text. Pure.
func vesselMessageBody(town string, in vessels.VesselMessageEmail) []string {
	author := strings.TrimSpace(in.AuthorName)
	if author == "" {
		author = "The harbormaster"
	}
	var out []string
	if in.Kind == vessels.EmailKindPhotosShared {
		n := "a photo"
		if in.PhotoCount != 1 {
			n = strconv.Itoa(in.PhotoCount) + " photos"
		}
		out = append(out, author+" at "+town+" shared "+n+" of "+in.VesselName+" with you.")
	} else {
		out = append(out, author+" at "+town+" wrote to you about "+in.VesselName+":")
		out = append(out, paragraphs(in.Body)...)
		if in.AsksReply {
			out = append(out, "The harbormaster asks you to reply. Open your vessel page to answer, and add photos if they help.")
		}
	}
	switch n := in.MorePhotos(); {
	case n == 1:
		out = append(out, "There is 1 more photo on your vessel page.")
	case n > 1:
		out = append(out, "There are "+strconv.Itoa(n)+" more photos on your vessel page.")
	}
	return out
}

// paragraphs splits a message on blank lines. Pure.
func paragraphs(body string) []string {
	var out []string
	for p := range strings.SplitSeq(strings.ReplaceAll(body, "\r\n", "\n"), "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// SendVesselMessageEmail emails the owner a staff message or a "shared photos" entry, with
// the photos inline (CID). Kind vessel_message, tracked, recorded with the owner as the
// recipient. The button opens the owner's vessel page under the town's base URL.
// An owner with no password gets "Set your password and reply" (a claim link): that email is
// NOT tracked (a single-use token), but it is recorded.
func (s *Service) SendVesselMessageEmail(ctx context.Context, tid uuid.UUID, in vessels.VesselMessageEmail) error {
	if in.OwnerEmail == "" {
		return fmt.Errorf("the vessel owner has no email address")
	}
	brand := s.brandForTenant(ctx, tid)
	base := s.tenantBase(ctx, tid)
	path := "/account/vessels/" + in.VesselID.String()
	label := "View and reply"
	if in.Kind == vessels.EmailKindPhotosShared {
		label = "View the photos"
	}
	var btn *email.Button
	if base != "" {
		btn = &email.Button{Text: label, URL: base + path}
	}
	track := true
	owner := in.OwnerMemberID
	if unclaimed, _ := s.memberUnclaimed(ctx, tid, owner); unclaimed && s.claimLink != nil && base != "" {
		if link, e := s.claimLink(ctx, base, in.OwnerEmail, path); e == nil && link != "" {
			btn = &email.Button{Text: "Set your password and reply", URL: link}
			track = false
		}
	}
	images := make([]email.Image, 0, len(in.Inline))
	for i, im := range in.Inline {
		images = append(images, email.Image{ContentID: im.ContentID, Alt: "Photo " + strconv.Itoa(i+1) + " of " + in.VesselName})
	}
	heading := vesselMessageHeading(in)
	m := email.Message{
		Brand: brand, Preheader: heading, Heading: heading,
		Body: vesselMessageBody(brand.Name, in), Images: images, Button: btn,
	}
	meta := emailMeta{Kind: "vessel_message", RecipientUserID: &owner}
	providerID, err := s.sendMessageInline(ctx, tid, in.OwnerEmail, vesselMessageSubject(brand.Name, in), m, meta, track, in.Inline)
	if err != nil {
		return err
	}
	if providerID == "" {
		return vessels.ErrEmailUnavailable
	}
	return nil
}

// vesselReplyBody builds the admins' vessel-reply email paragraphs: who wrote, the full message
// text (without truncation), owner contact details, and vessel facts. Pure.
func vesselReplyBody(in vessels.VesselReplyNotice) []string {
	who := firstNonEmpty(in.OwnerName, in.OwnerEmail, "The vessel owner")
	vessel := firstNonEmpty(in.VesselName, "a vessel")
	msgParagraphs := paragraphs(in.Body)

	var body []string
	switch {
	case len(msgParagraphs) > 0:
		intro := who + " wrote about " + vessel
		switch {
		case in.PhotoCount == 1:
			intro += " (1 photo)"
		case in.PhotoCount > 1:
			intro += " (" + strconv.Itoa(in.PhotoCount) + " photos)"
		}
		body = append(body, intro+":")
		body = append(body, msgParagraphs...)
	case in.PhotoCount == 1:
		body = append(body, who+" sent 1 photo of "+vessel+".")
	case in.PhotoCount > 1:
		body = append(body, who+" sent "+strconv.Itoa(in.PhotoCount)+" photos of "+vessel+".")
	default:
		body = append(body, who+" wrote about "+vessel+".")
	}

	body = appendContactLines(body, "Owner", in.OwnerName, in.OwnerEmail, in.OwnerPhone)
	body = appendVesselFactLines(body, adminVesselFacts{
		Name:          in.VesselName,
		Type:          in.VesselType,
		LoaFt:         in.VesselLoaFt,
		Registration:  in.VesselRegistration,
		HullID:        in.VesselHullID,
		Documentation: in.VesselDocumentation,
		Serial:        in.VesselSerial,
	})
	return append(body, "Open the vessel to read the conversation and reply.")
}

// NotifyAdminsVesselReply emails the active admins that the owner wrote about a vessel, with a
// "View and reply" button to the admin vessel page (convention #20: admin mail → admin URLs).
func (s *Service) NotifyAdminsVesselReply(ctx context.Context, tid uuid.UUID, in vessels.VesselReplyNotice) error {
	var btn *email.Button
	if base := s.tenantBase(ctx, tid); base != "" {
		btn = &email.Button{Text: "View and reply", URL: base + "/admin/vessels/" + in.VesselID.String()}
	}
	who := firstNonEmpty(in.OwnerName, in.OwnerEmail, "Vessel owner")
	vessel := firstNonEmpty(in.VesselName, "vessel")
	subject := who + " replied about " + vessel
	s.emailActiveAdmins(ctx, tid, subject, email.Message{
		Brand:     s.brandForTenant(ctx, tid),
		Preheader: subject,
		Heading:   subject,
		Body:      vesselReplyBody(in),
		Button:    btn,
	})
	return nil
}
