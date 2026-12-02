package app

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/timallfrey/tbs-sim/internal/alarms"
	"github.com/timallfrey/tbs-sim/internal/calc"
	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/live"
	"github.com/timallfrey/tbs-sim/internal/watch"
)

// conditionKinds are the alarm kinds driven by SyncConditions.
var conditionKinds = []string{
	alarms.KindComms, alarms.KindRoomTrip, alarms.KindPumpInhibit, alarms.KindRoomAlarm, alarms.KindRoomFan,
	alarms.KindUPS, alarms.KindUPSBypass, alarms.KindConfig, alarms.KindHeartbeat, alarms.KindHistorian,
	alarms.KindBankFault, alarms.KindTube, alarms.KindStale,
	alarms.KindDevice, alarms.KindInstrument, alarms.KindInhibit, alarms.KindNotify, alarms.KindLastResort,
}

// bankKnockOn are the alarm kinds a bank state can explain.
var bankKnockOn = map[string]bool{alarms.KindStale: true, alarms.KindBankFault: true, alarms.KindTube: true}

// statesExplaining are bank states during which points aren't sampled (or
// faults are expected), so stale-reading and bank/tube alarms are knock-on.
var statesExplaining = map[contract.BankState]string{
	contract.StateHazTrip:          "room trip",
	contract.StatePumpInhibited:    "sample pump inhibited",
	contract.StatePowerLost:        "power lost",
	contract.StateRestartPurge:     "restarting (tube purge)",
	contract.StateRestartStabilise: "restarting (analysers settling)",
	contract.StateStopped:          "stopped",
	contract.StateManual:           "in manual/maintenance",
	contract.StateCalibrating:      "calibrating",
	contract.StateBagSampling:      "bag sampling",
	contract.StateGCSampling:       "GC sampling",
	contract.StateHolding:          "holding on one point",
}

const (
	heartbeatGrace   = 5 * time.Second  // after comms come up
	heartbeatPersist = 10 * time.Second // the PLC must miss the heartbeat this long
)

// clock is the app's alarm/event time base: the PLC clock, extrapolated
// at wall rate since the last update (the server clock before any).
func (s *Service) clock() time.Time {
	wall := s.o.Now().UTC()
	pt := plcTime(s.tags.System.ClockUs)
	if pt.IsZero() || s.lastUpdate.IsZero() {
		return wall
	}
	return pt.Add(wall.Sub(s.lastUpdate))
}

// gasesForCalc converts reported values for the fire indicators (NaN = missing).
func gasesForCalc(v *historian.PointValue) calc.Gases {
	get := func(k string) float64 {
		if g, ok := v.Gases[k]; ok {
			return float64(g.Value)
		}
		return math.NaN()
	}
	return calc.Gases{COPpm: get(historian.GasCO), CO2Pct: get(historian.GasCO2), CH4Pct: get(historian.GasCH4), O2Pct: get(historian.GasO2)}
}

// evaluatePoint runs the per-reading alarm checks. Called with s.mu held.
func (s *Service) evaluatePoint(pt *config.Point, v *historian.PointValue) {
	v.Indicators = calc.FireIndicators(gasesForCalc(v))
	ch4, okC := v.Gases[historian.GasCH4]
	o2, okO := v.Gases[historian.GasO2]
	if v.Valid && okC && okO {
		tr := append(s.trend[pt.ID], calc.TrendSample{T: v.Time, CH4: float64(ch4.Value), O2: float64(o2.Value)})
		if len(tr) > calc.TrajectoryWindowSamples {
			tr = tr[len(tr)-calc.TrajectoryWindowSamples:]
		}
		s.trend[pt.ID] = tr
	}
	prof := s.conf().PointAlarmProfile(pt)
	in := alarms.PointInput{
		Point: pt.ID, Bank: pt.Bank, Valid: v.Valid, Values: map[string]float64{}, OverRange: map[string]bool{},
		Zone: calc.CowardZone(v.CowardZone),
	}
	for k, g := range v.Gases {
		in.Values[k] = float64(g.Value)
		in.OverRange[k] = g.OverRange
	}
	for k, ind := range v.Indicators {
		if ind.Valid {
			in.Values[k] = ind.Value
		}
	}
	if prof != nil && prof.Trajectory != nil {
		r := calc.Trajectory(s.trend[pt.ID], time.Duration(prof.Trajectory.HorizonH*float64(time.Hour)))
		s.traj[pt.ID] = r
		in.Trajectory = &r
	}
	s.applyTransitions(s.alarms.EvaluatePoint(v.Time, in, prof))
}

// conditions returns the condition alarm kinds to sync now and the active
// conditions. With PLC comms down only the comms alarm is synced: every
// other condition is frozen at its last known state.
func (s *Service) conditions(now time.Time) ([]string, []alarms.Record) {
	wall := s.o.Now().UTC()
	commsOK := s.connected && !s.stale
	if !commsOK {
		if wall.Sub(s.startedAt) < s.o.PLCStaleAfter && !s.everConnected {
			return nil, nil // starting up: give the first connection a moment
		}
		why := "PLC comms lost: live values are stale"
		if !s.everConnected {
			why = "No connection to the PLC"
		}
		return []string{alarms.KindComms}, []alarms.Record{{ID: "sys:comms", Kind: alarms.KindComms, Severity: alarms.Alarm, Message: why}}
	}

	var cs []alarms.Record
	add := func(id, kind string, sev alarms.Severity, bank, point, msg string) {
		cs = append(cs, alarms.Record{ID: id, Kind: kind, Severity: sev, Bank: bank, Point: point, Message: msg})
	}
	sys := &s.tags.System
	tripped := !sys.RoomHazPowerOK || !sys.HazVoltagePresent
	switch {
	case tripped:
		add("sys:room-trip", alarms.KindRoomTrip, alarms.Alarm, "", "", "Room trip: hazardous-area power off, sampling stopped")
	case !sys.RoomSamplePumpPermit:
		add("sys:pump-inhibit", alarms.KindPumpInhibit, alarms.Warning, "", "", "Sample pump inhibited by the room safety system")
	}
	for _, name := range watch.RoomAlarms(sys.RoomAlarm) {
		add("sys:room-alarm:"+name, alarms.KindRoomAlarm, alarms.Alarm, "", "", "Analyser room alarm: "+name)
	}
	if !sys.RoomFanOK {
		add("sys:room-fan", alarms.KindRoomFan, alarms.Warning, "", "", "Analyser room fan not running")
	}
	if sys.UPSOnBattery {
		if sys.UPSLowBattery {
			add("sys:ups", alarms.KindUPS, alarms.Alarm, "", "", fmt.Sprintf("UPS battery low: %.0f min runtime left", sys.UPSRuntimeMin))
		} else {
			add("sys:ups", alarms.KindUPS, alarms.Warning, "", "", fmt.Sprintf("Mains failed: UPS on battery, %.0f min runtime", sys.UPSRuntimeMin))
		}
	}
	if sys.UPSBypass {
		add("sys:ups-bypass", alarms.KindUPSBypass, alarms.Warning, "", "", "UPS in bypass: no battery protection")
	}
	cs = append(cs, s.notifyConditions()...)
	if s.activationFailed != "" {
		add("sys:activation", alarms.KindConfig, alarms.Alarm, "", "", s.activationFailed)
	}
	if !s.cfgState.InSync && s.cfgState.Mismatch != "" {
		add("sys:config", alarms.KindConfig, alarms.Warning, "", "", "PLC configuration: "+s.cfgState.Mismatch)
	}
	if sys.AppHeartbeatOK {
		s.appHBBadSince = time.Time{}
	} else if s.appHBBadSince.IsZero() {
		s.appHBBadSince = wall
	}
	if !sys.AppHeartbeatOK && wall.Sub(s.commsUpAt) > heartbeatGrace && wall.Sub(s.appHBBadSince) > heartbeatPersist {
		msg := "The PLC is not receiving the app heartbeat"
		if sys.ServerAlarmingLost {
			msg += ": it is telling the site PLC that server alarming is lost"
		}
		add("sys:app-heartbeat", alarms.KindHeartbeat, alarms.Warning, "", "", msg)
	}
	if n := s.writer.dropped.Load(); n > 0 {
		add("sys:historian", alarms.KindHistorian, alarms.Warning, "", "", fmt.Sprintf("%d historian write(s) lost", n))
	}
	for _, b := range s.conf().Site.Banks {
		for _, f := range watch.BankFaults(s.tags.Bank[b.Number-1].FaultWord) {
			sev := alarms.Alarm
			if f == "Analyser" {
				sev = alarms.Warning
			}
			add("bank:"+b.ID+":"+f, alarms.KindBankFault, sev, b.ID, "", fmt.Sprintf("Bank %s: %s", b.ID, bankFaultText[f]))
		}
	}
	for _, d := range s.conf().PlantDevices() {
		td := &s.tags.Device[d.Number-1]
		if td.Fault {
			add("device:"+d.ID, alarms.KindDevice, alarms.Warning, d.Bank, "",
				fmt.Sprintf("%s (%s) not responding: commanded %s, reports %s", d.Label, d.ID, onOff(td.Cmd), onOff(td.Fb)))
		}
		if td.Inhibited {
			add("inhibit:"+d.ID, alarms.KindInhibit, alarms.Warning, d.Bank, "", fmt.Sprintf("%s (%s) inhibited: out of service", d.Label, d.ID))
		}
	}
	for _, b := range s.conf().Site.Banks {
		for _, a := range b.Analysers {
			if s.tags.Analyser[a.Number-1].Inhibited {
				add("inhibit:"+a.ID, alarms.KindInhibit, alarms.Warning, b.ID, "", fmt.Sprintf("Analyser %s inhibited: out of service, bank %s running without it", a.ID, b.ID))
			}
		}
	}
	for _, in := range s.conf().PlantInstruments() {
		ta := &s.tags.Analog[in.Number-1]
		st := contract.AnalogAlarm(ta.AlarmState)
		if st == contract.AnalogNormal || ta.Quality != 0 {
			continue
		}
		sev := alarms.Warning
		if st == contract.AnalogHighAlarm || st == contract.AnalogLowAlarm {
			sev = alarms.Alarm
		}
		dir := "high"
		if st == contract.AnalogLowAlarm || st == contract.AnalogLowWarning {
			dir = "low"
		}
		add("instrument:"+in.ID, alarms.KindInstrument, sev, in.Bank, "", fmt.Sprintf("%s %s: %.1f %s", in.Label, dir, ta.Value, in.Unit))
	}
	for _, p := range s.conf().Site.Points {
		tp := &s.tags.Point[p.Number-1]
		if tp.TubeFault {
			add(alarms.PointID(p.ID, "tube"), alarms.KindTube, alarms.Warning, p.Bank, p.ID,
				fmt.Sprintf("Tube %s %v (%s)", p.ID, contract.TubeFaultCode(tp.TubeFaultCode), p.Name))
		}
		if !tp.Enabled {
			continue
		}
		rv, ok := s.revisit[p.ID]
		if !ok {
			continue
		}
		last := plcTime(tp.LastSampledUs)
		if v, ok := s.latest[p.ID]; ok && v.Time.After(last) {
			last = v.Time
		}
		if since := s.samplingSince[p.Bank]; since.After(last) {
			last = since
		}
		limit := time.Duration((2*rv + 60) * float64(time.Second))
		if !last.IsZero() && now.Sub(last) > limit {
			add(alarms.PointID(p.ID, "stale"), alarms.KindStale, alarms.Warning, p.Bank, p.ID,
				fmt.Sprintf("%s not sampled for %s (expected about every %s)", p.ID, humanDur(now.Sub(last)), humanDur(time.Duration(rv)*time.Second)))
		}
	}
	s.lastResortConditions(func(r alarms.Record) { cs = append(cs, r) })
	return conditionKinds, cs
}

var bankFaultText = map[string]string{
	"PumpNoFb":      "sample pump commanded but not running",
	"SampleFlowLow": "sample flow low",
	"ValveNoFb":     "valve not responding",
	"Analyser":      "an analyser is faulted (running degraded)",
	"NoAnalyser":    "no usable analyser",
}

// suppression explains knock-on alarms by first-class states.
func (s *Service) suppression(r alarms.Record) string {
	if !s.connected || s.stale {
		return r.Suppressed // frozen while comms are down
	}
	sys := &s.tags.System
	if r.Kind == alarms.KindRoomFan && (!sys.RoomHazPowerOK || !sys.HazVoltagePresent) {
		return "room trip"
	}
	if !bankKnockOn[r.Kind] || r.Bank == "" {
		return ""
	}
	b := s.conf().Bank(r.Bank)
	if b == nil {
		return ""
	}
	if why, ok := statesExplaining[contract.BankState(s.tags.Bank[b.Number-1].State)]; ok {
		return "bank " + b.ID + ": " + why
	}
	return ""
}

// syncAlarms brings condition alarms, suppression and shelves up to date.
// Called with s.mu held.
func (s *Service) syncAlarms() {
	now := s.clock()
	if s.connected && !s.stale {
		for _, b := range s.conf().Site.Banks {
			st := contract.BankState(s.tags.Bank[b.Number-1].State)
			sampling := st == contract.StateSampling
			if sampling && !s.bankSampling[b.ID] {
				s.samplingSince[b.ID] = now // the revisit clock restarts when sampling resumes
			}
			s.bankSampling[b.ID] = sampling
		}
	}
	commsOK := s.connected && !s.stale
	if commsOK {
		s.lastResortTrips(!s.lrWatching)
	}
	s.lrWatching = commsOK
	kinds, conds := s.conditions(now)
	if kinds != nil {
		s.applyTransitions(s.alarms.SyncConditions(now, kinds, conds, s.suppression))
	}
	s.applyTransitions(s.alarms.Suppress(now, s.suppression))
	s.applyTransitions(s.alarms.Tick(now))
	s.checkUPSShutdown(now)
}

// applyTransitions records, persists and publishes alarm changes.
func (s *Service) applyTransitions(ts []alarms.Transition) {
	if len(ts) == 0 {
		return
	}
	var log []historian.AlarmLogEntry
	for _, t := range ts {
		a := t.Alarm
		rec, _ := json.Marshal(a)
		if t.Kind == alarms.TUpdate { // current state only: not history
			id, at := a.ID, t.Time
			s.writer.enqueue("alarm state", func(ctx context.Context) error { return s.store.SaveAlarm(ctx, id, rec, at) })
			continue
		}
		log = append(log, historian.AlarmLogEntry{
			Time: t.Time, AlarmID: a.ID, Transition: t.Kind, Kind: a.Kind, Severity: string(a.Severity),
			PointID: a.Point, BankID: a.Bank, Message: a.Message, User: t.User, Note: t.Note, Record: rec,
		})
		id := a.ID
		if t.Kind == alarms.TNormal {
			s.writer.enqueue("alarm state", func(ctx context.Context) error { return s.store.DeleteAlarm(ctx, id) })
		} else {
			at := t.Time
			s.writer.enqueue("alarm state", func(ctx context.Context) error { return s.store.SaveAlarm(ctx, id, rec, at) })
		}
		if t.Kind == alarms.TRaise || t.Kind == alarms.TEscalate || t.Kind == alarms.TClear || t.Kind == alarms.TAck ||
			t.Kind == alarms.TShelve || t.Kind == alarms.TUnshelve {
			sev := historian.SeverityInfo
			if (t.Kind == alarms.TRaise || t.Kind == alarms.TEscalate) && a.Suppressed == "" {
				sev = historian.SeverityWarning
			}
			msg := fmt.Sprintf("alarm %s: %s", t.Kind, a.Message)
			if t.User != "" {
				msg += " (" + t.User + ")"
			}
			if a.Suppressed != "" {
				msg += " [suppressed: " + a.Suppressed + "]"
			}
			ev := historian.Event{Time: t.Time, Source: historian.SourceApp, Kind: "alarm", Severity: sev, BankID: a.Bank, PointID: a.Point, Message: msg}
			s.writer.events(ev)
			s.hub.Publish(live.Message{Type: live.TypeEvent, Data: ev})
		}
	}
	if len(log) > 0 {
		s.writer.enqueue("alarm log", func(ctx context.Context) error { return s.store.InsertAlarmLog(ctx, log) })
	}
	s.hub.Publish(live.Message{Type: live.TypeAlarms, Data: s.alarms.List()})
	s.changed()
}

// checkUPSShutdown shuts the app down cleanly once the UPS has reported a
// low battery for ShutdownOnLowBattery, recording why (PLAN.md §9 power).
func (s *Service) checkUPSShutdown(now time.Time) {
	if s.o.ShutdownOnLowBattery <= 0 || s.shutdownRequested {
		return
	}
	if !(s.connected && !s.stale && s.tags.System.UPSLowBattery) {
		s.lowBatterySince = time.Time{}
		return
	}
	if s.lowBatterySince.IsZero() {
		s.lowBatterySince = s.o.Now()
	}
	if s.o.Now().Sub(s.lowBatterySince) < s.o.ShutdownOnLowBattery {
		return
	}
	s.shutdownRequested = true
	reason := "UPS battery low"
	s.shutdownReason = reason
	s.appEvent(context.Background(), "power", historian.SeverityWarning, "Shutting down cleanly: "+reason, nil)
	if s.o.OnShutdown != nil {
		go s.o.OnShutdown(reason)
	}
}

// restoreAlarms loads persisted alarm state.
func (s *Service) restoreAlarms(ctx context.Context) {
	raws, err := s.store.LoadAlarms(ctx)
	if err != nil {
		s.log.Error("loading alarms", "err", err)
		return
	}
	var rs []alarms.Record
	for _, raw := range raws {
		var r alarms.Record
		if json.Unmarshal(raw, &r) == nil {
			rs = append(rs, r)
		}
	}
	s.alarms.Restore(rs)
}

// recordOutage notes, as a gap, any time the app was down since it last
// ran, with the cause if it shut down cleanly. Data is never back-filled.
func (s *Service) recordOutage(ctx context.Context) {
	st, err := s.store.LoadStatus(ctx)
	if err != nil {
		s.log.Error("loading app status", "err", err)
		return
	}
	now := s.o.Now().UTC()
	if !st.LastSeen.IsZero() && now.Sub(st.LastSeen) > 30*time.Second {
		cause := st.ShutdownReason
		if cause == "" {
			cause = "did not shut down cleanly (crash or power loss)"
		}
		gap := now.Sub(st.LastSeen)
		s.appEvent(ctx, "gap", historian.SeverityWarning,
			fmt.Sprintf("App was down for %v, from %s (%s); data in that period was not recorded", gap.Round(time.Second), st.LastSeen.Format(time.RFC3339), cause),
			map[string]any{"from": st.LastSeen, "to": now, "gap_s": gap.Seconds(), "cause": cause})
	}
	if err := s.store.SetShutdown(ctx, "", time.Time{}); err != nil {
		s.log.Error("clearing shutdown reason", "err", err)
	}
	if err := s.store.TouchStatus(ctx, now); err != nil {
		s.log.Error("touching app status", "err", err)
	}
}

// Alarms returns the current alarms.
func (s *Service) Alarms() []alarms.Record { return s.alarms.List() }

// AlarmByID returns one current alarm.
func (s *Service) AlarmByID(id string) (alarms.Record, bool) { return s.alarms.Get(id) }

// AlarmAction runs an operator action on an alarm.
func (s *Service) AlarmAction(id, action, user string, d time.Duration, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock()
	var ts []alarms.Transition
	var err error
	switch action {
	case "ack":
		ts, err = s.alarms.Ack(now, id, user)
	case "shelve":
		ts, err = s.alarms.Shelve(now, id, user, d, reason)
	case "unshelve":
		ts, err = s.alarms.Unshelve(now, id, user)
	default:
		err = fmt.Errorf("unknown action %q", action)
	}
	s.applyTransitions(ts)
	return err
}

// humanDur formats a duration for operators: "45 min", "1 h 44 min".
func humanDur(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %02d min", m/60, m%60)
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}
