package calc

import (
	"math"
	"time"
)

// TrendSample is one valid CH4/O2 reading for a point.
type TrendSample struct {
	T       time.Time
	CH4, O2 float64
}

// TrajectoryResult is a straight-line projection of a point on the Coward
// diagram.
type TrajectoryResult struct {
	Valid           bool          `json:"valid"` // enough data to judge
	EntersExplosive bool          `json:"enters_explosive"`
	ETA             time.Duration `json:"eta_ns,omitempty"` // from the latest sample to entering the explosive zone
	CH4PerHour      float64       `json:"ch4_per_hour"`
	O2PerHour       float64       `json:"o2_per_hour"`
	From            Pt            `json:"from"` // fitted position at the latest sample
	To              Pt            `json:"to"`   // projected position at the horizon (or entry)
}

// Trajectory fits CH4 and O2 against time (least squares) over the samples
// and projects forward up to horizon, reporting whether and when the
// projection enters the explosive zone. A point already explosive is
// reported as Valid but not "entering". Samples must be in time order.
func Trajectory(samples []TrendSample, horizon time.Duration) TrajectoryResult {
	n := len(samples)
	if n < TrajectoryMinSamples || samples[n-1].T.Sub(samples[0].T) < TrajectoryMinSpanMin*time.Minute {
		return TrajectoryResult{}
	}
	t0 := samples[0].T
	hours := func(t time.Time) float64 { return t.Sub(t0).Hours() }
	var sx, sxx, sc, so, sxc, sxo float64
	for _, s := range samples {
		x := hours(s.T)
		sx += x
		sxx += x * x
		sc += s.CH4
		so += s.O2
		sxc += x * s.CH4
		sxo += x * s.O2
	}
	fn := float64(n)
	den := fn*sxx - sx*sx
	if den == 0 {
		return TrajectoryResult{}
	}
	mc := (fn*sxc - sx*sc) / den
	mo := (fn*sxo - sx*so) / den
	bc := (sc - mc*sx) / fn
	bo := (so - mo*sx) / fn

	at := func(h float64) Pt {
		return Pt{CH4: math.Max(0, bc+mc*h), O2: math.Max(0, bo+mo*h)}
	}
	hLast := hours(samples[n-1].T)
	r := TrajectoryResult{Valid: true, CH4PerHour: mc, O2PerHour: mo, From: at(hLast)}
	if Coward(r.From.CH4, r.From.O2) == ZoneExplosive {
		r.To = r.From
		return r
	}
	const steps = 200
	for i := 1; i <= steps; i++ {
		dt := horizon * time.Duration(i) / steps
		p := at(hLast + dt.Hours())
		r.To = p
		if Coward(p.CH4, p.O2) == ZoneExplosive {
			r.EntersExplosive, r.ETA = true, dt
			break
		}
	}
	return r
}
