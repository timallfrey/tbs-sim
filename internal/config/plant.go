package config

import (
	"fmt"
	"slices"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

// Plant hardware: the analyser-room devices and instruments each bank has
// (PLAN.md §9 "System Maintenance mimic"). Every fitted bank slot has the
// standard program's set (contract.StandardBankDevices); BankOptions and
// PlantSpec say what is fitted. Numbers follow the IO layout rule (PLAN.md
// §6.6), which the PLC program and the app both follow.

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
	DevLRBeacon       = "lr_beacon" // site device: last-resort beacon/siren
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

// BankOptions are a bank slot's optional equipment (PLAN.md §4.2). The GC
// tap comes from site.gc_pod and the crossover from plant.crossover.
type BankOptions struct {
	// BagPort fits the bag-in and bag-out ports. Default true.
	BagPort *bool `yaml:"bag_port" json:"bag_port,omitempty"`
	// Cal lists the fitted cal gas and reference air inlets (CalGasNames).
	// Default: all of them.
	Cal []string `yaml:"cal" json:"cal,omitempty"`
}

// HasBagPort reports whether the bank has the bag-in/bag-out ports.
func (b *Bank) HasBagPort() bool {
	return b.Options == nil || b.Options.BagPort == nil || *b.Options.BagPort
}

// FittedCalGases returns the bank's fitted cal gas inlets, in CalGasNames order.
func (b *Bank) FittedCalGases() []string {
	if b.Options == nil || b.Options.Cal == nil {
		return CalGasNames
	}
	var out []string
	for _, g := range CalGasNames {
		if slices.Contains(b.Options.Cal, g) {
			out = append(out, g)
		}
	}
	return out
}

// HasGC reports whether the bank has a GC tap.
func (c *Config) HasGC(b *Bank) bool {
	return c.Site.GCPod != nil && slices.Contains(c.Site.GCPod.Banks, b.ID)
}

// Device IDs and labels for each standard bank device position. IDs are our
// own descriptive scheme, prefixed with the bank ID.
var bankDeviceNames = map[contract.BankDevice]struct{ id, kind, gas, label string }{
	contract.BankDevSamplePump: {"SAMPLE-PUMP", DevSamplePump, "", "Sample pump"},
	contract.BankDevInlet:      {"SAMPLE-INLET", DevSampleInlet, "", "Sample inlet"},
	contract.BankDevZero:       {"ZERO", DevCalZero, CalZero, "Zero gas"},
	contract.BankDevSpanCO:     {"SPAN-CO", DevCalSpan, CalSpanCO, "CO span"},
	contract.BankDevSpanCO2:    {"SPAN-CO2", DevCalSpan, CalSpanCO2, "CO2 span"},
	contract.BankDevSpanCH4:    {"SPAN-CH4", DevCalSpan, CalSpanCH4, "CH4 span"},
	contract.BankDevAirAR:      {"AIR-AR", DevRefAir, CalAirAR, "Analyser-room air"},
	contract.BankDevAirPR:      {"AIR-PR", DevRefAir, CalAirPR, "Pump-room air"},
	contract.BankDevBagIn:      {"BAG-IN", DevBagIn, "", "Bag in select"},
	contract.BankDevBagOut:     {"BAG-OUT", DevBagOut, "", "Bag out select"},
	contract.BankDevGC:         {"GC", DevGC, "", "To GC"},
	contract.BankDevCrossover:  {"CROSSOVER", DevCrossover, "", "Crossover"},
	contract.BankDevBypass:     {"BYPASS", DevAnalyserBypass, "", "Analyser bypass"},
	contract.BankDevCondensate: {"CONDENSATE", DevCondensate, "", "Condensate pump"},
	contract.BankDevCooler:     {"COOLER", DevCooler, "", "Gas cooler"},
}

// PlantDevices returns every fitted device in TBS_Device number order.
// Numbers follow the IO layout rule (contract numbering.go): point N's
// valve is device N, and each bank slot owns a fixed block, so a device's
// number never depends on the rest of the topology.
func (c *Config) PlantDevices() []PlantDevice {
	var out []PlantDevice
	for _, p := range c.Site.Points {
		out = append(out, PlantDevice{Number: int(contract.PointValveDevice(int32(p.Number))), ID: "PV-" + p.ID,
			Kind: DevPointValve, Bank: p.Bank, Point: p.ID, Label: p.ID + " select valve"})
	}
	prm := c.TopologyParams()
	for i := range c.Site.Banks {
		b := &c.Site.Banks[i]
		bn := int32(b.Number)
		groups := c.PurgeGroups(b)
		for _, sd := range contract.StandardBankDevices {
			if !prm.DeviceFitted(bn, sd) {
				continue
			}
			d := PlantDevice{Number: int(contract.BankDeviceNumber(bn, sd.Pos)), Bank: b.ID, HasFb: sd.HasFb}
			if sd.Kind == contract.DevicePurgePump {
				pts := groups[sd.Group-1]
				d.ID, d.Kind, d.Group, d.Points = fmt.Sprintf("%s-PURGE-%d", b.ID, sd.Group), DevPurgePump, int(sd.Group), pts
				d.Label = fmt.Sprintf("Purge pump %d", sd.Group)
				if len(pts) > 0 {
					d.Label += fmt.Sprintf(" (%s–%s)", pts[0], pts[len(pts)-1])
				}
			} else {
				n := bankDeviceNames[sd.Pos]
				d.ID, d.Kind, d.Gas, d.Label = b.ID+"-"+n.id, n.kind, n.gas, n.label
				if sd.Kind == contract.DeviceCrossover {
					d.Target = b.Plant.Crossover
					d.Label = "Crossover to bank " + d.Target
				}
			}
			out = append(out, d)
		}
	}
	if c.HasLRBeacon() {
		out = append(out, PlantDevice{Number: contract.DeviceLRBeaconNumber, ID: "LR-BEACON", Kind: DevLRBeacon, Label: "Last-resort beacon/siren"})
	}
	slices.SortFunc(out, func(a, b PlantDevice) int { return a.Number - b.Number })
	return out
}

// TopologyParams returns a parameter block holding only the config's
// topology members (PLAN.md §6.5): banks and analysers fitted, options,
// crossovers, purge pumps, each point's bank and purge group, and the site
// options (the last-resort beacon). Params
// fills in the rest.
func (c *Config) TopologyParams() *contract.Params {
	var p contract.Params
	if c.HasLRBeacon() {
		p.Site.Options |= contract.SiteOptionLRBeacon
	}
	for i := range c.Site.Banks {
		b := &c.Site.Banks[i]
		groups := c.PurgeGroups(b)
		bp := &p.Bank[b.Number-1]
		bp.Fitted = true
		for _, a := range b.Analysers {
			bp.AnalyserFitted[a.Slot-1] = true
		}
		bp.Options = c.BankOptionBits(b)
		if b.Plant != nil && b.Plant.Crossover != "" {
			if x := c.Bank(b.Plant.Crossover); x != nil {
				bp.CrossoverBank = int32(x.Number)
			}
		}
		bp.PurgePumps = int32(len(groups))
		for g, ids := range groups {
			for _, id := range ids {
				if pt := c.Point(id); pt != nil && pt.Number > 0 {
					pp := &p.Point[pt.Number-1]
					pp.Fitted, pp.Bank, pp.PurgeGroup = true, int32(b.Number), int32(g+1)
				}
			}
		}
	}
	return &p
}

// PlantInstruments returns every equipment instrument in TBS_Analog number
// order, numbered by the IO layout rule.
func (c *Config) PlantInstruments() []PlantInstrument {
	var out []PlantInstrument
	for i := range c.Site.Banks {
		b := &c.Site.Banks[i]
		bn := int32(b.Number)
		out = append(out,
			PlantInstrument{Number: int(contract.BankAnalogNumber(bn, contract.BankAnSampleVacuum)), ID: b.ID + "-PT-SAMPLE", Kind: InstVacuum, Bank: b.ID, Role: "sample_line", Unit: "kPa", Label: "Sample line vacuum"},
			PlantInstrument{Number: int(contract.BankAnalogNumber(bn, contract.BankAnMassFlow)), ID: b.ID + "-FT-MASS", Kind: InstMassFlow, Bank: b.ID, Role: "mass_flow", Unit: "L/h", Label: "Mass flow"})
		for g := range c.PurgeGroups(b) {
			out = append(out, PlantInstrument{Number: int(contract.BankAnalogNumber(bn, contract.BankAnPurgeVacuum1+contract.BankAnalog(g))),
				ID: fmt.Sprintf("%s-PT-PURGE-%d", b.ID, g+1), Kind: InstVacuum, Bank: b.ID, Group: g + 1, Role: "purge", Unit: "kPa", Label: fmt.Sprintf("Purge %d vacuum", g+1)})
		}
	}
	out = append(out,
		PlantInstrument{Number: contract.AnalogAnalyserRoomTemp, ID: "TT-ANALYSER-ROOM", Kind: InstTemperature, Role: "analyser_room", Unit: "°C", Label: "Analyser room temperature"},
		PlantInstrument{Number: contract.AnalogElectricalRoomTemp, ID: "TT-ELECTRICAL-ROOM", Kind: InstTemperature, Role: "electrical_room", Unit: "°C", Label: "Electrical room temperature"})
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
		if o := b.Options; o != nil {
			for j, g := range o.Cal {
				if !slices.Contains(CalGasNames, g) {
					v.add(fmt.Sprintf("%s.options.cal[%d]", p, j), "unknown cal gas %q (supported: %v)", g, CalGasNames)
				} else if slices.Index(o.Cal, g) != j {
					v.add(fmt.Sprintf("%s.options.cal[%d]", p, j), "%q listed twice", g)
				}
			}
		}
		for name, comp := range b.CalGases {
			if _, ok := defaultCalGases[name]; !ok {
				v.add(p+".cal_gases."+name, "unknown cal gas (supported: %v)", CalGasNames)
			} else if !slices.Contains(b.FittedCalGases(), name) {
				v.add(p+".cal_gases."+name, "the bank has no %s inlet (options.cal)", name)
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
}
