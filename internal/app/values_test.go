package app

import (
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/timallfrey/tbs-sim/internal/calc"
	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/historian"
)

func loadCfg(t *testing.T, name string) *config.Config {
	t.Helper()
	cfg, err := config.Load(filepath.Join("..", "..", "configs", name+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// reading with both analysers OK: lo and hi gas values.
func reading(lo, hi contract.Gases) *contract.Reading {
	return &contract.Reading{Valid: true, Seq: 1, AnalyserOK: [2]bool{true, true}, Avg: [2]contract.Gases{lo, hi}}
}

func TestPointValueRangeSelection(t *testing.T) {
	cfg := loadCfg(t, "2x20") // bank A: A-LO slot 1, A-HI slot 2; CH4 switch 4.5 up / 4.0 down
	bank, p1, p2 := cfg.Bank("A"), cfg.Point("P01"), cfg.Point("P02")
	rs := rangeState{}
	at := time.Unix(0, 0)
	pv := func(pt *config.Point, r *contract.Reading) historian.PointValue {
		return pointValue(bank, pt, r, at, nil, rs)
	}

	// P01 climbs through the CH4 switch-up point; P02 stays low in between.
	v := pv(p1, reading(contract.Gases{CH4Pct: 4.2, O2Pct: 20}, contract.Gases{CH4Pct: 4.3, O2Pct: 20}))
	if g := v.Gases[historian.GasCH4]; g.Source != calc.SrcLow || g.Analyser != "A-LO" || g.Value != 4.2 {
		t.Fatalf("P01 at 4.2 %%: %+v", g)
	}
	v = pv(p1, reading(contract.Gases{CH4Pct: 4.6, O2Pct: 20}, contract.Gases{CH4Pct: 4.7, O2Pct: 20}))
	if g := v.Gases[historian.GasCH4]; g.Source != calc.SrcHigh || g.Value != 4.7 {
		t.Fatalf("P01 at 4.6 %%: %+v, want switch to high", g)
	}
	pv(p2, reading(contract.Gases{CH4Pct: 0.3}, contract.Gases{CH4Pct: 0.3}))
	// Back in the hysteresis band: P01 stays on high (its own history).
	v = pv(p1, reading(contract.Gases{CH4Pct: 4.2, O2Pct: 20}, contract.Gases{CH4Pct: 4.25, O2Pct: 20}))
	if g := v.Gases[historian.GasCH4]; g.Source != calc.SrcHigh {
		t.Errorf("P01 in band: %+v, want high (hysteresis)", g)
	}
	// O2 is a fixed choice (use: low).
	if g := v.Gases[historian.GasO2]; g.Source != calc.SrcLow || g.Analyser != "A-LO" {
		t.Errorf("O2: %+v", g)
	}
	if v.CowardZone != string(calc.Coward(4.25, 20)) {
		t.Errorf("zone %s", v.CowardZone)
	}

	// Low analyser out: degraded, high range only.
	r := reading(contract.Gases{}, contract.Gases{COPpm: 12, CH4Pct: 0.4, O2Pct: 20.5})
	r.AnalyserOK[0] = false
	v = pv(p2, r)
	if g := v.Gases[historian.GasCO]; !g.Degraded || g.Analyser != "A-HI" || g.Value != 12 {
		t.Errorf("degraded CO: %+v", g)
	}

	// Invalid reading: values kept (flagged invalid), no zone.
	r = reading(contract.Gases{CH4Pct: 9, O2Pct: 19}, contract.Gases{CH4Pct: 9, O2Pct: 19})
	r.Valid = false
	if v = pv(p2, r); v.Valid || v.CowardZone != string(calc.ZoneUnknown) {
		t.Errorf("invalid reading: valid %v zone %s", v.Valid, v.CowardZone)
	}

	// Neither analyser: no gases at all.
	r = reading(contract.Gases{}, contract.Gases{})
	r.AnalyserOK = [2]bool{}
	if v = pv(p2, r); len(v.Gases) != 0 {
		t.Errorf("no analysers but gases %+v", v.Gases)
	}
}

func TestPointValueSingleAnalyser(t *testing.T) {
	cfg := loadCfg(t, "4x10") // bank C: one analyser, CH4 0–100 %
	r := &contract.Reading{Valid: true, AnalyserOK: [2]bool{true}, Avg: [2]contract.Gases{{CH4Pct: 100, O2Pct: 0.5}}}
	v := pointValue(cfg.Bank("C"), cfg.Point("P21"), r, time.Unix(0, 0), nil, rangeState{})
	g := v.Gases[historian.GasCH4]
	if g.Source != calc.SrcSingle || g.Analyser != "C-1" || !g.OverRange {
		t.Errorf("single CH4 at top: %+v", g)
	}
}

func TestRevisitEstimates(t *testing.T) {
	cfg := loadCfg(t, "2x20")
	p, err := cfg.Params()
	if err != nil {
		t.Fatal(err)
	}
	est := revisitEstimates(cfg, p)
	// Bank A: 20 points, P05 priority 4, dwell 90 s. S = 19 / (1 − 1/4) = 25.33 slots.
	if got, want := est["P01"], 19.0/0.75*90; math.Abs(got-want) > 1e-6 {
		t.Errorf("P01 revisit %v, want %v", got, want)
	}
	if est["P05"] != 4*90 {
		t.Errorf("P05 revisit %v, want 360", est["P05"])
	}
	if _, ok := est["P40"]; ok {
		t.Error("disabled P40 has a revisit estimate")
	}
}
