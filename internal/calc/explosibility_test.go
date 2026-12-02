package calc

import (
	"math"
	"strings"
	"testing"
)

var nanv = math.NaN()

func within(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

// Le Chatelier mixing: pure gases give their own limits; mixtures fall
// between, weighted by 1/L.
func TestMixtureTriangle(t *testing.T) {
	cases := []struct {
		name            string
		ch4, co, h2     float64
		lel, uel, noseX float64
	}{
		{"methane only", 1, 0, 0, CowardLELCH4Pct, CowardUELCH4Pct, CowardNoseCH4Pct},
		{"CO only", 0, 1, 0, LELCOPct, UELCOPct, NoseCOPct},
		{"H2 only", 0, 0, 1, LELH2Pct, UELH2Pct, NoseH2Pct},
		// Half CH4, half H2: 1/(0.5/5 + 0.5/4) = 4.444; 1/(0.5/15 + 0.5/75) = 25
		{"CH4 + H2", 1, 0, 1, 4.444, 25.0, 1 / (0.5/CowardNoseCH4Pct + 0.5/NoseH2Pct)},
		// Scale doesn't matter.
		{"CH4 + H2 scaled", 10, 0, 10, 4.444, 25.0, 1 / (0.5/CowardNoseCH4Pct + 0.5/NoseH2Pct)},
	}
	for _, c := range cases {
		tri := MixtureTriangle(c.ch4, c.co, c.h2)
		if !within(tri[0].CH4, c.lel, 0.01) || !within(tri[1].CH4, c.uel, 0.01) || !within(tri[2].CH4, c.noseX, 0.01) {
			t.Errorf("%s: triangle %v, want LEL %g UEL %g nose %g", c.name, tri, c.lel, c.uel, c.noseX)
		}
		if !within(tri[0].O2, AirLineO2(tri[0].CH4), 1e-9) || !within(tri[1].O2, AirLineO2(tri[1].CH4), 1e-9) {
			t.Errorf("%s: limits not on the air line", c.name)
		}
	}
	// Methane alone is exactly the Coward triangle.
	if tri := MixtureTriangle(3, 0, 0); tri != CowardTriangle() {
		t.Errorf("methane-only triangle %v differs from Coward %v", tri, CowardTriangle())
	}
}

func TestExplosive(t *testing.T) {
	cases := []struct {
		name               string
		ch4, coPpm, h2, o2 float64
		zone               CowardZone
		label              string
	}{
		{"fresh air", 0, 0, 0, 20.95, ZoneFuelLean, "CH4 + CO + H2"},
		{"methane in the triangle", 8, 0, nanv, 18, ZoneExplosive, "H2 not measured"},
		{"matches Coward without H2", 20, 50, nanv, 8, Coward(20.005, 8), "H2 not measured"},
		// 3 % CH4 alone is below its LEL (fuel-lean); with 2 % H2 the mixture
		// (5 % combustibles, LEL ≈ 4.6 %) is explosive.
		{"H2 makes it explosive", 3, 0, 2, 19.9, ZoneExplosive, "CH4 + CO + H2"},
		{"same without H2 measured", 3, 0, nanv, 19.9, ZoneFuelLean, "H2 not measured"},
		{"inert goaf (adding air or fuel never reaches the triangle)", 2, 100, 0.2, 5, ZoneInert, "CH4 + CO + H2"},
		{"rich goaf: adding air passes through the triangle", 30, 100, 1, 3, ZoneFuelRich, "CH4 + CO + H2"},
		{"rich seal", 30, 50, 0.5, 12, ZoneFuelRich, "CH4 + CO + H2"},
		{"no O2 reading", 5, 0, 0, nanv, ZoneUnknown, "not measured"},
		{"CO not measured", 8, nanv, 0, 18, ZoneExplosive, "CO not measured"},
	}
	for _, c := range cases {
		e := Explosive(c.ch4, c.coPpm, c.h2, c.o2)
		if e.Zone != c.zone || !strings.Contains(e.Label, c.label) {
			t.Errorf("%s: %v, want %s with %q", c.name, e, c.zone, c.label)
		}
		if math.IsNaN(c.h2) && e.H2Measured {
			t.Errorf("%s: H2 marked measured", c.name)
		}
	}
	// Never presented as complete without H2 (CLAUDE.md).
	if e := Explosive(1, 10, nanv, 20); e.H2Measured || !strings.Contains(e.Label, "H2 not measured") {
		t.Errorf("without H2: %v", e)
	}
}

func TestLab(t *testing.T) {
	g := LabGases{H2Pct: 0.05, COPpm: 120, CO2Pct: 1.2, CH4Pct: 2.0, O2Pct: 18.5, N2Pct: 77.3, C2H4Ppm: 3, C2H6Ppm: 6, ArPct: 0.93}
	if s, ok, _ := g.Sum(); !ok || !within(s, 100, 0.1) {
		t.Errorf("sum %g %v", s, ok)
	}
	bad := g
	bad.N2Pct = 70
	if _, ok, note := bad.Sum(); ok || !strings.Contains(note, "add up to") {
		t.Errorf("bad sum accepted: %s", note)
	}
	r := LabIndicatorsOf(g)
	// O2 deficiency = (20.95/79.01) × (77.3 + 0.93) − 18.5 = 2.243; Graham = 100 × 0.012 / 2.243 = 0.535
	if !r.Graham.Valid || !within(r.Graham.Value, 0.535, 0.005) || strings.Contains(r.Graham.Note, "by difference") {
		t.Errorf("Graham %+v", r.Graham)
	}
	if r.C2H4.Value != 1 || !within(r.C2H4C2H6.Value, 0.5, 1e-9) || !within(r.H2CO.Value, 0.05/0.012, 1e-9) {
		t.Errorf("lab indicators %+v %+v %+v", r.C2H4, r.C2H4C2H6, r.H2CO)
	}
	if !r.Explosive.H2Measured || r.Explosive.Zone == ZoneUnknown {
		t.Errorf("explosibility %v", r.Explosive)
	}
	none := LabIndicatorsOf(NaNLab())
	if none.C2H4.Valid || none.H2CO.Valid || none.Explosive.Zone != ZoneUnknown {
		t.Errorf("empty analysis gave indicators: %+v", none)
	}
}

func TestLabCrossCheck(t *testing.T) {
	g := LabGases{COPpm: 100, CO2Pct: 1.0, CH4Pct: 2.0, O2Pct: 19.0}
	cs := LabCrossCheck(g, 108, 1.02, 2.5, nanv)
	flag := map[string]bool{}
	for _, c := range cs {
		flag[c.Gas] = c.Flagged
	}
	// CO: |108−100| = 8 < max(5, 10) → fine. CO2: 0.02 < 0.1 → fine.
	// CH4: 0.5 > max(0.1, 0.2) → flagged. O2: analyser not available → skipped.
	if len(cs) != 3 || flag["co_ppm"] || flag["co2_pct"] || !flag["ch4_pct"] {
		t.Errorf("cross-check %+v", cs)
	}
}
