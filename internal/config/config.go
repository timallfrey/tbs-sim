// Package config is the master site configuration (PLAN.md §5): topology,
// per-point data, and the values the app pushes to the PLC as parameters.
// Everything topological lives here; nothing is hard-coded to one layout.
package config

// Config is one site configuration file.
type Config struct {
	// Version is the master config version, pushed to the PLC as
	// ConfigVersion. Bump it on every change.
	Version int  `yaml:"version"`
	Site    Site `yaml:"site"`
}

// Site describes one tube bundle installation.
type Site struct {
	Name               string              `yaml:"name"`
	Cabinets           []Cabinet           `yaml:"cabinets"`
	Banks              []Bank              `yaml:"banks"`  // 1..4
	Points             []Point             `yaml:"points"` // ≤ 40 total
	InterfaceConsumers []InterfaceConsumer `yaml:"interface_consumers"`
	GCPod              *GCPod              `yaml:"gc_pod"` // optional module
}

// Cabinet is a control cabinet on the non-hazardous side.
type Cabinet struct {
	ID   string `yaml:"id"`
	Name string `yaml:"name"`
}

// Bank is a selector manifold with its own sample pump and analysers.
type Bank struct {
	ID            string `yaml:"id"`
	Name          string `yaml:"name"`
	Cabinet       string `yaml:"cabinet"`
	ManifoldPorts int    `yaml:"manifold_ports"` // physical ports on the manifold

	Analysers []Analyser `yaml:"analysers"` // 1..2

	// RangeSwitch says how to pick the reported value for each gas measured
	// by both analysers. Required for every such gas; only valid with 2.
	RangeSwitch map[Gas]RangeSwitch `yaml:"range_switch"`

	// Sequence lists every point in the bank in sampling order. Optional;
	// the default is manifold port order.
	Sequence []string `yaml:"sequence"`

	Timing Timing     `yaml:"timing"`
	Faults BankFaults `yaml:"faults"`

	Number int `yaml:"-"` // 1-based bank number in the tag contract
}

// Range is an analyser's role within its bank.
type Range string

const (
	RangeLow    Range = "low"
	RangeHigh   Range = "high"
	RangeSingle Range = "single" // the bank's only analyser
)

// Analyser is one gas analyser.
type Analyser struct {
	ID    string           `yaml:"id"`
	Model string           `yaml:"model"`
	Range Range            `yaml:"range"`
	Gases map[Gas]GasRange `yaml:"gases"`

	Number int `yaml:"-"` // 1-based analyser number in the tag contract
	Slot   int `yaml:"-"` // 1 or 2 within its bank
}

// Gas is an analysed gas, as carried in the tag contract.
type Gas string

const (
	CO  Gas = "CO"
	CO2 Gas = "CO2"
	CH4 Gas = "CH4"
	O2  Gas = "O2"
)

// AnalyserGases lists the gases the tag contract carries, in display order.
var AnalyserGases = []Gas{CO, CO2, CH4, O2}

// Unit is a concentration unit.
type Unit string

const (
	PPM     Unit = "ppm"
	Percent Unit = "%"
)

// ContractUnit is the unit the tag contract uses for g.
func (g Gas) ContractUnit() Unit {
	if g == CO {
		return PPM
	}
	return Percent
}

// GasRange is an analyser's measuring range for one gas.
type GasRange struct {
	Min  float64 `yaml:"min"`
	Max  float64 `yaml:"max"`
	Unit Unit    `yaml:"unit"`
}

// RangeSwitch is either a hysteresis pair (report low range until ToHigh is
// reached, then high range until the value falls below ToLow) or a fixed
// choice (Use) for gases where switching is meaningless, e.g. identical O2
// ranges.
type RangeSwitch struct {
	ToHigh *float64 `yaml:"to_high"`
	ToLow  *float64 `yaml:"to_low"`
	Use    Range    `yaml:"use"` // low or high
}

// Timing is a bank's sequencing times, pushed to the PLC.
type Timing struct {
	FlushS            int `yaml:"flush_s"`
	StabiliseS        int `yaml:"stabilise_s"`
	ReadWindowS       int `yaml:"read_window_s"`
	RestartStabiliseS int `yaml:"restart_stabilise_s"`
	ManualTimeoutS    int `yaml:"manual_timeout_s"`
}

// BankFaults are a bank's fault thresholds, pushed to the PLC.
type BankFaults struct {
	SampleFlowMinLpm float64    `yaml:"sample_flow_min_lpm"`
	SampleFlowDelayS int        `yaml:"sample_flow_delay_s"`
	Tube             TubeFaults `yaml:"tube"` // defaults for every tube in the bank
}

// TubeFaults are the purge flow/vacuum band for a tube.
type TubeFaults struct {
	PurgeFlowMinLpm   float64 `yaml:"purge_flow_min_lpm"`
	PurgeFlowMaxLpm   float64 `yaml:"purge_flow_max_lpm"`
	PurgeVacuumMinKPa float64 `yaml:"purge_vacuum_min_kpa"`
	PurgeVacuumMaxKPa float64 `yaml:"purge_vacuum_max_kpa"`
	DelayS            int     `yaml:"delay_s"`
}

// TubeFaultsOverride overrides individual bank tube-fault defaults for one point.
type TubeFaultsOverride struct {
	PurgeFlowMinLpm   *float64 `yaml:"purge_flow_min_lpm"`
	PurgeFlowMaxLpm   *float64 `yaml:"purge_flow_max_lpm"`
	PurgeVacuumMinKPa *float64 `yaml:"purge_vacuum_min_kpa"`
	PurgeVacuumMaxKPa *float64 `yaml:"purge_vacuum_max_kpa"`
	DelayS            *int     `yaml:"delay_s"`
}

// Point is one sample point and its tube.
type Point struct {
	ID           string              `yaml:"id"`
	Name         string              `yaml:"name"`
	Description  string              `yaml:"description"`
	Bank         string              `yaml:"bank"`
	ManifoldPort int                 `yaml:"manifold_port"`
	Tube         Tube                `yaml:"tube"`
	TubeFaults   *TubeFaultsOverride `yaml:"tube_faults"`
	Map          *MapPos             `yaml:"map"`
	Enabled      *bool               `yaml:"enabled"`  // default true
	Priority     int                 `yaml:"priority"` // default 1; N ≥ 2 = also sampled every N slots

	Number int `yaml:"-"` // 1-based point number in the tag contract
}

// IsEnabled reports whether the point is enabled for sampling.
func (p *Point) IsEnabled() bool { return p.Enabled == nil || *p.Enabled }

// Tube is a sample tube from the point to the analyser room.
type Tube struct {
	LengthM      float64 `yaml:"length_m"`
	BoreMM       float64 `yaml:"bore_mm"`        // internal diameter
	PurgeFlowLpm float64 `yaml:"purge_flow_lpm"` // nominal design purge flow
}

// MapPos is a point's position on the mine plan, in plan coordinates.
type MapPos struct {
	X float64 `yaml:"x"`
	Y float64 `yaml:"y"`
}

// InterfaceConsumer is a site PLC or SCADA system that reads the mine interface data set.
type InterfaceConsumer struct {
	ID   string `yaml:"id"`
	Name string `yaml:"name"`
	Kind string `yaml:"kind"` // "stub" in the PoC
}

// GCPod is the optional direct-sampling GC module.
type GCPod struct {
	Banks []string `yaml:"banks"` // banks that can route a tube to the GC
}

// Bank returns the bank with the given ID, or nil.
func (c *Config) Bank(id string) *Bank {
	for i := range c.Site.Banks {
		if c.Site.Banks[i].ID == id {
			return &c.Site.Banks[i]
		}
	}
	return nil
}

// Point returns the point with the given ID, or nil.
func (c *Config) Point(id string) *Point {
	for i := range c.Site.Points {
		if c.Site.Points[i].ID == id {
			return &c.Site.Points[i]
		}
	}
	return nil
}

// BankPoints returns the bank's points in sampling order: the bank's
// Sequence if set, otherwise manifold port order.
func (c *Config) BankPoints(b *Bank) []*Point {
	var pts []*Point
	if len(b.Sequence) > 0 {
		for _, id := range b.Sequence {
			if p := c.Point(id); p != nil {
				pts = append(pts, p)
			}
		}
		return pts
	}
	for port := 1; port <= b.ManifoldPorts; port++ {
		for i := range c.Site.Points {
			p := &c.Site.Points[i]
			if p.Bank == b.ID && p.ManifoldPort == port {
				pts = append(pts, p)
			}
		}
	}
	return pts
}

// TubeFaults returns the point's effective tube fault band: the bank
// defaults with any per-point overrides applied.
func (c *Config) TubeFaults(p *Point) TubeFaults {
	var f TubeFaults
	if b := c.Bank(p.Bank); b != nil {
		f = b.Faults.Tube
	}
	if o := p.TubeFaults; o != nil {
		if o.PurgeFlowMinLpm != nil {
			f.PurgeFlowMinLpm = *o.PurgeFlowMinLpm
		}
		if o.PurgeFlowMaxLpm != nil {
			f.PurgeFlowMaxLpm = *o.PurgeFlowMaxLpm
		}
		if o.PurgeVacuumMinKPa != nil {
			f.PurgeVacuumMinKPa = *o.PurgeVacuumMinKPa
		}
		if o.PurgeVacuumMaxKPa != nil {
			f.PurgeVacuumMaxKPa = *o.PurgeVacuumMaxKPa
		}
		if o.DelayS != nil {
			f.DelayS = *o.DelayS
		}
	}
	return f
}
