package eng

import (
	"fmt"
	"time"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/sim"
	"github.com/timallfrey/tbs-sim/internal/sim/scenario"
	"github.com/timallfrey/tbs-sim/internal/watch"
)

// SimReport is what a candidate config did on the bench sim.
type SimReport struct {
	Scenario    string          `json:"scenario"`
	SimTime     string          `json:"sim_time"`
	Pass        bool            `json:"pass"`
	Verdict     string          `json:"verdict"`
	Banks       []SimBank       `json:"banks"`
	Faults      []string        `json:"faults"`
	Notable     []string        `json:"notable"` // scenario events and readings worth a look
	PeakByPoint map[string]Peak `json:"peaks"`
}

// SimBank is one bank's result.
type SimBank struct {
	ID            string `json:"id"`
	State         string `json:"state"`
	Readings      int    `json:"readings"`
	ValidReadings int    `json:"valid_readings"`
	PointsSampled int    `json:"points_sampled"`
	Points        int    `json:"points"`
}

// Peak is the highest CO and CH4 a point read (any analyser).
type Peak struct {
	COPpm  float32 `json:"co_ppm"`
	CH4Pct float32 `json:"ch4_pct"`
}

// SimTest runs a candidate config on the bench sim flat out, from a cold
// start (restart purge first), optionally under a scenario (its config is
// ignored: this config runs instead). It passes when every bank completes
// valid readings on every enabled point and no bank or tube fault appears
// that the scenario didn't script. PLAN.md §16.1.
func SimTest(c *config.Config, sc *scenario.Scenario, d time.Duration) (*SimReport, error) {
	if d <= 0 && sc != nil {
		d = time.Duration(sc.Duration)
	}
	if d <= 0 {
		d = defaultDuration(c)
	}
	var evs []watch.Event
	var scripted []string
	// Without a scenario, start cold: the restart purge is part of the test.
	// A scenario keeps its own start (its events are timed from it).
	s, err := sim.New(sim.Options{Config: c, Scenario: sc, Cold: sc == nil, FakeApp: true,
		Start: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		OnEvent: func(e sim.Event) {
			if e.Kind == sim.KindScenario {
				scripted = append(scripted, e.Msg)
			}
			evs = append(evs, e.Event)
		}})
	if err != nil {
		return nil, err
	}
	if err := s.RunFor(d); err != nil {
		return nil, err
	}
	r := &SimReport{Scenario: "fresh air (no scenario)", SimTime: d.String(), PeakByPoint: map[string]Peak{}}
	if sc != nil {
		r.Scenario = sc.Name
	}
	r.Notable = append(r.Notable, scripted...)
	tags := s.PLC().Snapshot()
	sampled := map[string]map[string]bool{}
	for _, b := range c.Site.Banks {
		sampled[b.ID] = map[string]bool{}
	}
	bank := map[string]*SimBank{}
	for i := range c.Site.Banks {
		b := &c.Site.Banks[i]
		r.Banks = append(r.Banks, SimBank{ID: b.ID, State: contract.BankState(tags.Bank[b.Number-1].State).String(), Points: enabledPoints(c, b)})
	}
	for i := range r.Banks {
		bank[r.Banks[i].ID] = &r.Banks[i]
	}
	for _, e := range evs {
		switch e.Kind {
		case watch.KindReading:
			sb := bank[e.Bank]
			if sb == nil || e.Reading == nil {
				continue
			}
			sb.Readings++
			if e.Reading.Valid {
				sb.ValidReadings++
				sampled[e.Bank][e.Point] = true
				pk := r.PeakByPoint[e.Point]
				for s := range contract.MaxAnalysersPerBank {
					if e.Reading.AnalyserOK[s] {
						pk.COPpm = max(pk.COPpm, e.Reading.Avg[s].COPpm)
						pk.CH4Pct = max(pk.CH4Pct, e.Reading.Avg[s].CH4Pct)
					}
				}
				r.PeakByPoint[e.Point] = pk
			}
		case watch.KindBankFault, watch.KindTubeFault:
			if e.Level > 0 { // raised, not cleared
				r.Faults = append(r.Faults, fmt.Sprintf("%s %s", e.Time.Sub(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)).Round(time.Second), e.Msg))
			}
		}
	}
	missing := []string{}
	for i := range r.Banks {
		sb := &r.Banks[i]
		sb.PointsSampled = len(sampled[sb.ID])
		if sb.PointsSampled < sb.Points {
			missing = append(missing, fmt.Sprintf("bank %s sampled %d of %d points", sb.ID, sb.PointsSampled, sb.Points))
		}
	}
	unscripted := len(r.Faults) > 0 && len(scripted) == 0
	switch {
	case len(missing) > 0:
		r.Verdict = "incomplete: " + fmt.Sprint(missing) + "; run longer, or check the timings"
	case unscripted:
		r.Verdict = fmt.Sprintf("%d fault(s) with no scripted cause", len(r.Faults))
	case len(r.Faults) > 0:
		r.Pass, r.Verdict = true, fmt.Sprintf("every bank sampled every point; %d fault(s) during scripted events: check they are the expected ones", len(r.Faults))
	default:
		r.Pass, r.Verdict = true, "every bank sampled every point with no faults"
	}
	return r, nil
}

// defaultDuration is long enough for a cold start's restart purge and
// stabilise, then two full cycles of the largest bank.
func defaultDuration(c *config.Config) time.Duration {
	prm, err := c.Params()
	if err != nil {
		return 6 * time.Hour
	}
	var d time.Duration
	for _, b := range c.Site.Banks {
		bp := prm.Bank[b.Number-1]
		dwell := time.Duration(bp.FlushS+bp.StabiliseS+bp.ReadWindowS) * time.Second
		cycle := time.Duration(len(c.BankPoints(&b))) * dwell
		d = max(d, time.Duration(bp.RestartPurgeS+bp.RestartStabiliseS)*time.Second+2*cycle)
	}
	return d.Round(time.Minute) + 10*time.Minute
}

func enabledPoints(c *config.Config, b *config.Bank) int {
	n := 0
	for _, p := range c.BankPoints(b) {
		if p.IsEnabled() {
			n++
		}
	}
	return n
}
