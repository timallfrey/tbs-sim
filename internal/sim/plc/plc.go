// Package plc is the bench sim's "PLC program" (PLAN.md §4, §7): per-bank
// sequencing, modes, trip/restart handling, fault detection, the command
// handshake, heartbeats and parameter validation. It is a simulator, never a
// production controller.
//
// It sees only the IO image, its Hardware build and its tags, like a real
// controller. App-only data (names, tube lengths, alarm levels) never reaches it.
package plc

import (
	"sync"
	"time"

	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/sim/simio"
)

// Tags is the PLC's whole tag database.
type Tags = contract.Tags

// PLC is the simulated controller. Scan runs the program; the Write methods
// are the app-writable tags. All methods are safe for concurrent use.
type PLC struct {
	mu   sync.Mutex
	hw   *Hardware
	tags Tags
	bank [contract.MaxBanks]*bankRT
	tube [contract.MaxPoints]tubeRT
	dev  deviceMap

	firstScan  bool
	poweredOff bool
	lastCmdSeq int32
	lastAppHB  int32
	appHBSeen  bool
	appHBAt    time.Time
	hbAcc      time.Duration

	// watchdogClock times the app heartbeat; nil = scan (PLC) time.
	watchdogClock func() time.Time

	// Current scan.
	now time.Time
	dt  time.Duration
	in  *simio.Inputs
}

// deviceMap gives the TBS_Device index of each physical device; -1 = none.
type deviceMap struct {
	pointValve                                            [contract.MaxPoints]int
	samplePump, purgePump, bagValve, calZero, calSpan, gc [contract.MaxBanks]int
}

// New creates a PLC for a hardware build. retained is the parameter block
// from retained memory; if it is nil or fails validation the PLC runs on
// safe defaults. A warm start assumes the tubes are already purged and goes
// straight to sampling; a cold start runs the restart sequence first.
func New(hw *Hardware, retained *contract.Params, warm bool) *PLC {
	p := &PLC{hw: hw, firstScan: true}

	if retained != nil && len(retained.Validate(&hw.Topology)) == 0 {
		p.tags.ParamActive = *retained
	} else {
		p.tags.ParamActive = defaultParams(hw)
		p.tags.System.RunningDefaults = true
	}
	p.tags.ParamStage = p.tags.ParamActive

	p.buildDevices()

	for i, fitted := range hw.Topology.BankFitted {
		if !fitted {
			continue
		}
		b := &bankRT{num: int32(i + 1), pts: hw.bankPoints(int32(i + 1)), mode: contract.ModeAuto}
		if warm {
			b.state = contract.StateSampling
		} else {
			b.state = contract.StateRestartPurge
		}
		p.bank[i] = b
	}
	for i := range hw.Analysers {
		if a := hw.Analysers[i]; a.Fitted {
			p.tags.Analyser[i] = contract.Analyser{Enabled: true, Bank: a.Bank, Slot: a.Slot}
		}
	}
	return p
}

func (p *PLC) buildDevices() {
	d := &p.dev
	for i := range d.pointValve {
		d.pointValve[i] = -1
	}
	for i := range contract.MaxBanks {
		d.samplePump[i], d.purgePump[i], d.bagValve[i], d.calZero[i], d.calSpan[i], d.gc[i] = -1, -1, -1, -1, -1, -1
	}
	next := 0
	add := func(kind contract.DeviceKind, bank, point int32, hasFb bool) int {
		p.tags.Device[next] = contract.Device{Kind: int32(kind), Bank: bank, Point: point, HasFb: hasFb}
		next++
		return next - 1
	}
	for i, fitted := range p.hw.Topology.BankFitted {
		if !fitted {
			continue
		}
		b := int32(i + 1)
		for _, n := range p.hw.bankPoints(b) {
			d.pointValve[n-1] = add(contract.DevicePointValve, b, n, false)
		}
		d.samplePump[i] = add(contract.DeviceSamplePump, b, 0, true)
		d.purgePump[i] = add(contract.DevicePurgePump, b, 0, true)
		d.bagValve[i] = add(contract.DeviceBagValve, b, 0, false)
		d.calZero[i] = add(contract.DeviceCalZero, b, 0, false)
		d.calSpan[i] = add(contract.DeviceCalSpan, b, 0, false)
		if p.hw.GCBank[i] {
			d.gc[i] = add(contract.DeviceGCValve, b, 0, false)
		}
	}
}

// PowerOff models the controller losing power (UPS exhausted): it stops
// scanning, so its heartbeat stops, and every output drops.
func (p *PLC) PowerOff() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.poweredOff = true
	for i := range p.tags.Device {
		p.tags.Device[i].Cmd, p.tags.Device[i].ManualOverride = false, false
	}
}

// PowerOn is a cold start after a power loss: tags in retained memory
// (parameters, counters, the last command) survive; runtime state does not.
// Every bank starts in Auto with the restart sequence, because the tubes
// stopped purging while the power was off.
func (p *PLC) PowerOn() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.poweredOff {
		return
	}
	p.poweredOff, p.firstScan, p.appHBSeen, p.hbAcc = false, true, false, 0
	if len(p.tags.ParamActive.Validate(&p.hw.Topology)) != 0 {
		p.tags.ParamActive = defaultParams(p.hw)
		p.tags.System.RunningDefaults = true
	}
	p.tube = [contract.MaxPoints]tubeRT{}
	for i, b := range p.bank {
		if b != nil {
			p.bank[i] = &bankRT{num: b.num, pts: b.pts, mode: contract.ModeAuto, state: contract.StateRestartPurge, result: b.result, seq: b.seq}
		}
	}
}

// Powered reports whether the controller is running.
func (p *PLC) Powered() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.poweredOff
}

// Snapshot returns a copy of every tag.
func (p *PLC) Snapshot() Tags {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.tags
}

// WriteCmd writes TBS_Cmd. The PLC acts on it at its next scan if Seq is new.
func (p *PLC) WriteCmd(c contract.Cmd) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tags.Cmd = c
}

// WriteAppHeartbeat writes TBS_AppHeartbeat.
func (p *PLC) WriteAppHeartbeat(v int32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tags.AppHeartbeat = v
}

// WriteParamStage writes TBS_ParamStage. It has no effect until WriteParams.
func (p *PLC) WriteParamStage(prm contract.Params) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tags.ParamStage = prm
}

// Scan runs one PLC scan: read inputs, run the program, write outputs.
func (p *PLC) Scan(now time.Time, dt time.Duration, in *simio.Inputs, out *simio.Outputs) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.poweredOff {
		*out = simio.Outputs{}
		return
	}
	p.now, p.dt, p.in = now, dt, in

	if p.firstScan {
		// Never act on a command written while the PLC wasn't running, and
		// never pretend it was done: reject it explicitly.
		if c := p.tags.Cmd; c.Seq != p.tags.CmdAck.Seq {
			p.tags.CmdAck = contract.CmdAck{Seq: c.Seq, Result: int32(contract.ResultRejectedMode), Reason: contract.ReasonNotRunning}
		}
		p.lastCmdSeq = p.tags.Cmd.Seq
		p.lastAppHB = p.tags.AppHeartbeat
		p.firstScan = false
	}

	p.appHeartbeat()
	p.commands()
	p.tubeFaults()
	for _, b := range p.bank {
		if b != nil {
			p.bankFaults(b)
			p.runBank(b)
		}
	}
	p.writeOutputs(out)
	p.writeStatus()
}

// UseWallClockWatchdog times the app heartbeat on the given clock instead
// of scan time. The app heartbeat is a comms watchdog, so when the sim runs
// accelerated and a real app writes it in wall time, it must be timed in
// wall time too. (On a real PLC the two clocks are the same.)
func (p *PLC) UseWallClockWatchdog(clock func() time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.watchdogClock = clock
}

func (p *PLC) appHeartbeat() {
	now := p.now
	if p.watchdogClock != nil {
		now = p.watchdogClock()
	}
	if hb := p.tags.AppHeartbeat; hb != p.lastAppHB {
		p.lastAppHB = hb
		p.appHBSeen = true
		p.appHBAt = now
	}
	p.tags.System.AppHeartbeatOK = p.appHBSeen && now.Sub(p.appHBAt) < AppHeartbeatTimeout
}

func (p *PLC) hazOK() bool {
	return p.in.Room.HazPowerOK && p.in.Room.HazVoltagePresent
}

func (p *PLC) setDev(idx int, on bool) {
	if idx >= 0 {
		p.tags.Device[idx].Cmd = on
	}
}

func (p *PLC) devCmd(idx int) bool { return idx >= 0 && p.tags.Device[idx].Cmd }

// autoOutputs drives a bank's devices for automatic operation: purge on,
// only `point` routed to the sample header, sample pump as given, all
// routes (bag, GC, cal) closed.
func (p *PLC) autoOutputs(b *bankRT, point int32, samplePump bool) {
	i := b.num - 1
	for _, n := range b.pts {
		p.setDev(p.dev.pointValve[n-1], n == point)
	}
	p.setDev(p.dev.samplePump[i], samplePump)
	p.setDev(p.dev.purgePump[i], true)
	for _, d := range []int{p.dev.bagValve[i], p.dev.calZero[i], p.dev.calSpan[i], p.dev.gc[i]} {
		p.setDev(d, false)
	}
	p.clearOverrides(b)
}

// allOff de-energises every device in a bank (hazardous power lost).
func (p *PLC) allOff(b *bankRT) {
	for idx := range p.tags.Device {
		if p.tags.Device[idx].Bank == b.num {
			p.tags.Device[idx].Cmd = false
		}
	}
	p.clearOverrides(b)
}

func (p *PLC) clearOverrides(b *bankRT) {
	for idx := range p.tags.Device {
		if p.tags.Device[idx].Bank == b.num {
			p.tags.Device[idx].ManualOverride = false
		}
	}
}

func (p *PLC) writeOutputs(out *simio.Outputs) {
	*out = simio.Outputs{}
	for n, idx := range p.dev.pointValve {
		out.PointValve[n] = p.devCmd(idx)
	}
	for i := range contract.MaxBanks {
		out.SamplePump[i] = p.devCmd(p.dev.samplePump[i])
		out.PurgePump[i] = p.devCmd(p.dev.purgePump[i])
		out.BagValve[i] = p.devCmd(p.dev.bagValve[i])
		out.CalZero[i] = p.devCmd(p.dev.calZero[i])
		out.CalSpan[i] = p.devCmd(p.dev.calSpan[i])
		out.GCValve[i] = p.devCmd(p.dev.gc[i])
	}
}

func (p *PLC) writeStatus() {
	in := p.in
	s := &p.tags.System
	p.hbAcc += p.dt
	for p.hbAcc >= HeartbeatPeriod {
		p.hbAcc -= HeartbeatPeriod
		s.Heartbeat++
	}
	s.ClockUs = p.now.UnixMicro()
	s.ConfigVersion = p.tags.ParamActive.ConfigVersion
	s.ConfigChecksum = p.tags.ParamActive.Checksum()
	s.RoomHazPowerOK = in.Room.HazPowerOK
	s.RoomSamplePumpPermit = in.Room.SamplePumpPermit
	s.RoomFanOK = in.Room.FanOK
	s.RoomAlarm = in.Room.Alarm
	s.HazVoltagePresent = in.Room.HazVoltagePresent
	s.UPSOnBattery = in.UPS.OnBattery
	s.UPSLowBattery = in.UPS.LowBattery
	s.UPSBypass = in.UPS.Bypass
	s.UPSRuntimeMin = in.UPS.RuntimeMin

	for i := range p.tags.Device {
		d := &p.tags.Device[i]
		switch contract.DeviceKind(d.Kind) {
		case contract.DeviceSamplePump:
			d.Fb = in.SamplePumpFb[d.Bank-1]
		case contract.DevicePurgePump:
			d.Fb = in.PurgePumpFb[d.Bank-1]
		}
	}

	for i := range p.tags.Analyser {
		a := &p.tags.Analyser[i]
		if !a.Enabled {
			continue
		}
		ai := &in.Analyser[i]
		a.CommsOK = ai.CommsOK
		a.StatusWord = ai.StatusWord
		a.InCal = ai.StatusWord&contract.AnalyserStatusMaintenance != 0
		if ai.CommsOK {
			a.Live = ai.Values
		} else {
			a.Live = contract.Gases{}
		}
	}

	for n := range p.tags.Point {
		bank := p.hw.Topology.PointBank[n]
		if bank == 0 {
			continue
		}
		pt := &p.tags.Point[n]
		pt.Bank = bank
		pt.Enabled = p.tags.ParamActive.Point[n].Enabled
		pt.PurgeFlowLpm = in.PurgeFlowLpm[n]
		pt.PurgeVacuumKPa = in.PurgeVacuumKPa[n]
		pt.Selected = p.devCmd(p.dev.pointValve[n])
	}

	for _, b := range p.bank {
		if b != nil {
			p.writeBankStatus(b)
		}
	}
}

func (p *PLC) writeBankStatus(b *bankRT) {
	i := b.num - 1
	t := &p.tags.Bank[i]
	t.Enabled = true
	t.State = int32(b.state)
	t.Mode = int32(b.mode)
	t.Step = int32(b.step)
	t.CurrentPoint = b.current
	t.NextPoints = [contract.NextPointsLen]int32{}
	switch b.state {
	case contract.StateSampling, contract.StateHolding, contract.StateRestartPurge,
		contract.StateRestartStabilise, contract.StatePumpInhibited:
		copy(t.NextPoints[:], b.seq.preview(&p.tags.ParamActive, b.pts, b.current, contract.NextPointsLen))
	}
	t.StepTimerMs = int32(b.stepT / time.Millisecond)
	t.SamplePumpRun = p.devCmd(p.dev.samplePump[i])
	t.SamplePumpFb = p.in.SamplePumpFb[i]
	t.SampleFlowLpm = p.in.SampleFlowLpm[i]
	t.SampleVacuumKPa = p.in.SampleVacuumKPa[i]
	t.ReadingValid = b.readingValid
	t.FaultWord = b.faultWord
	t.CycleCount = b.seq.cycles
	t.ManualRemainingS = 0
	if b.state == contract.StateManual {
		t.ManualRemainingS = int32((b.manualLeft + time.Second - 1) / time.Second)
	}
	t.Result = b.result
}
