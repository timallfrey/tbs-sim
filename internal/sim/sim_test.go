package sim

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/sim/process"
	"github.com/timallfrey/tbs-sim/internal/sim/scenario"
	"github.com/timallfrey/tbs-sim/internal/watch"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// run plays a scenario flat out against a config (the scenario's own if
// configName is "") and returns every event.
func run(t *testing.T, scenarioName, configName string, d time.Duration) []Event {
	t.Helper()
	var sc *scenario.Scenario // "" = no scenario: fresh air everywhere
	var path string
	if scenarioName != "" {
		var err error
		if sc, err = scenario.Load(filepath.Join("..", "..", "scenarios", scenarioName+".yaml")); err != nil {
			t.Fatal(err)
		}
		path = sc.ConfigPath()
	}
	if configName != "" {
		path = filepath.Join("..", "..", "configs", configName+".yaml")
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	var evs []Event
	s, err := New(Options{Config: cfg, Scenario: sc, Start: t0, FakeApp: true, OnEvent: func(e Event) { evs = append(evs, e) }})
	if err != nil {
		t.Fatal(err)
	}
	if d == 0 {
		d = sc.Duration.D()
	}
	if err := s.RunFor(d); err != nil {
		t.Fatal(err)
	}
	return evs
}

func ofKind(evs []Event, kind string) []Event {
	var out []Event
	for _, e := range evs {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func near(a float32, b, tol float64) bool { return math.Abs(float64(a)-b) <= tol }

// Scenario 1: everything sequences, nothing faults, values arrive intact.
func TestScenarioNormal(t *testing.T) {
	evs := run(t, "normal", "", 0)

	for _, kind := range []string{watch.KindTubeFault, watch.KindBankFault, watch.KindState} {
		if got := ofKind(evs, kind); len(got) > 0 {
			t.Errorf("unexpected %s events: %s …", kind, got[0].Msg)
		}
	}

	sampled := map[string]int{}
	for _, e := range ofKind(evs, watch.KindReading) {
		r := e.Reading
		if !r.Valid || !r.AnalyserOK[0] || !r.AnalyserOK[1] {
			t.Errorf("invalid reading: %s", e.Msg)
		}
		sampled[e.Point]++
		switch e.Point {
		case "P05": // goaf seal: CH4 35 % beyond the low range
			if !near(r.Avg[1].CH4Pct, 35, 0.5) || !near(r.Avg[0].CH4Pct, 5, 0.01) || !near(r.Avg[0].O2Pct, 5, 0.3) {
				t.Errorf("P05 reading off: %s", e.Msg)
			}
		case "P02":
			if !near(r.Avg[0].COPpm, 6, 1.5) || !near(r.Avg[0].CH4Pct, 0.35, 0.05) {
				t.Errorf("P02 reading off: %s", e.Msg)
			}
		}
	}
	for n := 1; n <= 39; n++ {
		id := pointID(n)
		if sampled[id] == 0 {
			t.Errorf("%s never sampled in 2 h", id)
		}
	}
	if sampled["P40"] != 0 {
		t.Error("disabled P40 was sampled")
	}
	// Priority 4 points come round far more often than normal ones.
	if sampled["P05"] < 2*sampled["P04"] || sampled["P31"] < 2*sampled["P33"] {
		t.Errorf("priority points: P05 %d vs P04 %d, P31 %d vs P33 %d", sampled["P05"], sampled["P04"], sampled["P31"], sampled["P33"])
	}
}

func pointID(n int) string { return fmt.Sprintf("P%02d", n) }

// Scenario 4: one latched Blocked fault on P07, its readings invalid,
// nothing else disturbed.
func TestScenarioTubeBlockage(t *testing.T) {
	evs := run(t, "tube-blockage", "", 0)

	tf := ofKind(evs, watch.KindTubeFault)
	if len(tf) != 1 || tf[0].Point != "P07" {
		t.Fatalf("tube fault events %v, want one on P07", tf)
	}
	code := contract.TubeFaultCode(tf[0].Tags.Point[6].TubeFaultCode)
	if code != contract.TubeFaultBlocked || tf[0].Elapsed < 25*time.Minute || tf[0].Elapsed > 28*time.Minute {
		t.Errorf("P07 fault %v at %v, want Blocked within 3 min of 25m", code, tf[0].Elapsed)
	}
	if bf := ofKind(evs, watch.KindBankFault); len(bf) > 0 {
		t.Errorf("knock-on bank faults: %s", bf[0].Msg)
	}

	sawBlockedRead := false
	for _, e := range ofKind(evs, watch.KindReading) {
		after := e.Elapsed > tf[0].Elapsed
		switch {
		case e.Point == "P07" && after:
			sawBlockedRead = true
			if e.Reading.Valid {
				t.Errorf("reading from blocked P07 marked valid: %s", e.Msg)
			}
		case !e.Reading.Valid:
			t.Errorf("unexpected invalid reading: %s", e.Msg)
		}
	}
	if !sawBlockedRead {
		t.Error("P07 not sampled after the blockage")
	}
}

// Scenario 6: bank A degrades to its high-range analyser and recovers;
// bank B never notices.
func TestScenarioAnalyserFault(t *testing.T) {
	evs := run(t, "analyser-fault", "", 0)

	var degraded, recovered int
	for _, e := range ofKind(evs, watch.KindReading) {
		r := e.Reading
		if !r.Valid {
			t.Errorf("reading invalid: %s", e.Msg)
		}
		lost := e.Bank == "A" && e.Elapsed > 20*time.Minute+time.Minute && e.Elapsed < 60*time.Minute
		switch {
		case lost:
			degraded++
			if r.AnalyserOK[0] || !r.AnalyserOK[1] {
				t.Errorf("during A-LO loss want high range only: %s", e.Msg)
			}
		case e.Bank == "A" && e.Elapsed > 61*time.Minute:
			recovered++
			fallthrough
		case e.Bank == "B", e.Elapsed < 20*time.Minute:
			if !r.AnalyserOK[0] || !r.AnalyserOK[1] {
				t.Errorf("want both analysers: %s", e.Msg)
			}
		}
	}
	if degraded < 20 || recovered < 10 {
		t.Errorf("degraded %d, recovered %d readings; want a run of each", degraded, recovered)
	}

	bf := ofKind(evs, watch.KindBankFault)
	if len(bf) != 2 || bf[0].Bank != "A" || bf[0].Tags.Bank[0].FaultWord != contract.BankFaultAnalyser ||
		bf[1].Tags.Bank[0].FaultWord != 0 {
		var msgs []string
		for _, e := range bf {
			msgs = append(msgs, e.Bank+": "+e.Msg)
		}
		t.Errorf("bank faults %v, want A Analyser raised then cleared", msgs)
	}
}

// The same scenario runs on every example layout, including single-analyser
// banks (1x10, 4x10 banks C and D). The normal scenario names points up to
// P40, so 1x10 runs on fresh air.
func TestNormalOnEveryLayout(t *testing.T) {
	for _, layout := range []string{"1x10", "1x40", "2x20", "4x10"} {
		t.Run(layout, func(t *testing.T) {
			scen := "normal"
			if layout == "1x10" {
				scen = ""
			}
			evs := run(t, scen, layout, 30*time.Minute)
			readings := ofKind(evs, watch.KindReading)
			banks := map[string]bool{}
			for _, e := range readings {
				banks[e.Bank] = true
				if !e.Reading.Valid {
					t.Errorf("invalid reading: %s", e.Msg)
				}
			}
			want := map[string]int{"1x10": 1, "1x40": 1, "2x20": 2, "4x10": 4}[layout]
			if len(banks) != want {
				t.Errorf("readings from %d banks, want %d", len(banks), want)
			}
			if f := append(ofKind(evs, watch.KindBankFault), ofKind(evs, watch.KindTubeFault)...); len(f) > 0 {
				t.Errorf("unexpected fault: %s", f[0].Msg)
			}
		})
	}
}

// The demo's core (PLAN.md §16.3): a bench started as 2×20 takes a 4×10
// parameter block through the command handshake, re-plumbs, and all four
// banks sample their own tubes with no faults. No code or restart needed.
func TestTopologyChangeOnBench(t *testing.T) {
	load := func(name string) *config.Config {
		c, err := config.Load(filepath.Join("..", "..", "configs", name+".yaml"))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	two, four := load("2x20"), load("4x10")
	var evs []Event
	s, err := New(Options{Config: two, Start: t0, FakeApp: true, OnEvent: func(e Event) { evs = append(evs, e) }})
	if err != nil {
		t.Fatal(err)
	}
	// Methane at P35 so we can see bank D's analyser get it.
	if err := s.Plant().SetSource("P35", process.NewSource(process.Composition{CH4Pct: 2.5, O2Pct: 20.4, CO2Pct: 0.1})); err != nil {
		t.Fatal(err)
	}
	if err := s.RunFor(10 * time.Minute); err != nil {
		t.Fatal(err)
	}

	prm, err := four.Params()
	if err != nil {
		t.Fatal(err)
	}
	prm.ConfigVersion = 2
	s.PLC().WriteParamStage(*prm)
	s.PLC().WriteCmd(contract.Cmd{Seq: 1, Code: int32(contract.CmdWriteParams)})
	if err := s.Step(); err != nil {
		t.Fatal(err)
	}
	if ack := s.PLC().Snapshot().CmdAck; ack.Seq != 1 || contract.CmdResult(ack.Result) != contract.ResultOK {
		t.Fatalf("WriteParams ack %+v", ack)
	}
	if replumbed := ofKind(evs, KindScenario); len(replumbed) != 1 || !strings.Contains(replumbed[0].Msg, "1×10, 2×10, 3×10, 4×10") {
		t.Fatalf("re-plumb events %v", replumbed)
	}
	evs = nil

	// Restart purge (longest tube) plus a full 10-point cycle.
	if err := s.RunFor(3 * time.Hour); err != nil {
		t.Fatal(err)
	}
	tg := s.PLC().Snapshot()
	for b := range 4 {
		bk := tg.Bank[b]
		if !bk.Enabled || contract.BankState(bk.State) != contract.StateSampling || bk.FaultWord != 0 {
			t.Errorf("bank %d: enabled %v state %v faults %b", b+1, bk.Enabled, contract.BankState(bk.State), bk.FaultWord)
		}
	}
	for n := range 40 {
		if tg.Point[n].TubeFault {
			t.Errorf("point %d tube fault %v", n+1, contract.TubeFaultCode(tg.Point[n].TubeFaultCode))
		}
	}
	if f := append(ofKind(evs, watch.KindBankFault), ofKind(evs, watch.KindTubeFault)...); len(f) > 0 {
		t.Errorf("fault after the change: %s", f[0].Msg)
	}
	var sawP35 bool
	for _, e := range ofKind(evs, watch.KindReading) {
		r := e.Reading
		bank := (r.Point-1)/10 + 1 // 4×10: points 1–10 bank 1, …
		if !r.Valid {
			t.Errorf("invalid reading %s", e.Msg)
		}
		if r.Point == 35 {
			sawP35 = true
			if got := r.Avg[0].CH4Pct; got < 2.2 || got > 2.8 {
				t.Errorf("P35 on bank %d read CH4 %.2f, want ~2.5", bank, got)
			}
		} else if r.Avg[0].CH4Pct > 0.5 {
			t.Errorf("point %d read P35's methane (%.2f): crossed plumbing", r.Point, r.Avg[0].CH4Pct)
		}
	}
	if !sawP35 {
		t.Error("no reading from P35 after the change")
	}
}
