package calc

import (
	"fmt"
	"math"
)

// Explosibility of a combustible mixture (PLAN.md §10, "Ellicott"): CH4,
// CO and H2 together, as total combustibles (x) against O2 (y). The
// mixture's explosive triangle comes from each gas's limits and nose by
// Le Chatelier's rule; the zones are decided by the same geometry as the
// Coward diagram. Without H2 the result is never presented as complete.
type Explosibility struct {
	Zone     CowardZone `json:"zone"`
	Total    float64    `json:"total_pct"` // combustibles, % (CH4 + CO + H2)
	O2       float64    `json:"o2_pct"`
	Triangle [3]Pt      `json:"triangle"` // LEL, UEL, nose (x = total combustibles %)
	// Regions are the zone polygons for this mixture, for drawing: the
	// same geometry Zone was decided with.
	Regions    map[CowardZone][]Pt `json:"regions,omitempty"`
	H2Measured bool                `json:"h2_measured"`
	Label      string              `json:"label"` // e.g. "CH4 + CO only: H2 not measured"
}

// fuel is one combustible's limits.
type fuel struct{ lel, uel, nose, noseO2 float64 }

var (
	fuelCH4 = fuel{CowardLELCH4Pct, CowardUELCH4Pct, CowardNoseCH4Pct, CowardNoseO2Pct}
	fuelCO  = fuel{LELCOPct, UELCOPct, NoseCOPct, NoseCOO2}
	fuelH2  = fuel{LELH2Pct, UELH2Pct, NoseH2Pct, NoseH2O2}
)

// MixtureTriangle is the explosive triangle (LEL, UEL, nose) of a
// combustible mixture with the given proportions (any scale; zeros
// allowed, not all zero). Le Chatelier: 1/L = Σ fᵢ/Lᵢ for each limit; the
// nose O2 mixes the same way, weighted by each gas's share at the nose.
func MixtureTriangle(ch4, co, h2 float64) [3]Pt {
	parts := []struct {
		f  float64
		gs fuel
	}{{ch4, fuelCH4}, {co, fuelCO}, {h2, fuelH2}}
	total := ch4 + co + h2
	var il, iu, in, o2w float64
	for _, p := range parts {
		f := p.f / total
		il += f / p.gs.lel
		iu += f / p.gs.uel
		in += f / p.gs.nose
	}
	lel, uel, nose := 1/il, 1/iu, 1/in
	for _, p := range parts { // the nose O2, weighted by each fuel's share of the nose mixture
		f := p.f / total
		o2w += (f / p.gs.nose * nose) * p.gs.noseO2
	}
	return [3]Pt{{lel, AirLineO2(lel)}, {uel, AirLineO2(uel)}, {nose, o2w}}
}

// Explosive classifies a mixture from CH4 %, CO ppm, H2 % and O2 %. H2 may
// be NaN (not measured): the mixture is then CH4 + CO only, labelled so.
// CO may be NaN (taken as 0, noted).
func Explosive(ch4Pct, coPpm, h2Pct, o2Pct float64) Explosibility {
	e := Explosibility{H2Measured: !math.IsNaN(h2Pct), O2: o2Pct}
	if math.IsNaN(ch4Pct) || math.IsNaN(o2Pct) {
		e.Zone, e.Label = ZoneUnknown, "CH4 or O2 not measured"
		return e
	}
	co := 0.0
	if !math.IsNaN(coPpm) {
		co = max(coPpm, 0) / 1e4
	}
	h2 := 0.0
	if e.H2Measured {
		h2 = max(h2Pct, 0)
	}
	ch4 := max(ch4Pct, 0)
	e.Total = ch4 + co + h2
	switch {
	case e.H2Measured:
		e.Label = "CH4 + CO + H2"
	default:
		e.Label = "CH4 + CO only: H2 not measured"
	}
	if math.IsNaN(coPpm) {
		e.Label += " (CO not measured)"
	}
	if e.Total <= 0 {
		// No fuel at all: nothing to classify against; methane's triangle
		// stands in (adding methane is the only way to make it explosive).
		e.Triangle = CowardTriangle()
		e.Zone = zoneIn(0, o2Pct, e.Triangle)
		e.Regions = regionsOf(e.Triangle)
		return e
	}
	e.Triangle = MixtureTriangle(ch4, co, h2)
	e.Zone = zoneIn(e.Total, o2Pct, e.Triangle)
	e.Regions = regionsOf(e.Triangle)
	return e
}

// String is for logs and tests.
func (e Explosibility) String() string {
	return fmt.Sprintf("%s: %.2f %% combustibles, %.2f %% O2 (%s)", e.Zone, e.Total, e.O2, e.Label)
}

// ExplosibilityRegions are display polygons for a mixture's zones (as
// CowardRegions does for methane).
func ExplosibilityRegions(tri [3]Pt) map[CowardZone][]Pt { return regionsOf(tri) }
