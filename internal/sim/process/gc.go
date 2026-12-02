package process

import (
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

// GC is the bench gas chromatograph (PLAN.md §9, M6). Each bank slot's GC
// tap feeds it: when the PLC routes a tube to the tap, the GC flushes its
// loop with the sample, injects once and publishes the analysis a run time
// later. It knows nothing about points: a result says which tap it came
// from and when it was injected, and the app matches it to the GC sample
// whose route was on that tap.
//
// Like a real micro-GC it reports H2, the C2s and nitrogen (as the balance,
// with argon in it), which the bank analysers don't measure. It is read
// from outside the sim loop (the bench GC endpoint), so it locks.
type GC struct {
	mu      sync.Mutex
	taps    [contract.MaxBanks]gcTap
	results []GCResult
	seq     int64
}

type gcTap struct {
	flushed  time.Duration // continuous flow through the loop so far
	injected bool          // this route's analysis is under way or done
	running  bool
	injAt    time.Time
	gas      Composition
}

// GCResult is one GC analysis. Gases use the lab keys (units in the names).
type GCResult struct {
	Seq        int64              `json:"seq"`
	Tap        int                `json:"tap"` // bank slot 1–4
	InjectedAt time.Time          `json:"injected_at"`
	AnalysedAt time.Time          `json:"analysed_at"`
	Gases      map[string]float64 `json:"gases"`
}

const gcKeep = 500 // results the GC keeps for collection

// step advances one tap. flowing = sample gas is passing through the tap.
func (g *GC) step(now time.Time, dt time.Duration, b int, flowing bool, gas Composition, rng *rand.Rand) {
	g.mu.Lock()
	defer g.mu.Unlock()
	t := &g.taps[b]
	if t.running && !now.Before(t.injAt.Add(gcRunTime)) {
		t.running = false
		g.seq++
		g.results = append(g.results, GCResult{Seq: g.seq, Tap: b + 1, InjectedAt: t.injAt, AnalysedAt: now, Gases: gcReport(t.gas, rng)})
		if len(g.results) > gcKeep {
			g.results = slices.Clone(g.results[len(g.results)-gcKeep:])
		}
	}
	if !flowing {
		t.flushed, t.injected = 0, false
		return
	}
	t.flushed += dt
	if !t.injected && t.flushed >= gcFlushTime {
		t.injected, t.running, t.injAt, t.gas = true, true, now, gas
	}
}

// Results returns the analyses after seq (oldest first) and the latest seq.
func (g *GC) Results(after int64) ([]GCResult, int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := []GCResult{}
	for _, r := range g.results {
		if r.Seq > after {
			out = append(out, r)
		}
	}
	return out, g.seq
}

// gcReport is what the GC reports for a gas: each component with a little
// noise, rounded to its reporting resolution, and N2 (+Ar) as the balance.
func gcReport(c Composition, rng *rand.Rand) map[string]float64 {
	round := func(v float64, decimals int) float64 {
		p := math.Pow10(decimals)
		return math.Round(v*p) / p
	}
	noisy := func(v float64, decimals int) float64 {
		return round(max(0, v*(1+rng.NormFloat64()*gcNoiseFrac)), decimals)
	}
	r := map[string]float64{
		"h2_pct":   noisy(c.H2Ppm/1e4, 3),
		"co_ppm":   noisy(c.COPpm, 0),
		"co2_pct":  noisy(c.CO2Pct, 2),
		"ch4_pct":  noisy(c.CH4Pct, 2),
		"o2_pct":   noisy(c.O2Pct, 2),
		"c2h4_ppm": noisy(c.C2H4Ppm, 1),
		"c2h6_ppm": noisy(c.C2H6Ppm, 1),
	}
	sum := r["h2_pct"] + r["co_ppm"]/1e4 + r["co2_pct"] + r["ch4_pct"] + r["o2_pct"] + (r["c2h4_ppm"]+r["c2h6_ppm"])/1e4
	r["n2_pct"] = round(max(0, 100-sum), 2)
	return r
}
