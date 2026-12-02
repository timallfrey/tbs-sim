package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Change is one difference between two configs, in words a reviewer can
// check (PLAN.md §15.2 step 4).
type Change struct {
	Section string `json:"section"` // Site, Topology, Points, Analysers, Timing and faults, Alarms, Last resort, Map, P&ID
	Item    string `json:"item"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
}

// Diff lists what changes going from the running config a to b. Both must
// come from Load or Parse.
func Diff(a, b *Config) []Change {
	var out []Change
	add := func(sec, item string, from, to any) {
		f, t := str(from), str(to)
		if f != t {
			out = append(out, Change{sec, item, f, t})
		}
	}

	add("Site", "Site ID", a.Site.ID, b.Site.ID)
	add("Site", "Name", a.Site.Name, b.Site.Name)
	add("Site", "Config version", a.Version, b.Version)

	// Topology: the bank arrangement first, as the headline.
	add("Topology", "Arrangement", arrangement(a), arrangement(b))
	banks := unionIDs(bankIDs(a), bankIDs(b))
	for _, id := range banks {
		ba, bb := a.Bank(id), b.Bank(id)
		item := "Bank " + id
		switch {
		case ba == nil:
			add("Topology", item, "", "added: "+bankSummary(b, bb))
			continue
		case bb == nil:
			add("Topology", item, "removed: "+bankSummary(a, ba), "")
			continue
		}
		add("Topology", item+" points", pointList(a, ba), pointList(b, bb))
		add("Topology", item+" options", optionSummary(a, ba), optionSummary(b, bb))
		add("Topology", item+" purge pumps", len(a.PurgeGroups(ba)), len(b.PurgeGroups(bb)))
		add("Topology", item+" cabinet", ba.Cabinet, bb.Cabinet)
		add("Analysers", item+" analysers", analyserSummary(ba), analyserSummary(bb))
		add("Analysers", item+" range switching", ba.RangeSwitch, bb.RangeSwitch)
		add("Timing and faults", item+" timing", ba.Timing, bb.Timing)
		add("Timing and faults", item+" fault thresholds", ba.Faults, bb.Faults)
		add("Analysers", item+" cal cylinders", ba.CalGases, bb.CalGases)
	}

	pa, pb := map[string]*Point{}, map[string]*Point{}
	for i := range a.Site.Points {
		pa[a.Site.Points[i].ID] = &a.Site.Points[i]
	}
	for i := range b.Site.Points {
		pb[b.Site.Points[i].ID] = &b.Site.Points[i]
	}
	for _, id := range unionIDs(slices.Collect(maps.Keys(pa)), slices.Collect(maps.Keys(pb))) {
		x, y := pa[id], pb[id]
		switch {
		case x == nil:
			add("Points", id, "", fmt.Sprintf("added: %q, bank %s port %d", y.Name, y.Bank, y.ManifoldPort))
			continue
		case y == nil:
			add("Points", id, fmt.Sprintf("removed: %q, bank %s port %d", x.Name, x.Bank, x.ManifoldPort), "")
			continue
		}
		add("Points", id+" bank and port", fmt.Sprintf("bank %s port %d (point %d)", x.Bank, x.ManifoldPort, x.Number), fmt.Sprintf("bank %s port %d (point %d)", y.Bank, y.ManifoldPort, y.Number))
		add("Points", id+" name", x.Name, y.Name)
		add("Points", id+" tube", x.Tube, y.Tube)
		add("Points", id+" tube fault band", a.TubeFaults(x), b.TubeFaults(y))
		add("Points", id+" enabled", x.IsEnabled(), y.IsEnabled())
		add("Points", id+" priority", x.Priority, y.Priority)
		add("Alarms", id+" alarm profile", profileName(x), profileName(y))
		add("Last resort", id+" class", x.Class, y.Class)
		add("Last resort", id+" limits", lrSummary(a.PointLastResort(x)), lrSummary(b.PointLastResort(y)))
		add("Map", id+" position", x.Map, y.Map)
		add("Map", id+" tube route", x.Route, y.Route)
	}

	for _, name := range unionIDs(slices.Collect(maps.Keys(a.Site.AlarmProfiles)), slices.Collect(maps.Keys(b.Site.AlarmProfiles))) {
		x, okx := a.Site.AlarmProfiles[name]
		y, oky := b.Site.AlarmProfiles[name]
		switch {
		case !okx:
			add("Alarms", "Profile "+name, "", "added")
		case !oky:
			add("Alarms", "Profile "+name, "removed", "")
		default:
			add("Alarms", "Profile "+name, x, y)
		}
	}
	la, lb := a.Site.LastResort, b.Site.LastResort
	if la == nil {
		la = &LastResort{}
	}
	if lb == nil {
		lb = &LastResort{}
	}
	add("Topology", "Last-resort beacon", la.Beacon, lb.Beacon)
	add("Last resort", "Hysteresis", la.Hysteresis, lb.Hysteresis)
	add("Last resort", "Minimum on-time (s)", la.MinOnS, lb.MinOnS)
	for _, name := range unionIDs(slices.Collect(maps.Keys(la.Classes)), slices.Collect(maps.Keys(lb.Classes))) {
		x, okx := la.Classes[name]
		y, oky := lb.Classes[name]
		switch {
		case !okx:
			add("Last resort", "Class "+name, "", "added: "+lrLimits(y))
		case !oky:
			add("Last resort", "Class "+name, "removed: "+lrLimits(x), "")
		default:
			add("Last resort", "Class "+name, lrLimits(x), lrLimits(y))
		}
	}
	add("Map", "Mine plan", a.Site.Map, b.Site.Map)
	add("Site", "Cabinets", a.Site.Cabinets, b.Site.Cabinets)
	add("Site", "Interface consumers", a.Site.InterfaceConsumers, b.Site.InterfaceConsumers)
	add("P&ID", "Layout overrides", a.Site.PID, b.Site.PID)
	return out
}

func str(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int, bool:
		return fmt.Sprint(x)
	}
	b, _ := json.Marshal(v)
	if string(b) == "null" || string(b) == "{}" || string(b) == "[]" {
		return ""
	}
	return string(b)
}

func bankIDs(c *Config) []string {
	var ids []string
	for _, b := range c.Site.Banks {
		ids = append(ids, b.ID)
	}
	return ids
}

// unionIDs merges two ID lists: a's order first, then b's new ones.
func unionIDs(a, b []string) []string {
	slices.Sort(a)
	slices.Sort(b)
	out := slices.Clone(a)
	for _, id := range b {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// arrangement is e.g. "2×20" or "1×10 + 1×12".
func arrangement(c *Config) string {
	var parts []string
	for i := range c.Site.Banks {
		parts = append(parts, fmt.Sprintf("%d", len(c.BankPoints(&c.Site.Banks[i]))))
	}
	if len(parts) > 0 && !slices.ContainsFunc(parts, func(p string) bool { return p != parts[0] }) {
		return fmt.Sprintf("%d×%s", len(parts), parts[0])
	}
	return strings.Join(parts, " + ")
}

func bankSummary(c *Config, b *Bank) string {
	return fmt.Sprintf("%d points, %s", len(c.BankPoints(b)), analyserSummary(b))
}

func pointList(c *Config, b *Bank) string {
	var ids []string
	for _, p := range c.Site.Points {
		if p.Bank == b.ID {
			ids = append(ids, fmt.Sprintf("%s@%d", p.ID, p.Number))
		}
	}
	slices.Sort(ids)
	return fmt.Sprintf("%d: %s", len(ids), strings.Join(ids, " "))
}

func optionSummary(c *Config, b *Bank) string {
	var o []string
	if b.HasBagPort() {
		o = append(o, "bag port")
	}
	if c.HasGC(b) {
		o = append(o, "GC tap")
	}
	if b.Plant != nil && b.Plant.Crossover != "" {
		o = append(o, "crossover to "+b.Plant.Crossover)
	}
	o = append(o, "cal: "+strings.Join(b.FittedCalGases(), ", "))
	return strings.Join(o, "; ")
}

func analyserSummary(b *Bank) string {
	var s []string
	for _, a := range b.Analysers {
		s = append(s, fmt.Sprintf("%s (%s %s)", a.ID, a.Model, a.Range))
	}
	return strings.Join(s, ", ")
}

func profileName(p *Point) string {
	if p.AlarmProfile == "" {
		return "default"
	}
	return p.AlarmProfile
}

// lrSummary is a point's effective last-resort limits in words.
func lrSummary(r PointLR) string {
	if !r.Enabled {
		return "none"
	}
	return lrLimits(r.Limits)
}

func lrLimits(l LRLimits) string {
	var s []string
	if l.COPpm != nil {
		s = append(s, fmt.Sprintf("CO ≥ %g ppm", *l.COPpm))
	}
	if l.CH4Pct != nil {
		s = append(s, fmt.Sprintf("CH4 ≥ %g %%", *l.CH4Pct))
	}
	if l.O2Pct != nil {
		s = append(s, fmt.Sprintf("O2 ≤ %g %%", *l.O2Pct))
	}
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ", ")
}
