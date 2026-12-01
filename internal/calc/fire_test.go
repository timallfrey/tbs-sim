package calc

import (
	"math"
	"testing"
	"time"
)

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

// Worked by hand from the definitions in constants.go, not domain-team
// reference data.
// VERIFY: replace with domain-team reference cases.
func TestFireIndicators(t *testing.T) {
	// A heating: N2 = 100 − 19.95 − 0.6 − 0 − 0.005 = 79.445;
	// ΔO2 = (20.95/79.01) × 79.445 − 19.95 = 1.1153.
	ind := FireIndicators(Gases{COPpm: 50, CO2Pct: 0.6, CH4Pct: 0, O2Pct: 19.95})
	checks := map[string]float64{"o2_deficiency": 1.1153, "graham": 0.4483, "young": 50.21, "co_co2": 0.8929}
	for k, want := range checks {
		if got := ind[k]; !got.Valid || !near(got.Value, want, 0.005*math.Max(1, want)) {
			t.Errorf("%s = %+v, want %.4f", k, got, want)
		}
	}

	// Fresh air: no deficiency, ratios not valid (not zero, not huge).
	air := FireIndicators(Gases{COPpm: 0, CO2Pct: AirCO2Pct, CH4Pct: 0, O2Pct: AirO2Pct})
	if d := air["o2_deficiency"]; !near(d.Value, 0, 1e-9) {
		t.Errorf("fresh-air deficiency %v", d.Value)
	}
	for _, k := range []string{"graham", "young", "co_co2"} {
		if air[k].Valid {
			t.Errorf("%s valid in fresh air: %+v", k, air[k])
		}
	}

	// Missing CO: no Graham or CO/CO2, Young still computed.
	nan := math.NaN()
	part := FireIndicators(Gases{COPpm: nan, CO2Pct: 0.6, CH4Pct: 0, O2Pct: 19.95})
	if _, ok := part["graham"]; ok {
		t.Error("Graham computed without CO")
	}
	if !part["young"].Valid {
		t.Error("Young missing")
	}
}

func samples(n int, span time.Duration, f func(h float64) (ch4, o2 float64)) []TrendSample {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var out []TrendSample
	for i := range n {
		h := span.Hours() * float64(i) / float64(n-1)
		c, o := f(h)
		out = append(out, TrendSample{T: t0.Add(time.Duration(h * float64(time.Hour))), CH4: c, O2: o})
	}
	return out
}

func TestTrajectory(t *testing.T) {
	// Methane rising 0.5 %/h in air from 1 %: at 2 % after 2 h, LEL (5 %) 6 h later.
	r := Trajectory(samples(9, 2*time.Hour, func(h float64) (float64, float64) { c := 1 + 0.5*h; return c, AirLineO2(c) }), 12*time.Hour)
	if !r.Valid || !r.EntersExplosive || !near(r.ETA.Hours(), 6, 0.1) || !near(r.CH4PerHour, 0.5, 1e-9) {
		t.Errorf("rising methane: %+v", r)
	}

	// A seal with air ingress, moving from (20, 8) toward (9, 16) over 10 h.
	// Entry where 8 + 8u = 12 + (14 − 11u)(5.81/9): u ≈ 0.863, i.e. 8.63 h;
	// after 2 h of samples the ETA is ≈ 6.63 h.
	seal := func(h float64) (float64, float64) { u := h / 10; return 20 - 11*u, 8 + 8*u }
	r = Trajectory(samples(5, 2*time.Hour, seal), 24*time.Hour)
	tri := CowardTriangle()
	edge := (tri[1].O2 - tri[2].O2) / (tri[1].CH4 - tri[2].CH4)
	u := (12 + (20-6)*edge - 8) / (8 + 11*edge)
	if !r.EntersExplosive || !near(r.ETA.Hours(), 10*u-2, 0.15) {
		t.Errorf("seal ingress: %+v, want ETA %.2f h", r, 10*u-2)
	}
	// Same trend, but the horizon is too short to get there.
	if r = Trajectory(samples(5, 2*time.Hour, seal), 4*time.Hour); !r.Valid || r.EntersExplosive {
		t.Errorf("short horizon: %+v", r)
	}

	// Stationary fresh air with noise, and methane falling: no warning.
	noise := []float64{0.02, -0.01, 0.015, -0.02, 0.01, 0, -0.015, 0.02}
	i := 0
	r = Trajectory(samples(8, 3*time.Hour, func(float64) (float64, float64) { i++; return 0.01 + noise[i-1]/10, AirO2Pct + noise[i-1] }), 24*time.Hour)
	if !r.Valid || r.EntersExplosive {
		t.Errorf("fresh air: %+v", r)
	}
	r = Trajectory(samples(6, 2*time.Hour, func(h float64) (float64, float64) { c := 4 - h; return c, AirLineO2(c) }), 24*time.Hour)
	if r.EntersExplosive {
		t.Errorf("methane falling: %+v", r)
	}

	// Already explosive: valid, not "entering".
	r = Trajectory(samples(6, time.Hour, func(float64) (float64, float64) { return 9, 18 }), 24*time.Hour)
	if !r.Valid || r.EntersExplosive {
		t.Errorf("explosive now: %+v", r)
	}

	// Too few samples or too short a span: not judged.
	if r = Trajectory(samples(4, 2*time.Hour, seal), 24*time.Hour); r.Valid {
		t.Error("4 samples judged")
	}
	if r = Trajectory(samples(6, 20*time.Minute, seal), 24*time.Hour); r.Valid {
		t.Error("20 min span judged")
	}
}
