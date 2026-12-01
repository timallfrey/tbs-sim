package plc

import (
	"time"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

// bankRT is one bank's runtime state.
type bankRT struct {
	num  int32
	pts  []int32 // point numbers plumbed to this bank
	seq  seqState
	mode contract.BankMode

	state contract.BankState
	timer time.Duration // time in the current state (restart sequence)

	// Per-point cycle.
	current      int32
	step         contract.PointStep
	stepT        time.Duration
	timing       contract.BankParams // latched at point select: changes apply at the next point
	acc          readAcc
	readingValid bool
	result       contract.Reading

	// Manual / Maintenance.
	manualLeft       time.Duration
	purgeInterrupted bool // purge pump stopped during the takeover

	// Faults.
	faultWord int32
	pumpNoFbT time.Duration
	flowLowT  time.Duration
}

// readAcc accumulates one read window.
type readAcc struct {
	started bool
	flowOK  bool // sample flow good for the whole window
	ok      [contract.MaxAnalysersPerBank]bool
	n       [contract.MaxAnalysersPerBank]int
	sum     [contract.MaxAnalysersPerBank][4]float64
}

func (b *bankRT) enter(s contract.BankState) {
	b.state = s
	b.timer = 0
}

func (b *bankRT) selectPoint(n int32) {
	b.current = n
	b.step = contract.StepSelect
	b.stepT = 0
	b.acc = readAcc{}
	b.readingValid = false
}

func (b *bankRT) abortReading() {
	b.step = contract.StepNone
	b.stepT = 0
	b.acc = readAcc{}
	b.readingValid = false
}

func (p *PLC) startRestart(b *bankRT) {
	b.abortReading()
	b.current = 0
	b.enter(contract.StateRestartPurge)
}

// runBank is the bank state machine (PLAN.md §7.1). Trip, inhibit and
// restart are states, checked first, so their knock-on effects never show
// up as faults.
func (p *PLC) runBank(b *bankRT) {
	i := b.num - 1
	room := &p.in.Room
	prm := &p.tags.ParamActive.Bank[i]

	if !p.hazOK() {
		if b.state != contract.StateHazTrip {
			b.abortReading()
			if b.mode == contract.ModeManual || b.mode == contract.ModeMaintenance {
				b.mode = contract.ModeAuto // a trip ends a manual takeover
			}
			b.enter(contract.StateHazTrip)
		}
		p.allOff(b)
		return
	}
	if b.state == contract.StateHazTrip { // power restored
		if b.mode == contract.ModeStopped {
			b.enter(contract.StateStopped)
		} else {
			p.startRestart(b)
		}
	}

	switch b.mode {
	case contract.ModeStopped:
		if b.state != contract.StateStopped {
			b.abortReading()
			b.current = 0
			b.enter(contract.StateStopped)
		}
		p.autoOutputs(b, 0, false) // keep purging so tubes stay fresh
		return
	case contract.ModeManual, contract.ModeMaintenance:
		p.runManual(b)
		return
	}

	// Auto.
	if b.state == contract.StateStopped {
		p.startRestart(b)
	}
	if !room.SamplePumpPermit && b.state != contract.StateRestartPurge {
		// The room system has cut the sample pump; the analysers see room
		// air. Hold position and keep commanding the pump.
		if b.state != contract.StatePumpInhibited {
			b.abortReading()
			b.enter(contract.StatePumpInhibited)
		}
		p.autoOutputs(b, b.current, true)
		return
	}
	if b.state == contract.StatePumpInhibited {
		// Tubes kept purging; only the analyser line needs flushing again.
		b.enter(contract.StateSampling)
		if b.current != 0 {
			b.selectPoint(b.current)
		}
	}

	switch b.state {
	case contract.StateRestartPurge:
		b.timer += p.dt
		p.autoOutputs(b, 0, false)
		if b.timer >= secs(prm.RestartPurgeS) {
			b.current = b.seq.pick(&p.tags.ParamActive, b.pts, 0)
			b.enter(contract.StateRestartStabilise)
			p.autoOutputs(b, b.current, b.current != 0)
		}
	case contract.StateRestartStabilise:
		b.timer += p.dt
		p.autoOutputs(b, b.current, b.current != 0)
		if b.timer >= secs(prm.RestartStabiliseS) {
			b.enter(contract.StateSampling)
			if b.current != 0 {
				b.selectPoint(b.current)
			}
		}
	case contract.StateSampling, contract.StateHolding:
		p.runCycle(b)
	}
}

// runCycle runs the per-point cycle: select, flush, stabilise, read, advance.
func (p *PLC) runCycle(b *bankRT) {
	prm := &p.tags.ParamActive
	if b.current == 0 {
		n := b.seq.pick(prm, b.pts, 0)
		if n == 0 { // no enabled points
			b.abortReading()
			p.autoOutputs(b, 0, false)
			return
		}
		b.selectPoint(n)
	}

	b.stepT += p.dt
	switch b.step {
	case contract.StepSelect:
		b.timing = prm.Bank[b.num-1]
		b.step, b.stepT = contract.StepFlush, 0
	case contract.StepFlush:
		if b.stepT >= secs(b.timing.FlushS) {
			b.step, b.stepT = contract.StepStabilise, 0
		}
	case contract.StepStabilise:
		if b.stepT >= secs(b.timing.StabiliseS) {
			b.step, b.stepT = contract.StepRead, 0
			b.acc = readAcc{}
		}
	case contract.StepRead:
		p.accumulate(b)
		if b.stepT >= secs(b.timing.ReadWindowS) {
			p.publish(b)
			if b.state == contract.StateHolding {
				b.stepT, b.acc = 0, readAcc{}
			} else {
				b.selectPoint(b.seq.pick(prm, b.pts, b.current))
			}
		}
	}
	p.autoOutputs(b, b.current, b.current != 0)
}

// analyserUsable reports whether analyser index ai can be read from.
func (p *PLC) analyserUsable(ai int) bool {
	a := &p.in.Analyser[ai]
	return a.CommsOK && a.StatusWord&(contract.AnalyserStatusFault|contract.AnalyserStatusMaintenance) == 0
}

func (p *PLC) accumulate(b *bankRT) {
	i := b.num - 1
	acc := &b.acc
	if !acc.started {
		acc.started, acc.flowOK = true, true
		acc.ok = [contract.MaxAnalysersPerBank]bool{true, true}
	}
	flowOK := p.in.SamplePumpFb[i] && p.in.SampleFlowLpm[i] >= b.timing.SampleFlowMinLpm
	acc.flowOK = acc.flowOK && flowOK

	anyOK := false
	for s := range contract.MaxAnalysersPerBank {
		ai := p.hw.slotAnalyser(b.num, int32(s+1))
		ok := ai >= 0 && p.analyserUsable(ai)
		acc.ok[s] = acc.ok[s] && ok
		if ok {
			anyOK = true
			v := p.in.Analyser[ai].Values
			acc.sum[s][0] += float64(v.COPpm)
			acc.sum[s][1] += float64(v.CO2Pct)
			acc.sum[s][2] += float64(v.CH4Pct)
			acc.sum[s][3] += float64(v.O2Pct)
			acc.n[s]++
		}
	}
	b.readingValid = flowOK && anyOK
}

// publish latches the read window's result into Bank.Result.
func (p *PLC) publish(b *bankRT) {
	r := contract.Reading{
		Seq:    b.result.Seq + 1,
		Point:  b.current,
		TimeUs: p.now.UnixMicro(),
	}
	for s := range contract.MaxAnalysersPerBank {
		if !b.acc.ok[s] || b.acc.n[s] == 0 {
			continue
		}
		n := float64(b.acc.n[s])
		r.AnalyserOK[s] = true
		r.Avg[s] = contract.Gases{
			COPpm:  float32(b.acc.sum[s][0] / n),
			CO2Pct: float32(b.acc.sum[s][1] / n),
			CH4Pct: float32(b.acc.sum[s][2] / n),
			O2Pct:  float32(b.acc.sum[s][3] / n),
		}
	}
	r.Valid = b.acc.flowOK && (r.AnalyserOK[0] || r.AnalyserOK[1])
	b.result = r
	b.readingValid = false
	if r.Valid {
		p.tags.Point[b.current-1].LastSampledUs = r.TimeUs
	}
}

func (p *PLC) runManual(b *bankRT) {
	if b.state != contract.StateManual { // e.g. mode changed by a trip path
		p.enterManual(b)
	}
	b.manualLeft -= p.dt
	if !p.in.PurgePumpFb[b.num-1] {
		b.purgeInterrupted = true
	}
	if b.manualLeft <= 0 || !p.tags.System.AppHeartbeatOK {
		p.manualReturn(b)
	}
}

func (p *PLC) enterManual(b *bankRT) {
	b.abortReading()
	b.enter(contract.StateManual)
	b.manualLeft = secs(p.tags.ParamActive.Bank[b.num-1].ManualTimeoutS)
	b.purgeInterrupted = false
	// Devices keep their current state: a bumpless takeover.
}

// manualReturn puts the bank's devices in a safe automatic state and resumes
// Auto. If the purge stopped during the takeover the tubes are stale, so the
// full restart sequence runs; otherwise sampling resumes at the next point.
func (p *PLC) manualReturn(b *bankRT) {
	b.mode = contract.ModeAuto
	b.abortReading()
	b.current = 0
	p.autoOutputs(b, 0, false)
	if b.purgeInterrupted {
		p.startRestart(b)
	} else {
		b.enter(contract.StateSampling)
	}
}

// bankFaults evaluates the sample pump, sample flow and analyser faults.
// Everything the trip/inhibit states explain is suppressed.
func (p *PLC) bankFaults(b *bankRT) {
	i := b.num - 1
	prm := &p.tags.ParamActive.Bank[i]
	powered := p.hazOK()
	permitted := powered && p.in.Room.SamplePumpPermit
	delay := secs(prm.SampleFlowDelayS)
	var fw int32

	pumpCmd := p.devCmd(p.dev.samplePump[i])
	fb := p.in.SamplePumpFb[i]
	if permitted && pumpCmd && !fb {
		b.pumpNoFbT += p.dt
	} else {
		b.pumpNoFbT = 0
	}
	if b.pumpNoFbT > 0 && b.pumpNoFbT >= delay {
		fw |= contract.BankFaultPumpNoFb
	}

	routeOpen := false
	for _, n := range b.pts {
		routeOpen = routeOpen || p.devCmd(p.dev.pointValve[n-1])
	}
	// Low sample flow from a tube already latched as faulted is that tube's
	// fault, not the bank's; the reading is still marked invalid.
	knownTube := b.current != 0 && p.tags.Point[b.current-1].TubeFault
	if permitted && fb && routeOpen && !knownTube && p.in.SampleFlowLpm[i] < prm.SampleFlowMinLpm {
		b.flowLowT += p.dt
	} else {
		b.flowLowT = 0
	}
	if b.flowLowT > 0 && b.flowLowT >= delay {
		fw |= contract.BankFaultSampleFlowLow
	}

	// Analysers are unpowered in a trip and still booting during the restart purge.
	if powered && b.state != contract.StateHazTrip && b.state != contract.StateRestartPurge {
		fitted, healthy := 0, 0
		for s := range int32(contract.MaxAnalysersPerBank) {
			ai := p.hw.slotAnalyser(b.num, s+1)
			if ai < 0 {
				continue
			}
			fitted++
			a := &p.in.Analyser[ai]
			if a.CommsOK && a.StatusWord&contract.AnalyserStatusFault == 0 {
				healthy++
			}
		}
		if healthy < fitted {
			fw |= contract.BankFaultAnalyser
		}
		if fitted > 0 && healthy == 0 {
			fw |= contract.BankFaultNoAnalyser
		}
	}
	b.faultWord = fw
}
