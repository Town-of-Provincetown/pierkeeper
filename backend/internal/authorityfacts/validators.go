package authorityfacts

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/phone"
)

var (
	fieldKeyRe       = regexp.MustCompile(`^[a-z][a-z0-9_]*\.[a-z][a-z0-9_]*$`)
	townGeoidRe      = regexp.MustCompile(`^[0-9]{10}$`)
	fullDateRe       = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	monthDayRe       = regexp.MustCompile(`^\d{2}-\d{2}$`)
	officeTitleDotRe = regexp.MustCompile(`(?i)(?:^|[\s,;(\[\-])(mr|mrs|ms|dr|capt)\.\s*([a-z]+)`)
	officeTitleSpRe  = regexp.MustCompile(`(?i)(?:^|[\s,;(\[\-])(mr|mrs|ms|miss|dr|capt|captain|chief)\s+([a-z]+)`)
	officePrefixRe   = regexp.MustCompile(`(?i)(?:^|[\s,;(\[\-])(?:attn\s*:|c/o(?:\s|$|[.,;)\]])|contact\s*:)`)
	displayEmailRe   = regexp.MustCompile(`[^<\s]+\s*<[^<>\s]+@[^<>\s]+>`)
	phoneMobileRe    = regexp.MustCompile(`(?i)(?:\b(?:cell|mobile|sms|text|txt|personal)\b|\(\s*[cm]\s*\)|\[\s*[cm]\s*\]|(?:^|[\s,;/\-\[])[cm]\s*[:.])`)
)

// consumerWebmailDomains lists consumer email providers refused on office.email.
var consumerWebmailDomains = map[string]bool{
	"gmail.com":      true,
	"googlemail.com": true,
	"yahoo.com":      true,
	"ymail.com":      true,
	"rocketmail.com": true,
	"hotmail.com":    true,
	"outlook.com":    true,
	"live.com":       true,
	"msn.com":        true,
	"aol.com":        true,
	"aim.com":        true,
	"icloud.com":     true,
	"me.com":         true,
	"mac.com":        true,
	"proton.me":      true,
	"protonmail.com": true,
	"pm.me":          true,
	"gmx.com":        true,
	"gmx.net":        true,
	"mail.com":       true,
	"zoho.com":       true,
	"fastmail.com":   true,
	"comcast.net":    true,
	"verizon.net":    true,
	"att.net":        true,
	"sbcglobal.net":  true,
	"charter.net":    true,
	"cox.net":        true,
	"earthlink.net":  true,
	"optonline.net":  true,
}

// departmentTokens lists generic municipal department tokens allowed in office.email local parts.
var departmentTokens = map[string]bool{
	"harbormaster":   true,
	"harbor":         true,
	"harbour":        true,
	"marine":         true,
	"marina":         true,
	"mooring":        true,
	"moorings":       true,
	"office":         true,
	"clerk":          true,
	"info":           true,
	"port":           true,
	"dock":           true,
	"dockmaster":     true,
	"waterfront":     true,
	"waterways":      true,
	"shellfish":      true,
	"townhall":       true,
	"selectboard":    true,
	"administration": true,
	"admin":          true,
	"dept":           true,
	"department":     true,
	"general":        true,
	"contact":        true,
	"permits":        true,
	"slips":          true,
	"ramp":           true,
	"town":           true,
	"city":           true,
	"municipal":      true,
	"municipality":   true,
	"village":        true,
	"selectmen":      true,
	"staff":          true,
	"help":           true,
	"support":        true,
	"billing":        true,
	"finance":        true,
	"treasurer":      true,
	"collector":      true,
	"transient":      true,
	"boating":        true,
	"berths":         true,
	"piers":          true,
	"pier":           true,
	"wharf":          true,
	"anchorage":      true,
	"public":         true,
}

// departmentCompoundLocalParts lists safe compound local parts without delimiters.
var departmentCompoundLocalParts = map[string]bool{
	"harboroffice":     true,
	"harbouroffice":    true,
	"harbordept":       true,
	"harbordepartment": true,
	"harborinfo":       true,
	"townclerk":        true,
	"townoffice":       true,
	"mooringinfo":      true,
	"mooringoffice":    true,
	"marinedept":       true,
	"marinedepartment": true,
	"waterfrontoffice": true,
	"dockoffice":       true,
}

// streetDrFollowers lists address unit/direction tokens that indicate "Dr" / "Dr." is "Drive".
var streetDrFollowers = map[string]bool{
	"suite": true, "ste": true, "unit": true, "apt": true,
	"floor": true, "fl": true, "bldg": true, "building": true,
	"rm": true, "room": true, "box": true,
	"n": true, "s": true, "e": true, "w": true,
	"north": true, "south": true, "east": true, "west": true,
}

// CanTransitionFieldState reports whether a field state transition is valid.
func CanTransitionFieldState(from, to string) bool {
	if from == FieldStateProposed {
		return to == FieldStateApproved || to == FieldStateRejected
	}
	return false
}

// CanTransitionFactState reports whether a fact state transition is valid.
// Allowed transitions: proposed -> approved|rejected, approved -> superseded|rejected.
// rejected and superseded are terminal.
func CanTransitionFactState(from, to string) bool {
	switch from {
	case FactStateProposed:
		return to == FactStateApproved || to == FactStateRejected
	case FactStateApproved:
		return to == FactStateSuperseded || to == FactStateRejected
	default:
		return false
	}
}

// ValidateFieldInput normalizes and validates a new field definition.
func ValidateFieldInput(in *ProposeFieldInput) error {
	in.Key = strings.TrimSpace(in.Key)
	in.Label = strings.TrimSpace(in.Label)
	in.GroupKey = strings.TrimSpace(in.GroupKey)
	in.ValueType = strings.TrimSpace(in.ValueType)

	if !slices.Contains(GroupKeys, in.GroupKey) {
		return bad("groupKey", "Choose a valid field group.")
	}
	if !fieldKeyRe.MatchString(in.Key) {
		return bad("key", "Use <group>.<snake_case> for the field key.")
	}
	prefix, _, _ := strings.Cut(in.Key, ".")
	if prefix != in.GroupKey {
		return bad("key", fmt.Sprintf("Field key %q must start with group %q.", in.Key, in.GroupKey+"."))
	}
	if in.Label == "" || utf8.RuneCountInString(in.Label) > MaxLabelLength {
		return bad("label", fmt.Sprintf("Enter a label of 1 to %d characters.", MaxLabelLength))
	}
	if !slices.Contains(ValueTypes, in.ValueType) {
		return bad("valueType", "Choose a valid value type.")
	}
	if in.Unit != nil {
		u := strings.TrimSpace(*in.Unit)
		if u == "" {
			in.Unit = nil
		} else if utf8.RuneCountInString(u) > MaxUnitLength {
			return bad("unit", fmt.Sprintf("Use at most %d characters for unit.", MaxUnitLength))
		} else {
			in.Unit = &u
		}
	}
	return nil
}

// ValidateTownGeoid validates a 10-digit Census town geoid.
func ValidateTownGeoid(geoid string) (string, error) {
	g := strings.TrimSpace(geoid)
	if !townGeoidRe.MatchString(g) {
		return "", bad("townGeoid", "Enter a 10-digit Census town geoid.")
	}
	return g, nil
}

// ValidateHTTPURL validates that raw is an http or https URL with a valid domain host,
// no userinfo, no IP literal, and no whitespace or control characters.
func ValidateHTTPURL(field, raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > MaxURLLength {
		return "", bad(field, "Enter an http or https URL.")
	}
	for _, r := range s {
		if unicode.IsSpace(r) || r <= 0x1f || r == 0x7f {
			return "", bad(field, "Enter an http or https URL.")
		}
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return "", bad(field, "Enter an http or https URL.")
	}
	hostname := u.Hostname()
	if !isValidDomainHost(hostname) {
		return "", bad(field, "Enter an http or https URL with a valid domain name.")
	}
	return s, nil
}

// ValidateSource validates source metadata for a fact.
func ValidateSource(sourceURL, sourceKind string, linkedFromURL *string, quote string, confidence *float64) (string, *string, string, error) {
	cleanURL, err := ValidateHTTPURL("sourceUrl", sourceURL)
	if err != nil {
		return "", nil, "", err
	}
	kind := strings.TrimSpace(sourceKind)
	if !slices.Contains(SourceKinds, kind) {
		return "", nil, "", bad("sourceKind", "Choose official, state, or vendor_portal.")
	}
	var cleanLinked *string
	if linkedFromURL != nil {
		trimmed := strings.TrimSpace(*linkedFromURL)
		if trimmed != "" {
			u, err := ValidateHTTPURL("linkedFromUrl", trimmed)
			if err != nil {
				return "", nil, "", err
			}
			cleanLinked = &u
		}
	}
	cleanQuote := strings.TrimSpace(quote)
	if utf8.RuneCountInString(cleanQuote) > MaxQuoteLength {
		return "", nil, "", bad("quote", fmt.Sprintf("Quote must be at most %d characters.", MaxQuoteLength))
	}
	if confidence != nil {
		if math.IsNaN(*confidence) || math.IsInf(*confidence, 0) || *confidence < 0 || *confidence > 1 {
			return "", nil, "", bad("confidence", "Confidence must be between 0 and 1.")
		}
	}
	return cleanURL, cleanLinked, cleanQuote, nil
}

func normalizeUnicodeSpaces(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, s)
}

func hasOfficeTitle(norm string) bool {
	for _, m := range officeTitleDotRe.FindAllStringSubmatch(norm, -1) {
		title := strings.ToLower(m[1])
		follower := strings.ToLower(m[2])
		if title == "dr" && streetDrFollowers[follower] {
			continue
		}
		return true
	}
	for _, m := range officeTitleSpRe.FindAllStringSubmatch(norm, -1) {
		title := strings.ToLower(m[1])
		follower := strings.ToLower(m[2])
		if title == "dr" && streetDrFollowers[follower] {
			continue
		}
		return true
	}
	return false
}

// ValidateOfficeText refuses person titles, contact prefixes, and display-name email syntax
// on office.* fields.
func ValidateOfficeText(field, raw string) error {
	norm := normalizeUnicodeSpaces(raw)
	if strings.ContainsAny(norm, "<>") || displayEmailRe.MatchString(norm) {
		return bad(field, "Office fields cannot contain display-name email syntax.")
	}
	if officePrefixRe.MatchString(norm) || hasOfficeTitle(norm) {
		return bad(field, "Office fields must hold generic office contacts without personal titles or contact prefixes.")
	}
	return nil
}

// ValidateOfficePhoneRaw checks raw office.phone input before E.164 normalization and refuses
// mobile/personal markers or person prefixes.
func ValidateOfficePhoneRaw(raw string) error {
	norm := normalizeUnicodeSpaces(raw)
	if phoneMobileRe.MatchString(norm) {
		return bad("value", "Office phone cannot be labeled as cell, mobile, SMS, text, or personal.")
	}
	return ValidateOfficeText("value", norm)
}

// ValidateEmail validates a plain email address without display-name syntax.
func ValidateEmail(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 320 || strings.ContainsAny(s, "<>") {
		return "", bad("value", "Enter a plain email address without display names.")
	}
	for _, r := range s {
		if unicode.IsSpace(r) {
			return "", bad("value", "Enter a plain email address without display names.")
		}
	}
	addr, err := mail.ParseAddress(s)
	if err != nil || addr.Name != "" || !strings.EqualFold(addr.Address, s) {
		return "", bad("value", "Enter a plain email address without display names.")
	}
	lower := strings.ToLower(s)
	local, domain, ok := strings.Cut(lower, "@")
	if !ok || local == "" || domain == "" || !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return "", bad("value", "Enter a valid email address.")
	}
	return lower, nil
}

// ValidateOfficeEmail refuses consumer webmail domains and requires a generic department local part.
func ValidateOfficeEmail(raw string) (string, error) {
	if err := ValidateOfficeText("value", raw); err != nil {
		return "", err
	}
	lower, err := ValidateEmail(raw)
	if err != nil {
		return "", err
	}
	local, domain, _ := strings.Cut(lower, "@")
	if isConsumerWebmailDomain(domain) {
		return "", bad("value", "Office email cannot use a consumer webmail domain.")
	}
	if !isGenericDepartmentLocal(local) {
		return "", bad("value", "Office email must use a generic department address such as harbormaster, harbor, marine, moorings, office, clerk, or info.")
	}
	return lower, nil
}

func isConsumerWebmailDomain(domain string) bool {
	if consumerWebmailDomains[domain] {
		return true
	}
	for d := range consumerWebmailDomains {
		if strings.HasSuffix(domain, "."+d) {
			return true
		}
	}
	return false
}

func isGenericDepartmentLocal(local string) bool {
	if local == "" || strings.Contains(local, "+") {
		return false
	}
	if departmentTokens[local] || departmentCompoundLocalParts[local] {
		return true
	}
	parts := strings.FieldsFunc(local, func(r rune) bool {
		return r == '.' || r == '-' || r == '_'
	})
	if len(parts) <= 1 {
		return false
	}
	// Reject leading/trailing/repeated delimiters (e.g. ".harbor" or "harbor..office").
	joinedLen := 0
	for _, p := range parts {
		joinedLen += len(p)
		if !departmentTokens[p] {
			return false
		}
	}
	return joinedLen+len(parts)-1 == len(local)
}

// ValidateValue validates and canonicalizes a JSON fact value according to fieldKey and valueType.
func ValidateValue(fieldKey, valueType string, raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, bad("value", "Enter a value.")
	}
	isOffice := strings.HasPrefix(fieldKey, "office.")

	switch valueType {
	case TypeText:
		var s string
		if err := decodeStrictJSON(trimmed, &s); err != nil {
			return nil, bad("value", "Value must be a text string.")
		}
		s = strings.TrimSpace(s)
		if s == "" || utf8.RuneCountInString(s) > MaxTextLength {
			return nil, bad("value", fmt.Sprintf("Enter text between 1 and %d characters.", MaxTextLength))
		}
		if isOffice {
			if err := ValidateOfficeText("value", s); err != nil {
				return nil, err
			}
		}
		return json.Marshal(s)

	case TypeLink:
		var s string
		if err := decodeStrictJSON(trimmed, &s); err != nil {
			return nil, bad("value", "Value must be a URL string.")
		}
		if isOffice && (strings.ContainsAny(s, "<>") || displayEmailRe.MatchString(s)) {
			return nil, bad("value", "Office fields cannot contain display-name email syntax.")
		}
		u, err := ValidateHTTPURL("value", s)
		if err != nil {
			return nil, err
		}
		if isOffice {
			parsed, _ := url.Parse(u)
			if parsed != nil {
				if err := ValidateOfficeText("value", parsed.Hostname()); err != nil {
					return nil, err
				}
			}
		}
		if fieldKey == "office.official_website" {
			if err := validateOfficialWebsiteURL(u); err != nil {
				return nil, err
			}
		}
		return json.Marshal(u)

	case TypePhone:
		var s string
		if err := decodeStrictJSON(trimmed, &s); err != nil {
			return nil, bad("value", "Value must be a phone number string.")
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return nil, bad("value", "Enter a phone number.")
		}
		if isOffice {
			if err := ValidateOfficePhoneRaw(s); err != nil {
				return nil, err
			}
		}
		norm, err := phone.Normalize(s)
		if err != nil {
			return nil, bad("value", phone.ErrInvalid.Error())
		}
		return json.Marshal(norm)

	case TypeEmail:
		var s string
		if err := decodeStrictJSON(trimmed, &s); err != nil {
			return nil, bad("value", "Value must be an email string.")
		}
		var norm string
		var err error
		if fieldKey == "office.email" || isOffice {
			norm, err = ValidateOfficeEmail(s)
		} else {
			norm, err = ValidateEmail(s)
		}
		if err != nil {
			return nil, err
		}
		return json.Marshal(norm)

	case TypeBoolean:
		var b bool
		if err := decodeStrictJSON(trimmed, &b); err != nil {
			return nil, bad("value", "Value must be true or false.")
		}
		return json.Marshal(b)

	case TypeNumber:
		// Reject strings, booleans, arrays, objects; require a finite JSON number.
		if trimmed[0] != '-' && (trimmed[0] < '0' || trimmed[0] > '9') {
			return nil, bad("value", "Value must be a number.")
		}
		var f float64
		if err := decodeStrictJSON(trimmed, &f); err != nil {
			return nil, bad("value", "Value must be a number.")
		}
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, bad("value", "Value must be a finite number.")
		}
		return json.Marshal(f)

	case TypeDateRange:
		var dr DateRangeValue
		if err := decodeStrictObject(trimmed, &dr); err != nil {
			return nil, bad("value", "Value must be a date range object with start and end.")
		}
		dr.Start = strings.TrimSpace(dr.Start)
		dr.End = strings.TrimSpace(dr.End)
		if err := validateDateRange(dr); err != nil {
			return nil, err
		}
		return json.Marshal(dr)

	case TypeRate:
		var rawRate struct {
			AmountCents       *int64   `json:"amount_cents"`
			Period            string   `json:"period"`
			Basis             string   `json:"basis"`
			BaseLengthFt      *float64 `json:"base_length_ft"`
			OverageCentsPerFt *int64   `json:"overage_cents_per_ft"`
			MinimumCents      *int64   `json:"minimum_cents"`
		}
		if err := decodeStrictObject(trimmed, &rawRate); err != nil {
			return nil, bad("value", "Value must be a valid rate object.")
		}
		if rawRate.AmountCents == nil || *rawRate.AmountCents < 0 {
			return nil, bad("value", "Rate amount_cents must be an integer >= 0.")
		}
		period := strings.TrimSpace(rawRate.Period)
		if !slices.Contains(RatePeriods, period) {
			return nil, bad("value", "Choose a valid rate period.")
		}
		basis := strings.TrimSpace(rawRate.Basis)
		if !slices.Contains(RateBases, basis) {
			return nil, bad("value", "Rate basis must be per_vessel or per_foot.")
		}
		if (rawRate.BaseLengthFt == nil) != (rawRate.OverageCentsPerFt == nil) {
			return nil, bad("value", "Provide both base_length_ft and overage_cents_per_ft together.")
		}
		if rawRate.BaseLengthFt != nil {
			if math.IsNaN(*rawRate.BaseLengthFt) || math.IsInf(*rawRate.BaseLengthFt, 0) || *rawRate.BaseLengthFt <= 0 {
				return nil, bad("value", "base_length_ft must be > 0.")
			}
		}
		if rawRate.OverageCentsPerFt != nil && *rawRate.OverageCentsPerFt < 0 {
			return nil, bad("value", "overage_cents_per_ft must be >= 0.")
		}
		if rawRate.MinimumCents != nil && *rawRate.MinimumCents < 0 {
			return nil, bad("value", "minimum_cents must be >= 0.")
		}
		r := RateValue{
			AmountCents:       *rawRate.AmountCents,
			Period:            period,
			Basis:             basis,
			BaseLengthFt:      rawRate.BaseLengthFt,
			OverageCentsPerFt: rawRate.OverageCentsPerFt,
			MinimumCents:      rawRate.MinimumCents,
		}
		return json.Marshal(r)

	default:
		return nil, bad("valueType", "Unsupported value type.")
	}
}

func validateDateRange(dr DateRangeValue) error {
	if dr.Start == "" || dr.End == "" {
		return bad("value", "Date range requires both start and end.")
	}
	switch {
	case fullDateRe.MatchString(dr.Start) && fullDateRe.MatchString(dr.End):
		s, err1 := time.Parse("2006-01-02", dr.Start)
		e, err2 := time.Parse("2006-01-02", dr.End)
		if err1 != nil || err2 != nil || s.After(e) {
			return bad("value", "Enter valid YYYY-MM-DD dates with start <= end.")
		}
	case monthDayRe.MatchString(dr.Start) && monthDayRe.MatchString(dr.End):
		s, err1 := time.Parse("2006-01-02", "2000-"+dr.Start)
		e, err2 := time.Parse("2006-01-02", "2000-"+dr.End)
		if err1 != nil || err2 != nil || s.After(e) {
			return bad("value", "Enter valid MM-DD dates with start <= end.")
		}
	default:
		return bad("value", "Date range start and end must both use YYYY-MM-DD or MM-DD.")
	}
	return nil
}

// ParseAndCanonicalizeQualifiers decodes JSON qualifiers strictly, validates all values,
// and returns the normalized struct, canonical JSON bytes, and deterministic qualifier_key.
func ParseAndCanonicalizeQualifiers(raw json.RawMessage) (Qualifiers, json.RawMessage, string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return CanonicalizeQualifiers(Qualifiers{})
	}
	var q Qualifiers
	if err := decodeStrictObject(trimmed, &q); err != nil {
		return Qualifiers{}, nil, "", bad("qualifiers", "Qualifiers must be an object with allowed keys only.")
	}
	return CanonicalizeQualifiers(q)
}

// CanonicalizeQualifiers validates Qualifiers and builds its canonical JSON and qualifier_key.
func CanonicalizeQualifiers(q Qualifiers) (Qualifiers, json.RawMessage, string, error) {
	q.Residency = strings.TrimSpace(q.Residency)
	q.VesselType = strings.TrimSpace(q.VesselType)
	q.Use = strings.TrimSpace(q.Use)
	q.Location = strings.TrimSpace(q.Location)

	if q.Residency != "" && !slices.Contains(Residencies, q.Residency) {
		return Qualifiers{}, nil, "", bad("qualifiers", "Invalid residency qualifier.")
	}
	if q.VesselType != "" && !slices.Contains(VesselTypes, q.VesselType) {
		return Qualifiers{}, nil, "", bad("qualifiers", "Invalid vessel_type qualifier.")
	}
	if q.Use != "" && !slices.Contains(Uses, q.Use) {
		return Qualifiers{}, nil, "", bad("qualifiers", "Invalid use qualifier.")
	}
	if q.MinLengthFt != nil {
		if math.IsNaN(*q.MinLengthFt) || math.IsInf(*q.MinLengthFt, 0) || *q.MinLengthFt <= 0 {
			return Qualifiers{}, nil, "", bad("qualifiers", "min_length_ft must be > 0.")
		}
	}
	if q.MaxLengthFt != nil {
		if math.IsNaN(*q.MaxLengthFt) || math.IsInf(*q.MaxLengthFt, 0) || *q.MaxLengthFt <= 0 {
			return Qualifiers{}, nil, "", bad("qualifiers", "max_length_ft must be > 0.")
		}
	}
	if q.MinLengthFt != nil && q.MaxLengthFt != nil && *q.MinLengthFt > *q.MaxLengthFt {
		return Qualifiers{}, nil, "", bad("qualifiers", "min_length_ft cannot exceed max_length_ft.")
	}
	if utf8.RuneCountInString(q.Location) > MaxLocationLength {
		return Qualifiers{}, nil, "", bad("qualifiers", fmt.Sprintf("location must be at most %d characters.", MaxLocationLength))
	}

	var parts []string
	if q.Residency != "" {
		parts = append(parts, "residency="+url.QueryEscape(q.Residency))
	}
	if q.VesselType != "" {
		parts = append(parts, "vessel_type="+url.QueryEscape(q.VesselType))
	}
	if q.Use != "" {
		parts = append(parts, "use="+url.QueryEscape(q.Use))
	}
	if q.MinLengthFt != nil {
		parts = append(parts, "min_length_ft="+strconv.FormatFloat(*q.MinLengthFt, 'f', -1, 64))
	}
	if q.MaxLengthFt != nil {
		parts = append(parts, "max_length_ft="+strconv.FormatFloat(*q.MaxLengthFt, 'f', -1, 64))
	}
	if q.Location != "" {
		parts = append(parts, "location="+url.QueryEscape(strings.ToLower(q.Location)))
	}

	b, err := json.Marshal(q)
	if err != nil {
		return Qualifiers{}, nil, "", err
	}
	return q, b, strings.Join(parts, "&"), nil
}

func decodeStrictJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return ensureEOF(dec)
}

func decodeStrictObject(raw []byte, dst any) error {
	// Ensure the JSON value starts with '{' so arrays, primitives, and null fail cleanly.
	if len(raw) == 0 || raw[0] != '{' {
		return errors.New("expected JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return ensureEOF(dec)
}

func ensureEOF(dec *json.Decoder) error {
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}
