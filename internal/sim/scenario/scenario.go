// Package scenario loads and applies YAML test/demo scenarios (PLAN.md §8):
// gas at the sample points over time, plus scripted plant events and
// operator commands, in plant time from the start of the run.
package scenario

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/sim/process"
)

// Scenario is one scenario file.
type Scenario struct {
	Name        string   `yaml:"name"`
	Description string   `yaml:"description"`
	Config      string   `yaml:"config"` // site config, relative to the scenario file
	Duration    Duration `yaml:"duration"`
	Seed        uint64   `yaml:"seed"`
	Start       string   `yaml:"start"` // "warm" (default): tubes purged, sampling; "cold": restart sequence

	// Points sets the starting gas at sample points. Gases not given are
	// fresh air; points not listed are fresh air.
	Points map[string]process.GasValues `yaml:"points"`
	Events []Event                      `yaml:"events"`

	dir string
}

// Event happens at a time. Exactly one of the action fields is set.
type Event struct {
	At   Duration `yaml:"at"`
	Note string   `yaml:"note"` // logged when the event fires

	Gas      *GasEvent      `yaml:"gas"`
	Tube     *TubeEvent     `yaml:"tube"`
	Analyser *AnalyserEvent `yaml:"analyser"`
	Room     *RoomEvent     `yaml:"room"`
	UPS      *UPSEvent      `yaml:"ups"`
	Cmd      *CmdEvent      `yaml:"cmd"`
	Comms    *CommsEvent    `yaml:"comms"`
	Device   *DeviceEvent   `yaml:"device"`
	Bag      *BagEvent      `yaml:"bag"`
	PLC      *PLCEvent      `yaml:"plc"`
}

// DeviceEvent sticks a device (seized valve, pump that won't run) or frees it.
type DeviceEvent struct {
	ID        string `yaml:"id"`
	Condition string `yaml:"condition"` // stuck, normal
}

// BagEvent sets what's in the bag at a bank's bag-in port.
type BagEvent struct {
	Bank string            `yaml:"bank"`
	Set  process.GasValues `yaml:"set"`
}

// PLCEvent halts the controller (program mode: no scans, no acks) or resumes it.
type PLCEvent struct {
	Halt bool `yaml:"halt"`
}

// CommsEvent takes the PLC's link to the app down or up (the tag server
// drops clients and refuses connections while down).
type CommsEvent struct {
	Down bool `yaml:"down"`
}

// GasEvent steps (set) or ramps (ramp + over) gas at a sample point.
type GasEvent struct {
	Point string             `yaml:"point"`
	Set   *process.GasValues `yaml:"set"`
	Ramp  *process.GasValues `yaml:"ramp"`
	Over  Duration           `yaml:"over"`
}

// TubeEvent changes a tube's condition.
type TubeEvent struct {
	Point        string  `yaml:"point"`
	Condition    string  `yaml:"condition"`     // normal, blocked, leak, low_flow
	LeakFraction float64 `yaml:"leak_fraction"` // air fraction for leaks; default 0.3
}

// AnalyserEvent changes an analyser's condition and/or starts drift.
type AnalyserEvent struct {
	Analyser     string             `yaml:"analyser"`
	Condition    string             `yaml:"condition"` // normal, comms_loss, fault, maintenance
	DriftPerHour *process.GasValues `yaml:"drift_per_hour"`
}

// RoomEvent changes the room safety system's status contacts.
type RoomEvent struct {
	HazPower         *bool     `yaml:"haz_power"`
	SamplePumpPermit *bool     `yaml:"sample_pump_permit"`
	Fan              *bool     `yaml:"fan"`
	Alarms           *[]string `yaml:"alarms"`      // vent_fail, flammable, toxic, o2_deficiency
	HazVoltage       *bool     `yaml:"haz_voltage"` // force the voltage monitor; null follows haz_power
}

// UPSEvent changes the UPS state.
type UPSEvent struct {
	Mains  *bool `yaml:"mains"`
	Bypass *bool `yaml:"bypass"`
}

// CmdEvent sends a command through the handshake, as the app would.
type CmdEvent struct {
	Code   string  `yaml:"code"` // contract.CmdCode name, e.g. SampleNow
	Bank   string  `yaml:"bank"`
	Point  string  `yaml:"point"`
	Device int32   `yaml:"device"`
	Arg    float32 `yaml:"arg"`
}

// Duration is a time.Duration written as "90s", "25m", "2h".
type Duration time.Duration

func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return fmt.Errorf("line %d: %w", n.Line, err)
	}
	*d = Duration(v)
	return nil
}

// D returns d as a time.Duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

var alarmBits = map[string]int32{
	"vent_fail":     contract.RoomAlarmVentFail,
	"flammable":     contract.RoomAlarmFlammable,
	"toxic":         contract.RoomAlarmToxic,
	"o2_deficiency": contract.RoomAlarmO2Deficiency,
}

// Load reads a scenario file and checks its structure.
func Load(path string) (*Scenario, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("load scenario: %w", err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var s Scenario
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("load scenario %s: %w", path, err)
	}
	s.dir = filepath.Dir(path)
	if err := s.check(); err != nil {
		return nil, fmt.Errorf("scenario %s: %w", path, err)
	}
	slices.SortStableFunc(s.Events, func(a, b Event) int { return int(a.At - b.At) })
	return &s, nil
}

// ConfigPath returns the scenario's site config path (relative paths are
// from the scenario file's directory), or "" if none.
func (s *Scenario) ConfigPath() string {
	if s.Config == "" || filepath.IsAbs(s.Config) {
		return s.Config
	}
	return filepath.Join(s.dir, s.Config)
}

// Warm reports whether the run starts with tubes purged and banks sampling.
func (s *Scenario) Warm() bool { return s.Start != "cold" }

func (s *Scenario) check() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if strings.TrimSpace(s.Name) == "" {
		bad("name is required")
	}
	if s.Duration <= 0 {
		bad("duration must be positive")
	}
	if s.Start != "" && s.Start != "warm" && s.Start != "cold" {
		bad("start %q: must be warm or cold", s.Start)
	}
	for i, e := range s.Events {
		p := fmt.Sprintf("events[%d]", i)
		n := 0
		for _, set := range []bool{e.Gas != nil, e.Tube != nil, e.Analyser != nil, e.Room != nil, e.UPS != nil, e.Cmd != nil, e.Comms != nil,
			e.Device != nil, e.Bag != nil, e.PLC != nil} {
			if set {
				n++
			}
		}
		if n != 1 {
			bad("%s: exactly one of gas, tube, analyser, room, ups, cmd, comms, device, bag, plc is required", p)
			continue
		}
		if e.At < 0 {
			bad("%s: at must not be negative", p)
		}
		switch {
		case e.Gas != nil:
			g := e.Gas
			switch {
			case (g.Set == nil) == (g.Ramp == nil):
				bad("%s.gas: exactly one of set or ramp is required", p)
			case g.Set != nil && g.Over != 0:
				bad("%s.gas: over only applies to ramp", p)
			case g.Ramp != nil && g.Over <= 0:
				bad("%s.gas: ramp needs a positive over", p)
			case g.Set != nil && g.Set.Empty(), g.Ramp != nil && g.Ramp.Empty():
				bad("%s.gas: no gases given", p)
			}
		case e.Tube != nil:
			if _, err := process.ParseTubeCondition(e.Tube.Condition); err != nil {
				bad("%s.tube: %w", p, err)
			}
			if f := e.Tube.LeakFraction; f < 0 || f >= 1 {
				bad("%s.tube.leak_fraction %g: must be in [0, 1)", p, f)
			}
		case e.Analyser != nil:
			if e.Analyser.Condition == "" && e.Analyser.DriftPerHour == nil {
				bad("%s.analyser: condition or drift_per_hour is required", p)
			}
			if c := e.Analyser.Condition; c != "" {
				if _, err := process.ParseAnalyserCondition(c); err != nil {
					bad("%s.analyser: %w", p, err)
				}
			}
		case e.Room != nil:
			if e.Room.Alarms != nil {
				for _, a := range *e.Room.Alarms {
					if _, ok := alarmBits[a]; !ok {
						bad("%s.room.alarms: unknown alarm %q", p, a)
					}
				}
			}
		case e.Device != nil:
			if e.Device.Condition != "stuck" && e.Device.Condition != "normal" {
				bad("%s.device.condition %q: stuck or normal", p, e.Device.Condition)
			}
		case e.Cmd != nil:
			if _, ok := contract.ParseCmdCode(e.Cmd.Code); !ok {
				bad("%s.cmd.code: unknown command %q", p, e.Cmd.Code)
			}
		}
	}
	return errors.Join(errs...)
}

// Validate checks every point, analyser and bank the scenario names exists
// in the site config.
func (s *Scenario) Validate(cfg *config.Config) error {
	var errs []error
	point := func(where, id string) {
		if cfg.Point(id) == nil {
			errs = append(errs, fmt.Errorf("%s: unknown point %q", where, id))
		}
	}
	for _, id := range slices.Sorted(maps.Keys(s.Points)) {
		point("points", id)
	}
	for i, e := range s.Events {
		p := fmt.Sprintf("events[%d]", i)
		switch {
		case e.Gas != nil:
			point(p+".gas", e.Gas.Point)
		case e.Tube != nil:
			point(p+".tube", e.Tube.Point)
		case e.Analyser != nil:
			if !hasAnalyser(cfg, e.Analyser.Analyser) {
				errs = append(errs, fmt.Errorf("%s.analyser: unknown analyser %q", p, e.Analyser.Analyser))
			}
		case e.Device != nil:
			if cfg.Device(e.Device.ID) == nil {
				errs = append(errs, fmt.Errorf("%s.device: unknown device %q", p, e.Device.ID))
			}
		case e.Bag != nil:
			if cfg.Bank(e.Bag.Bank) == nil {
				errs = append(errs, fmt.Errorf("%s.bag: unknown bank %q", p, e.Bag.Bank))
			}
		case e.Cmd != nil:
			if _, err := e.Cmd.Resolve(cfg); err != nil {
				errs = append(errs, fmt.Errorf("%s.cmd: %w", p, err))
			}
		}
	}
	return errors.Join(errs...)
}

func hasAnalyser(cfg *config.Config, id string) bool {
	for _, b := range cfg.Site.Banks {
		for _, a := range b.Analysers {
			if a.ID == id {
				return true
			}
		}
	}
	return false
}

// Resolve turns a command event into a contract command (Seq unset).
func (c *CmdEvent) Resolve(cfg *config.Config) (contract.Cmd, error) {
	code, ok := contract.ParseCmdCode(c.Code)
	if !ok {
		return contract.Cmd{}, fmt.Errorf("unknown command %q", c.Code)
	}
	cmd := contract.Cmd{Code: int32(code), Device: c.Device, Arg: c.Arg}
	if c.Bank != "" {
		b := cfg.Bank(c.Bank)
		if b == nil {
			return cmd, fmt.Errorf("unknown bank %q", c.Bank)
		}
		cmd.Bank = int32(b.Number)
	}
	if c.Point != "" {
		pt := cfg.Point(c.Point)
		if pt == nil {
			return cmd, fmt.Errorf("unknown point %q", c.Point)
		}
		cmd.Point = int32(pt.Number)
	}
	return cmd, nil
}

// Install sets up the plant's gas sources: starting gas plus every scripted
// gas change. Call once, before the run, with the run's start time.
func (s *Scenario) Install(p *process.Plant, start time.Time) error {
	sources := map[string]*process.Source{}
	src := func(id string) *process.Source {
		if sources[id] == nil {
			base := process.Air
			if v, ok := s.Points[id]; ok {
				base = v.Apply(base)
			}
			sources[id] = process.NewSource(base)
		}
		return sources[id]
	}
	for id := range s.Points {
		src(id)
	}
	for _, e := range s.Events {
		if g := e.Gas; g != nil {
			at := start.Add(e.At.D())
			if g.Set != nil {
				src(g.Point).Set(at, *g.Set)
			} else {
				src(g.Point).Ramp(at, g.Over.D(), *g.Ramp)
			}
		}
	}
	for id, sr := range sources {
		if err := p.SetSource(id, sr); err != nil {
			return err
		}
	}
	return nil
}

// ApplyPlant applies a runtime plant event (tube, analyser, room, UPS).
// Gas events are already installed and commands are sent by the runner, so
// both are no-ops here.
func (e *Event) ApplyPlant(p *process.Plant, now time.Time) error {
	switch {
	case e.Tube != nil:
		c, err := process.ParseTubeCondition(e.Tube.Condition)
		if err != nil {
			return err
		}
		return p.SetTube(e.Tube.Point, c, e.Tube.LeakFraction)
	case e.Analyser != nil:
		a := e.Analyser
		if a.Condition != "" {
			c, err := process.ParseAnalyserCondition(a.Condition)
			if err != nil {
				return err
			}
			if err := p.SetAnalyser(a.Analyser, c); err != nil {
				return err
			}
		}
		if a.DriftPerHour != nil {
			return p.SetAnalyserDrift(a.Analyser, *a.DriftPerHour, now)
		}
	case e.Room != nil:
		r := e.Room
		set := func(dst *bool, v *bool) {
			if v != nil {
				*dst = *v
			}
		}
		set(&p.Room.HazPowerOK, r.HazPower)
		set(&p.Room.SamplePumpPermit, r.SamplePumpPermit)
		set(&p.Room.FanOK, r.Fan)
		p.Room.HazVoltageOverride = r.HazVoltage
		if r.Alarms != nil {
			p.Room.Alarm = 0
			for _, a := range *r.Alarms {
				p.Room.Alarm |= alarmBits[a]
			}
		}
	case e.Device != nil:
		return p.SetDeviceStuck(e.Device.ID, e.Device.Condition == "stuck")
	case e.Bag != nil:
		return p.SetBagGas(e.Bag.Bank, e.Bag.Set)
	case e.UPS != nil:
		if e.UPS.Mains != nil {
			p.UPS.MainsOK = *e.UPS.Mains
		}
		if e.UPS.Bypass != nil {
			p.UPS.Bypass = *e.UPS.Bypass
		}
	}
	return nil
}

// Describe returns a short description of the event for logs.
func (e *Event) Describe() string {
	if e.Note != "" {
		return e.Note
	}
	switch {
	case e.Gas != nil:
		return "gas change at " + e.Gas.Point
	case e.Tube != nil:
		return fmt.Sprintf("tube %s → %s", e.Tube.Point, e.Tube.Condition)
	case e.Analyser != nil:
		return fmt.Sprintf("analyser %s → %s", e.Analyser.Analyser, e.Analyser.Condition)
	case e.Room != nil:
		return "room system change"
	case e.UPS != nil:
		return "UPS change"
	case e.Cmd != nil:
		return "command " + e.Cmd.Code
	case e.Device != nil:
		return fmt.Sprintf("device %s → %s", e.Device.ID, e.Device.Condition)
	case e.Bag != nil:
		return "bag at bank " + e.Bag.Bank + " changed"
	case e.PLC != nil:
		if e.PLC.Halt {
			return "PLC halted (program mode)"
		}
		return "PLC running"
	case e.Comms != nil:
		if e.Comms.Down {
			return "PLC comms down"
		}
		return "PLC comms up"
	}
	return ""
}
