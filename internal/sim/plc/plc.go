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

	lrSince [contract.MaxPoints][len(lrGases)]time.Time // when each latched limit tripped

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

// New creates a PLC running the standard program. retained is the
// parameter block from retained memory: the topology in it says what plant
// is fitted (PLAN.md §4.2). If its values are invalid but its topology is
// good, the PLC samples on safe default timings (RunningDefaults). Without a
// valid topology it can't know what to sample, so it stays Unconfigured
// until the app pushes a block. A warm start assumes the tubes are already
// purged and goes straight to sampling; a cold start runs the restart
// sequence first.
func New(retained *contract.Params, warm bool) *PLC {
	p := &PLC{firstScan: true}
	p.loadRetained(retained)
	p.tags.ParamStage = p.tags.ParamActive
	p.configure(warm)
	return p
}

// loadRetained makes a retained block active, or falls back to defaults.
func (p *PLC) loadRetained(retained *contract.Params) {
	s := &p.tags.System
	s.RunningDefaults, s.Unconfigured = false, false
	switch {
	case retained != nil && len(retained.Validate()) == 0:
		p.tags.ParamActive = *retained
	case retained != nil && retained.ValidTopology():
		p.tags.ParamActive = defaultParams(retained)
		s.RunningDefaults = true
	default:
		p.tags.ParamActive = contract.Params{}
		s.Unconfigured = true
	}
}

// configure (re)builds the hardware, device table and banks from the
// active block's topology. Every bank starts in Auto, sampling (warm) or in
// the restart sequence (cold). A bank slot that stays fitted keeps its
// reading sequence, so the app never sees a reading Seq go backwards; tube
// faults latched on points that stay fitted are kept (the tube is real).
func (p *PLC) configure(warm bool) {
	prev := p.bank
	p.hw = HardwareFromParams(&p.tags.ParamActive)
	p.dev = deviceMap{}
	p.tags.Device = [contract.MaxDevices]contract.Device{}
	p.tags.Analog = [contract.MaxAnalogs]contract.Analog{}
	p.buildDevices()

	p.bank = [contract.MaxBanks]*bankRT{}
	for i, fitted := range p.hw.Topology.BankFitted {
		if !fitted {
			p.tags.Bank[i] = contract.Bank{}
			continue
		}
		b := &bankRT{num: int32(i + 1), pts: p.hw.bankPoints(int32(i + 1)), mode: contract.ModeAuto}
		if warm {
			b.state = contract.StateSampling
		} else {
			b.state = contract.StateRestartPurge
		}
		if old := prev[i]; old != nil {
			b.result, b.seq.cycles = old.result, old.seq.cycles
		}
		p.bank[i] = b
	}
	for i := range p.hw.Analysers {
		a := p.hw.Analysers[i]
		inhibited := p.tags.Analyser[i].Enabled && p.tags.Analyser[i].Inhibited
		if a.Fitted {
			p.tags.Analyser[i] = contract.Analyser{Enabled: true, Bank: a.Bank, Slot: a.Slot, Inhibited: inhibited}
		} else {
			p.tags.Analyser[i] = contract.Analyser{}
		}
	}
	for n := range p.tags.Point {
		if p.hw.Topology.PointBank[n] == 0 {
			p.tags.Point[n] = contract.Point{}
			p.tube[n] = tubeRT{}
		}
	}
}

// applyTopology makes a block with a new topology active (PLAN.md §12,
// agreed 2026-12-02). The caller has checked that every bank is in Auto
// with no route. Everything stops at once: readings in progress are
// discarded, every output drops to its safe (off) state, and every bank
// runs the full restart sequence on the new plumbing.
func (p *PLC) applyTopology(prm contract.Params) {
	p.tags.ParamActive = prm
	p.tags.System.RunningDefaults, p.tags.System.Unconfigured = false, false
	p.configure(false)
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
	if p.tags.System.RunningDefaults || p.tags.System.Unconfigured || len(p.tags.ParamActive.Validate()) != 0 {
		retained := p.tags.ParamActive
		p.loadRetained(&retained)
	}
	p.tube = [contract.MaxPoints]tubeRT{}
	p.configure(false)
	for _, b := range p.bank {
		if b != nil {
			b.seq = seqState{cycles: b.seq.cycles}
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
	p.deviceFeedback()
	p.commands()
	p.tubeFaults()
	for _, b := range p.bank {
		if b != nil {
			p.bankFaults(b)
			p.runBank(b)
		}
	}
	p.lastResortStatus()
	p.writeOutputs(out)
	p.analogs()
	p.writeStatus()
	p.siteInterface()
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

func (p *PLC) writeStatus() {
	in := p.in
	s := &p.tags.System
	p.hbAcc += p.dt
	for p.hbAcc >= HeartbeatPeriod {
		p.hbAcc -= HeartbeatPeriod
		s.Heartbeat++
	}
	s.ClockUs = p.now.UnixMicro()
	s.ProgramVersion = contract.ProgramVersion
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

	for i := range p.tags.Analyser {
		a := &p.tags.Analyser[i]
		if !a.Enabled {
			continue
		}
		ai := &in.Analyser[i]
		a.CommsOK = ai.CommsOK
		a.StatusWord = ai.StatusWord
		a.InCal = ai.StatusWord&contract.AnalyserStatusMaintenance != 0
		if ai.CommsOK && !a.Inhibited {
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
	t.SamplePumpRun = p.devCmd(p.dev.bank[i].samplePump)
	t.SamplePumpFb = p.devOn(p.dev.bank[i].samplePump)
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
	t.Route, t.RouteArg = b.route, 0
	if b.route != 0 {
		t.RouteArg = b.routeArg
	}
	t.MaintUser, t.MaintSinceUs = b.maintUser, b.maintSinceUs
}
