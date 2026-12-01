package process

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/timallfrey/tbs-sim/internal/calc"
	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/sim/simio"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func f(v float64) *float64 { return &v }

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

func TestSourceStepsAndRamps(t *testing.T) {
	s := NewSource(Air)
	s.Set(t0.Add(10*time.Minute), GasValues{CH4Pct: f(2)})
	s.Ramp(t0.Add(20*time.Minute), 10*time.Minute, GasValues{CH4Pct: f(4), COPpm: f(100)})
	tests := []struct {
		at      time.Duration
		ch4, co float64
	}{
		{0, 0, 0},
		{10*time.Minute - time.Second, 0, 0},
		{10 * time.Minute, 2, 0},
		{20 * time.Minute, 2, 0},
		{25 * time.Minute, 3, 50},
		{30 * time.Minute, 4, 100},
		{time.Hour, 4, 100},
	}
	for _, tc := range tests {
		c := s.At(t0.Add(tc.at))
		if !near(c.CH4Pct, tc.ch4, 1e-9) || !near(c.COPpm, tc.co, 1e-9) || c.O2Pct != calc.AirO2Pct {
			t.Errorf("at %v: CH4 %v CO %v O2 %v; want %v %v %v", tc.at, c.CH4Pct, c.COPpm, c.O2Pct, tc.ch4, tc.co, calc.AirO2Pct)
		}
	}
	// A later change overrides the rest of an earlier ramp.
	s.Set(t0.Add(25*time.Minute), GasValues{CH4Pct: f(0.5)})
	if c := s.At(t0.Add(40 * time.Minute)); c.CH4Pct != 0.5 {
		t.Errorf("after override CH4 = %v, want 0.5", c.CH4Pct)
	}
}

// Gas stepped at the sample point arrives at the analyser end one tube
// volume later; with the pump stopped it doesn't arrive at all.
func TestTubeTransitAndStagnation(t *testing.T) {
	src := NewSource(Air)
	src.Set(t0.Add(5*time.Minute), GasValues{CH4Pct: f(3)})
	tb := newTube(0, 1000, 6.35, 2, src, t0)
	transit, _ := calc.TubeTransit(1000, 6.35, 2) // 15.8 min
	arrive := 5*time.Minute + transit

	dt := 100 * time.Millisecond
	now := t0
	run := func(until time.Duration, running bool) {
		for ; now.Before(t0.Add(until)); now = now.Add(dt) {
			tb.step(now, dt, running)
		}
	}
	run(arrive-20*time.Second, true)
	if g := tb.endGas(); g.CH4Pct != 0 {
		t.Fatalf("CH4 %v at end %v before transit completes", g.CH4Pct, now.Sub(t0))
	}
	run(arrive+20*time.Second, true)
	if g := tb.endGas(); g.CH4Pct != 3 {
		t.Fatalf("CH4 %v at end %v after transit, want 3", g.CH4Pct, now.Sub(t0))
	}

	// Second tube: pump stops before the slug arrives; it must not arrive
	// until flow resumes, then arrive after the remaining transit.
	tb = newTube(0, 1000, 6.35, 2, src, t0)
	now = t0
	run(10*time.Minute, true)
	run(60*time.Minute, false)
	if g := tb.endGas(); g.CH4Pct != 0 {
		t.Fatalf("stagnant tube delivered CH4 %v", g.CH4Pct)
	}
	run(60*time.Minute+arrive-10*time.Minute-time.Minute, true)
	if g := tb.endGas(); g.CH4Pct != 0 {
		t.Errorf("CH4 arrived early after restart: %v", g.CH4Pct)
	}
	run(60*time.Minute+arrive-10*time.Minute+time.Minute, true)
	if g := tb.endGas(); g.CH4Pct != 3 {
		t.Errorf("CH4 %v after restart + remaining transit, want 3", g.CH4Pct)
	}
	if len(tb.hist)-tb.head > 3000 {
		t.Errorf("history not pruned: %d points", len(tb.hist)-tb.head)
	}
}

func TestTubeLeakDilutes(t *testing.T) {
	src := NewSource(Composition{CH4Pct: 10, O2Pct: 10})
	tb := newTube(0, 100, 6.35, 2, src, t0)
	tb.cond, tb.leakFrac = TubeLeak, 0.5
	g := tb.endGas()
	if !near(g.CH4Pct, 5, 1e-9) || !near(g.O2Pct, (10+calc.AirO2Pct)/2, 1e-9) {
		t.Errorf("leak gas %+v, want CH4 5, O2 %.3f", g, (10+calc.AirO2Pct)/2)
	}
	if fl, vac := tb.target(true); fl <= tb.nominalFlow || vac != leakVacKPa {
		t.Errorf("leak target flow %v vac %v", fl, vac)
	}
}

func TestAnalyserClampBootAndFaults(t *testing.T) {
	a := &analyser{
		cfg: config.Analyser{Gases: map[config.Gas]config.GasRange{
			config.CH4: {Min: 0, Max: 5, Unit: config.Percent},
			config.O2:  {Min: 0, Max: 25, Unit: config.Percent},
		}},
		cond: AnalyserNormal,
		cell: Air,
	}
	rng := rand.New(rand.NewPCG(1, 2))
	var out simio.AnalyserIn
	dt := 100 * time.Millisecond
	gas := Composition{CH4Pct: 40, O2Pct: 12}

	a.step(t0, dt, true, gas, rng, &out) // power-up: booting
	if out.CommsOK {
		t.Error("comms during boot")
	}
	now := t0
	for i := 0; i < 1200; i++ { // 2 min: boot done, cell settled
		now = now.Add(dt)
		a.step(now, dt, true, gas, rng, &out)
	}
	if !out.CommsOK || out.Values.CH4Pct != 5 || out.StatusWord&contract.AnalyserStatusOutOfRange == 0 {
		t.Errorf("over-range: %+v, want CH4 clamped to 5 with OutOfRange", out)
	}
	if !near(float64(out.Values.O2Pct), 12, 0.3) {
		t.Errorf("O2 %v, want ≈ 12", out.Values.O2Pct)
	}
	if out.Values.COPpm != 0 {
		t.Error("unmeasured gas should read 0")
	}

	a.cond = AnalyserCommsLoss
	a.step(now, dt, true, gas, rng, &out)
	if out.CommsOK {
		t.Error("comms_loss should drop comms")
	}
	a.cond = AnalyserFault
	a.step(now, dt, true, gas, rng, &out)
	if !out.CommsOK || out.StatusWord&contract.AnalyserStatusFault == 0 {
		t.Error("fault should set the status fault bit")
	}
	a.step(now, dt, false, gas, rng, &out)
	if out.CommsOK {
		t.Error("unpowered analyser has comms")
	}
}
