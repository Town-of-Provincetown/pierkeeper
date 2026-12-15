package billing

import (
	"context"
	"errors"
	"sort"
	"time"
	_ "time/tzdata" // the runtime image may have no zoneinfo; reports read the viewer's time zone

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// Accounting reports: money earned in a date range and money owed now. Both read the
// charges ledger line by line, because each line carries its GL code. A line counts as
// earned on the day it was paid; a refund counts as negative on the day it was refunded.
// So the report for a past month never changes when a later refund happens.

// ErrBadRange is returned for a malformed or reversed date range.
var ErrBadRange = errors.New("bad date range")

// ReportLine is one ledger line in a report.
type ReportLine struct {
	ChargeID         uuid.UUID
	Kind             string
	Description      string
	AmountCents      int
	GLCode           string
	Method           string
	Reference        string
	At               time.Time // paid, refunded, or issued (owed)
	InvoiceID        *uuid.UUID
	InvoiceReference string
	HolderUserID     uuid.UUID
	HolderName       string
	HolderEmail      string
	Clearing         bool // a bank payment that has not cleared yet
	AgeDays          int  // owed lines only
}

// GLTotal is the money for one GL code.
type GLTotal struct {
	GLCode         string
	Description    string
	CollectedCents int
	RefundedCents  int
	NetCents       int
	OwedCents      int
}

// MethodTotal is the money for one payment method.
type MethodTotal struct {
	Method         string
	CollectedCents int
	RefundedCents  int
	NetCents       int
}

// EarnedReport is the money received and refunded in [From, To].
type EarnedReport struct {
	From           string // YYYY-MM-DD, inclusive
	To             string // YYYY-MM-DD, inclusive
	TimeZone       string
	CollectedCents int
	RefundedCents  int
	NetCents       int
	ClearingCents  int // part of CollectedCents still clearing (bank payments)
	ByGLCode       []GLTotal
	ByMethod       []MethodTotal
	Collected      []ReportLine
	Refunded       []ReportLine
}

// Aging splits the owed total by how long ago the holder was asked to pay.
type Aging struct {
	CurrentCents    int // 0–30 days
	Days31To60Cents int
	Days61To90Cents int
	Over90Cents     int
}

// HolderOwed is what one person owes.
type HolderOwed struct {
	HolderUserID uuid.UUID
	Name         string
	Email        string
	OwedCents    int
	OldestAt     time.Time
	Lines        int
}

// OwedReport is every line still owed, at AsOf.
type OwedReport struct {
	AsOf       time.Time
	TotalCents int
	Aging      Aging
	ByGLCode   []GLTotal
	ByHolder   []HolderOwed
	Lines      []ReportLine
}

// ReportRange turns two inclusive calendar days in a time zone into the half-open
// instant range [start, end). An empty zone is UTC; an unknown zone is ErrBadRange.
func ReportRange(from, to, tz string) (time.Time, time.Time, string, error) {
	loc := time.UTC
	if tz != "" {
		l, err := time.LoadLocation(tz)
		if err != nil {
			return time.Time{}, time.Time{}, "", ErrBadRange
		}
		loc = l
	}
	start, err1 := time.ParseInLocation("2006-01-02", from, loc)
	last, err2 := time.ParseInLocation("2006-01-02", to, loc)
	if err1 != nil || err2 != nil || last.Before(start) {
		return time.Time{}, time.Time{}, "", ErrBadRange
	}
	return start, last.AddDate(0, 0, 1), loc.String(), nil
}

// AgingDays is the number of whole days from issued to now.
func AgingDays(issued, now time.Time) int {
	d := int(now.Sub(issued).Hours() / 24)
	if d < 0 {
		return 0
	}
	return d
}

func (a *Aging) add(days, cents int) {
	switch {
	case days <= 30:
		a.CurrentCents += cents
	case days <= 60:
		a.Days31To60Cents += cents
	case days <= 90:
		a.Days61To90Cents += cents
	default:
		a.Over90Cents += cents
	}
}

// SummarizeEarned totals collected and refunded lines by GL code and by method.
// glDesc gives the registry description for a code (missing = "").
func SummarizeEarned(collected, refunded []ReportLine, glDesc map[string]string) EarnedReport {
	r := EarnedReport{Collected: collected, Refunded: refunded}
	byGL := map[string]*GLTotal{}
	byMethod := map[string]*MethodTotal{}
	gl := func(code string) *GLTotal {
		if t, ok := byGL[code]; ok {
			return t
		}
		t := &GLTotal{GLCode: code, Description: glDesc[code]}
		byGL[code] = t
		return t
	}
	method := func(m string) *MethodTotal {
		if t, ok := byMethod[m]; ok {
			return t
		}
		t := &MethodTotal{Method: m}
		byMethod[m] = t
		return t
	}
	for _, l := range collected {
		r.CollectedCents += l.AmountCents
		if l.Clearing {
			r.ClearingCents += l.AmountCents
		}
		gl(l.GLCode).CollectedCents += l.AmountCents
		method(l.Method).CollectedCents += l.AmountCents
	}
	for _, l := range refunded {
		r.RefundedCents += l.AmountCents
		gl(l.GLCode).RefundedCents += l.AmountCents
		method(l.Method).RefundedCents += l.AmountCents
	}
	r.NetCents = r.CollectedCents - r.RefundedCents
	for _, t := range byGL {
		t.NetCents = t.CollectedCents - t.RefundedCents
		r.ByGLCode = append(r.ByGLCode, *t)
	}
	for _, t := range byMethod {
		t.NetCents = t.CollectedCents - t.RefundedCents
		r.ByMethod = append(r.ByMethod, *t)
	}
	sort.Slice(r.ByGLCode, func(i, j int) bool { return r.ByGLCode[i].GLCode < r.ByGLCode[j].GLCode })
	sort.Slice(r.ByMethod, func(i, j int) bool {
		if r.ByMethod[i].NetCents != r.ByMethod[j].NetCents {
			return r.ByMethod[i].NetCents > r.ByMethod[j].NetCents
		}
		return r.ByMethod[i].Method < r.ByMethod[j].Method
	})
	return r
}

// SummarizeOwed totals owed lines by GL code, by holder (largest first) and by age.
func SummarizeOwed(lines []ReportLine, now time.Time, glDesc map[string]string) OwedReport {
	r := OwedReport{AsOf: now, Lines: lines}
	byGL := map[string]*GLTotal{}
	byHolder := map[uuid.UUID]*HolderOwed{}
	for i := range lines {
		l := &lines[i]
		l.AgeDays = AgingDays(l.At, now)
		r.TotalCents += l.AmountCents
		r.Aging.add(l.AgeDays, l.AmountCents)
		t, ok := byGL[l.GLCode]
		if !ok {
			t = &GLTotal{GLCode: l.GLCode, Description: glDesc[l.GLCode]}
			byGL[l.GLCode] = t
		}
		t.OwedCents += l.AmountCents
		h, ok := byHolder[l.HolderUserID]
		if !ok {
			h = &HolderOwed{HolderUserID: l.HolderUserID, Name: l.HolderName, Email: l.HolderEmail, OldestAt: l.At}
			byHolder[l.HolderUserID] = h
		}
		h.OwedCents += l.AmountCents
		h.Lines++
		if l.At.Before(h.OldestAt) {
			h.OldestAt = l.At
		}
	}
	for _, t := range byGL {
		r.ByGLCode = append(r.ByGLCode, *t)
	}
	for _, h := range byHolder {
		r.ByHolder = append(r.ByHolder, *h)
	}
	sort.Slice(r.ByGLCode, func(i, j int) bool { return r.ByGLCode[i].GLCode < r.ByGLCode[j].GLCode })
	sort.Slice(r.ByHolder, func(i, j int) bool {
		if r.ByHolder[i].OwedCents != r.ByHolder[j].OwedCents {
			return r.ByHolder[i].OwedCents > r.ByHolder[j].OwedCents
		}
		return r.ByHolder[i].Email < r.ByHolder[j].Email
	})
	return r
}

func glDescriptions(ctx context.Context, q *gen.Queries) (map[string]string, error) {
	codes, err := q.ListAllGLCodes(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(codes))
	for _, c := range codes {
		out[c.Code] = c.Description
	}
	return out, nil
}

func invoiceRef(id pgtype.UUID, issued pgtype.Timestamptz, n int32) (*uuid.UUID, string) {
	if !id.Valid || n == 0 {
		return nil, ""
	}
	u := uuid.UUID(id.Bytes)
	return &u, InvoiceReference(issued.Time, int(n))
}

// EarnedReport reads the money received and refunded between two inclusive days.
func (s *Service) EarnedReport(ctx context.Context, tid uuid.UUID, from, to, tz string) (EarnedReport, error) {
	start, end, zone, err := ReportRange(from, to, tz)
	if err != nil {
		return EarnedReport{}, err
	}
	var out EarnedReport
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		desc, e := glDescriptions(ctx, q)
		if e != nil {
			return e
		}
		fa, ta := pgtype.Timestamptz{Time: start, Valid: true}, pgtype.Timestamptz{Time: end, Valid: true}
		paid, e := q.ListCollectedLinesBetween(ctx, gen.ListCollectedLinesBetweenParams{FromAt: fa, ToAt: ta})
		if e != nil {
			return e
		}
		refunded, e := q.ListRefundedLinesBetween(ctx, gen.ListRefundedLinesBetweenParams{FromAt: fa, ToAt: ta})
		if e != nil {
			return e
		}
		collected := make([]ReportLine, 0, len(paid))
		for _, r := range paid {
			inv, ref := invoiceRef(r.InvoiceID, r.IssuedAt, r.InvoiceNumber)
			collected = append(collected, ReportLine{
				ChargeID: r.ID, Kind: r.Kind, Description: r.Description, AmountCents: int(r.AmountCents),
				GLCode: r.GlCode, Method: r.Method, Reference: r.Reference, At: r.At.Time,
				InvoiceID: inv, InvoiceReference: ref, HolderUserID: r.HolderUserID,
				HolderName: r.HolderName, HolderEmail: r.HolderEmail, Clearing: r.PaymentStatus == "processing",
			})
		}
		back := make([]ReportLine, 0, len(refunded))
		for _, r := range refunded {
			inv, ref := invoiceRef(r.InvoiceID, r.IssuedAt, r.InvoiceNumber)
			back = append(back, ReportLine{
				ChargeID: r.ID, Kind: r.Kind, Description: r.Description, AmountCents: int(r.AmountCents),
				GLCode: r.GlCode, Method: r.Method, Reference: r.Reference, At: r.At.Time,
				InvoiceID: inv, InvoiceReference: ref, HolderUserID: r.HolderUserID,
				HolderName: r.HolderName, HolderEmail: r.HolderEmail,
			})
		}
		out = SummarizeEarned(collected, back, desc)
		return nil
	})
	if err != nil {
		return EarnedReport{}, err
	}
	out.From, out.To, out.TimeZone = from, to, zone
	return out, nil
}

// OwedReport reads every line still owed, aged at now.
func (s *Service) OwedReport(ctx context.Context, tid uuid.UUID, now time.Time) (OwedReport, error) {
	var out OwedReport
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		desc, e := glDescriptions(ctx, q)
		if e != nil {
			return e
		}
		rows, e := q.ListOwedLines(ctx)
		if e != nil {
			return e
		}
		lines := make([]ReportLine, 0, len(rows))
		for _, r := range rows {
			inv, ref := invoiceRef(r.InvoiceID, r.IssuedAt, r.InvoiceNumber)
			lines = append(lines, ReportLine{
				ChargeID: r.ID, Kind: r.Kind, Description: r.Description, AmountCents: int(r.AmountCents),
				GLCode: r.GlCode, At: r.IssuedAt.Time, InvoiceID: inv, InvoiceReference: ref,
				HolderUserID: r.HolderUserID, HolderName: r.HolderName, HolderEmail: r.HolderEmail,
			})
		}
		out = SummarizeOwed(lines, now, desc)
		return nil
	})
	return out, err
}
