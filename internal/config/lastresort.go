package config

import (
	"fmt"
	"maps"
	"slices"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

// LastResort is the PLC's last-resort limits (PLAN.md §19 layer 1):
// engineering config, pushed to the PLC as parameters. Each point's class
// says which limits apply and at what level; a point may override a value
// or turn its limits off. They must sit outside the point's normal alarm
// levels (including the range operators may move those within), so they
// trip only on genuine extremes.
//
// VERIFY: every value is a placeholder until the domain team and the
// mine's trigger-action response plan supply them (PLAN.md §12).
type LastResort struct {
	// Beacon fits the local beacon/siren output (a site device).
	Beacon     bool                `yaml:"beacon" json:"beacon"`
	Hysteresis LRHysteresis        `yaml:"hysteresis" json:"hysteresis"`
	MinOnS     int                 `yaml:"min_on_s" json:"min_on_s"`
	Classes    map[string]LRLimits `yaml:"classes" json:"classes"`
}

// LRHysteresis is how far back past a limit a reading must be to clear it.
type LRHysteresis struct {
	COPpm  float64 `yaml:"co_ppm" json:"co_ppm"`
	CH4Pct float64 `yaml:"ch4_pct" json:"ch4_pct"`
	O2Pct  float64 `yaml:"o2_pct" json:"o2_pct"`
}

// LRLimits are a class's limits; nil = that limit doesn't apply.
type LRLimits struct {
	COPpm  *float64 `yaml:"co_ppm" json:"co_ppm,omitempty"`   // high-high
	CH4Pct *float64 `yaml:"ch4_pct" json:"ch4_pct,omitempty"` // high-high
	O2Pct  *float64 `yaml:"o2_pct" json:"o2_pct,omitempty"`   // low-low
}

// LROverride changes a point's class limits. Values may only be given for
// limits the class applies.
type LROverride struct {
	Enabled *bool    `yaml:"enabled" json:"enabled,omitempty"` // false = no limits on this point
	COPpm   *float64 `yaml:"co_ppm" json:"co_ppm,omitempty"`
	CH4Pct  *float64 `yaml:"ch4_pct" json:"ch4_pct,omitempty"`
	O2Pct   *float64 `yaml:"o2_pct" json:"o2_pct,omitempty"`
}

// PointLR is a point's effective last-resort limits.
type PointLR struct {
	Class   string   `json:"class"`
	Enabled bool     `json:"enabled"`
	Limits  LRLimits `json:"limits"`
}

// Apply returns the contract LRGas bits of the limits that apply.
func (l LRLimits) Apply() int32 {
	var a int32
	if l.COPpm != nil {
		a |= contract.LRCO
	}
	if l.CH4Pct != nil {
		a |= contract.LRCH4
	}
	if l.O2Pct != nil {
		a |= contract.LRO2
	}
	return a
}

// PointLastResort returns a point's effective limits: its class's, with
// its overrides. Disabled when the site has none, the class applies none,
// or the point turns them off.
func (c *Config) PointLastResort(p *Point) PointLR {
	r := PointLR{Class: p.Class}
	lr := c.Site.LastResort
	if lr == nil {
		return r
	}
	cl, ok := lr.Classes[p.Class]
	if !ok {
		return r
	}
	r.Limits = cl
	if o := p.LastResort; o != nil {
		if o.COPpm != nil && cl.COPpm != nil {
			r.Limits.COPpm = o.COPpm
		}
		if o.CH4Pct != nil && cl.CH4Pct != nil {
			r.Limits.CH4Pct = o.CH4Pct
		}
		if o.O2Pct != nil && cl.O2Pct != nil {
			r.Limits.O2Pct = o.O2Pct
		}
	}
	r.Enabled = r.Limits.Apply() != 0 && (p.LastResort == nil || p.LastResort.Enabled == nil || *p.LastResort.Enabled)
	return r
}

func (c *Config) validateLastResort(v *validator) {
	lr := c.Site.LastResort
	if lr == nil {
		for i, pt := range c.Site.Points {
			if pt.LastResort != nil {
				v.add(fmt.Sprintf("site.points[%d].last_resort", i), "set without site.last_resort")
			}
		}
		return
	}
	p := "site.last_resort"
	v.limit(p+".hysteresis.co_ppm", lr.Hysteresis.COPpm, contract.LimitLRHystCO)
	v.limit(p+".hysteresis.ch4_pct", lr.Hysteresis.CH4Pct, contract.LimitLRHystCH4)
	v.limit(p+".hysteresis.o2_pct", lr.Hysteresis.O2Pct, contract.LimitLRHystO2)
	v.limit(p+".min_on_s", float64(lr.MinOnS), contract.LimitLRMinOnS)
	if len(lr.Classes) == 0 {
		v.add(p+".classes", "at least one point class is required")
	}
	for _, name := range slices.Sorted(maps.Keys(lr.Classes)) {
		validateLRLimits(v, p+".classes."+name, lr.Classes[name])
	}
	for i := range c.Site.Points {
		pt := &c.Site.Points[i]
		pp := fmt.Sprintf("site.points[%d]", i)
		cl, ok := lr.Classes[pt.Class]
		switch {
		case pt.Class == "":
			v.add(pp+".class", "a point class is required (one of %v)", slices.Sorted(maps.Keys(lr.Classes)))
			continue
		case !ok:
			v.add(pp+".class", "unknown class %q (one of %v)", pt.Class, slices.Sorted(maps.Keys(lr.Classes)))
			continue
		}
		if o := pt.LastResort; o != nil {
			for _, g := range []struct {
				name        string
				over, class *float64
			}{{"co_ppm", o.COPpm, cl.COPpm}, {"ch4_pct", o.CH4Pct, cl.CH4Pct}, {"o2_pct", o.O2Pct, cl.O2Pct}} {
				if g.over != nil && g.class == nil {
					v.add(pp+".last_resort."+g.name, "class %q has no %s limit to override", pt.Class, g.name)
				}
			}
			validateLRLimits(v, pp+".last_resort", LRLimits{o.COPpm, o.CH4Pct, o.O2Pct})
		}
		eff := c.PointLastResort(pt)
		if !eff.Enabled {
			continue
		}
		prof := c.PointAlarmProfile(pt)
		outside := func(gas, metric, unit string, limit *float64, above bool) {
			if limit == nil || prof == nil {
				return
			}
			lv, ok := prof.Levels[metric]
			if !ok {
				return
			}
			worst, what := normalExtreme(lv, above)
			if worst == nil {
				return
			}
			if above && *limit <= *worst || !above && *limit >= *worst {
				side := "above"
				if !above {
					side = "below"
				}
				v.add(pp+".last_resort", "%s last-resort limit %g %s must be %s the point's normal alarm levels (%s %g %s in profile %q): it would trip on ordinary alarms",
					gas, *limit, unit, side, what, *worst, unit, profileName(pt))
			}
		}
		outside("CO", "co_ppm", "ppm", eff.Limits.COPpm, true)
		outside("CH4", "ch4_pct", "%", eff.Limits.CH4Pct, true)
		outside("O2", "o2_pct", "%", eff.Limits.O2Pct, false)
	}
}

func validateLRLimits(v *validator, p string, l LRLimits) {
	if l.COPpm != nil {
		v.limit(p+".co_ppm", *l.COPpm, contract.LimitLRCOPpm)
	}
	if l.CH4Pct != nil {
		v.limit(p+".ch4_pct", *l.CH4Pct, contract.LimitLRCH4Pct)
	}
	if l.O2Pct != nil {
		v.limit(p+".o2_pct", *l.O2Pct, contract.LimitLRO2Pct)
	}
}

// normalExtreme is the most extreme level a metric's normal alarms can be
// set to: the highest "above" level (or the top of its adjust range), or
// the lowest "below" level (or the bottom of its adjust range).
func normalExtreme(lv MetricLevels, above bool) (*float64, string) {
	var worst *float64
	what := ""
	for _, l := range []struct {
		name string
		l    *Limit
	}{{"warning", lv.Warning}, {"alarm", lv.Alarm}} {
		if l.l == nil {
			continue
		}
		x := l.l.Below
		if above {
			x = l.l.Above
		}
		if x != nil && (worst == nil || above && *x > *worst || !above && *x < *worst) {
			worst, what = x, l.name+" at"
		}
	}
	if r := lv.Adjust; r != nil && worst != nil {
		if above && r[1] > *worst {
			worst, what = &r[1], "adjustable up to"
		}
		if !above && r[0] < *worst {
			worst, what = &r[0], "adjustable down to"
		}
	}
	return worst, what
}
