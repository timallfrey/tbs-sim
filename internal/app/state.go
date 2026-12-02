package app

import (
	"fmt"
	"time"

	"github.com/timallfrey/tbs-sim/internal/calc"
	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/watch"
)

// State is the live view the HMI renders. Everything is keyed by config
// IDs and names; PLC numbers never reach the UI.
type State struct {
	Site        string            `json:"site"`
	PLC         PLCState          `json:"plc"`
	Config      ConfigState       `json:"config"`
	Room        RoomState         `json:"room"`
	UPS         UPSState          `json:"ups"`
	LastResort  LastResortState   `json:"last_resort"`
	Banks       []BankState       `json:"banks"`
	Points      []PointState      `json:"points"`
	Analysers   []AnalyserState   `json:"analysers"`
	Devices     []DeviceState     `json:"devices"`
	Instruments []InstrumentState `json:"instruments"`
}

// DeviceState is one plant device as the PLC reports it.
type DeviceState struct {
	ID             string `json:"id"`
	Number         int    `json:"number"`
	Kind           string `json:"kind"` // config device kind
	Bank           string `json:"bank"`
	Point          string `json:"point,omitempty"`
	Gas            string `json:"gas,omitempty"`
	Group          int    `json:"group,omitempty"`
	Label          string `json:"label"`
	HasFb          bool   `json:"has_fb"`
	Cmd            bool   `json:"cmd"`
	Fb             bool   `json:"fb"`
	Fault          bool   `json:"fault"`
	Inhibited      bool   `json:"inhibited"`
	ManualOverride bool   `json:"manual_override"`
}

// InstrumentState is one equipment instrument as the PLC reports it.
type InstrumentState struct {
	ID      string  `json:"id"`
	Kind    string  `json:"kind"`
	Bank    string  `json:"bank,omitempty"`
	Group   int     `json:"group,omitempty"`
	Role    string  `json:"role"`
	Label   string  `json:"label"`
	Unit    string  `json:"unit"`
	Value   float32 `json:"value"`
	Quality string  `json:"quality"` // good, bad, inactive
	Alarm   string  `json:"alarm"`   // PLC-evaluated: Normal, LowWarning, HighWarning, LowAlarm, HighAlarm
}

// RouteState is a bank's active route.
type RouteState struct {
	Kind  string `json:"kind"` // BagIn, BagOut, GC, Cal
	Point string `json:"point,omitempty"`
	Gas   string `json:"gas,omitempty"` // config cal gas name
	Text  string `json:"text"`
}

// MaintState is who has taken a bank into Manual/Maintenance.
type MaintState struct {
	UserID int32     `json:"user_id"`
	User   string    `json:"user"`
	Since  time.Time `json:"since"`
}

// PLCState is the app's view of its PLC connection.
type PLCState struct {
	Connected      bool      `json:"connected"` // transport up
	CommsOK        bool      `json:"comms_ok"`  // connected and heartbeat moving; false = live values are stale
	Heartbeat      int32     `json:"heartbeat"`
	Clock          time.Time `json:"clock"`            // PLC clock; ages are measured against this
	AppHeartbeatOK bool      `json:"app_heartbeat_ok"` // PLC's view of us
	LastUpdate     time.Time `json:"last_update"`      // app wall clock
	CommsLostSince time.Time `json:"comms_lost_since,omitzero"`
}

// ConfigState compares the app's master config with what the PLC runs.
type ConfigState struct {
	AppVersion      int32        `json:"app_version"`
	AppChecksum     string       `json:"app_checksum"`
	PLCVersion      int32        `json:"plc_version"`
	PLCChecksum     string       `json:"plc_checksum"`
	RunningDefaults bool         `json:"running_defaults"`
	Unconfigured    bool         `json:"unconfigured"`         // PLC has no valid topology: sampling nothing
	ProgramVersion  int32        `json:"program_version"`      // PLC's standard program version
	AppProgram      int32        `json:"app_program"`          // program version the app's config was built for
	Package         *PackageInfo `json:"package,omitempty"`    // the active config package
	Activating      string       `json:"activating,omitempty"` // a package activation in progress
	PendingSettings int          `json:"pending_settings"`     // operational setting requests awaiting a second person
	InSync          bool         `json:"in_sync"`
	Mismatch        string       `json:"mismatch,omitempty"`
	AutoPush        bool         `json:"auto_push"`
	LastPush        time.Time    `json:"last_push,omitzero"`
	LastPushResult  string       `json:"last_push_result,omitempty"`
}

// RoomState is the room safety system's status (read only).
type RoomState struct {
	HazPowerOK        bool     `json:"haz_power_ok"`
	HazVoltagePresent bool     `json:"haz_voltage_present"`
	SamplePumpPermit  bool     `json:"sample_pump_permit"`
	FanOK             bool     `json:"fan_ok"`
	Alarms            []string `json:"alarms"`
}

// UPSState is the UPS status.
type UPSState struct {
	OnBattery  bool    `json:"on_battery"`
	LowBattery bool    `json:"low_battery"`
	Bypass     bool    `json:"bypass"`
	RuntimeMin float32 `json:"runtime_min"`
}

// BankState is one bank.
type BankState struct {
	ID               string      `json:"id"`
	Name             string      `json:"name"`
	State            string      `json:"state"`
	Mode             string      `json:"mode"`
	Step             string      `json:"step"`
	CurrentPoint     string      `json:"current_point,omitempty"`
	NextPoints       []string    `json:"next_points"`
	StepTimerMs      int32       `json:"step_timer_ms"`
	SamplePumpRun    bool        `json:"sample_pump_run"`
	SamplePumpFb     bool        `json:"sample_pump_fb"`
	SampleFlowLpm    float32     `json:"sample_flow_lpm"`
	SampleVacuumKPa  float32     `json:"sample_vacuum_kpa"`
	ReadingValid     bool        `json:"reading_valid"`
	Faults           []string    `json:"faults"`
	CycleCount       int32       `json:"cycle_count"`
	ManualRemainingS int32       `json:"manual_remaining_s"`
	Route            *RouteState `json:"route"`
	Maint            *MaintState `json:"maint"`
}

// PointState is one sample point and its tube.
type PointState struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Bank           string     `json:"bank"`
	Enabled        bool       `json:"enabled"`
	Selected       bool       `json:"selected"`
	PurgeFlowLpm   float32    `json:"purge_flow_lpm"`
	PurgeVacuumKPa float32    `json:"purge_vacuum_kpa"`
	TubeFault      bool       `json:"tube_fault"`
	TubeFaultCode  string     `json:"tube_fault_code,omitempty"`
	LastSampled    *time.Time `json:"last_sampled"` // PLC clock; nil = no valid reading since PLC start
	GasAgeS        *float32   `json:"gas_age_s"`    // tube transit at the current purge flow; nil if no flow
	RevisitS       *float64   `json:"revisit_s"`    // approx. time between samples; nil if unknown

	// Latest is the newest reported value (possibly from before an app
	// restart; its Time gives its true age). nil = never sampled.
	Latest *historian.PointValue `json:"latest"`

	Alarm      string                 `json:"alarm,omitempty"`      // worst annunciated active alarm: warning, alarm or critical
	Trajectory *calc.TrajectoryResult `json:"trajectory,omitempty"` // latest CH4/O2 projection, if evaluated

	LastResort PointLRState `json:"last_resort"`
}

// LastResortState is the PLC's last-resort layer (PLAN.md §19).
type LastResortState struct {
	AnyActive bool `json:"any_active"`
	// ServerAlarmingLost is what the PLC tells the site PLC: it has lost
	// the app heartbeat. Seen here only when the app is connected but its
	// heartbeat isn't reaching the PLC.
	ServerAlarmingLost bool  `json:"server_alarming_lost"`
	Points             int   `json:"points"`           // points with a limit latched
	Beacon             *bool `json:"beacon,omitempty"` // beacon output on; nil = not fitted
}

// PointLRState is a point's last-resort limits as the PLC runs them (its
// active parameters: read only here, they change only with a config
// package) and their state.
type PointLRState struct {
	Class      string         `json:"class,omitempty"` // from the config
	Enabled    bool           `json:"enabled"`         // the PLC evaluates limits for this point
	COPpm      *float32       `json:"co_ppm,omitempty"`
	CH4Pct     *float32       `json:"ch4_pct,omitempty"`
	O2Pct      *float32       `json:"o2_pct,omitempty"`
	Active     []string       `json:"active"` // latched: CO, CH4, O2
	TrippedAt  *time.Time     `json:"tripped_at,omitempty"`
	TripGases  []string       `json:"trip_gases,omitempty"`
	TripValues contract.Gases `json:"trip_values"`
	ClearedAt  *time.Time     `json:"cleared_at,omitempty"`
}

// AnalyserState is one analyser.
type AnalyserState struct {
	ID        string             `json:"id"`
	Bank      string             `json:"bank"`
	Slot      int                `json:"slot"`
	Range     string             `json:"range"`
	CommsOK   bool               `json:"comms_ok"`
	Status    []string           `json:"status"`
	InCal     bool               `json:"in_cal"`
	Live      map[string]float32 `json:"live"` // measured gases only; empty without comms
	Inhibited bool               `json:"inhibited"`
}

// ReadingMsg is a completed read window as sent on the live feed.
type ReadingMsg struct {
	Time      time.Time             `json:"time"`
	Point     string                `json:"point"`
	Bank      string                `json:"bank"`
	Valid     bool                  `json:"valid"`
	Missed    int                   `json:"missed,omitempty"` // readings lost before this one
	GasAgeS   *float32              `json:"gas_age_s"`
	Analysers []AnalyserReadMsg     `json:"analysers"`
	Value     *historian.PointValue `json:"value"` // after range selection
}

// AnalyserReadMsg is one analyser's part of a reading.
type AnalyserReadMsg struct {
	ID     string             `json:"id"`
	Slot   int                `json:"slot"`
	Range  string             `json:"range"`
	OK     bool               `json:"ok"`
	Values map[string]float32 `json:"values"` // measured gases only; empty if not OK
}

func checksumHex(c int32) string { return fmt.Sprintf("%08x", uint32(c)) }

func plcTime(us int64) time.Time {
	if us == 0 {
		return time.Time{}
	}
	return time.UnixMicro(us).UTC()
}

// gasValues picks an analyser's measured gases out of a contract value set.
func gasValues(a *config.Analyser, g contract.Gases) map[string]float32 {
	out := map[string]float32{}
	for _, gas := range config.AnalyserGases {
		if _, ok := a.Gases[gas]; !ok {
			continue
		}
		switch gas {
		case config.CO:
			out["co_ppm"] = g.COPpm
		case config.CO2:
			out["co2_pct"] = g.CO2Pct
		case config.CH4:
			out["ch4_pct"] = g.CH4Pct
		case config.O2:
			out["o2_pct"] = g.O2Pct
		}
	}
	return out
}

// gasAge is the tube transit at a measured flow, or nil.
func gasAge(p *config.Point, flowLpm float32) *float32 {
	d, err := calc.TubeTransit(p.Tube.LengthM, p.Tube.BoreMM, float64(flowLpm))
	if err != nil {
		return nil
	}
	s := float32(d.Seconds())
	return &s
}

// buildState renders tags into the live view.
func buildState(cfg *config.Config, w *watch.Watcher, t *contract.Tags,
	latest map[string]historian.PointValue, revisit map[string]float64) State {
	st := State{Site: cfg.Site.Name}
	sys := &t.System
	st.Room = RoomState{
		HazPowerOK: sys.RoomHazPowerOK, HazVoltagePresent: sys.HazVoltagePresent,
		SamplePumpPermit: sys.RoomSamplePumpPermit, FanOK: sys.RoomFanOK, Alarms: watch.RoomAlarms(sys.RoomAlarm),
	}
	st.LastResort = LastResortState{AnyActive: sys.LRAnyActive, ServerAlarmingLost: sys.ServerAlarmingLost}
	if t.Device[contract.DeviceLRBeaconNumber-1].Kind == int32(contract.DeviceLRBeacon) {
		on := t.Device[contract.DeviceLRBeaconNumber-1].Cmd
		st.LastResort.Beacon = &on
	}
	st.UPS = UPSState{OnBattery: sys.UPSOnBattery, LowBattery: sys.UPSLowBattery, Bypass: sys.UPSBypass, RuntimeMin: sys.UPSRuntimeMin}

	for _, b := range cfg.Site.Banks {
		tb := &t.Bank[b.Number-1]
		next := []string{}
		for _, n := range tb.NextPoints {
			if n != 0 {
				next = append(next, w.PointID(n))
			}
		}
		bs := BankState{
			ID: b.ID, Name: b.Name,
			State: contract.BankState(tb.State).String(), Mode: contract.BankMode(tb.Mode).String(),
			Step: contract.PointStep(tb.Step).String(), NextPoints: next, StepTimerMs: tb.StepTimerMs,
			SamplePumpRun: tb.SamplePumpRun, SamplePumpFb: tb.SamplePumpFb,
			SampleFlowLpm: tb.SampleFlowLpm, SampleVacuumKPa: tb.SampleVacuumKPa,
			ReadingValid: tb.ReadingValid, Faults: watch.BankFaults(tb.FaultWord),
			CycleCount: tb.CycleCount, ManualRemainingS: tb.ManualRemainingS,
		}
		if tb.CurrentPoint != 0 {
			bs.CurrentPoint = w.PointID(tb.CurrentPoint)
		}
		if tb.Route != 0 {
			r := &RouteState{Kind: contract.RouteKind(tb.Route).String(), Text: w.RouteText(tb.Route, tb.RouteArg)}
			switch contract.RouteKind(tb.Route) {
			case contract.RouteBagOut, contract.RouteGC:
				r.Point = w.PointID(tb.RouteArg)
			case contract.RouteCal:
				r.Gas = calGasName(contract.CalGas(tb.RouteArg))
			}
			bs.Route = r
		}
		if tb.MaintSinceUs != 0 {
			bs.Maint = &MaintState{UserID: tb.MaintUser, Since: plcTime(tb.MaintSinceUs)}
		}
		st.Banks = append(st.Banks, bs)

		for _, a := range b.Analysers {
			ta := &t.Analyser[a.Number-1]
			as := AnalyserState{
				ID: a.ID, Bank: b.ID, Slot: a.Slot, Range: string(a.Range), CommsOK: ta.CommsOK,
				Status: watch.AnalyserStatus(ta.StatusWord), InCal: ta.InCal, Live: map[string]float32{}, Inhibited: ta.Inhibited,
			}
			if ta.CommsOK {
				as.Live = gasValues(&a, ta.Live)
			}
			st.Analysers = append(st.Analysers, as)
		}
	}

	for _, d := range cfg.PlantDevices() {
		td := &t.Device[d.Number-1]
		st.Devices = append(st.Devices, DeviceState{
			ID: d.ID, Number: d.Number, Kind: d.Kind, Bank: d.Bank, Point: d.Point, Gas: d.Gas, Group: d.Group, Label: d.Label,
			HasFb: d.HasFb, Cmd: td.Cmd, Fb: td.Fb, Fault: td.Fault, Inhibited: td.Inhibited, ManualOverride: td.ManualOverride,
		})
	}
	for _, in := range cfg.PlantInstruments() {
		ta := &t.Analog[in.Number-1]
		q := "good"
		switch {
		case ta.Quality&contract.AnalogQualityBad != 0:
			q = "bad"
		case ta.Quality&contract.AnalogQualityNotActive != 0:
			q = "inactive"
		}
		st.Instruments = append(st.Instruments, InstrumentState{
			ID: in.ID, Kind: in.Kind, Bank: in.Bank, Group: in.Group, Role: in.Role, Label: in.Label, Unit: in.Unit,
			Value: ta.Value, Quality: q, Alarm: contract.AnalogAlarm(ta.AlarmState).String(),
		})
	}

	for i := range cfg.Site.Points {
		p := &cfg.Site.Points[i]
		tp := &t.Point[p.Number-1]
		ps := PointState{
			ID: p.ID, Name: p.Name, Bank: p.Bank, Enabled: tp.Enabled, Selected: tp.Selected,
			PurgeFlowLpm: tp.PurgeFlowLpm, PurgeVacuumKPa: tp.PurgeVacuumKPa, TubeFault: tp.TubeFault,
			GasAgeS: gasAge(p, tp.PurgeFlowLpm),
		}
		if tp.TubeFault {
			ps.TubeFaultCode = contract.TubeFaultCode(tp.TubeFaultCode).String()
		}
		if ls := plcTime(tp.LastSampledUs); !ls.IsZero() {
			ps.LastSampled = &ls
		}
		if v, ok := latest[p.ID]; ok {
			ps.Latest = &v
		}
		if r, ok := revisit[p.ID]; ok {
			ps.RevisitS = &r
		}
		ps.LastResort = pointLR(p, &t.ParamActive.Point[p.Number-1], tp)
		if tp.LRActive != 0 {
			st.LastResort.Points++
		}
		st.Points = append(st.Points, ps)
	}
	return st
}

// calGasName maps a contract cal gas to its config name.
func calGasName(g contract.CalGas) string {
	for name, code := range calGasCodes {
		if code == g {
			return name
		}
	}
	return ""
}

// calGasCodes mirrors the PLC's cal gas numbering.
var calGasCodes = map[string]contract.CalGas{
	config.CalZero: contract.CalGasZero, config.CalSpanCO: contract.CalGasSpanCO,
	config.CalSpanCO2: contract.CalGasSpanCO2, config.CalSpanCH4: contract.CalGasSpanCH4,
	config.CalAirAR: contract.CalGasAirAnalyserRm, config.CalAirPR: contract.CalGasAirPumpRm,
}

// lrNames are the LRGas bits by name.
var lrNames = []struct {
	bit  int32
	name string
}{{contract.LRCO, "CO"}, {contract.LRCH4, "CH4"}, {contract.LRO2, "O2"}}

func lrList(bits int32) []string {
	out := []string{}
	for _, g := range lrNames {
		if bits&g.bit != 0 {
			out = append(out, g.name)
		}
	}
	return out
}

func pointLR(p *config.Point, prm *contract.PointParams, tp *contract.Point) PointLRState {
	r := PointLRState{Class: p.Class, Enabled: prm.LREnabled && prm.LRApply != 0, Active: lrList(tp.LRActive)}
	if r.Enabled {
		f := func(bit int32, v float32) *float32 {
			if prm.LRApply&bit == 0 {
				return nil
			}
			return &v
		}
		r.COPpm, r.CH4Pct, r.O2Pct = f(contract.LRCO, prm.LRCOHiHiPpm), f(contract.LRCH4, prm.LRCH4HiHiPct), f(contract.LRO2, prm.LRO2LoLoPct)
	}
	if t := plcTime(tp.LRTripUs); !t.IsZero() {
		r.TrippedAt, r.TripGases, r.TripValues = &t, lrList(tp.LRTripBits), tp.LRTripValue
	}
	if t := plcTime(tp.LRClearUs); !t.IsZero() && tp.LRActive == 0 {
		r.ClearedAt = &t
	}
	return r
}
