package app

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/timallfrey/tbs-sim/internal/calc"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/historian"
)

// Bag and GC samples and their lab results (PLAN.md §9, M6):
//
//  1. an operator requests a bag sample of a point: the PLC routes its tube
//     to the bag port (one command, through the handshake);
//  2. the operator fills the bag and confirms: the record keeps who, when,
//     and the point's reported analyser values at that moment; the route
//     ends;
//  3. a label with the sample ID (and a QR code) goes on the bag;
//  4. the lab's results are entered or imported against the sample ID, and
//     feed the lab-only fire indicators, combined combustibles with H2,
//     and the cross-check against the analysers.

// ErrSample is a refused sample action.
var ErrSample = errors.New("sample")

// LabKeys are the gases a lab or GC result may report, with their units.
var LabKeys = []string{"h2_pct", "co_ppm", "co2_pct", "ch4_pct", "o2_pct", "n2_pct", "c2h4_ppm", "c2h6_ppm", "ar_pct"}

// RequestSample routes a point's tube to the bag port (kind bag) or the GC
// (kind gc) and records the sample. A PLC refusal is returned in plain
// words and nothing is recorded.
func (s *Service) RequestSample(ctx context.Context, user *historian.User, kind, pointID, note string) (*historian.Sample, error) {
	p := s.conf().Point(pointID)
	if p == nil {
		return nil, fmt.Errorf("%w: unknown point %q", ErrSample, pointID)
	}
	code := "RouteToBagPort"
	if kind == historian.SampleGC {
		code = "RouteToGC"
	} else if kind != historian.SampleBag {
		return nil, fmt.Errorf("%w: kind is bag or gc", ErrSample)
	}
	res, err := s.Operate(ctx, user, OperatorCommand{Code: code, Bank: p.Bank, Point: p.ID})
	if err != nil {
		return nil, err
	}
	if !res.Accepted {
		return nil, fmt.Errorf("%w: the PLC refused the route: %s", ErrSample, res.Message)
	}
	now := s.o.Now().UTC()
	smp := &historian.Sample{Kind: kind, PointID: p.ID, BankID: p.Bank, State: historian.SampleRouting, RequestedBy: user.Username, RequestedAt: now, Note: strings.TrimSpace(note)}
	if kind == historian.SampleGC {
		smp.State = historian.SampleAnalysing
		at := s.clock()
		smp.FilledAt, smp.FilledBy, smp.AtFill = &at, user.Username, s.atFill(p.ID)
	}
	for n := 1; ; n++ { // BS-YYMMDD-NNN (GS- for GC), numbered per day
		prefix := map[string]string{historian.SampleBag: "BS-", historian.SampleGC: "GS-"}[kind] + now.Format("060102") + "-"
		existing, err := s.store.SamplesList(ctx, "", prefix, 1000)
		if err != nil {
			return nil, err
		}
		smp.ID = fmt.Sprintf("%s%03d", prefix, len(existing)+n)
		if err = s.store.AddSample(ctx, smp); err == nil {
			break
		} else if !errors.Is(err, historian.ErrSampleExists) || n > 5 {
			return nil, err
		}
	}
	s.AuditAction(user, "sample-request", smp.ID, fmt.Sprintf("%s of %s routed", kind, p.ID), note)
	s.appEvent(ctx, "sample", historian.SeverityInfo, fmt.Sprintf("%s sample %s of %s requested by %s", kind, smp.ID, p.ID, user.Username), nil)
	return smp, nil
}

// atFill snapshots the point's latest reported values: the analysers'
// view of the tube when the sample was taken (with provenance and age).
func (s *Service) atFill(pointID string) json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.latest[pointID]; ok {
		b, _ := json.Marshal(v)
		return b
	}
	return nil
}

// routeHolds reports whether a bank is still on the route a sample needs.
func (s *Service) routeHolds(smp *historian.Sample) bool {
	c := s.conf()
	b, p := c.Bank(smp.BankID), c.Point(smp.PointID)
	if b == nil || p == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	bk := s.tags.Bank[b.Number-1]
	want := contract.RouteBagOut
	if smp.Kind == historian.SampleGC {
		want = contract.RouteGC
	}
	return contract.RouteKind(bk.Route) == want && bk.RouteArg == int32(p.Number)
}

// FillSample confirms the bag is filled: the record takes the fill time
// (PLC clock, like readings) and the analysers' values at fill, and the
// route ends. A route that already ended (timeout, trip) can't be filled.
func (s *Service) FillSample(ctx context.Context, user *historian.User, id, note string) (*historian.Sample, error) {
	smp, err := s.store.Sample(ctx, id)
	if err != nil {
		return nil, err
	}
	if smp.State != historian.SampleRouting || smp.Kind != historian.SampleBag {
		return nil, fmt.Errorf("%w: %s is %s", ErrSample, id, smp.State)
	}
	if !s.routeHolds(smp) {
		return nil, fmt.Errorf("%w: the bag route for %s has ended (timeout, trip or another route): cancel this sample and request again", ErrSample, smp.PointID)
	}
	at := s.clock()
	smp.State, smp.FilledBy, smp.FilledAt, smp.AtFill = historian.SampleFilled, user.Username, &at, s.atFill(smp.PointID)
	if note = strings.TrimSpace(note); note != "" {
		smp.Note = strings.TrimSpace(smp.Note + "\n" + note)
	}
	if err := s.store.UpdateSample(ctx, smp); err != nil {
		return nil, err
	}
	if res, err := s.Operate(ctx, user, OperatorCommand{Code: "EndRoute", Bank: smp.BankID}); err != nil || !res.Accepted {
		s.log.Warn("ending the bag route after a fill", "sample", id, "err", err, "result", res.Message)
	}
	s.AuditAction(user, "sample-fill", smp.ID, "filled", note)
	s.appEvent(ctx, "sample", historian.SeverityInfo, fmt.Sprintf("bag %s of %s filled by %s", smp.ID, smp.PointID, user.Username), nil)
	return smp, nil
}

// CancelSample abandons a sample, ending its route if it still holds.
func (s *Service) CancelSample(ctx context.Context, user *historian.User, id, reason string) error {
	smp, err := s.store.Sample(ctx, id)
	if err != nil {
		return err
	}
	if smp.State == historian.SampleResulted || smp.State == historian.SampleCancelled {
		return fmt.Errorf("%w: %s is %s", ErrSample, id, smp.State)
	}
	if strings.TrimSpace(reason) == "" {
		return fmt.Errorf("%w: a reason is required", ErrSample)
	}
	if (smp.State == historian.SampleRouting || smp.State == historian.SampleAnalysing) && s.routeHolds(smp) {
		s.Operate(ctx, user, OperatorCommand{Code: "EndRoute", Bank: smp.BankID})
	}
	smp.State, smp.CancelReason = historian.SampleCancelled, strings.TrimSpace(reason)
	if err := s.store.UpdateSample(ctx, smp); err != nil {
		return err
	}
	s.AuditAction(user, "sample-cancel", id, "cancelled", reason)
	return nil
}

// EndSampleRoute ends a GC sample's route once the GC has its sample: the
// bank goes back to sampling and the sample keeps waiting for the GC's
// result. (The GC injects once per route; until the route ends the bank
// is held off its cycle, up to the PLC's route timeout.)
func (s *Service) EndSampleRoute(ctx context.Context, user *historian.User, id string) error {
	smp, err := s.store.Sample(ctx, id)
	if err != nil {
		return err
	}
	if smp.Kind != historian.SampleGC || (smp.State != historian.SampleAnalysing && smp.State != historian.SampleResulted) {
		return fmt.Errorf("%w: %s isn't a GC sample on its route", ErrSample, id)
	}
	if !s.routeHolds(smp) {
		return fmt.Errorf("%w: the GC route for %s has already ended", ErrSample, smp.PointID)
	}
	res, err := s.Operate(ctx, user, OperatorCommand{Code: "EndRoute", Bank: smp.BankID})
	if err != nil {
		return err
	}
	if !res.Accepted {
		return fmt.Errorf("%w: the PLC refused: %s", ErrSample, res.Message)
	}
	s.AuditAction(user, "sample-end-route", id, "GC route ended", "")
	return nil
}

// LabEntry is a result to record against a sample.
type LabEntry struct {
	SampleID   string             `json:"sample_id"`
	Source     string             `json:"source"` // lab (default), gc_direct
	LabID      string             `json:"lab_id"`
	AnalysedAt time.Time          `json:"analysed_at"`
	Gases      map[string]float64 `json:"gases"`
	Note       string             `json:"note"`
	ImportFile string             `json:"-"`
}

// AddLabResult records a lab (or GC) analysis against a sample ID. Values
// are checked (known gases, plausible ranges); a sum far from 100 % is a
// warning on the result, not a refusal: the lab's sheet is the record.
func (s *Service) AddLabResult(ctx context.Context, user *historian.User, e LabEntry) (*ResultView, error) {
	smp, err := s.store.Sample(ctx, strings.TrimSpace(e.SampleID))
	if err != nil {
		return nil, fmt.Errorf("%w: no sample %q", ErrSample, e.SampleID)
	}
	switch smp.State {
	case historian.SampleCancelled:
		return nil, fmt.Errorf("%w: %s was cancelled", ErrSample, smp.ID)
	case historian.SampleRouting:
		return nil, fmt.Errorf("%w: %s hasn't been filled yet", ErrSample, smp.ID)
	}
	if e.Source == "" {
		e.Source = historian.SourceLab
	}
	if e.Source != historian.SourceLab && e.Source != historian.SourceGC {
		return nil, fmt.Errorf("%w: source is lab or gc_direct", ErrSample)
	}
	if len(e.Gases) == 0 {
		return nil, fmt.Errorf("%w: no gases in the result", ErrSample)
	}
	for k, v := range e.Gases {
		lim := 100.0
		if strings.HasSuffix(k, "_ppm") {
			lim = 1e6
		}
		switch {
		case !slices.Contains(LabKeys, k):
			return nil, fmt.Errorf("%w: unknown gas %q (use %s)", ErrSample, k, strings.Join(LabKeys, ", "))
		case math.IsNaN(v) || v < 0 || v > lim:
			return nil, fmt.Errorf("%w: %s = %g is outside 0–%g", ErrSample, k, v, lim)
		}
	}
	if e.AnalysedAt.IsZero() {
		return nil, fmt.Errorf("%w: when was it analysed?", ErrSample)
	}
	if smp.FilledAt != nil && e.AnalysedAt.Before(smp.FilledAt.Add(-time.Hour)) {
		return nil, fmt.Errorf("%w: analysed %s, before the sample was taken (%s)", ErrSample, e.AnalysedAt.Format(time.RFC3339), smp.FilledAt.Format(time.RFC3339))
	}
	r := &historian.LabResult{SampleID: smp.ID, Source: e.Source, LabID: strings.TrimSpace(e.LabID), AnalysedAt: e.AnalysedAt.UTC(), Gases: e.Gases,
		EnteredBy: user.Username, EnteredAt: s.o.Now().UTC(), ImportFile: e.ImportFile, Note: strings.TrimSpace(e.Note)}
	if err := s.store.AddLabResult(ctx, r); err != nil {
		return nil, err
	}
	smp.State = historian.SampleResulted
	if err := s.store.UpdateSample(ctx, smp); err != nil {
		return nil, err
	}
	s.AuditAction(user, "lab-result", smp.ID, fmt.Sprintf("%s result recorded", e.Source), r.LabID)
	v := resultView(smp, *r)
	msg := fmt.Sprintf("%s result for %s (%s): %s", e.Source, smp.ID, smp.PointID, v.Indicators.Explosive.Label)
	if v.Flagged {
		msg += "; differs from the analysers at fill"
	}
	s.appEvent(ctx, "sample", historian.SeverityInfo, msg, nil)
	return &v, nil
}

// ResultView is a result with what it means.
type ResultView struct {
	historian.LabResult
	PointID    string             `json:"point_id"`
	FilledAt   *time.Time         `json:"filled_at,omitempty"`
	Indicators calc.LabIndicators `json:"indicators"`
	Sum        float64            `json:"sum_pct"`
	SumOK      bool               `json:"sum_ok"`
	SumNote    string             `json:"sum_note,omitempty"`
	CrossCheck []calc.CrossCheck  `json:"cross_check"`
	Flagged    bool               `json:"cross_check_flagged"`
}

func labGases(m map[string]float64) calc.LabGases {
	g := calc.NaNLab()
	set := map[string]*float64{"h2_pct": &g.H2Pct, "co_ppm": &g.COPpm, "co2_pct": &g.CO2Pct, "ch4_pct": &g.CH4Pct, "o2_pct": &g.O2Pct,
		"n2_pct": &g.N2Pct, "c2h4_ppm": &g.C2H4Ppm, "c2h6_ppm": &g.C2H6Ppm, "ar_pct": &g.ArPct}
	for k, v := range m {
		if p := set[k]; p != nil {
			*p = v
		}
	}
	return g
}

func resultView(smp *historian.Sample, r historian.LabResult) ResultView {
	g := labGases(r.Gases)
	v := ResultView{LabResult: r, PointID: smp.PointID, FilledAt: smp.FilledAt, Indicators: calc.LabIndicatorsOf(g), CrossCheck: []calc.CrossCheck{}}
	v.Sum, v.SumOK, v.SumNote = g.Sum()
	var at historian.PointValue
	if len(smp.AtFill) > 0 && json.Unmarshal(smp.AtFill, &at) == nil {
		an := func(k string) float64 {
			if gv, ok := at.Gases[k]; ok {
				return float64(gv.Value)
			}
			return math.NaN()
		}
		v.CrossCheck = calc.LabCrossCheck(g, an(historian.GasCO), an(historian.GasCO2), an(historian.GasCH4), an(historian.GasO2))
		for _, c := range v.CrossCheck {
			v.Flagged = v.Flagged || c.Flagged
		}
	}
	return v
}

// SampleDetail is a sample and its results.
type SampleDetail struct {
	historian.Sample
	PointName  string       `json:"point_name"`
	RouteHolds bool         `json:"route_holds"` // the PLC is still on this sample's route
	Results    []ResultView `json:"results"`
}

// SampleDetail returns a sample with its results and their meaning.
func (s *Service) SampleDetail(ctx context.Context, id string) (*SampleDetail, error) {
	smp, err := s.store.Sample(ctx, id)
	if err != nil {
		return nil, err
	}
	d := &SampleDetail{Sample: *smp, Results: []ResultView{}}
	if p := s.conf().Point(smp.PointID); p != nil {
		d.PointName = p.Name
	}
	// A GC route outlasts its result until someone ends it (or the timeout).
	open := smp.State == historian.SampleRouting || smp.State == historian.SampleAnalysing || (smp.Kind == historian.SampleGC && smp.State == historian.SampleResulted)
	d.RouteHolds = open && s.routeHolds(smp)
	rs, err := s.store.LabResults(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, r := range rs {
		d.Results = append(d.Results, resultView(smp, r))
	}
	return d, nil
}

// PointLab returns a point's lab and GC results, newest first, with their
// meaning (for the point drawer, trends and the combined-combustibles diagram).
func (s *Service) PointLab(ctx context.Context, pointID string) ([]ResultView, error) {
	rs, err := s.store.PointLabResults(ctx, pointID, 100)
	if err != nil {
		return nil, err
	}
	out := []ResultView{}
	cache := map[string]*historian.Sample{}
	for _, r := range rs {
		smp := cache[r.SampleID]
		if smp == nil {
			if smp, err = s.store.Sample(ctx, r.SampleID); err != nil {
				continue
			}
			cache[r.SampleID] = smp
		}
		out = append(out, resultView(smp, r))
	}
	return out, nil
}

// ImportRow is one row of a lab CSV import.
type ImportRow struct {
	Row      int    `json:"row"`
	SampleID string `json:"sample_id"`
	OK       bool   `json:"ok"`
	Error    string `json:"error,omitempty"`
	Warning  string `json:"warning,omitempty"`
}

// ImportLabCSV imports lab results from a CSV with a header row:
// sample_id, lab_id, analysed_at (RFC 3339 or "2006-01-02 15:04", local to
// the given zone), then any of the gas columns (LabKeys, with units in the
// names). Empty cells are "not reported". Each row is checked and recorded
// on its own; the result says which rows failed and why.
func (s *Service) ImportLabCSV(ctx context.Context, user *historian.User, file string, data []byte, zone *time.Location) ([]ImportRow, error) {
	r := csv.NewReader(bytes.NewReader(data))
	r.TrimLeadingSpace = true
	r.FieldsPerRecord = -1
	head, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("%w: CSV: %v", ErrSample, err)
	}
	col := map[string]int{}
	for i, h := range head {
		col[strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\uFEFF")))] = i
	}
	for _, need := range []string{"sample_id", "analysed_at"} {
		if _, ok := col[need]; !ok {
			return nil, fmt.Errorf("%w: CSV needs a %s column (columns: sample_id, lab_id, analysed_at, %s)", ErrSample, need, strings.Join(LabKeys, ", "))
		}
	}
	for h := range col {
		if h != "sample_id" && h != "lab_id" && h != "analysed_at" && h != "note" && !slices.Contains(LabKeys, h) {
			return nil, fmt.Errorf("%w: unknown column %q", ErrSample, h)
		}
	}
	if zone == nil {
		zone = time.UTC
	}
	var out []ImportRow
	for row := 2; ; row++ {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			out = append(out, ImportRow{Row: row, Error: err.Error()})
			continue
		}
		cell := func(name string) string {
			if i, ok := col[name]; ok && i < len(rec) {
				return strings.TrimSpace(rec[i])
			}
			return ""
		}
		ir := ImportRow{Row: row, SampleID: cell("sample_id")}
		e := LabEntry{SampleID: ir.SampleID, LabID: cell("lab_id"), Note: cell("note"), Gases: map[string]float64{}, ImportFile: file}
		at := cell("analysed_at")
		if t, err := time.Parse(time.RFC3339, at); err == nil {
			e.AnalysedAt = t
		} else if t, err := time.ParseInLocation("2006-01-02 15:04", at, zone); err == nil {
			e.AnalysedAt = t
		} else {
			ir.Error = fmt.Sprintf("analysed_at %q: use 2026-12-02T14:30:00+10:00 or 2026-12-02 14:30", at)
			out = append(out, ir)
			continue
		}
		for _, k := range LabKeys {
			if c := cell(k); c != "" {
				v, err := strconv.ParseFloat(c, 64)
				if err != nil {
					ir.Error = fmt.Sprintf("%s %q is not a number", k, c)
					break
				}
				e.Gases[k] = v
			}
		}
		if ir.Error == "" {
			if v, err := s.AddLabResult(ctx, user, e); err != nil {
				ir.Error = strings.TrimPrefix(err.Error(), "sample: ")
			} else {
				ir.OK = true
				if !v.SumOK {
					ir.Warning = v.SumNote
				}
				if v.Flagged {
					ir.Warning = strings.TrimSpace(ir.Warning + " Differs from the analysers at fill.")
				}
			}
		}
		out = append(out, ir)
	}
	s.AuditAction(user, "lab-import", file, fmt.Sprintf("%d row(s)", len(out)), "")
	return out, nil
}
