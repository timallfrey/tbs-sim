package config

import (
	"fmt"
	"slices"
)

// Plant hardware: the analyser-room devices and instruments each bank has
// (PLAN.md §9 "System Maintenance mimic"). Every bank gets the standard set
// below; PlantSpec adjusts it. The order of PlantDevices and
// PlantInstruments defines the TBS_Device / TBS_Analog numbering, which
// the PLC's hardware build and the app both derive from here.

// PlantSpec adjusts a bank's standard plant.
type PlantSpec struct {
	// PurgeGroups lists the points each purge pump serves. Default: groups
	// of up to 10 in manifold port order.
	PurgeGroups [][]string `yaml:"purge_groups" json:"purge_groups"`
	// Crossover, if set, is the bank whose sample header this bank's
	// crossover valve connects to.
	Crossover string `yaml:"crossover" json:"crossover"`
}

// MaxPurgeGroups is the most purge pumps a bank may have.
const MaxPurgeGroups = 4

// Device kinds (config names).
const (
	DevPointValve     = "point_valve"
	DevSamplePump     = "sample_pump"
	DevPurgePump      = "purge_pump"
	DevSampleInlet    = "sample_inlet"
	DevCalZero        = "cal_zero"
	DevCalSpan        = "cal_span"
	DevRefAir         = "ref_air"
	DevBagIn          = "bag_in"
	DevBagOut         = "bag_out"
	DevGC             = "gc"
	DevCrossover      = "crossover"
	DevAnalyserBypass = "analyser_bypass"
	DevCondensate     = "condensate_pump"
	DevCooler         = "cooler"
)

// Cal gas names (also the CalGases keys).
const (
	CalZero    = "zero"
	CalSpanCO  = "span_co"
	CalSpanCO2 = "span_co2"
	CalSpanCH4 = "span_ch4"
	CalAirAR   = "air_analyser_room"
	CalAirPR   = "air_pump_room"
)

// PlantDevice is one device. Number is its 1-based TBS_Device number.
type PlantDevice struct {
	Number int      `json:"number"`
	ID     string   `json:"id"`
	Kind   string   `json:"kind"`
	Bank   string   `json:"bank"`
	Point  string   `json:"point,omitempty"`  // point_valve
	Gas    string   `json:"gas,omitempty"`    // cal_zero, cal_span, ref_air: the cal gas name
	Group  int      `json:"group,omitempty"`  // purge_pump: 1-based group
	Points []string `json:"points,omitempty"` // purge_pump: the points it serves
	Target string   `json:"target,omitempty"` // crossover: the other bank
	HasFb  bool     `json:"has_fb"`
	Label  string   `json:"label"`
}

// Instrument kinds (config names).
const (
	InstVacuum      = "vacuum"
	InstMassFlow    = "mass_flow"
	InstTemperature = "temperature"
)

// PlantInstrument is one equipment instrument. Number is its 1-based
// TBS_Analog number.
type PlantInstrument struct {
	Number int    `json:"number"`
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Bank   string `json:"bank,omitempty"` // "" = site-wide
	Group  int    `json:"group,omitempty"`
	Role   string `json:"role"` // sample_line, purge, mass_flow, analyser_room, electrical_room
	Unit   string `json:"unit"`
	Label  string `json:"label"`
}

// PurgeGroups returns a bank's purge groups (explicit or default).
func (c *Config) PurgeGroups(b *Bank) [][]string {
	if b.Plant != nil && len(b.Plant.PurgeGroups) > 0 {
		return b.Plant.PurgeGroups
	}
	var ids []string
	for port := 1; port <= b.ManifoldPorts; port++ {
		for _, p := range c.Site.Points {
			if p.Bank == b.ID && p.ManifoldPort == port {
				ids = append(ids, p.ID)
			}
		}
	}
	var groups [][]string
	for len(ids) > 0 {
		n := min(10, len(ids))
		groups = append(groups, ids[:n])
		ids = ids[n:]
	}
	return groups
}

var spanLabel = map[string]string{CalSpanCO: "CO span", CalSpanCO2: "CO2 span", CalSpanCH4: "CH4 span"}

// PlantDevices returns every device, numbered.
func (c *Config) PlantDevices() []PlantDevice {
	var out []PlantDevice
	add := func(d PlantDevice) {
		d.Number = len(out) + 1
		out = append(out, d)
	}
	for i := range c.Site.Banks {
		b := &c.Site.Banks[i]
		for port := 1; port <= b.ManifoldPorts; port++ {
			for _, p := range c.Site.Points {
				if p.Bank == b.ID && p.ManifoldPort == port {
					add(PlantDevice{ID: "PV-" + p.ID, Kind: DevPointValve, Bank: b.ID, Point: p.ID, Label: p.ID + " select valve"})
				}
			}
		}
		id := func(s string) string { return b.ID + "-" + s }
		add(PlantDevice{ID: id("SAMPLE-PUMP"), Kind: DevSamplePump, Bank: b.ID, HasFb: true, Label: "Sample pump"})
		for g, pts := range c.PurgeGroups(b) {
			lbl := fmt.Sprintf("Purge pump %d", g+1)
			if len(pts) > 0 {
				lbl += fmt.Sprintf(" (%s–%s)", pts[0], pts[len(pts)-1])
			}
			add(PlantDevice{ID: id(fmt.Sprintf("PURGE-%d", g+1)), Kind: DevPurgePump, Bank: b.ID, Group: g + 1, Points: pts, HasFb: true, Label: lbl})
		}
		add(PlantDevice{ID: id("SAMPLE-INLET"), Kind: DevSampleInlet, Bank: b.ID, HasFb: true, Label: "Sample inlet"})
		add(PlantDevice{ID: id("ZERO"), Kind: DevCalZero, Bank: b.ID, Gas: CalZero, HasFb: true, Label: "Zero gas"})
		for _, g := range []string{CalSpanCO, CalSpanCO2, CalSpanCH4} {
			add(PlantDevice{ID: id("SPAN-" + map[string]string{CalSpanCO: "CO", CalSpanCO2: "CO2", CalSpanCH4: "CH4"}[g]), Kind: DevCalSpan, Bank: b.ID, Gas: g, HasFb: true, Label: spanLabel[g]})
		}
		add(PlantDevice{ID: id("AIR-AR"), Kind: DevRefAir, Bank: b.ID, Gas: CalAirAR, HasFb: true, Label: "Analyser-room air"})
		add(PlantDevice{ID: id("AIR-PR"), Kind: DevRefAir, Bank: b.ID, Gas: CalAirPR, HasFb: true, Label: "Pump-room air"})
		add(PlantDevice{ID: id("BAG-IN"), Kind: DevBagIn, Bank: b.ID, HasFb: true, Label: "Bag in select"})
		add(PlantDevice{ID: id("BAG-OUT"), Kind: DevBagOut, Bank: b.ID, HasFb: true, Label: "Bag out select"})
		if c.Site.GCPod != nil && slices.Contains(c.Site.GCPod.Banks, b.ID) {
			add(PlantDevice{ID: id("GC"), Kind: DevGC, Bank: b.ID, HasFb: true, Label: "To GC"})
		}
		if b.Plant != nil && b.Plant.Crossover != "" {
			add(PlantDevice{ID: id("CROSSOVER"), Kind: DevCrossover, Bank: b.ID, Target: b.Plant.Crossover, HasFb: true, Label: "Crossover to bank " + b.Plant.Crossover})
		}
		add(PlantDevice{ID: id("BYPASS"), Kind: DevAnalyserBypass, Bank: b.ID, HasFb: true, Label: "Analyser bypass"})
		add(PlantDevice{ID: id("CONDENSATE"), Kind: DevCondensate, Bank: b.ID, HasFb: true, Label: "Condensate pump"})
		add(PlantDevice{ID: id("COOLER"), Kind: DevCooler, Bank: b.ID, HasFb: true, Label: "Gas cooler"})
	}
	return out
}

// PlantInstruments returns every equipment instrument, numbered.
func (c *Config) PlantInstruments() []PlantInstrument {
	var out []PlantInstrument
	add := func(in PlantInstrument) {
		in.Number = len(out) + 1
		out = append(out, in)
	}
	for i := range c.Site.Banks {
		b := &c.Site.Banks[i]
		add(PlantInstrument{ID: b.ID + "-PT-SAMPLE", Kind: InstVacuum, Bank: b.ID, Role: "sample_line", Unit: "kPa", Label: "Sample line vacuum"})
		add(PlantInstrument{ID: b.ID + "-FT-MASS", Kind: InstMassFlow, Bank: b.ID, Role: "mass_flow", Unit: "L/h", Label: "Mass flow"})
		for g := range c.PurgeGroups(b) {
			add(PlantInstrument{ID: fmt.Sprintf("%s-PT-PURGE-%d", b.ID, g+1), Kind: InstVacuum, Bank: b.ID, Group: g + 1, Role: "purge", Unit: "kPa", Label: fmt.Sprintf("Purge %d vacuum", g+1)})
		}
	}
	add(PlantInstrument{ID: "TT-ANALYSER-ROOM", Kind: InstTemperature, Role: "analyser_room", Unit: "°C", Label: "Analyser room temperature"})
	add(PlantInstrument{ID: "TT-ELECTRICAL-ROOM", Kind: InstTemperature, Role: "electrical_room", Unit: "°C", Label: "Electrical room temperature"})
	return out
}

// Device returns a device by ID, or nil.
func (c *Config) Device(id string) *PlantDevice {
	for _, d := range c.PlantDevices() {
		if d.ID == id {
			return &d
		}
	}
	return nil
}

// Default cal gas cylinders (single component in nitrogen) and reference air.
// VERIFY: cylinder concentrations used on site (PLAN.md §12).
var defaultCalGases = map[string]map[Gas]float64{
	CalZero:    {CO: 0, CO2: 0, CH4: 0, O2: 0},
	CalSpanCO:  {CO: 800, CO2: 0, CH4: 0, O2: 0},
	CalSpanCO2: {CO: 0, CO2: 1.6, CH4: 0, O2: 0},
	CalSpanCH4: {CO: 0, CO2: 0, CH4: 4.0, O2: 0},
	CalAirAR:   {CO: 0, CO2: 0.04, CH4: 0, O2: 20.95},
	CalAirPR:   {CO: 0, CO2: 0.04, CH4: 0, O2: 20.95},
}

// CalGasNames lists the cal gases in display order.
var CalGasNames = []string{CalZero, CalSpanCO, CalSpanCO2, CalSpanCH4, CalAirAR, CalAirPR}

// CalGas returns a bank's composition for a cal gas: the bank's cal_gases
// entry, else the default. ok is false for an unknown name.
func (c *Config) CalGas(b *Bank, name string) (map[Gas]float64, bool) {
	def, ok := defaultCalGases[name]
	if !ok {
		return nil, false
	}
	out := map[Gas]float64{}
	for g, v := range def {
		out[g] = v
	}
	for g, v := range b.CalGases[name] {
		out[g] = v
	}
	return out, true
}

func (c *Config) validatePlant(v *validator) {
	for i := range c.Site.Banks {
		b := &c.Site.Banks[i]
		p := fmt.Sprintf("site.banks[%d]", i)
		for name, comp := range b.CalGases {
			if _, ok := defaultCalGases[name]; !ok {
				v.add(p+".cal_gases."+name, "unknown cal gas (supported: %v)", CalGasNames)
			}
			for g, val := range comp {
				if !slices.Contains(AnalyserGases, g) || val < 0 {
					v.add(p+".cal_gases."+name, "bad entry %s: %g", g, val)
				}
			}
		}
		if b.Plant == nil {
			continue
		}
		if x := b.Plant.Crossover; x != "" && (x == b.ID || c.Bank(x) == nil) {
			v.add(p+".plant.crossover", "%q must be another bank", x)
		}
		if g := b.Plant.PurgeGroups; len(g) > 0 {
			if len(g) > MaxPurgeGroups {
				v.add(p+".plant.purge_groups", "%d groups; at most %d", len(g), MaxPurgeGroups)
			}
			seen := map[string]bool{}
			for _, grp := range g {
				for _, id := range grp {
					pt := c.Point(id)
					switch {
					case pt == nil || pt.Bank != b.ID:
						v.add(p+".plant.purge_groups", "point %q is not in bank %s", id, b.ID)
					case seen[id]:
						v.add(p+".plant.purge_groups", "point %s in two groups", id)
					}
					seen[id] = true
				}
			}
			for _, pt := range c.Site.Points {
				if pt.Bank == b.ID && !seen[pt.ID] {
					v.add(p+".plant.purge_groups", "point %s has no purge pump", pt.ID)
				}
			}
		}
	}
	if n := len(c.PlantDevices()); n > 128 {
		v.add("site.banks", "plant has %d devices; the tag contract allows 128", n)
	}
	if n := len(c.PlantInstruments()); n > 32 {
		v.add("site.banks", "plant has %d instruments; the tag contract allows 32", n)
	}
}
