package process

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/timallfrey/tbs-sim/internal/calc"
)

// TubeCondition is a scripted tube state.
type TubeCondition string

const (
	TubeNormal  TubeCondition = "normal"
	TubeBlocked TubeCondition = "blocked"
	TubeLeak    TubeCondition = "leak"
	TubeLowFlow TubeCondition = "low_flow"
)

// ParseTubeCondition validates a condition name.
func ParseTubeCondition(s string) (TubeCondition, error) {
	switch c := TubeCondition(s); c {
	case TubeNormal, TubeBlocked, TubeLeak, TubeLowFlow:
		return c, nil
	}
	return "", fmt.Errorf("unknown tube condition %q (normal, blocked, leak, low_flow)", s)
}

// tube models one sample tube. Gas moves through it as plug flow: the tube
// tracks the cumulative volume pumped, and the gas at the analyser end is
// whatever entered at the sample point one tube volume ago. When the flow
// stops, the gas in the tube stops moving and goes stale.
type tube struct {
	bank        int // 0-based
	volumeL     float64
	nominalFlow float64 // L/min
	nominalVac  float64 // kPa
	src         *Source

	cond     TubeCondition
	leakFrac float64

	flow, vac float64 // lagged actual values
	cum       float64 // litres pumped since start
	hist      []volPoint
	head      int
	lastHist  time.Time
}

type volPoint struct {
	t   time.Time
	cum float64
}

func newTube(bank int, lengthM, boreMM, flowLpm float64, src *Source, start time.Time) *tube {
	return &tube{
		bank:        bank,
		volumeL:     calc.TubeVolumeL(lengthM, boreMM),
		nominalFlow: flowLpm,
		nominalVac:  baseVacuumKPa + vacuumPerKmKPa*lengthM/1000,
		src:         src,
		cond:        TubeNormal,
		flow:        flowLpm, // warm: already purging
		vac:         baseVacuumKPa + vacuumPerKmKPa*lengthM/1000,
		hist:        []volPoint{{start, 0}},
		lastHist:    start,
	}
}

// target returns the steady flow and vacuum for the tube's condition.
func (t *tube) target(running bool) (flow, vac float64) {
	if !running {
		return 0, 0
	}
	switch t.cond {
	case TubeBlocked:
		return t.nominalFlow * blockedFlowFactor, blockedVacKPa
	case TubeLeak:
		return t.nominalFlow * leakFlowFactor, leakVacKPa
	case TubeLowFlow:
		return t.nominalFlow * lowFlowFactor, t.nominalVac * lowFlowVacFactor
	}
	return t.nominalFlow, t.nominalVac
}

func (t *tube) step(now time.Time, dt time.Duration, running bool) {
	tf, tv := t.target(running)
	k := 1 - math.Exp(-dt.Seconds()/flowLag.Seconds())
	t.flow += (tf - t.flow) * k
	t.vac += (tv - t.vac) * k
	t.cum += t.flow * dt.Minutes()

	// Record volume history while gas is moving. After a stagnant spell,
	// first mark where flow restarted so nothing maps into the stopped time.
	if now.Sub(t.lastHist) >= historyStep {
		if last := t.hist[len(t.hist)-1]; t.cum != last.cum {
			if gap := now.Add(-historyStep); gap.After(last.t.Add(historyStep)) {
				t.hist = append(t.hist, volPoint{gap, last.cum})
			}
			t.hist = append(t.hist, volPoint{now, t.cum})
		}
		t.lastHist = now
	}
	// Drop history the tube end can no longer need.
	need := t.cum - t.volumeL
	for t.head+1 < len(t.hist) && t.hist[t.head+1].cum <= need {
		t.head++
	}
	if t.head > 4096 {
		t.hist = append([]volPoint(nil), t.hist[t.head:]...)
		t.head = 0
	}
}

// endGas returns the gas arriving at the analyser end of the tube.
func (t *tube) endGas() Composition {
	entered := t.enteredAt(t.cum - t.volumeL)
	g := t.src.At(entered)
	if t.cond == TubeLeak {
		g = Mix(g, Air, t.leakFrac)
	}
	return g
}

// enteredAt returns when the gas now at cumulative volume target entered
// the tube. Before the recorded history, the tube is assumed to have been
// purging at its nominal flow.
func (t *tube) enteredAt(target float64) time.Time {
	h := t.hist[t.head:]
	if target <= h[0].cum {
		mins := (h[0].cum - target) / t.nominalFlow
		return h[0].t.Add(-time.Duration(mins * float64(time.Minute)))
	}
	// First point with cum ≥ target; interpolate from the one before.
	i := sort.Search(len(h), func(i int) bool { return h[i].cum >= target })
	if i == len(h) { // between the last history point and now
		return h[len(h)-1].t
	}
	a, b := h[i-1], h[i]
	if b.cum == a.cum {
		return a.t
	}
	f := (target - a.cum) / (b.cum - a.cum)
	return a.t.Add(time.Duration(f * float64(b.t.Sub(a.t))))
}
