// Package config is the master site configuration (PLAN.md §5): topology,
// per-point data, and the values the app pushes to the PLC as parameters.
// Everything topological lives here; nothing is hard-coded to one layout.
package config

// Config is one site configuration file.
type Config struct {
	// Version is the master config version, pushed to the PLC as
	// ConfigVersion. Bump it on every change.
	Version int  `yaml:"version" json:"version"`
	Site    Site `yaml:"site" json:"site"`
}

// Site describes one tube bundle installation.
type Site struct {
	// ID identifies the installation; a config package is only ever
	// installed on the site it names (PLAN.md §15). Default: the name,
	// lower-cased with spaces as dashes.
	ID                 string              `yaml:"id" json:"id"`
	Name               string              `yaml:"name" json:"name"`
	Cabinets           []Cabinet           `yaml:"cabinets" json:"cabinets"`
	Banks              []Bank              `yaml:"banks" json:"banks"`   // 1..4
	Points             []Point             `yaml:"points" json:"points"` // ≤ 40 total
	InterfaceConsumers []InterfaceConsumer `yaml:"interface_consumers" json:"interface_consumers"`
	GCPod              *GCPod              `yaml:"gc_pod" json:"gc_pod"` // optional module
	Map                *SiteMap            `yaml:"map" json:"map"`       // optional mine plan for the HMI map

	// AlarmProfiles are named sets of alarm levels (app only). A point uses
	// its alarm_profile, or the profile named "default".
	AlarmProfiles map[string]AlarmProfile `yaml:"alarm_profiles" json:"alarm_profiles"`

	// LastResort is the PLC's last-resort limits by point class (PLAN.md
	// §19). Optional; without it the PLC has none.
	LastResort *LastResort `yaml:"last_resort" json:"last_resort,omitempty"`

	// PID holds an engineer's tweaks to the generated P&ID screens (PLAN.md
	// §17). Optional; bindings are never part of it.
	PID *PIDOverrides `yaml:"pid" json:"pid,omitempty"`
}

// PIDOverrides are layout tweaks applied on top of the generated P&IDs.
// They are keyed by sheet and node ID, so they survive regeneration while
// the node still exists; the rest are reported and dropped, never an error.
type PIDOverrides struct {
	// Nudge moves a node: "bank-A/v-bagin" → offset in drawing units.
	Nudge map[string]PIDOffset `yaml:"nudge" json:"nudge,omitempty"`
	// Annotations add free text to a sheet.
	Annotations []PIDAnnotation `yaml:"annotations" json:"annotations,omitempty"`
	// PointOrder draws a bank's manifold in this point order instead of
	// manifold port order (display only; sampling order is unaffected).
	PointOrder map[string][]string `yaml:"point_order" json:"point_order,omitempty"`
}

// PIDOffset is a nudge in drawing units.
type PIDOffset struct {
	DX float64 `yaml:"dx" json:"dx"`
	DY float64 `yaml:"dy" json:"dy"`
}

// PIDAnnotation is a note on a sheet ("overview" or "bank-<ID>").
type PIDAnnotation struct {
	Sheet string  `yaml:"sheet" json:"sheet"`
	X     float64 `yaml:"x" json:"x"`
	Y     float64 `yaml:"y" json:"y"`
	Text  string  `yaml:"text" json:"text"`
}

// Cabinet is a control cabinet on the non-hazardous side.
type Cabinet struct {
	ID   string `yaml:"id" json:"id"`
	Name string `yaml:"name" json:"name"`
}

// Bank is a selector manifold with its own sample pump and analysers.
type Bank struct {
	ID            string `yaml:"id" json:"id"`
	Name          string `yaml:"name" json:"name"`
	Cabinet       string `yaml:"cabinet" json:"cabinet"`
	ManifoldPorts int    `yaml:"manifold_ports" json:"manifold_ports"` // physical ports on the manifold

	Analysers []Analyser `yaml:"analysers" json:"analysers"` // 1..2

	// RangeSwitch says how to pick the reported value for each gas measured
	// by both analysers. Required for every such gas; only valid with 2.
	RangeSwitch map[Gas]RangeSwitch `yaml:"range_switch" json:"range_switch"`

	// Sequence lists every point in the bank in sampling order. Optional;
	// the default is manifold port order.
	Sequence []string `yaml:"sequence" json:"sequence"`

	Timing Timing     `yaml:"timing" json:"timing"`
	Faults BankFaults `yaml:"faults" json:"faults"`

	// Options says which optional equipment the bank slot has fitted (see
	// plant.go). Default: bag port and every cal gas inlet.
	Options *BankOptions `yaml:"options" json:"options,omitempty"`
	// Plant adjusts the bank's standard analyser-room plant (see plant.go).
	Plant *PlantSpec `yaml:"plant" json:"plant"`
	// CalGases overrides cylinder compositions by cal gas name
	// (zero, span_co, span_co2, span_ch4).
	CalGases map[string]map[Gas]float64 `yaml:"cal_gases" json:"cal_gases"`

	Number int `yaml:"-" json:"-"` // 1-based bank number in the tag contract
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
	ID    string           `yaml:"id" json:"id"`
	Model string           `yaml:"model" json:"model"`
	Range Range            `yaml:"range" json:"range"`
	Gases map[Gas]GasRange `yaml:"gases" json:"gases"`

	Number int `yaml:"-" json:"-"` // 1-based analyser number in the tag contract
	Slot   int `yaml:"-" json:"-"` // 1 or 2 within its bank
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
	Min  float64 `yaml:"min" json:"min"`
	Max  float64 `yaml:"max" json:"max"`
	Unit Unit    `yaml:"unit" json:"unit"`
}

// RangeSwitch is either a hysteresis pair (report low range until ToHigh is
// reached, then high range until the value falls below ToLow) or a fixed
// choice (Use) for gases where switching is meaningless, e.g. identical O2
// ranges.
type RangeSwitch struct {
	ToHigh *float64 `yaml:"to_high" json:"to_high"`
	ToLow  *float64 `yaml:"to_low" json:"to_low"`
	Use    Range    `yaml:"use" json:"use"` // low or high
}

// Timing is a bank's sequencing times, pushed to the PLC.
type Timing struct {
	FlushS            int `yaml:"flush_s" json:"flush_s"`
	StabiliseS        int `yaml:"stabilise_s" json:"stabilise_s"`
	ReadWindowS       int `yaml:"read_window_s" json:"read_window_s"`
	RestartStabiliseS int `yaml:"restart_stabilise_s" json:"restart_stabilise_s"`
	ManualTimeoutS    int `yaml:"manual_timeout_s" json:"manual_timeout_s"`
}

// BankFaults are a bank's fault thresholds, pushed to the PLC.
type BankFaults struct {
	SampleFlowMinLpm float64    `yaml:"sample_flow_min_lpm" json:"sample_flow_min_lpm"`
	SampleFlowDelayS int        `yaml:"sample_flow_delay_s" json:"sample_flow_delay_s"`
	Tube             TubeFaults `yaml:"tube" json:"tube"` // defaults for every tube in the bank
}

// TubeFaults are the purge flow/vacuum band for a tube.
type TubeFaults struct {
	PurgeFlowMinLpm   float64 `yaml:"purge_flow_min_lpm" json:"purge_flow_min_lpm"`
	PurgeFlowMaxLpm   float64 `yaml:"purge_flow_max_lpm" json:"purge_flow_max_lpm"`
	PurgeVacuumMinKPa float64 `yaml:"purge_vacuum_min_kpa" json:"purge_vacuum_min_kpa"`
	PurgeVacuumMaxKPa float64 `yaml:"purge_vacuum_max_kpa" json:"purge_vacuum_max_kpa"`
	DelayS            int     `yaml:"delay_s" json:"delay_s"`
}

// TubeFaultsOverride overrides individual bank tube-fault defaults for one point.
type TubeFaultsOverride struct {
	PurgeFlowMinLpm   *float64 `yaml:"purge_flow_min_lpm" json:"purge_flow_min_lpm"`
	PurgeFlowMaxLpm   *float64 `yaml:"purge_flow_max_lpm" json:"purge_flow_max_lpm"`
	PurgeVacuumMinKPa *float64 `yaml:"purge_vacuum_min_kpa" json:"purge_vacuum_min_kpa"`
	PurgeVacuumMaxKPa *float64 `yaml:"purge_vacuum_max_kpa" json:"purge_vacuum_max_kpa"`
	DelayS            *int     `yaml:"delay_s" json:"delay_s"`
}

// Point is one sample point and its tube.
type Point struct {
	ID           string              `yaml:"id" json:"id"`
	Name         string              `yaml:"name" json:"name"`
	Description  string              `yaml:"description" json:"description"`
	Bank         string              `yaml:"bank" json:"bank"`
	ManifoldPort int                 `yaml:"manifold_port" json:"manifold_port"`
	Tube         Tube                `yaml:"tube" json:"tube"`
	TubeFaults   *TubeFaultsOverride `yaml:"tube_faults" json:"tube_faults"`
	Map          *MapPos             `yaml:"map" json:"map"`
	Route        []MapPos            `yaml:"route" json:"route"`                 // tube route on the plan, surface → point; optional
	Enabled      *bool               `yaml:"enabled" json:"enabled"`             // default true
	Priority     int                 `yaml:"priority" json:"priority"`           // default 1 (base order); N ≥ 2 = every N slots instead
	AlarmProfile string              `yaml:"alarm_profile" json:"alarm_profile"` // default: the "default" profile, if any
	// Class is the point's kind (e.g. working, return, seal_goaf): it sets
	// its last-resort limits (site.last_resort.classes).
	Class      string      `yaml:"class" json:"class,omitempty"`
	LastResort *LROverride `yaml:"last_resort" json:"last_resort,omitempty"`

	Number int `yaml:"-" json:"-"` // 1-based point number in the tag contract
}

// IsEnabled reports whether the point is enabled for sampling.
func (p *Point) IsEnabled() bool { return p.Enabled == nil || *p.Enabled }

// Tube is a sample tube from the point to the analyser room.
type Tube struct {
	LengthM      float64 `yaml:"length_m" json:"length_m"`
	BoreMM       float64 `yaml:"bore_mm" json:"bore_mm"`               // internal diameter
	PurgeFlowLpm float64 `yaml:"purge_flow_lpm" json:"purge_flow_lpm"` // nominal design purge flow
}

// MapPos is a point's position on the mine plan, in plan coordinates.
// Alarm metrics: the reported gases and the fire indicators.
var AlarmMetrics = []string{"co_ppm", "co2_pct", "ch4_pct", "o2_pct", "graham", "young", "co_co2"}

// AlarmProfile is a set of alarm levels for a kind of point (e.g.
// ventilated roadway vs sealed goaf, where 35 % CH4 is normal).
type AlarmProfile struct {
	Levels     map[string]MetricLevels `yaml:"levels" json:"levels"` // by AlarmMetrics name
	Coward     *CowardAlarms           `yaml:"coward" json:"coward"`
	Trajectory *TrajectoryAlarm        `yaml:"trajectory" json:"trajectory"` // nil = off
}

// MetricLevels are a metric's warning and alarm limits.
type MetricLevels struct {
	Warning *Limit `yaml:"warning" json:"warning"`
	Alarm   *Limit `yaml:"alarm" json:"alarm"`
	// Adjust is the engineered range operators may move these levels
	// within, as an operational setting (PLAN.md §15.1). Without it the
	// levels are fixed by the package.
	Adjust *[2]float64 `yaml:"adjust" json:"adjust,omitempty"`
}

// Limit trips when the value is at or above Above, or at or below Below
// (set exactly one). It resets once the value is back past the limit by
// Deadband.
type Limit struct {
	Above    *float64 `yaml:"above" json:"above,omitempty"`
	Below    *float64 `yaml:"below" json:"below,omitempty"`
	Deadband float64  `yaml:"deadband" json:"deadband,omitempty"`
}

// Threshold is the limit's value (above or below), or nil.
func (l *Limit) Threshold() *float64 {
	switch {
	case l == nil:
		return nil
	case l.Above != nil:
		return l.Above
	}
	return l.Below
}

// CowardAlarms raise on explosibility zones (calc.CowardZone names).
type CowardAlarms struct {
	Warning []string `yaml:"warning" json:"warning"`
	Alarm   []string `yaml:"alarm" json:"alarm"`
}

// TrajectoryAlarm warns when a point's CH4/O2 trend projects into the
// explosive zone within the horizon.
type TrajectoryAlarm struct {
	HorizonH float64 `yaml:"horizon_h" json:"horizon_h"`
}

// PointAlarmProfile returns the profile a point uses, or nil for none.
func (c *Config) PointAlarmProfile(p *Point) *AlarmProfile {
	name := p.AlarmProfile
	if name == "" {
		name = "default"
	}
	if prof, ok := c.Site.AlarmProfiles[name]; ok {
		return &prof
	}
	return nil
}

// SiteMap is a simple 2D mine plan in plan coordinates (PoC: polylines;
// DXF survey import later). y grows downwards, as in SVG.
type SiteMap struct {
	Width    float64   `yaml:"width" json:"width"`
	Height   float64   `yaml:"height" json:"height"`
	Surface  *MapPos   `yaml:"surface" json:"surface"` // analyser room / tube entry; default tube routes start here
	Roadways []Roadway `yaml:"roadways" json:"roadways"`
}

// Roadway is a named polyline on the plan.
type Roadway struct {
	Name string   `yaml:"name" json:"name"`
	Line []MapPos `yaml:"line" json:"line"`
}

type MapPos struct {
	X float64 `yaml:"x" json:"x"`
	Y float64 `yaml:"y" json:"y"`
}

// InterfaceConsumer is a site PLC or SCADA system that reads the mine interface data set.
type InterfaceConsumer struct {
	ID   string `yaml:"id" json:"id"`
	Name string `yaml:"name" json:"name"`
	Kind string `yaml:"kind" json:"kind"` // "stub" in the PoC
}

// GCPod is the optional direct-sampling GC module.
type GCPod struct {
	Banks []string `yaml:"banks" json:"banks"` // banks that can route a tube to the GC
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
