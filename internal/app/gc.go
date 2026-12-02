package app

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/timallfrey/tbs-sim/internal/gcclient"
	"github.com/timallfrey/tbs-sim/internal/historian"
)

// The direct-sampling GC (PLAN.md §9, M6). An operator requests a GC
// sample: the PLC routes the point's tube to the bank's GC tap and the
// sample is recorded as analysing from that moment. The GC reports its
// analyses on its own interface (not the PLC contract), each saying which
// tap it came through and when it was injected; the app records each one as
// a gc_direct result against the GC sample whose route was on that tap.

// GCSource is the GC's interface (gcclient.Client).
type GCSource interface {
	Fetch(ctx context.Context, after int64) (*gcclient.Batch, error)
}

// gcUser records GC results: the instrument, not a person.
var gcUser = &historian.User{Username: "gc"}

// gcLoop collects the GC's analyses. A GC restart (new boot) starts the
// numbering again; results already recorded are recognised by their GC
// ID, so collecting from the start after a server restart is harmless.
func (s *Service) gcLoop(ctx context.Context) {
	every := s.o.GCPoll
	if every <= 0 {
		every = 5 * time.Second
	}
	var boot string
	var after int64
	reachable := true
	first := true
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		b, err := s.o.GC.Fetch(ctx, after)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			if reachable {
				s.appEvent(ctx, "gc", historian.SeverityWarning, fmt.Sprintf("GC not reachable: %v", err), nil)
			}
			reachable = false
		default:
			if !reachable {
				s.appEvent(ctx, "gc", historian.SeverityInfo, "GC reachable again", nil)
			}
			reachable = true
			if b.Boot != boot || b.Latest < after {
				boot, after = b.Boot, 0
				if b, err = s.o.GC.Fetch(ctx, 0); err != nil {
					continue
				}
			}
			for _, r := range b.Results {
				s.RecordGC(ctx, r, first)
				after = max(after, r.Seq)
			}
			first = false
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// gcLabID names a GC analysis: its tap and injection time (unique per GC).
func gcLabID(r gcclient.Result) string {
	return fmt.Sprintf("GC-T%d-%s", r.Tap, r.InjectedAt.UTC().Format("20060102T150405Z"))
}

// RecordGC records one GC analysis against its sample: the GC sample on
// that tap's bank whose route started most recently before the injection,
// no longer ago than the bank's route timeout. An analysis already
// recorded is skipped. One that matches no waiting sample is reported
// (only logged for the backlog the GC holds when the server starts) and
// not recorded: a value is never attached to a point it can't be traced to.
func (s *Service) RecordGC(ctx context.Context, r gcclient.Result, backlog bool) {
	id := gcLabID(r)
	c := s.conf()
	unmatched := func(why string) {
		msg := fmt.Sprintf("GC analysis %s (tap %d, injected %s) not recorded: %s", id, r.Tap, r.InjectedAt.UTC().Format(time.RFC3339), why)
		if backlog {
			s.log.Info(msg)
			return
		}
		s.appEvent(ctx, "gc", historian.SeverityWarning, msg, nil)
	}
	var bankID string
	var timeout time.Duration
	for _, b := range c.Site.Banks {
		if b.Number == r.Tap {
			bankID = b.ID
			s.mu.Lock()
			timeout = time.Duration(s.tags.ParamActive.Bank[b.Number-1].ManualTimeoutS) * time.Second
			s.mu.Unlock()
		}
	}
	if bankID == "" {
		unmatched("no bank in that slot")
		return
	}
	if timeout <= 0 {
		timeout = time.Hour
	}
	list, err := s.store.SamplesList(ctx, "", "GS-", 200)
	if err != nil {
		s.log.Warn("GC: listing samples", "err", err)
		return
	}
	var smp *historian.Sample
	for i := range list {
		x := &list[i]
		if x.BankID != bankID || x.FilledAt == nil || x.FilledAt.After(r.InjectedAt) || r.InjectedAt.Sub(*x.FilledAt) > timeout {
			continue
		}
		if smp == nil || x.FilledAt.After(*smp.FilledAt) {
			smp = x
		}
	}
	if smp == nil {
		unmatched(fmt.Sprintf("no GC sample of bank %s was routed then", bankID))
		return
	}
	got, err := s.store.LabResults(ctx, smp.ID)
	if err != nil {
		s.log.Warn("GC: reading results", "sample", smp.ID, "err", err)
		return
	}
	if slices.ContainsFunc(got, func(x historian.LabResult) bool { return x.Source == historian.SourceGC && x.LabID == id }) {
		return // already recorded
	}
	if smp.State != historian.SampleAnalysing {
		unmatched(fmt.Sprintf("%s is %s", smp.ID, smp.State))
		return
	}
	note := fmt.Sprintf("GC tap %s, injected %s", bankID, r.InjectedAt.UTC().Format(time.RFC3339))
	if _, err := s.AddLabResult(ctx, gcUser, LabEntry{SampleID: smp.ID, Source: historian.SourceGC, LabID: id, AnalysedAt: r.AnalysedAt, Gases: r.Gases, Note: note}); err != nil {
		unmatched(err.Error())
	}
}
