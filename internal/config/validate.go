package config

import (
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/timallfrey/tbs-sim/internal/calc"
	"github.com/timallfrey/tbs-sim/internal/contract"
)

// Issue is one validation problem, located by its YAML path.
type Issue struct {
	Path string // e.g. "site.points[3].bank"
	Msg  string
}

// ValidationError lists every problem found in a config.
type ValidationError struct {
	Issues []Issue
}

func (e *ValidationError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "invalid config (%d issue(s)):", len(e.Issues))
	for _, is := range e.Issues {
		fmt.Fprintf(&b, "\n  %s: %s", is.Path, is.Msg)
	}
	return b.String()
}

type validator struct{ issues []Issue }

var siteID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

func (v *validator) add(path, format string, args ...any) {
	v.issues = append(v.issues, Issue{path, fmt.Sprintf(format, args...)})
}

func (v *validator) limit(path string, val float64, l contract.Limit) {
	if math.IsNaN(val) || !l.Contains(val) {
		v.add(path, "%g outside %s", val, l)
	}
}

// id checks an ID is present and unique within seen.
func (v *validator) id(path, id string, seen map[string]bool) {
	switch {
	case strings.TrimSpace(id) == "":
		v.add(path, "id is required")
	case seen[id]:
		v.add(path, "duplicate id %q", id)
	}
	seen[id] = true
}

func (c *Config) validate() error {
	v := &validator{}
	s := &c.Site

	if c.Version < 1 || c.Version > math.MaxInt32 {
		v.add("version", "must be between 1 and %d", math.MaxInt32)
	}
	if strings.TrimSpace(s.Name) == "" {
		v.add("site.name", "is required")
	}
	if s.ID != "" && !siteID.MatchString(s.ID) {
		v.add("site.id", "%q: use lower-case letters, digits and dashes", s.ID)
	}

	cabinets := map[string]bool{}
	if len(s.Cabinets) == 0 {
		v.add("site.cabinets", "at least one cabinet is required")
	}
	for i, cab := range s.Cabinets {
		v.id(fmt.Sprintf("site.cabinets[%d].id", i), cab.ID, cabinets)
	}

	c.validateBanks(v, cabinets)
	c.validatePoints(v)
	c.validateSequences(v)

	consumers := map[string]bool{}
	for i, ic := range s.InterfaceConsumers {
		p := fmt.Sprintf("site.interface_consumers[%d]", i)
		v.id(p+".id", ic.ID, consumers)
		if ic.Kind != "stub" {
			v.add(p+".kind", "unknown kind %q (supported: stub)", ic.Kind)
		}
	}

	if s.GCPod != nil {
		if len(s.GCPod.Banks) == 0 {
			v.add("site.gc_pod.banks", "at least one bank is required")
		}
		for i, id := range s.GCPod.Banks {
			if c.Bank(id) == nil {
				v.add(fmt.Sprintf("site.gc_pod.banks[%d]", i), "unknown bank %q", id)
			}
		}
	}

	c.validateMap(v)
	c.validateAlarms(v)
	c.validateLastResort(v)
	c.validatePlant(v)

	if len(v.issues) > 0 {
		return &ValidationError{v.issues}
	}
	return nil
}

func (c *Config) validateMap(v *validator) {
	m := c.Site.Map
	inside := func(path string, p MapPos) {
		if m != nil && (p.X < 0 || p.Y < 0 || p.X > m.Width || p.Y > m.Height) {
			v.add(path, "(%g, %g) is outside the map (%g × %g)", p.X, p.Y, m.Width, m.Height)
		}
	}
	if m != nil {
		if !(m.Width > 0) || !(m.Height > 0) {
			v.add("site.map", "width and height must be positive")
		}
		if m.Surface != nil {
			inside("site.map.surface", *m.Surface)
		}
		for i, r := range m.Roadways {
			p := fmt.Sprintf("site.map.roadways[%d]", i)
			if len(r.Line) < 2 {
				v.add(p+".line", "needs at least 2 points")
			}
			for j, q := range r.Line {
				inside(fmt.Sprintf("%s.line[%d]", p, j), q)
			}
		}
	}
	for i, pt := range c.Site.Points {
		p := fmt.Sprintf("site.points[%d]", i)
		if pt.Map != nil {
			inside(p+".map", *pt.Map)
		}
		if len(pt.Route) == 1 {
			v.add(p+".route", "needs at least 2 points")
		}
		for j, q := range pt.Route {
			inside(fmt.Sprintf("%s.route[%d]", p, j), q)
		}
	}
}

func (c *Config) validateBanks(v *validator, cabinets map[string]bool) {
	s := &c.Site
	if n := len(s.Banks); n < 1 || n > contract.MaxBanks {
		v.add("site.banks", "%d banks; must be 1 to %d", n, contract.MaxBanks)
	}
	banks, analysers := map[string]bool{}, map[string]bool{}
	ports := 0
	for i := range s.Banks {
		b := &s.Banks[i]
		p := fmt.Sprintf("site.banks[%d]", i)
		v.id(p+".id", b.ID, banks)
		if !cabinets[b.Cabinet] {
			v.add(p+".cabinet", "unknown cabinet %q", b.Cabinet)
		}
		if b.ManifoldPorts < 1 {
			v.add(p+".manifold_ports", "must be at least 1")
		}
		ports += max(b.ManifoldPorts, 0)

		if n := len(b.Analysers); n < 1 || n > contract.MaxAnalysersPerBank {
			v.add(p+".analysers", "%d analysers; must be 1 to %d", n, contract.MaxAnalysersPerBank)
		}
		for j := range b.Analysers {
			validateAnalyser(v, fmt.Sprintf("%s.analysers[%d]", p, j), &b.Analysers[j], len(b.Analysers), analysers)
		}
		validateRangeSwitch(v, p, b)

		t := b.Timing
		v.limit(p+".timing.flush_s", float64(t.FlushS), contract.LimitFlushS)
		v.limit(p+".timing.stabilise_s", float64(t.StabiliseS), contract.LimitStabiliseS)
		v.limit(p+".timing.read_window_s", float64(t.ReadWindowS), contract.LimitReadWindowS)
		v.limit(p+".timing.restart_stabilise_s", float64(t.RestartStabiliseS), contract.LimitRestartStabiliseS)
		v.limit(p+".timing.manual_timeout_s", float64(t.ManualTimeoutS), contract.LimitManualTimeoutS)

		f := b.Faults
		v.limit(p+".faults.sample_flow_min_lpm", f.SampleFlowMinLpm, contract.LimitSampleFlowLpm)
		v.limit(p+".faults.sample_flow_delay_s", float64(f.SampleFlowDelayS), contract.LimitFaultDelayS)
		validateTubeFaults(v, p+".faults.tube", f.Tube)
	}
	if ports > contract.MaxPoints {
		v.add("site.banks", "manifold ports total %d; must be at most %d", ports, contract.MaxPoints)
	}
}

func validateAnalyser(v *validator, p string, a *Analyser, inBank int, seen map[string]bool) {
	v.id(p+".id", a.ID, seen)
	if strings.TrimSpace(a.Model) == "" {
		v.add(p+".model", "is required")
	}
	switch {
	case inBank == 1 && a.Range != RangeSingle:
		v.add(p+".range", "%q: a bank's only analyser must be %q", a.Range, RangeSingle)
	case inBank == 2 && a.Range != RangeLow && a.Range != RangeHigh:
		v.add(p+".range", "%q: with two analysers each must be %q or %q", a.Range, RangeLow, RangeHigh)
	}
	if len(a.Gases) == 0 {
		v.add(p+".gases", "at least one gas is required")
	}
	for _, g := range sortedGases(a.Gases) {
		gp := fmt.Sprintf("%s.gases.%s", p, g)
		r := a.Gases[g]
		if !slices.Contains(AnalyserGases, g) {
			v.add(gp, "unknown gas (supported: %v)", AnalyserGases)
			continue
		}
		if r.Unit != g.ContractUnit() {
			v.add(gp+".unit", "%q; %s must be in %q", r.Unit, g, g.ContractUnit())
		}
		if r.Min < 0 || !(r.Min < r.Max) {
			v.add(gp, "range %g..%g; need 0 <= min < max", r.Min, r.Max)
		}
	}
}

func validateRangeSwitch(v *validator, p string, b *Bank) {
	if len(b.Analysers) != 2 {
		if len(b.RangeSwitch) > 0 {
			v.add(p+".range_switch", "only valid for banks with two analysers")
		}
		return
	}
	lo, hi := &b.Analysers[0], &b.Analysers[1]
	if lo.Range == RangeHigh {
		lo, hi = hi, lo
	}
	if lo.Range != RangeLow || hi.Range != RangeHigh {
		return // reported against the analysers
	}

	for _, g := range AnalyserGases {
		_, inLo := lo.Gases[g]
		_, inHi := hi.Gases[g]
		if _, ok := b.RangeSwitch[g]; inLo && inHi && !ok {
			v.add(p+".range_switch", "%s is measured by both analysers; a range_switch entry is required", g)
		}
	}
	for _, g := range sortedGases(b.RangeSwitch) {
		rs := b.RangeSwitch[g]
		gp := fmt.Sprintf("%s.range_switch.%s", p, g)
		lr, inLo := lo.Gases[g]
		hr, inHi := hi.Gases[g]
		if !inLo || !inHi {
			v.add(gp, "%s is not measured by both analysers", g)
			continue
		}
		hasPair := rs.ToHigh != nil || rs.ToLow != nil
		switch {
		case rs.Use != "" && hasPair:
			v.add(gp, "set either use or to_high/to_low, not both")
		case rs.Use != "":
			if rs.Use != RangeLow && rs.Use != RangeHigh {
				v.add(gp+".use", "%q; must be %q or %q", rs.Use, RangeLow, RangeHigh)
			}
		case rs.ToHigh == nil || rs.ToLow == nil:
			v.add(gp, "both to_high and to_low are required")
		default:
			up, down := *rs.ToHigh, *rs.ToLow
			if !(down < up) {
				v.add(gp, "to_low %g must be below to_high %g", down, up)
			}
			if up > lr.Max {
				v.add(gp+".to_high", "%g is above the low-range analyser's max %g", up, lr.Max)
			}
			if down < hr.Min {
				v.add(gp+".to_low", "%g is below the high-range analyser's min %g", down, hr.Min)
			}
		}
	}
}

func validateTubeFaults(v *validator, p string, f TubeFaults) {
	v.limit(p+".purge_flow_min_lpm", f.PurgeFlowMinLpm, contract.LimitPurgeFlowLpm)
	v.limit(p+".purge_flow_max_lpm", f.PurgeFlowMaxLpm, contract.LimitPurgeFlowLpm)
	if f.PurgeFlowMinLpm > f.PurgeFlowMaxLpm {
		v.add(p, "purge_flow_min_lpm %g is above purge_flow_max_lpm %g", f.PurgeFlowMinLpm, f.PurgeFlowMaxLpm)
	}
	v.limit(p+".purge_vacuum_min_kpa", f.PurgeVacuumMinKPa, contract.LimitVacuumKPa)
	v.limit(p+".purge_vacuum_max_kpa", f.PurgeVacuumMaxKPa, contract.LimitVacuumKPa)
	if f.PurgeVacuumMinKPa > f.PurgeVacuumMaxKPa {
		v.add(p, "purge_vacuum_min_kpa %g is above purge_vacuum_max_kpa %g", f.PurgeVacuumMinKPa, f.PurgeVacuumMaxKPa)
	}
	v.limit(p+".delay_s", float64(f.DelayS), contract.LimitFaultDelayS)
}

func (c *Config) validatePoints(v *validator) {
	s := &c.Site
	if n := len(s.Points); n > contract.MaxPoints {
		v.add("site.points", "%d points; must be at most %d", n, contract.MaxPoints)
	}
	ids := map[string]bool{}
	type port struct {
		bank string
		port int
	}
	ports := map[port]string{}
	for i := range s.Points {
		pt := &s.Points[i]
		p := fmt.Sprintf("site.points[%d]", i)
		v.id(p+".id", pt.ID, ids)
		if strings.TrimSpace(pt.Name) == "" {
			v.add(p+".name", "is required")
		}
		b := c.Bank(pt.Bank)
		if b == nil {
			v.add(p+".bank", "unknown bank %q", pt.Bank)
		} else if pt.ManifoldPort < 1 || pt.ManifoldPort > b.ManifoldPorts {
			v.add(p+".manifold_port", "%d outside bank %s ports 1..%d", pt.ManifoldPort, b.ID, b.ManifoldPorts)
		} else if other, dup := ports[port{b.ID, pt.ManifoldPort}]; dup {
			v.add(p+".manifold_port", "bank %s port %d already used by %s", b.ID, pt.ManifoldPort, other)
		} else {
			ports[port{b.ID, pt.ManifoldPort}] = pt.ID
		}

		t := pt.Tube
		if !(t.LengthM > 0) {
			v.add(p+".tube.length_m", "must be positive")
		}
		if !(t.BoreMM > 0) {
			v.add(p+".tube.bore_mm", "must be positive")
		}
		if !(t.PurgeFlowLpm > 0) {
			v.add(p+".tube.purge_flow_lpm", "must be positive")
		}
		v.limit(p+".priority", float64(pt.Priority), contract.LimitPriority)
		// Check the merged band, unless the bank's own band is already reported.
		if pt.TubeFaults != nil && b != nil {
			var bankCheck validator
			validateTubeFaults(&bankCheck, "", b.Faults.Tube)
			if len(bankCheck.issues) == 0 {
				validateTubeFaults(v, p+".tube_faults", c.TubeFaults(pt))
			}
		}
	}

	// Restart purge time comes from the tubes, so check it fits the PLC limit.
	for i := range s.Banks {
		b := &s.Banks[i]
		d, longest, err := c.RestartPurge(b)
		if err != nil {
			continue // tube issues already reported
		}
		if !contract.LimitRestartPurgeS.Contains(d.Seconds()) {
			v.add(fmt.Sprintf("site.banks[%d]", i), "restart purge %v (from point %s) exceeds limit %s s",
				d, longest.ID, contract.LimitRestartPurgeS)
		}
	}
}

func (c *Config) validateSequences(v *validator) {
	for i := range c.Site.Banks {
		b := &c.Site.Banks[i]
		if len(b.Sequence) == 0 {
			continue
		}
		p := fmt.Sprintf("site.banks[%d].sequence", i)
		listed := map[string]bool{}
		for j, id := range b.Sequence {
			pt := c.Point(id)
			switch {
			case pt == nil:
				v.add(fmt.Sprintf("%s[%d]", p, j), "unknown point %q", id)
			case pt.Bank != b.ID:
				v.add(fmt.Sprintf("%s[%d]", p, j), "point %s is in bank %s", id, pt.Bank)
			case listed[id]:
				v.add(fmt.Sprintf("%s[%d]", p, j), "point %s listed twice", id)
			}
			listed[id] = true
		}
		for _, pt := range c.Site.Points {
			if pt.Bank == b.ID && !listed[pt.ID] {
				v.add(p, "point %s is missing; the sequence must list every point in the bank", pt.ID)
			}
		}
	}
}

// RestartPurge returns the bank's restart purge time and the enabled point
// with the longest tube transit. A bank with no enabled points needs none.
func (c *Config) RestartPurge(b *Bank) (time.Duration, *Point, error) {
	var longest time.Duration
	var which *Point
	for i := range c.Site.Points {
		p := &c.Site.Points[i]
		if p.Bank != b.ID || !p.IsEnabled() {
			continue
		}
		d, err := calc.TubeTransit(p.Tube.LengthM, p.Tube.BoreMM, p.Tube.PurgeFlowLpm)
		if err != nil {
			return 0, nil, fmt.Errorf("point %s: %w", p.ID, err)
		}
		if which == nil || d > longest {
			longest, which = d, p
		}
	}
	return calc.RestartPurge(longest), which, nil
}

func sortedGases[V any](m map[Gas]V) []Gas {
	gs := make([]Gas, 0, len(m))
	for g := range m {
		gs = append(gs, g)
	}
	slices.Sort(gs)
	return gs
}

var cowardZones = []string{"explosive", "fuel-rich", "fuel-lean", "not-explosive"}

func (c *Config) validateAlarms(v *validator) {
	for _, name := range slices.Sorted(maps.Keys(c.Site.AlarmProfiles)) {
		prof := c.Site.AlarmProfiles[name]
		p := "site.alarm_profiles." + name
		for _, m := range slices.Sorted(maps.Keys(prof.Levels)) {
			mp := p + ".levels." + m
			if !slices.Contains(AlarmMetrics, m) {
				v.add(mp, "unknown metric (supported: %v)", AlarmMetrics)
				continue
			}
			lv := prof.Levels[m]
			if lv.Warning == nil && lv.Alarm == nil {
				v.add(mp, "needs warning and/or alarm")
			}
			for _, l := range []struct {
				name string
				l    *Limit
			}{{"warning", lv.Warning}, {"alarm", lv.Alarm}} {
				if l.l == nil {
					continue
				}
				if (l.l.Above == nil) == (l.l.Below == nil) {
					v.add(mp+"."+l.name, "set exactly one of above or below")
				}
				if l.l.Deadband < 0 {
					v.add(mp+"."+l.name+".deadband", "must not be negative")
				}
			}
			if r := lv.Adjust; r != nil {
				if r[0] > r[1] {
					v.add(mp+".adjust", "[%g, %g]: min above max", r[0], r[1])
				}
				for _, l := range []*Limit{lv.Warning, lv.Alarm} {
					if x := l.Threshold(); x != nil && (*x < r[0] || *x > r[1]) {
						v.add(mp, "level %g outside its adjust range [%g, %g]", *x, r[0], r[1])
					}
				}
			}
			if w, a := lv.Warning, lv.Alarm; w != nil && a != nil {
				switch {
				case w.Above != nil && a.Above != nil && *a.Above < *w.Above:
					v.add(mp, "alarm (above %g) is less severe than warning (above %g)", *a.Above, *w.Above)
				case w.Below != nil && a.Below != nil && *a.Below > *w.Below:
					v.add(mp, "alarm (below %g) is less severe than warning (below %g)", *a.Below, *w.Below)
				case (w.Above != nil) != (a.Above != nil):
					v.add(mp, "warning and alarm must both be above or both below")
				}
			}
		}
		if prof.Coward != nil {
			for _, z := range append(slices.Clone(prof.Coward.Warning), prof.Coward.Alarm...) {
				if !slices.Contains(cowardZones, z) {
					v.add(p+".coward", "unknown zone %q (supported: %v)", z, cowardZones)
				}
			}
		}
		if prof.Trajectory != nil && !(prof.Trajectory.HorizonH > 0) {
			v.add(p+".trajectory.horizon_h", "must be positive")
		}
	}
	for i, pt := range c.Site.Points {
		if pt.AlarmProfile != "" {
			if _, ok := c.Site.AlarmProfiles[pt.AlarmProfile]; !ok {
				v.add(fmt.Sprintf("site.points[%d].alarm_profile", i), "unknown profile %q", pt.AlarmProfile)
			}
		}
	}
}
