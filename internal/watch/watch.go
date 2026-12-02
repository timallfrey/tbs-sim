// Package watch turns successive tag snapshots into named events: state
// changes, readings, faults, command acks. The sim's log view and the app
// both use it. It may use config names (IDs); the PLC itself never does.
package watch

import (
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
)

// Event kinds.
const (
	KindScenario        = "scenario"
	KindSystem          = "system"
	KindState           = "state"
	KindMode            = "mode"
	KindPoint           = "point"
	KindReading         = "reading"
	KindBankFault       = "bank-fault"
	KindTubeFault       = "tube-fault"
	KindAnalyser        = "analyser"
	KindCmd             = "cmd"
	KindDevice          = "device"
	KindRoute           = "route"
	KindMaint           = "maintenance"
	KindAnalog          = "instrument"
	KindLastResort      = "last-resort" // a trip
	KindLastResortClear = "last-resort-clear"
)

// Event is one change seen in the PLC's tags.
type Event struct {
	Time  time.Time
	Kind  string
	Level slog.Level
	Bank  string // bank ID, if any
	Point string // point ID, if any
	Msg   string

	Reading *contract.Reading // KindReading
	Missed  int               // KindReading: readings lost since the previous one seen
	State   contract.BankState
	Tags    *contract.Tags // snapshot after the change
}

// Watcher diffs successive tag snapshots into events.
type Watcher struct {
	cfg     *config.Config
	prev    contract.Tags
	started bool

	deviceID   [contract.MaxDevices]string
	analogID   [contract.MaxAnalogs]string
	bankID     [contract.MaxBanks]string
	pointID    [contract.MaxPoints]string
	analyserID [contract.MaxAnalysers]string
}

// New returns a watcher; its first Diff (and the first after Reset) only
// records the baseline.
func New(cfg *config.Config) *Watcher {
	w := &Watcher{cfg: cfg}
	for _, d := range cfg.PlantDevices() {
		w.deviceID[d.Number-1] = d.ID
	}
	for _, in := range cfg.PlantInstruments() {
		w.analogID[in.Number-1] = in.ID
	}
	for _, b := range cfg.Site.Banks {
		w.bankID[b.Number-1] = b.ID
		for _, a := range b.Analysers {
			w.analyserID[a.Number-1] = a.ID
		}
	}
	for _, p := range cfg.Site.Points {
		w.pointID[p.Number-1] = p.ID
	}
	return w
}

// Reset makes the next Diff a new baseline, e.g. after a reconnect.
func (w *Watcher) Reset() { w.started = false }

// BankID returns the ID of bank number n, or "".
func (w *Watcher) BankID(n int32) string {
	if n < 1 || n > contract.MaxBanks {
		return ""
	}
	return w.bankID[n-1]
}

// PointID returns the ID of point number n, or "-".
func (w *Watcher) PointID(n int32) string { return w.point(n) }

// AnalyserID returns the ID of analyser number n, or "".
func (w *Watcher) AnalyserID(n int32) string {
	if n < 1 || n > contract.MaxAnalysers {
		return ""
	}
	return w.analyserID[n-1]
}

func (w *Watcher) point(n int32) string {
	if n < 1 || n > contract.MaxPoints {
		return "-"
	}
	return w.pointID[n-1]
}

// Diff returns the events between the previous snapshot and cur.
func (w *Watcher) Diff(now time.Time, cur contract.Tags) []Event {
	if !w.started {
		w.started, w.prev = true, cur
		return nil
	}
	prev := &w.prev
	var evs []Event
	add := func(e Event) {
		e.Time, e.Tags = now, &cur
		evs = append(evs, e)
	}
	level := func(bad bool) slog.Level {
		if bad {
			return slog.LevelWarn
		}
		return slog.LevelInfo
	}

	// System.
	ps, cs := &prev.System, &cur.System
	flag := func(name string, was, is, goodWhen bool) {
		if was != is {
			add(Event{Kind: KindSystem, Level: level(is != goodWhen), Msg: fmt.Sprintf("%s %v", name, is)})
		}
	}
	flag("RunningDefaults", ps.RunningDefaults, cs.RunningDefaults, false)
	flag("Unconfigured", ps.Unconfigured, cs.Unconfigured, false)
	if ps.ProgramVersion != cs.ProgramVersion && ps.ProgramVersion != 0 {
		add(Event{Kind: KindSystem, Level: slog.LevelWarn, Msg: fmt.Sprintf("ProgramVersion %d → %d", ps.ProgramVersion, cs.ProgramVersion)})
	}
	if !prev.ParamActive.SameTopology(&cur.ParamActive) && prev.System.Heartbeat != 0 {
		add(Event{Kind: KindSystem, Level: slog.LevelWarn, Msg: "PLC topology changed: all banks restarting"})
	}
	flag("AppHeartbeatOK", ps.AppHeartbeatOK, cs.AppHeartbeatOK, true)
	if ps.ServerAlarmingLost != cs.ServerAlarmingLost {
		msg := "ServerAlarmingLost false: the server is alarming again"
		if cs.ServerAlarmingLost {
			msg = "ServerAlarmingLost true: the site PLC is told only last-resort limits are active"
		}
		add(Event{Kind: KindSystem, Level: level(cs.ServerAlarmingLost), Msg: msg})
	}
	flag("RoomHazPowerOK", ps.RoomHazPowerOK, cs.RoomHazPowerOK, true)
	flag("RoomSamplePumpPermit", ps.RoomSamplePumpPermit, cs.RoomSamplePumpPermit, true)
	flag("RoomFanOK", ps.RoomFanOK, cs.RoomFanOK, true)
	flag("HazVoltagePresent", ps.HazVoltagePresent, cs.HazVoltagePresent, true)
	flag("UPSOnBattery", ps.UPSOnBattery, cs.UPSOnBattery, false)
	flag("UPSLowBattery", ps.UPSLowBattery, cs.UPSLowBattery, false)
	flag("UPSBypass", ps.UPSBypass, cs.UPSBypass, false)
	if ps.RoomAlarm != cs.RoomAlarm {
		add(Event{Kind: KindSystem, Level: level(cs.RoomAlarm != 0), Msg: "RoomAlarm " + RoomAlarmNames(cs.RoomAlarm)})
	}
	if ps.ConfigVersion != cs.ConfigVersion || ps.ConfigChecksum != cs.ConfigChecksum {
		add(Event{Kind: KindSystem, Msg: fmt.Sprintf("active config v%d checksum %08x", cs.ConfigVersion, uint32(cs.ConfigChecksum))})
	}

	// Banks.
	for i := range cur.Bank {
		pb, cb := &prev.Bank[i], &cur.Bank[i]
		if !cb.Enabled {
			continue
		}
		bank := w.bankID[i]
		if pb.Mode != cb.Mode {
			add(Event{Kind: KindMode, Bank: bank, Msg: fmt.Sprintf("mode %v → %v", contract.BankMode(pb.Mode), contract.BankMode(cb.Mode))})
		}
		if pb.State != cb.State {
			st := contract.BankState(cb.State)
			bad := st == contract.StateHazTrip || st == contract.StatePumpInhibited || st == contract.StatePowerLost
			add(Event{Kind: KindState, Level: level(bad), Bank: bank, State: st,
				Msg: fmt.Sprintf("state %v → %v", contract.BankState(pb.State), st)})
		}
		if pb.CurrentPoint != cb.CurrentPoint && cb.CurrentPoint != 0 {
			add(Event{Kind: KindPoint, Level: slog.LevelDebug, Bank: bank, Point: w.point(cb.CurrentPoint),
				Msg: fmt.Sprintf("selected %s, next %s", w.point(cb.CurrentPoint), w.points(cb.NextPoints[:]))})
		}
		if pb.Result.Seq != cb.Result.Seq {
			r := cb.Result
			missed := int(r.Seq - pb.Result.Seq - 1)
			if missed < 0 { // PLC restarted its count
				missed = 0
			}
			msg := w.formatReading(i, &r)
			if missed > 0 {
				msg += fmt.Sprintf(" (%d reading(s) missed before this)", missed)
			}
			add(Event{Kind: KindReading, Level: level(!r.Valid || missed > 0), Bank: bank, Point: w.point(r.Point),
				Reading: &r, Missed: missed, Msg: msg})
		}
		if pb.FaultWord != cb.FaultWord {
			add(Event{Kind: KindBankFault, Level: level(cb.FaultWord != 0), Bank: bank,
				Msg: "faults " + BankFaultNames(cb.FaultWord)})
		}
	}

	// Last-resort limits (PLAN.md §19).
	for n := range cur.Point {
		pp, cp := &prev.Point[n], &cur.Point[n]
		if pp.LRActive == cp.LRActive && pp.LRTripCount == cp.LRTripCount {
			continue
		}
		pt := w.pointID[n]
		bank := ""
		if cp.Bank > 0 {
			bank = w.bankID[cp.Bank-1]
		}
		if cp.LRTripCount != pp.LRTripCount {
			v := cp.LRTripValue
			add(Event{Kind: KindLastResort, Level: slog.LevelError, Bank: bank, Point: pt,
				Msg: fmt.Sprintf("LAST-RESORT %s %s tripped (CO %.0f ppm, CH4 %.2f %%, O2 %.2f %%)", pt, LRGasNames(cp.LRTripBits), v.COPpm, v.CH4Pct, v.O2Pct)})
		}
		if cleared := pp.LRActive &^ cp.LRActive; cleared != 0 {
			add(Event{Kind: KindLastResortClear, Bank: bank, Point: pt, Msg: fmt.Sprintf("last-resort %s %s cleared", pt, LRGasNames(cleared))})
		}
	}

	// Tubes.
	for n := range cur.Point {
		pp, cp := &prev.Point[n], &cur.Point[n]
		if pp.TubeFault == cp.TubeFault {
			continue
		}
		pt := w.pointID[n]
		bank := ""
		if cp.Bank > 0 {
			bank = w.bankID[cp.Bank-1]
		}
		if cp.TubeFault {
			add(Event{Kind: KindTubeFault, Level: slog.LevelWarn, Bank: bank, Point: pt,
				Msg: fmt.Sprintf("tube %s %v (flow %.2f L/min, vacuum %.1f kPa)", pt,
					contract.TubeFaultCode(cp.TubeFaultCode), cp.PurgeFlowLpm, cp.PurgeVacuumKPa)})
		} else {
			add(Event{Kind: KindTubeFault, Bank: bank, Point: pt, Msg: fmt.Sprintf("tube %s fault reset", pt)})
		}
	}

	// Analysers.
	for i := range cur.Analyser {
		pa, ca := &prev.Analyser[i], &cur.Analyser[i]
		// OutOfRange comes and goes with every high point on a low-range
		// unit; it's carried in the tags but not worth a log line.
		const quiet = ^contract.AnalyserStatusOutOfRange
		if !ca.Enabled || (pa.CommsOK == ca.CommsOK && pa.StatusWord&quiet == ca.StatusWord&quiet) {
			continue
		}
		bad := !ca.CommsOK || ca.StatusWord&contract.AnalyserStatusFault != 0
		add(Event{Kind: KindAnalyser, Level: level(bad), Bank: w.bankID[ca.Bank-1],
			Msg: fmt.Sprintf("analyser %s comms %v status %s", w.analyserID[i], ca.CommsOK, AnalyserStatusNames(ca.StatusWord))})
	}

	// Analyser inhibits.
	for i := range cur.Analyser {
		if pa, ca := &prev.Analyser[i], &cur.Analyser[i]; ca.Enabled && pa.Inhibited != ca.Inhibited {
			what := "returned to service"
			if ca.Inhibited {
				what = "inhibited (out of service)"
			}
			add(Event{Kind: KindAnalyser, Level: level(ca.Inhibited), Bank: w.bankID[ca.Bank-1], Msg: "analyser " + w.analyserID[i] + " " + what})
		}
	}

	// Devices: faults and inhibits (commands themselves are logged as commands).
	for i := range cur.Device {
		pd, cd := &prev.Device[i], &cur.Device[i]
		if cd.Kind == 0 {
			continue
		}
		bank := w.BankID(cd.Bank)
		if pd.Fault != cd.Fault {
			msg := fmt.Sprintf("device %s fault cleared", w.deviceID[i])
			if cd.Fault {
				msg = fmt.Sprintf("device %s fault: commanded %s, reports %s", w.deviceID[i], onOff(cd.Cmd), onOff(cd.Fb))
			}
			add(Event{Kind: KindDevice, Level: level(cd.Fault), Bank: bank, Msg: msg})
		}
		if pd.Inhibited != cd.Inhibited {
			what := "returned to service"
			if cd.Inhibited {
				what = "inhibited (out of service)"
			}
			add(Event{Kind: KindDevice, Level: level(cd.Inhibited), Bank: bank, Msg: "device " + w.deviceID[i] + " " + what})
		}
	}

	// Instruments: PLC-evaluated alarm states.
	for i := range cur.Analog {
		pa, ca := &prev.Analog[i], &cur.Analog[i]
		if ca.Kind != 0 && (pa.AlarmState != ca.AlarmState || pa.Quality&contract.AnalogQualityBad != ca.Quality&contract.AnalogQualityBad) {
			st := contract.AnalogAlarm(ca.AlarmState).String()
			if ca.Quality&contract.AnalogQualityBad != 0 {
				st = "bad signal"
			}
			add(Event{Kind: KindAnalog, Level: level(ca.AlarmState != 0 || ca.Quality&contract.AnalogQualityBad != 0), Bank: w.BankID(ca.Bank),
				Msg: fmt.Sprintf("instrument %s %s (%.1f)", w.analogID[i], st, ca.Value)})
		}
	}

	// Banks: routes and maintenance takeovers.
	for i := range cur.Bank {
		pb, cb := &prev.Bank[i], &cur.Bank[i]
		if !cb.Enabled {
			continue
		}
		bank := w.bankID[i]
		if pb.Route != cb.Route || pb.RouteArg != cb.RouteArg {
			msg := "route ended"
			if cb.Route != 0 {
				msg = "route " + w.RouteText(cb.Route, cb.RouteArg)
			}
			add(Event{Kind: KindRoute, Bank: bank, Msg: msg})
		}
		if pb.MaintUser != cb.MaintUser || pb.MaintSinceUs != cb.MaintSinceUs {
			msg := "takeover ended"
			if cb.MaintSinceUs != 0 {
				msg = fmt.Sprintf("taken over by user %d", cb.MaintUser)
			}
			add(Event{Kind: KindMaint, Bank: bank, Msg: msg})
		}
	}

	// Commands.
	if prev.CmdAck != cur.CmdAck {
		a := cur.CmdAck
		res := contract.CmdResult(a.Result)
		add(Event{Kind: KindCmd, Level: level(res != contract.ResultOK),
			Msg: fmt.Sprintf("cmd seq %d %v → %v (reason %d)", a.Seq, contract.CmdCode(cur.Cmd.Code), res, a.Reason)})
	}

	w.prev = cur
	return evs
}

func (w *Watcher) points(ns []int32) string {
	var s []string
	for _, n := range ns {
		if n != 0 {
			s = append(s, w.point(n))
		}
	}
	return "[" + strings.Join(s, " ") + "]"
}

func (w *Watcher) formatReading(bank int, r *contract.Reading) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s", w.point(r.Point))
	if !r.Valid {
		b.WriteString(" INVALID")
	}
	for s := range contract.MaxAnalysersPerBank {
		n := contract.AnalyserNumber(int32(bank+1), int32(s+1))
		id := w.analyserID[n-1]
		if id == "" {
			// A slot this config doesn't name (the PLC's topology differs).
			if !r.AnalyserOK[s] {
				continue
			}
			id = fmt.Sprintf("analyser%d", n)
		}
		if !r.AnalyserOK[s] {
			fmt.Fprintf(&b, " %s{--}", id)
			continue
		}
		g := r.Avg[s]
		fmt.Fprintf(&b, " %s{CO %.1fppm CO2 %.2f%% CH4 %.2f%% O2 %.2f%%}", id, g.COPpm, g.CO2Pct, g.CH4Pct, g.O2Pct)
	}
	return b.String()
}

func bitList(v int32, names map[int32]string, order []int32) []string {
	s := []string{}
	for _, bit := range order {
		if v&bit != 0 {
			s = append(s, names[bit])
		}
	}
	return s
}

func joinOrNone(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ",")
}

var (
	bankFaultBits = []int32{contract.BankFaultPumpNoFb, contract.BankFaultSampleFlowLow, contract.BankFaultValveNoFb,
		contract.BankFaultAnalyser, contract.BankFaultNoAnalyser}
	bankFaultName = map[int32]string{
		contract.BankFaultPumpNoFb: "PumpNoFb", contract.BankFaultSampleFlowLow: "SampleFlowLow",
		contract.BankFaultValveNoFb: "ValveNoFb", contract.BankFaultAnalyser: "Analyser",
		contract.BankFaultNoAnalyser: "NoAnalyser",
	}
	roomAlarmBits = []int32{contract.RoomAlarmVentFail, contract.RoomAlarmFlammable, contract.RoomAlarmToxic, contract.RoomAlarmO2Deficiency}
	roomAlarmName = map[int32]string{
		contract.RoomAlarmVentFail: "VentFail", contract.RoomAlarmFlammable: "Flammable",
		contract.RoomAlarmToxic: "Toxic", contract.RoomAlarmO2Deficiency: "O2Deficiency",
	}
	analyserStatusBits = []int32{contract.AnalyserStatusFault, contract.AnalyserStatusMaintenance, contract.AnalyserStatusOutOfRange}
	analyserStatusName = map[int32]string{
		contract.AnalyserStatusFault: "Fault", contract.AnalyserStatusMaintenance: "Maintenance",
		contract.AnalyserStatusOutOfRange: "OutOfRange",
	}
)

// BankFaults names the set bits of a Bank.FaultWord.
func BankFaults(v int32) []string { return bitList(v, bankFaultName, bankFaultBits) }

// RoomAlarms names the set bits of System.RoomAlarm.
func RoomAlarms(v int32) []string { return bitList(v, roomAlarmName, roomAlarmBits) }

// AnalyserStatus names the set bits of Analyser.StatusWord.
func AnalyserStatus(v int32) []string { return bitList(v, analyserStatusName, analyserStatusBits) }

// BankFaultNames is BankFaults joined, or "none".
func BankFaultNames(v int32) string { return joinOrNone(BankFaults(v)) }

// RoomAlarmNames is RoomAlarms joined, or "none".
func RoomAlarmNames(v int32) string { return joinOrNone(RoomAlarms(v)) }

// AnalyserStatusNames is AnalyserStatus joined, or "none".
func AnalyserStatusNames(v int32) string { return joinOrNone(AnalyserStatus(v)) }

// Summary returns a one-line-per-bank status view.
func (w *Watcher) Summary(t contract.Tags) []string {
	var lines []string
	for i, b := range t.Bank {
		if !b.Enabled {
			continue
		}
		line := fmt.Sprintf("bank %s: %-16v mode %-11v point %-4s step %-9v next %s cycles %d faults %s",
			w.bankID[i], contract.BankState(b.State), contract.BankMode(b.Mode), w.point(b.CurrentPoint),
			contract.PointStep(b.Step), w.points(b.NextPoints[:]), b.CycleCount, BankFaultNames(b.FaultWord))
		lines = append(lines, line)
	}
	var faults []string
	for n, p := range t.Point {
		if p.TubeFault {
			faults = append(faults, fmt.Sprintf("%s:%v", w.pointID[n], contract.TubeFaultCode(p.TubeFaultCode)))
		}
	}
	if len(faults) > 0 {
		lines = append(lines, "tube faults: "+strings.Join(faults, " "))
	}
	return lines
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// RouteText describes a bank route.
func (w *Watcher) RouteText(route, arg int32) string {
	switch contract.RouteKind(route) {
	case contract.RouteBagIn:
		return "bag in → analysers"
	case contract.RouteBagOut:
		return w.PointID(arg) + " → bag out"
	case contract.RouteGC:
		return w.PointID(arg) + " → GC"
	case contract.RouteCal:
		return contract.CalGas(arg).String() + " → analysers"
	}
	return contract.RouteKind(route).String()
}

// DeviceID returns the config ID of device number n, or "".
func (w *Watcher) DeviceID(n int32) string {
	if n < 1 || n > contract.MaxDevices {
		return ""
	}
	return w.deviceID[n-1]
}

// LRGasNames names LRGas bits, e.g. "CO high-high, O2 low-low".
func LRGasNames(bits int32) string {
	var out []string
	for _, b := range []struct {
		bit  int32
		name string
	}{{contract.LRCO, "CO high-high"}, {contract.LRCH4, "CH4 high-high"}, {contract.LRO2, "O2 low-low"}} {
		if bits&b.bit != 0 {
			out = append(out, b.name)
		}
	}
	if len(out) == 0 {
		return "none"
	}
	return strings.Join(out, ", ")
}
