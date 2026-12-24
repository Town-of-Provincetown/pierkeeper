package applications

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
)

type adminVesselFacts struct {
	Name          string
	Type          string
	LoaFt         float64
	Registration  string
	HullID        string
	Documentation string
	Serial        string
}

type adminFieldAnswer struct {
	Label string
	Value string
}

type adminAppNotice struct {
	ApplicationID     uuid.UUID
	Reference         string
	PermitTypeName    string
	PermitNumber      string
	PermitStatus      string
	ApplicationStatus string
	LocationLabel     string
	Kind              string
	Note              string
	ApplicantName     string
	ApplicantEmail    string
	ApplicantPhone    string
	Vessel            adminVesselFacts
	PermitAnswers     []adminFieldAnswer
	ProfileFacts      []adminFieldAnswer
}

func (s *Service) loadAdminAppNotice(ctx context.Context, tenantID, appID uuid.UUID) (adminAppNotice, error) {
	if s.store == nil {
		return adminAppNotice{}, errors.New("store is nil")
	}
	var out adminAppNotice
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		row, e := q.GetApplicationAdminNotice(ctx, appID)
		if e != nil {
			return e
		}
		appFields, e := q.ListFieldsForPermitType(ctx, row.PermitTypeID)
		if e != nil {
			return e
		}
		profFields, e := q.ListProfileFields(ctx)
		if e != nil {
			return e
		}

		appFV := decodeFieldValues(row.FieldValues)
		permitAnswers := make([]adminFieldAnswer, 0, len(appFields))
		for _, f := range appFields {
			if f.FieldType == "document" {
				continue
			}
			val, ok := appFV[f.ID.String()]
			if !ok {
				continue
			}
			if formatted, valid := formatFieldAnswer(f.FieldType, val); valid {
				permitAnswers = append(permitAnswers, adminFieldAnswer{Label: f.Label, Value: formatted})
			}
		}

		profVals := decodeProfileValues(row.ApplicantProfileValues)
		profileFacts := make([]adminFieldAnswer, 0, len(profFields))
		for _, f := range profFields {
			if f.FieldKey == profileNameKey || f.FieldKey == profile.PhoneKey || f.FieldType == "document" {
				continue
			}
			val, ok := profVals[f.FieldKey]
			if !ok {
				continue
			}
			if formatted, valid := formatFieldAnswer(f.FieldType, val); valid {
				profileFacts = append(profileFacts, adminFieldAnswer{Label: f.Label, Value: formatted})
			}
		}

		vesselFV := decodeFieldValues(row.VesselFieldValues)
		location := strings.TrimSpace(row.UnitLabel)
		if location == "" {
			location = strings.TrimSpace(row.MooringLabel)
		}

		out = adminAppNotice{
			ApplicationID:     row.ID,
			Reference:         applicationReference(row.CreatedAt.Time, row.ApplicationNumber),
			PermitTypeName:    strings.TrimSpace(row.PermitTypeName),
			PermitNumber:      strings.TrimSpace(row.PermitNumber),
			PermitStatus:      strings.TrimSpace(row.PermitStatus),
			ApplicationStatus: strings.TrimSpace(row.Status),
			LocationLabel:     location,
			Kind:              strings.TrimSpace(derefStr(row.Kind)),
			Note:              strings.TrimSpace(row.Note),
			ApplicantName:     strings.TrimSpace(row.ApplicantName),
			ApplicantEmail:    strings.TrimSpace(row.ApplicantEmail),
			ApplicantPhone:    strings.TrimSpace(row.ApplicantPhone),
			Vessel: adminVesselFacts{
				Name:          strings.TrimSpace(row.VesselName),
				Type:          strings.TrimSpace(row.VesselType),
				LoaFt:         row.VesselLoaFt,
				Registration:  stringMapField(vesselFV, "registration_number"),
				HullID:        firstNonEmpty(stringMapField(vesselFV, "hull_id"), strings.TrimSpace(row.InsuranceHullID)),
				Documentation: stringMapField(vesselFV, "documentation_number"),
				Serial:        stringMapField(vesselFV, "serial_number"),
			},
			PermitAnswers: permitAnswers,
			ProfileFacts:  profileFacts,
		}
		return nil
	})
	if err != nil {
		slog.ErrorContext(ctx, "email: load admin application notice context", "tenant", tenantID, "application", appID, "err", err)
		return adminAppNotice{}, err
	}
	return out, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func stringMapField(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return strings.TrimSpace(s)
}

func formatLengthFt(loa float64) string {
	if loa <= 0 {
		return ""
	}
	return strconv.FormatFloat(loa, 'f', -1, 64) + " ft"
}

func formatFieldAnswer(fieldType string, val any) (string, bool) {
	if val == nil || fieldType == "document" {
		return "", false
	}
	switch fieldType {
	case "address":
		return formatAddressAnswer(val)
	case "boolean":
		if b, ok := val.(bool); ok {
			if b {
				return "Yes", true
			}
			return "No", true
		}
	}
	switch v := val.(type) {
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return "", false
		}
		return s, true
	case bool:
		if v {
			return "Yes", true
		}
		return "No", true
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), true
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 32), true
	case int:
		return strconv.Itoa(v), true
	case int32:
		return strconv.FormatInt(int64(v), 10), true
	case int64:
		return strconv.FormatInt(v, 10), true
	case []string:
		var parts []string
		for _, item := range v {
			if s := strings.TrimSpace(item); s != "" {
				parts = append(parts, s)
			}
		}
		if len(parts) == 0 {
			return "", false
		}
		return strings.Join(parts, ", "), true
	case []any:
		var parts []string
		for _, item := range v {
			if s, ok := formatFieldAnswer("", item); ok {
				parts = append(parts, s)
			}
		}
		if len(parts) == 0 {
			return "", false
		}
		return strings.Join(parts, ", "), true
	case map[string]any:
		return formatAddressAnswer(v)
	default:
		return "", false
	}
}

func formatAddressAnswer(val any) (string, bool) {
	m, ok := val.(map[string]any)
	if !ok {
		return "", false
	}
	keys := []string{"street", "street2", "city", "state", "zip"}
	var parts []string
	for _, k := range keys {
		if s, ok := m[k].(string); ok {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				parts = append(parts, trimmed)
			}
		}
	}
	if len(parts) == 0 {
		return "", false
	}
	return strings.Join(parts, ", "), true
}

func appendContactLines(out []string, roleLabel, name, emailAddr, phone string) []string {
	name = strings.TrimSpace(name)
	emailAddr = strings.TrimSpace(emailAddr)
	phone = strings.TrimSpace(phone)
	if name != "" && name != emailAddr {
		out = append(out, roleLabel+": "+name)
	}
	if emailAddr != "" {
		out = append(out, "Email: "+emailAddr)
	}
	if phone != "" {
		out = append(out, "Phone: "+phone)
	}
	return out
}

func appendVesselFactLines(out []string, v adminVesselFacts) []string {
	var parts []string
	if s := strings.TrimSpace(v.Name); s != "" {
		parts = append(parts, s)
	}
	if s := strings.TrimSpace(v.Type); s != "" {
		parts = append(parts, s)
	}
	if s := formatLengthFt(v.LoaFt); s != "" {
		parts = append(parts, s)
	}
	if len(parts) > 0 {
		out = append(out, "Vessel: "+strings.Join(parts, " · "))
	}
	if s := strings.TrimSpace(v.Documentation); s != "" {
		out = append(out, "USCG documentation #: "+s)
	}
	if s := strings.TrimSpace(v.Registration); s != "" {
		out = append(out, "State registration #: "+s)
	}
	if s := strings.TrimSpace(v.HullID); s != "" {
		out = append(out, "Hull ID: "+s)
	}
	if s := strings.TrimSpace(v.Serial); s != "" {
		out = append(out, "Manufacturer serial #: "+s)
	}
	return out
}

func adminSubmittedEmailBody(n adminAppNotice) []string {
	typeName := typeNameOr(n.PermitTypeName)
	who := firstNonEmpty(n.ApplicantName, n.ApplicantEmail, "An applicant")
	summary := who + " submitted a " + typeName + " application"
	if n.Vessel.Name != "" {
		summary += " for " + n.Vessel.Name
	}
	summary += "."

	body := []string{summary}
	body = append(body, "Permit type: "+typeName)
	if n.Reference != "" {
		body = append(body, "Application: "+n.Reference)
	}
	if n.LocationLabel != "" {
		body = append(body, "Location: "+n.LocationLabel)
	}
	body = appendContactLines(body, "Applicant", n.ApplicantName, n.ApplicantEmail, n.ApplicantPhone)
	body = appendVesselFactLines(body, n.Vessel)
	if n.Note != "" {
		body = append(body, "Note: "+n.Note)
	}
	for _, a := range n.PermitAnswers {
		body = append(body, a.Label+": "+a.Value)
	}
	for _, f := range n.ProfileFacts {
		body = append(body, f.Label+": "+f.Value)
	}
	return append(body, "Review the application in the harbor console.")
}

func adminAppMessageEmailBody(n adminAppNotice, bounced bool, messageBody string) []string {
	typeName := typeNameOr(n.PermitTypeName)
	who := firstNonEmpty(n.ApplicantName, n.ApplicantEmail, "An applicant")
	var intro string
	if bounced {
		intro = who + " replied to your request for information on a " + typeName + " application. It is back under review."
	} else {
		intro = who + " sent a message about their " + typeName + " application."
	}

	body := []string{intro}
	if msgParagraphs := paragraphs(messageBody); len(msgParagraphs) > 0 {
		body = append(body, "Message:")
		body = append(body, msgParagraphs...)
	}

	body = append(body, "Permit type: "+typeName)
	if n.Reference != "" {
		body = append(body, "Application: "+n.Reference)
	}
	if n.PermitNumber != "" {
		body = append(body, "Permit #: "+n.PermitNumber)
	}
	if n.LocationLabel != "" {
		body = append(body, "Location: "+n.LocationLabel)
	}
	body = appendContactLines(body, "Applicant", n.ApplicantName, n.ApplicantEmail, n.ApplicantPhone)
	body = appendVesselFactLines(body, n.Vessel)
	return append(body, "Open the record to view the conversation and reply.")
}
