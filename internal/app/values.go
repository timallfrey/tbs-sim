package app

import (
	"math"
	"time"

	"github.com/timallfrey/tbs-sim/internal/calc"
	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/historian"
)

// gasKeys maps config gases to the API/historian keys and contract fields.
var gasKeys = []struct {
	gas config.Gas
	key string
	tol float64
	get func(contract.Gases) float32
}{
	{config.CO, historian.GasCO, calc.CrossCheckCOPpm, func(g contract.Gases) float32 { return g.COPpm }},
	{config.CO2, historian.GasCO2, calc.CrossCheckCO2Pct, func(g contract.Gases) float32 { return g.CO2Pct }},
	{config.CH4, historian.GasCH4, calc.CrossCheckCH4Pct, func(g contract.Gases) float32 { return g.CH4Pct }},
	{config.O2, historian.GasO2, calc.CrossCheckO2Pct, func(g contract.Gases) float32 { return g.O2Pct }},
}

// rangeState is the source used last time, per point and gas key.
type rangeState map[string]map[string]string

func (rs rangeState) get(point, key string) string { return rs[point][key] }

func (rs rangeState) set(point, key, src string) {
	if rs[point] == nil {
		rs[point] = map[string]string{}
	}
	rs[point][key] = src
}

// seed restores hysteresis state from stored values after a restart.
func (rs rangeState) seed(vs []historian.PointValue) {
	for _, v := range vs {
		for k, g := range v.Gases {
			if g.Source == calc.SrcLow || g.Source == calc.SrcHigh {
				rs.set(v.PointID, k, g.Source)
			}
		}
	}
}

// pointValue turns one reading into reported values: range selection per
// gas, then the Coward zone (only for a valid reading with CH4 and O2).
func pointValue(bank *config.Bank, pt *config.Point, r *contract.Reading, at time.Time, age *float32, rs rangeState) historian.PointValue {
	v := historian.PointValue{
		Time: at, PointID: pt.ID, BankID: bank.ID, Valid: r.Valid, Gases: map[string]historian.GasValue{},
		CowardZone: string(calc.ZoneUnknown), GasAgeS: age, ResultSeq: r.Seq,
	}
	var lo, hi *config.Analyser
	for i := range bank.Analysers {
		a := &bank.Analysers[i]
		switch a.Range {
		case config.RangeLow:
			lo = a
		case config.RangeHigh:
			hi = a
		default: // single
			lo = a
		}
	}
	measured := func(a *config.Analyser, g config.Gas) (config.GasRange, bool) {
		if a == nil {
			return config.GasRange{}, false
		}
		gr, ok := a.Gases[g]
		return gr, ok
	}

	for _, gk := range gasKeys {
		loRange, loHas := measured(lo, gk.gas)
		hiRange, hiHas := measured(hi, gk.gas)
		var sel calc.Selection
		var src *config.Analyser
		switch {
		case loHas && hiHas:
			pair := calc.RangePair{
				LowOK: r.AnalyserOK[lo.Slot-1], HighOK: r.AnalyserOK[hi.Slot-1],
				Low: float64(gk.get(r.Avg[lo.Slot-1])), High: float64(gk.get(r.Avg[hi.Slot-1])),
				LowMax: loRange.Max, HighMax: hiRange.Max,
			}
			rsw := bank.RangeSwitch[gk.gas]
			sw := calc.RangeSwitch{Fixed: string(rsw.Use)}
			if rsw.ToHigh != nil && rsw.ToLow != nil {
				sw.ToHigh, sw.ToLow = *rsw.ToHigh, *rsw.ToLow
			}
			sel = calc.SelectRange(rs.get(pt.ID, gk.key), pair, sw, gk.tol)
			if sel.OK {
				rs.set(pt.ID, gk.key, sel.Source)
			}
			src = lo
			if sel.Source == calc.SrcHigh {
				src = hi
			}
		case loHas || hiHas: // one analyser measures this gas
			a, gr := lo, loRange
			if !loHas {
				a, gr = hi, hiRange
			}
			sel = calc.SelectSingle(float64(gk.get(r.Avg[a.Slot-1])), r.AnalyserOK[a.Slot-1], gr.Max)
			if sel.OK && a.Range != config.RangeSingle {
				sel.Source = string(a.Range)
			}
			src = a
		}
		if !sel.OK {
			continue
		}
		v.Gases[gk.key] = historian.GasValue{
			Value: float32(sel.Value), Analyser: src.ID, Source: sel.Source,
			Degraded: sel.Degraded, OverRange: sel.OverRange, CrossCheckFail: sel.CrossCheckFail,
		}
	}

	ch4, okCH4 := v.Gases[historian.GasCH4]
	o2, okO2 := v.Gases[historian.GasO2]
	if r.Valid && okCH4 && okO2 {
		v.CowardZone = string(calc.Coward(float64(ch4.Value), float64(o2.Value)))
	}
	return v
}

// revisitEstimates approximates how often each point is sampled: a bank of
// n enabled points with dwell d, where priority points (every N slots) take
// extra slots. Base-cycle slots S solve S = (n − k)/(1 − Σ1/N) for k
// priority points; a normal point comes round every S·d, a priority point
// every N·d. 0 = unknown (no enabled points, or priority points starve the
// rest). Used only to judge staleness in the UI.
func revisitEstimates(cfg *config.Config, p *contract.Params) map[string]float64 {
	out := map[string]float64{}
	for _, b := range cfg.Site.Banks {
		bp := &p.Bank[b.Number-1]
		dwell := float64(bp.FlushS + bp.StabiliseS + bp.ReadWindowS)
		var n, k int
		share := 0.0
		for _, pt := range cfg.BankPoints(&b) {
			pp := &p.Point[pt.Number-1]
			if !pp.Enabled {
				continue
			}
			n++
			if pp.Priority >= 2 {
				k++
				share += 1 / float64(pp.Priority)
			}
		}
		if n == 0 || share >= 1 {
			continue
		}
		slots := math.Max(1, float64(n-k)/(1-share))
		for _, pt := range cfg.BankPoints(&b) {
			pp := &p.Point[pt.Number-1]
			switch {
			case !pp.Enabled:
			case pp.Priority >= 2:
				out[pt.ID] = float64(pp.Priority) * dwell
			default:
				out[pt.ID] = slots * dwell
			}
		}
	}
	return out
}
