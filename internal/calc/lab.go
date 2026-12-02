package calc

import (
	"fmt"
	"math"
)

// LabGases is a lab (bag) or direct-GC analysis (PLAN.md §9). Units are in
// the names; NaN = not reported.
type LabGases struct {
	H2Pct   float64 `json:"h2_pct"`
	COPpm   float64 `json:"co_ppm"`
	CO2Pct  float64 `json:"co2_pct"`
	CH4Pct  float64 `json:"ch4_pct"`
	O2Pct   float64 `json:"o2_pct"`
	N2Pct   float64 `json:"n2_pct"`
	C2H4Ppm float64 `json:"c2h4_ppm"`
	C2H6Ppm float64 `json:"c2h6_ppm"`
	ArPct   float64 `json:"ar_pct"`
}

// NaNLab is an analysis with nothing reported, to fill in.
func NaNLab() LabGases {
	n := math.NaN()
	return LabGases{n, n, n, n, n, n, n, n, n}
}

// Sum is the total of the reported gases in %, and whether it's within
// LabSumTolerancePct of 100 (all the main gases must be reported for the
// check to mean anything: O2, N2, CO2, CH4).
func (g LabGases) Sum() (float64, bool, string) {
	if missing(g.O2Pct, g.N2Pct, g.CO2Pct, g.CH4Pct) {
		return 0, true, "not all of O2, N2, CO2 and CH4 reported: sum not checked"
	}
	s := 0.0
	for _, v := range []float64{g.H2Pct, g.COPpm / 1e4, g.CO2Pct, g.CH4Pct, g.O2Pct, g.N2Pct, g.C2H4Ppm / 1e4, g.C2H6Ppm / 1e4, g.ArPct} {
		if !math.IsNaN(v) {
			s += v
		}
	}
	if math.Abs(s-100) > LabSumTolerancePct {
		return s, false, fmt.Sprintf("gases add up to %.2f %%, not 100 %% (±%g): check for a missing gas or a typing error", s, LabSumTolerancePct)
	}
	return s, true, ""
}

// LabIndicators are the fire indicators from a lab or GC analysis.
type LabIndicators struct {
	Graham    Indicator     `json:"graham"`
	Young     Indicator     `json:"young"`
	COCO2     Indicator     `json:"co_co2"`
	C2H4      Indicator     `json:"c2h4_present"` // Value 1 = present
	C2H4C2H6  Indicator     `json:"c2h4_c2h6"`
	H2CO      Indicator     `json:"h2_co"`
	Explosive Explosibility `json:"explosibility"`
	Notes     []string      `json:"notes,omitempty"`
}

// LabIndicatorsOf computes the indicators from a lab analysis. With N2
// measured, the O2 deficiency uses it (plus argon if reported, matching
// AirN2Pct which includes argon) instead of N2 by difference.
func LabIndicatorsOf(g LabGases) LabIndicators {
	var r LabIndicators
	field := Gases{COPpm: g.COPpm, CO2Pct: g.CO2Pct, CH4Pct: g.CH4Pct, O2Pct: g.O2Pct}
	if !missing(g.N2Pct, g.O2Pct) {
		n2 := g.N2Pct
		if !math.IsNaN(g.ArPct) {
			n2 += g.ArPct
		} else {
			r.Notes = append(r.Notes, "argon not reported: N2 taken as N2 + Ar")
		}
		d := (AirO2Pct/AirN2Pct)*n2 - g.O2Pct
		measured := func(ind Indicator) Indicator {
			if ind.Note == n2Note {
				ind.Note = "N2 measured"
			}
			return ind
		}
		if !math.IsNaN(g.COPpm) {
			r.Graham = measured(ratioOverDeficiency(g.COPpm/1e4, d))
		}
		if !math.IsNaN(g.CO2Pct) {
			r.Young = measured(ratioOverDeficiency(g.CO2Pct-AirCO2Pct, d))
		}
	} else {
		if gr, ok := GrahamsRatio(field); ok {
			r.Graham = gr
		}
		if y, ok := YoungsRatio(field); ok {
			r.Young = y
		}
	}
	if c, ok := COCO2Ratio(field); ok {
		r.COCO2 = c
	}
	switch {
	case math.IsNaN(g.C2H4Ppm):
		r.C2H4 = Indicator{Note: "C2H4 not reported"}
	case g.C2H4Ppm >= C2H4PresentPpm:
		r.C2H4 = Indicator{Value: 1, Valid: true, Note: fmt.Sprintf("%.1f ppm C2H4: a sign of advanced heating", g.C2H4Ppm)}
	default:
		r.C2H4 = Indicator{Value: 0, Valid: true}
	}
	switch {
	case missing(g.C2H4Ppm, g.C2H6Ppm):
		r.C2H4C2H6 = Indicator{Note: "C2H4 or C2H6 not reported"}
	case g.C2H6Ppm <= 0:
		r.C2H4C2H6 = Indicator{Note: "no C2H6"}
	default:
		r.C2H4C2H6 = Indicator{Value: g.C2H4Ppm / g.C2H6Ppm, Valid: true}
	}
	switch {
	case missing(g.H2Pct, g.COPpm):
		r.H2CO = Indicator{Note: "H2 or CO not reported"}
	case g.COPpm <= 0:
		r.H2CO = Indicator{Note: "no CO"}
	default:
		r.H2CO = Indicator{Value: g.H2Pct / (g.COPpm / 1e4), Valid: true}
	}
	r.Explosive = Explosive(g.CH4Pct, g.COPpm, g.H2Pct, g.O2Pct)
	return r
}

// CrossCheck compares one gas between the lab and the analysers at fill.
type CrossCheck struct {
	Gas      string  `json:"gas"`
	Lab      float64 `json:"lab"`
	Analyser float64 `json:"analyser"`
	Diff     float64 `json:"diff"`
	Limit    float64 `json:"limit"`
	Flagged  bool    `json:"flagged"`
}

// LabCrossCheck compares a lab analysis with the analysers' reported
// values at fill (CO ppm, CO2/CH4/O2 %; NaN = not available), flagging any
// gas that differs by more than its tolerance (constants.go).
func LabCrossCheck(lab LabGases, coPpm, co2Pct, ch4Pct, o2Pct float64) []CrossCheck {
	var out []CrossCheck
	for _, c := range []struct {
		gas             string
		lab, an, absTol float64
	}{
		{"co_ppm", lab.COPpm, coPpm, LabCheckCOPpm},
		{"co2_pct", lab.CO2Pct, co2Pct, LabCheckCO2Pct},
		{"ch4_pct", lab.CH4Pct, ch4Pct, LabCheckCH4Pct},
		{"o2_pct", lab.O2Pct, o2Pct, LabCheckO2Pct},
	} {
		if missing(c.lab, c.an) {
			continue
		}
		lim := math.Max(c.absTol, LabCheckFraction*math.Abs(c.lab))
		d := c.an - c.lab
		out = append(out, CrossCheck{Gas: c.gas, Lab: c.lab, Analyser: c.an, Diff: d, Limit: lim, Flagged: math.Abs(d) > lim})
	}
	return out
}
