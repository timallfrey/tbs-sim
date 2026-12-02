package process

import (
	"sort"
	"time"

	"github.com/timallfrey/tbs-sim/internal/calc"
)

// Composition is a gas mixture. Balance (N2, Ar) is implicit.
type Composition struct {
	COPpm   float64
	CO2Pct  float64
	CH4Pct  float64
	O2Pct   float64
	H2Ppm   float64 // bag/GC path only (the analysers don't see it)
	C2H4Ppm float64 // bag/GC path only
	C2H6Ppm float64 // bag/GC path only
}

// Air is fresh air.
var Air = Composition{CO2Pct: calc.AirCO2Pct, O2Pct: calc.AirO2Pct}

// Mix returns (1-f)·a + f·b.
func Mix(a, b Composition, f float64) Composition {
	m := func(x, y float64) float64 { return (1-f)*x + f*y }
	return Composition{
		COPpm: m(a.COPpm, b.COPpm), CO2Pct: m(a.CO2Pct, b.CO2Pct), CH4Pct: m(a.CH4Pct, b.CH4Pct),
		O2Pct: m(a.O2Pct, b.O2Pct), H2Ppm: m(a.H2Ppm, b.H2Ppm), C2H4Ppm: m(a.C2H4Ppm, b.C2H4Ppm),
		C2H6Ppm: m(a.C2H6Ppm, b.C2H6Ppm),
	}
}

func (c *Composition) fields() [nGases]*float64 {
	return [nGases]*float64{&c.COPpm, &c.CO2Pct, &c.CH4Pct, &c.O2Pct, &c.H2Ppm, &c.C2H4Ppm, &c.C2H6Ppm}
}

const nGases = 7

// GasValues is a partial composition: nil fields are left unchanged.
type GasValues struct {
	COPpm   *float64 `yaml:"co_ppm"`
	CO2Pct  *float64 `yaml:"co2_pct"`
	CH4Pct  *float64 `yaml:"ch4_pct"`
	O2Pct   *float64 `yaml:"o2_pct"`
	H2Ppm   *float64 `yaml:"h2_ppm"`
	C2H4Ppm *float64 `yaml:"c2h4_ppm"`
	C2H6Ppm *float64 `yaml:"c2h6_ppm"`
}

func (g *GasValues) fields() [nGases]*float64 {
	return [nGases]*float64{g.COPpm, g.CO2Pct, g.CH4Pct, g.O2Pct, g.H2Ppm, g.C2H4Ppm, g.C2H6Ppm}
}

// Empty reports whether no gas is set.
func (g *GasValues) Empty() bool {
	for _, f := range g.fields() {
		if f != nil {
			return false
		}
	}
	return true
}

// Apply returns base with the set fields of g overwritten.
func (g *GasValues) Apply(base Composition) Composition {
	out := base
	dst := out.fields()
	for i, f := range g.fields() {
		if f != nil {
			*dst[i] = *f
		}
	}
	return out
}

// Source is the gas at a sample point over time: a base composition with
// scripted steps and ramps per gas.
type Source struct {
	base Composition
	tl   [nGases]timeline
}

// NewSource returns a constant source.
func NewSource(base Composition) *Source { return &Source{base: base} }

// At returns the composition at the sample point at time t.
func (s *Source) At(t time.Time) Composition {
	c := s.base
	f := c.fields()
	for i := range s.tl {
		*f[i] = s.tl[i].eval(t, *f[i])
	}
	return c
}

// Set steps the given gases to new values at time at.
func (s *Source) Set(at time.Time, v GasValues) { s.change(at, 0, v) }

// Ramp changes the given gases linearly from their value at time at to the
// targets at at+over.
func (s *Source) Ramp(at time.Time, over time.Duration, v GasValues) { s.change(at, over, v) }

func (s *Source) change(at time.Time, over time.Duration, v GasValues) {
	base := s.base.fields()
	for i, f := range v.fields() {
		if f != nil {
			s.tl[i].change(at, over, *f, *base[i])
		}
	}
}

// timeline is a piecewise-linear value over time. Before the first knot it
// is the base value. Two knots at the same time make a step.
type timeline struct{ knots []knot }

type knot struct {
	t time.Time
	v float64
}

func (tl *timeline) eval(t time.Time, base float64) float64 {
	k := tl.knots
	i := sort.Search(len(k), func(i int) bool { return k[i].t.After(t) }) - 1
	switch {
	case i < 0:
		return base
	case i == len(k)-1:
		return k[i].v
	}
	a, b := k[i], k[i+1]
	f := float64(t.Sub(a.t)) / float64(b.t.Sub(a.t))
	return a.v + f*(b.v-a.v)
}

// change moves to v, over a duration (0 = step), starting at at. A change
// overrides anything previously scripted after at.
func (tl *timeline) change(at time.Time, over time.Duration, v, base float64) {
	from := tl.eval(at, base)
	i := sort.Search(len(tl.knots), func(i int) bool { return tl.knots[i].t.After(at) })
	tl.knots = append(tl.knots[:i], knot{at, from}, knot{at.Add(over), v})
}
