package process

import (
	"fmt"
	"math"
	"math/rand/v2"
	"time"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/sim/simio"
)

// AnalyserCondition is a scripted analyser state.
type AnalyserCondition string

const (
	AnalyserNormal      AnalyserCondition = "normal"
	AnalyserCommsLoss   AnalyserCondition = "comms_loss"
	AnalyserFault       AnalyserCondition = "fault"
	AnalyserMaintenance AnalyserCondition = "maintenance"
)

// ParseAnalyserCondition validates a condition name.
func ParseAnalyserCondition(s string) (AnalyserCondition, error) {
	switch c := AnalyserCondition(s); c {
	case AnalyserNormal, AnalyserCommsLoss, AnalyserFault, AnalyserMaintenance:
		return c, nil
	}
	return "", fmt.Errorf("unknown analyser condition %q (normal, comms_loss, fault, maintenance)", s)
}

// analyser models one gas analyser: first-order cell response, noise,
// drift, range clamp and scripted faults.
type analyser struct {
	cfg  config.Analyser
	bank int // 0-based

	cond       AnalyserCondition
	drift      Composition // offset per hour
	driftSince time.Time

	cell    Composition
	booting time.Duration
	powered bool
}

func (a *analyser) step(now time.Time, dt time.Duration, powered bool, line Composition, rng *rand.Rand, out *simio.AnalyserIn) {
	*out = simio.AnalyserIn{}
	if !powered {
		a.powered = false
		return
	}
	if !a.powered { // power just restored
		a.powered = true
		a.booting = analyserBoot
	}
	k := 1 - math.Exp(-dt.Seconds()/cellLag.Seconds())
	cf, lf := a.cell.fields(), line.fields()
	for i := range cf {
		*cf[i] += (*lf[i] - *cf[i]) * k
	}
	if a.booting > 0 {
		a.booting -= dt
		return
	}

	out.CommsOK = a.cond != AnalyserCommsLoss
	switch a.cond {
	case AnalyserFault:
		out.StatusWord |= contract.AnalyserStatusFault
	case AnalyserMaintenance:
		out.StatusWord |= contract.AnalyserStatusMaintenance
	}

	hours := 0.0
	if !a.driftSince.IsZero() {
		hours = now.Sub(a.driftSince).Hours()
	}
	read := func(g config.Gas, cell, drift float64) float32 {
		r, ok := a.cfg.Gases[g]
		if !ok {
			return 0
		}
		span := r.Max - r.Min
		v := cell + drift*hours + rng.NormFloat64()*noiseFracOfSpan*span
		if v > r.Max {
			v = r.Max
			out.StatusWord |= contract.AnalyserStatusOutOfRange
		}
		// Like a real analyser, let noise go a little below the bottom of
		// the range so averages near zero aren't biased upwards.
		return float32(max(v, r.Min-underRangeFrac*span))
	}
	out.Values = contract.Gases{
		COPpm:  read(config.CO, a.cell.COPpm, a.drift.COPpm),
		CO2Pct: read(config.CO2, a.cell.CO2Pct, a.drift.CO2Pct),
		CH4Pct: read(config.CH4, a.cell.CH4Pct, a.drift.CH4Pct),
		O2Pct:  read(config.O2, a.cell.O2Pct, a.drift.O2Pct),
	}
}
