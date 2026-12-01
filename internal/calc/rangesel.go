package calc

import "math"

// Range selection (PLAN.md §9): a bank with a low- and a high-range
// analyser reports one value per gas. Report from the low range until the
// low reading reaches ToHigh, then from the high range until the high
// reading falls below ToLow. The hysteresis state is per point: the bank
// samples other points in between.

// Analyser roles in a selection.
const (
	SrcLow    = "low"
	SrcHigh   = "high"
	SrcSingle = "single"
)

// RangeSwitch is one gas's switching rule: a hysteresis pair, or a fixed
// choice ("low"/"high") where switching is meaningless.
type RangeSwitch struct {
	ToHigh, ToLow float64
	Fixed         string
}

// RangePair is one gas from both analysers. A value is only used if its OK
// flag is set (analyser usable and measures the gas).
type RangePair struct {
	Low, High       float64
	LowOK, HighOK   bool
	LowMax, HighMax float64 // range tops, to detect clamped (over-range) values
}

// Selection is the reported value for one gas.
type Selection struct {
	Value          float64 `json:"value"`
	Source         string  `json:"source"`           // low, high, single; "" if no value
	OK             bool    `json:"ok"`               // a value is available
	Degraded       bool    `json:"degraded"`         // only one of two analysers usable
	OverRange      bool    `json:"over_range"`       // value is clamped at its analyser's range top: true value ≥ Value
	CrossCheckFail bool    `json:"cross_check_fail"` // both usable in the overlap and disagree beyond tolerance
}

// atTop reports whether v is clamped at the top of its range.
func atTop(v, top float64) bool { return v >= top-1e-9*math.Max(1, math.Abs(top)) }

// SelectRange picks the reported value. prev is the source used for this
// point last time ("" if none). tol is the cross-check tolerance.
func SelectRange(prev string, r RangePair, sw RangeSwitch, tol float64) Selection {
	var src string
	degraded := false
	switch {
	case !r.LowOK && !r.HighOK:
		return Selection{}
	case !r.LowOK:
		src, degraded = SrcHigh, true
	case !r.HighOK:
		src, degraded = SrcLow, true
	case sw.Fixed != "":
		src = sw.Fixed
	case prev == SrcLow:
		src = SrcLow
		if r.Low >= sw.ToHigh {
			src = SrcHigh
		}
	case prev == SrcHigh:
		src = SrcHigh
		if r.High < sw.ToLow {
			src = SrcLow
		}
	default: // no history: pick by where the value is
		src = SrcHigh
		if r.Low < sw.ToHigh {
			src = SrcLow
		}
	}

	s := Selection{Source: src, OK: true, Degraded: degraded}
	if src == SrcLow {
		s.Value, s.OverRange = r.Low, atTop(r.Low, r.LowMax)
	} else {
		s.Value, s.OverRange = r.High, atTop(r.High, r.HighMax)
	}
	if r.LowOK && r.HighOK && !atTop(r.Low, r.LowMax) && math.Abs(r.Low-r.High) > tol {
		s.CrossCheckFail = true
	}
	return s
}

// SelectSingle is the reported value for a bank with one analyser.
func SelectSingle(v float64, ok bool, top float64) Selection {
	if !ok {
		return Selection{}
	}
	return Selection{Value: v, Source: SrcSingle, OK: true, OverRange: atTop(v, top)}
}
