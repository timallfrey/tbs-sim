package sim

import (
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/sim/plc"
)

// Event kinds.
const (
	KindScenario  = "scenario"
	KindSystem    = "system"
	KindState     = "state"
	KindMode      = "mode"
	KindPoint     = "point"
	KindReading   = "reading"
	KindBankFault = "bank-fault"
	KindTubeFault = "tube-fault"
	KindAnalyser  = "analyser"
	KindCmd       = "cmd"
)

// Event is one change seen in the PLC's tags (or a scenario event firing).
type Event struct {
	Time    time.Time
	Elapsed time.Duration
	Kind    string
	Level   slog.Level
	Bank    string // bank ID, if any
	Point   string // point ID, if any
	Msg     string

	Reading *contract.Reading // KindReading
	State   contract.BankState
	Tags    *plc.Tags // snapshot after the change, for tests
}

// watcher diffs successive tag snapshots into events. It's a bench tool,
// so it may use config names; the PLC itself never does.
type watcher struct {
	cfg     *config.Config
	prev    plc.Tags
	started bool

	bankID     [contract.MaxBanks]string
	pointID    [contract.MaxPoints]string
	analyserID [contract.MaxAnalysers]string
}

// newWatcher returns a watcher; its first diff only records the baseline.
func newWatcher(cfg *config.Config) *watcher {
	w := &watcher{cfg: cfg}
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

func (w *watcher) point(n int32) string {
	if n < 1 || n > contract.MaxPoints {
		return "-"
	}
	return w.pointID[n-1]
}

func (w *watcher) diff(now time.Time, elapsed time.Duration, cur plc.Tags) []Event {
	if !w.started {
		w.started, w.prev = true, cur
		return nil
	}
	prev := &w.prev
	var evs []Event
	add := func(e Event) {
		e.Time, e.Elapsed, e.Tags = now, elapsed, &cur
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
	flag("AppHeartbeatOK", ps.AppHeartbeatOK, cs.AppHeartbeatOK, true)
	flag("RoomHazPowerOK", ps.RoomHazPowerOK, cs.RoomHazPowerOK, true)
	flag("RoomSamplePumpPermit", ps.RoomSamplePumpPermit, cs.RoomSamplePumpPermit, true)
	flag("RoomFanOK", ps.RoomFanOK, cs.RoomFanOK, true)
	flag("HazVoltagePresent", ps.HazVoltagePresent, cs.HazVoltagePresent, true)
	flag("UPSOnBattery", ps.UPSOnBattery, cs.UPSOnBattery, false)
	flag("UPSLowBattery", ps.UPSLowBattery, cs.UPSLowBattery, false)
	flag("UPSBypass", ps.UPSBypass, cs.UPSBypass, false)
	if ps.RoomAlarm != cs.RoomAlarm {
		add(Event{Kind: KindSystem, Level: level(cs.RoomAlarm != 0), Msg: "RoomAlarm " + roomAlarmNames(cs.RoomAlarm)})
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
			add(Event{Kind: KindReading, Level: level(!r.Valid), Bank: bank, Point: w.point(r.Point),
				Reading: &r, Msg: w.formatReading(i, &r)})
		}
		if pb.FaultWord != cb.FaultWord {
			add(Event{Kind: KindBankFault, Level: level(cb.FaultWord != 0), Bank: bank,
				Msg: "faults " + bankFaultNames(cb.FaultWord)})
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
			Msg: fmt.Sprintf("analyser %s comms %v status %s", w.analyserID[i], ca.CommsOK, analyserStatusNames(ca.StatusWord))})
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

func (w *watcher) points(ns []int32) string {
	var s []string
	for _, n := range ns {
		if n != 0 {
			s = append(s, w.point(n))
		}
	}
	return "[" + strings.Join(s, " ") + "]"
}

func (w *watcher) formatReading(bank int, r *contract.Reading) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s", w.point(r.Point))
	if !r.Valid {
		b.WriteString(" INVALID")
	}
	for s := range contract.MaxAnalysersPerBank {
		id := w.slotAnalyser(bank, s+1)
		if id == "" {
			continue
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

func (w *watcher) slotAnalyser(bank, slot int) string {
	b := &w.cfg.Site.Banks[bank]
	if slot <= len(b.Analysers) {
		return b.Analysers[slot-1].ID
	}
	return ""
}

func bitNames(v int32, names map[int32]string, order []int32) string {
	if v == 0 {
		return "none"
	}
	var s []string
	for _, bit := range order {
		if v&bit != 0 {
			s = append(s, names[bit])
		}
	}
	return strings.Join(s, ",")
}

func bankFaultNames(v int32) string {
	return bitNames(v, map[int32]string{
		contract.BankFaultPumpNoFb: "PumpNoFb", contract.BankFaultSampleFlowLow: "SampleFlowLow",
		contract.BankFaultValveNoFb: "ValveNoFb", contract.BankFaultAnalyser: "Analyser",
		contract.BankFaultNoAnalyser: "NoAnalyser",
	}, []int32{contract.BankFaultPumpNoFb, contract.BankFaultSampleFlowLow, contract.BankFaultValveNoFb,
		contract.BankFaultAnalyser, contract.BankFaultNoAnalyser})
}

func roomAlarmNames(v int32) string {
	return bitNames(v, map[int32]string{
		contract.RoomAlarmVentFail: "VentFail", contract.RoomAlarmFlammable: "Flammable",
		contract.RoomAlarmToxic: "Toxic", contract.RoomAlarmO2Deficiency: "O2Deficiency",
	}, []int32{contract.RoomAlarmVentFail, contract.RoomAlarmFlammable, contract.RoomAlarmToxic, contract.RoomAlarmO2Deficiency})
}

func analyserStatusNames(v int32) string {
	return bitNames(v, map[int32]string{
		contract.AnalyserStatusFault: "Fault", contract.AnalyserStatusMaintenance: "Maintenance",
		contract.AnalyserStatusOutOfRange: "OutOfRange",
	}, []int32{contract.AnalyserStatusFault, contract.AnalyserStatusMaintenance, contract.AnalyserStatusOutOfRange})
}

// Summary returns a one-line-per-bank status view.
func (s *Sim) Summary() []string {
	t := s.plc.Snapshot()
	w := s.watch
	var lines []string
	for i, b := range t.Bank {
		if !b.Enabled {
			continue
		}
		line := fmt.Sprintf("bank %s: %-16v mode %-11v point %-4s step %-9v next %s cycles %d faults %s",
			w.bankID[i], contract.BankState(b.State), contract.BankMode(b.Mode), w.point(b.CurrentPoint),
			contract.PointStep(b.Step), w.points(b.NextPoints[:]), b.CycleCount, bankFaultNames(b.FaultWord))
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
