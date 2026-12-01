package calc

import "testing"

// Coward cases. Expected zones are worked from the geometry of the VERIFY
// triangle (LEL 5 %, UEL 15 %, nose 6 % CH4 / 12 % O2), not domain-team
// reference data.
// VERIFY: replace or extend with domain-team reference mixtures.
func TestCoward(t *testing.T) {
	tests := []struct {
		name    string
		ch4, o2 float64
		want    CowardZone
	}{
		{"fresh air", 0, 20.95, ZoneFuelLean},
		{"return air 0.5 % CH4", 0.5, 20.8, ZoneFuelLean},
		{"9 % CH4 in air", 9, AirLineO2(9), ZoneExplosive},
		{"LEL exactly", 5, AirLineO2(5), ZoneExplosive},
		{"nose exactly", 6, 12, ZoneExplosive},
		{"inside, below air line", 8, 15, ZoneExplosive},
		{"goaf 35 % CH4 5 % O2", 35, 5, ZoneFuelRich},
		{"sealed 60 % CH4 1 % O2", 60, 1, ZoneFuelRich},
		{"inertised 10 % CH4 2 % O2", 10, 2, ZoneInert},
		{"below nose, low CH4", 3, 10, ZoneInert},
		{"low O2, lean: CH4 addition can't reach", 2, 11.5, ZoneInert},
		{"lean with O2 above nose", 2, 16, ZoneFuelLean},
		{"just above UEL on air line", 16, AirLineO2(16), ZoneFuelRich},
		{"missing O2", 5, nan(), ZoneUnknown},
		// Analyser noise around fresh air must not flip the zone.
		{"fresh air, O2 reads high", 0.01, 21.0, ZoneFuelLean},
		{"fresh air, CH4 reads negative", -0.01, 20.96, ZoneFuelLean},
		{"fresh air, O2 just under the line", 0, 20.9, ZoneFuelLean},
	}
	for _, tc := range tests {
		if got := Coward(tc.ch4, tc.o2); got != tc.want {
			t.Errorf("%s (CH4 %g, O2 %g): %v, want %v", tc.name, tc.ch4, tc.o2, got, tc.want)
		}
	}
}

func nan() float64 { var z float64; return z / z }

func TestCowardTriangleOnAirLine(t *testing.T) {
	tri := CowardTriangle()
	if tri[0].O2 != AirLineO2(5) || tri[1].O2 != AirLineO2(15) || tri[2] != (Pt{6, 12}) {
		t.Errorf("triangle %+v", tri)
	}
}

func TestSelectRange(t *testing.T) {
	co := RangeSwitch{ToHigh: 900, ToLow: 800}
	pair := func(lo, hi float64) RangePair {
		return RangePair{Low: lo, High: hi, LowOK: true, HighOK: true, LowMax: 1000, HighMax: 10000}
	}
	tests := []struct {
		name string
		prev string
		in   RangePair
		sw   RangeSwitch
		want Selection
	}{
		{"no history, low value", "", pair(50, 55), co, Selection{Value: 50, Source: SrcLow, OK: true}},
		{"no history, high value", "", pair(1000, 2500), co, Selection{Value: 2500, Source: SrcHigh, OK: true, OverRange: false}},
		{"low stays below switch-up", SrcLow, pair(880, 885), co, Selection{Value: 880, Source: SrcLow, OK: true}},
		{"low reaches switch-up", SrcLow, pair(905, 910), co, Selection{Value: 910, Source: SrcHigh, OK: true}},
		{"high holds in hysteresis band", SrcHigh, pair(850, 850), co, Selection{Value: 850, Source: SrcHigh, OK: true}},
		{"high falls below switch-down", SrcHigh, pair(790, 795), co, Selection{Value: 790, Source: SrcLow, OK: true}},
		{"fixed choice", SrcHigh, pair(20.9, 20.95), RangeSwitch{Fixed: SrcLow}, Selection{Value: 20.9, Source: SrcLow, OK: true}},
		{"high range faulted: degraded low", "", RangePair{Low: 40, LowOK: true, LowMax: 1000, HighMax: 10000}, co,
			Selection{Value: 40, Source: SrcLow, OK: true, Degraded: true}},
		{"low faulted: degraded high", SrcLow, RangePair{High: 12, HighOK: true, LowMax: 1000, HighMax: 10000}, co,
			Selection{Value: 12, Source: SrcHigh, OK: true, Degraded: true}},
		{"only low, clamped: over range", "", RangePair{Low: 1000, LowOK: true, LowMax: 1000, HighMax: 10000}, co,
			Selection{Value: 1000, Source: SrcLow, OK: true, Degraded: true, OverRange: true}},
		{"neither", SrcLow, RangePair{}, co, Selection{}},
		{"overlap disagreement", SrcLow, pair(100, 160), co, Selection{Value: 100, Source: SrcLow, OK: true, CrossCheckFail: true}},
		{"no cross-check when low is clamped", "", pair(1000, 3000), co, Selection{Value: 3000, Source: SrcHigh, OK: true}},
	}
	for _, tc := range tests {
		if got := SelectRange(tc.prev, tc.in, tc.sw, CrossCheckCOPpm); got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestSelectSingle(t *testing.T) {
	if s := SelectSingle(100, true, 100); !s.OverRange || s.Source != SrcSingle {
		t.Errorf("at top: %+v", s)
	}
	if s := SelectSingle(5, false, 100); s.OK {
		t.Errorf("not ok: %+v", s)
	}
}

// Each display region's interior must classify as its own zone.
func TestCowardRegionsMatchClassification(t *testing.T) {
	for zone, poly := range CowardRegions() {
		var c Pt
		for _, p := range poly {
			c.CH4 += p.CH4 / float64(len(poly))
			c.O2 += p.O2 / float64(len(poly))
		}
		if got := Coward(c.CH4, c.O2); got != zone {
			t.Errorf("centroid %+v of %s region classifies as %s", c, zone, got)
		}
	}
	// The fuel-rich region's lower corner sits where the air→nose ray meets O2 = 0.
	fr := CowardRegions()[ZoneFuelRich]
	if x := fr[2]; x.O2 != 0 || x.CH4 < 13 || x.CH4 > 15 {
		t.Errorf("fuel-rich corner %+v", x)
	}
}

// Readings on and around the air line (analyser noise either side) must
// classify by CH4 alone: lean below LEL, explosive between, rich above UEL.
func TestCowardAirLineSweep(t *testing.T) {
	for ch4 := -0.05; ch4 <= 30; ch4 += 0.01 {
		for _, noise := range []float64{-0.05, -0.01, -1e-9, 0, 1e-9, 0.01, 0.05, 0.1} {
			if ch4 > CowardLELCH4Pct-0.1 && ch4 < CowardLELCH4Pct+0.1 || ch4 > CowardUELCH4Pct-0.1 && ch4 < CowardUELCH4Pct+0.1 {
				continue // boundaries: below-line noise legitimately moves across
			}
			want := ZoneFuelLean
			switch {
			case ch4 > CowardUELCH4Pct:
				want = ZoneFuelRich
			case ch4 > CowardLELCH4Pct:
				want = ZoneExplosive
			}
			if got := Coward(ch4, AirLineO2(max(ch4, 0))+noise); got != want {
				t.Fatalf("CH4 %.2f, O2 air line %+g: %v, want %v", ch4, noise, got, want)
			}
		}
	}
}
