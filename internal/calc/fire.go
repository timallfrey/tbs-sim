package calc

import "math"

// Gases is a full composition for the fire indicators. CO in ppm, the
// rest in %. NaN = not measured.
type Gases struct {
	COPpm, CO2Pct, CH4Pct, O2Pct float64
}

// Indicator is one computed ratio.
type Indicator struct {
	Value float64 `json:"value"`
	Valid bool    `json:"valid"`
	Note  string  `json:"note,omitempty"` // why not valid, or assumptions
}

func missing(vs ...float64) bool {
	for _, v := range vs {
		if math.IsNaN(v) {
			return true
		}
	}
	return false
}

// O2Deficiency is the oxygen consumed relative to the nitrogen present (%
// O2), with N2 by difference. ok is false if a gas is missing.
func O2Deficiency(g Gases) (float64, bool) {
	if missing(g.CO2Pct, g.CH4Pct, g.O2Pct) {
		return 0, false
	}
	co := g.COPpm
	if math.IsNaN(co) {
		co = 0
	}
	n2 := 100 - g.O2Pct - g.CO2Pct - g.CH4Pct - co/1e4
	return (AirO2Pct/AirN2Pct)*n2 - g.O2Pct, true
}

const n2Note = "N2 by difference (not measured)"

// GrahamsRatio is 100 × CO / O2 deficiency (both %).
func GrahamsRatio(g Gases) (Indicator, bool) {
	d, ok := O2Deficiency(g)
	if !ok || missing(g.COPpm) {
		return Indicator{}, false
	}
	return ratioOverDeficiency(g.COPpm/1e4, d), true
}

// YoungsRatio is 100 × CO2 in excess of fresh air / O2 deficiency.
func YoungsRatio(g Gases) (Indicator, bool) {
	d, ok := O2Deficiency(g)
	if !ok {
		return Indicator{}, false
	}
	return ratioOverDeficiency(g.CO2Pct-AirCO2Pct, d), true
}

func ratioOverDeficiency(num, d float64) Indicator {
	if d < FireRatioMinO2DeficiencyPct {
		return Indicator{Value: 0, Valid: false, Note: "O2 deficiency too small to be meaningful"}
	}
	return Indicator{Value: 100 * num / d, Valid: true, Note: n2Note}
}

// COCO2Ratio is 100 × CO / CO2 in excess of fresh air (both %).
func COCO2Ratio(g Gases) (Indicator, bool) {
	if missing(g.COPpm, g.CO2Pct) {
		return Indicator{}, false
	}
	ex := g.CO2Pct - AirCO2Pct
	if ex < FireRatioMinCO2ExcessPct {
		return Indicator{Valid: false, Note: "CO2 too close to fresh air to be meaningful"}, true
	}
	return Indicator{Value: 100 * (g.COPpm / 1e4) / ex, Valid: true}, true
}

// FireIndicators computes every indicator it can; missing gases leave
// entries out. Keys match the alarm metrics: graham, young, co_co2,
// o2_deficiency.
func FireIndicators(g Gases) map[string]Indicator {
	out := map[string]Indicator{}
	if d, ok := O2Deficiency(g); ok {
		out["o2_deficiency"] = Indicator{Value: d, Valid: true, Note: n2Note}
	}
	if v, ok := GrahamsRatio(g); ok {
		out["graham"] = v
	}
	if v, ok := YoungsRatio(g); ok {
		out["young"] = v
	}
	if v, ok := COCO2Ratio(g); ok {
		out["co_co2"] = v
	}
	return out
}
