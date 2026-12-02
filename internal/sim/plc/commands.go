package plc

import (
	"github.com/timallfrey/tbs-sim/internal/contract"
)

// commands runs the handshake: act once per new Cmd.Seq and echo it in CmdAck.
func (p *PLC) commands() {
	c := p.tags.Cmd
	if c.Seq == p.lastCmdSeq {
		return
	}
	p.lastCmdSeq = c.Seq
	res, reason := p.exec(c)
	p.tags.CmdAck = contract.CmdAck{Seq: c.Seq, Result: int32(res), Reason: reason}
}

const (
	ok            = contract.ResultOK
	rejPermissive = contract.ResultRejectedPermissive
	rejRange      = contract.ResultRejectedRange
	rejMode       = contract.ResultRejectedMode
	rejCode       = contract.ResultRejectedCode
	rejTarget     = contract.ResultRejectedTarget
	rejParams     = contract.ResultRejectedParams
	reasonNone    = contract.ReasonNone
)

func (p *PLC) exec(c contract.Cmd) (contract.CmdResult, int32) {
	switch code := contract.CmdCode(c.Code); code {
	case contract.CmdSetMode:
		return p.cmdSetMode(c)
	case contract.CmdSampleNow:
		return p.cmdSampleNow(c)
	case contract.CmdHoldPoint:
		b, res := p.cmdBank(c)
		if b == nil {
			return res, reasonNone
		}
		if b.state != contract.StateSampling {
			return rejMode, reasonNone
		}
		if b.current == 0 {
			return rejMode, contract.ReasonNoPoint
		}
		b.state = contract.StateHolding
		return ok, reasonNone
	case contract.CmdResume:
		b, res := p.cmdBank(c)
		if b == nil {
			return res, reasonNone
		}
		if b.state != contract.StateHolding {
			return rejMode, reasonNone
		}
		b.state = contract.StateSampling // the current read window completes, then the sequence advances
		return ok, reasonNone
	case contract.CmdSetDevice:
		return p.cmdSetDevice(c)
	case contract.CmdResetTubeFault:
		if c.Point < 1 || c.Point > contract.MaxPoints || p.hw.Topology.PointBank[c.Point-1] == 0 {
			return rejTarget, reasonNone
		}
		pt := &p.tags.Point[c.Point-1]
		pt.TubeFault, pt.TubeFaultCode = false, int32(contract.TubeFaultNone)
		p.tube[c.Point-1] = tubeRT{}
		return ok, reasonNone
	case contract.CmdWriteParams:
		stage := p.tags.ParamStage
		if errs := stage.Validate(); len(errs) > 0 {
			return rejParams, int32(len(errs))
		}
		if p.tags.System.Unconfigured || !stage.SameTopology(&p.tags.ParamActive) {
			// A new topology (PLAN.md §12): only with every bank in Auto and
			// no route, then a full restart on the new plumbing.
			for _, b := range p.bank {
				if b != nil && (b.mode != contract.ModeAuto || b.route != 0) {
					return rejMode, contract.ReasonTopologyBusy
				}
			}
			p.applyTopology(stage)
			return ok, reasonNone
		}
		// Point timings are latched at each point select, so a running read
		// window is never changed.
		p.tags.ParamActive = stage
		p.tags.System.RunningDefaults = false
		return ok, reasonNone
	case contract.CmdRouteBagIn, contract.CmdRouteBagOut, contract.CmdRouteToGC, contract.CmdStartCalRoute:
		return p.cmdRoute(c)
	case contract.CmdEndRoute, contract.CmdEndCalRoute:
		b, res := p.cmdBank(c)
		if b == nil {
			return res, reasonNone
		}
		if b.route == 0 {
			return rejMode, reasonNone
		}
		p.endRoute(b)
		return ok, reasonNone
	case contract.CmdClearLastResort:
		return p.cmdClearLastResort(c)
	case contract.CmdSetInhibit:
		return p.cmdSetInhibit(c)
	case contract.CmdSetAnalyserInhibit:
		if c.Device < 1 || c.Device > contract.MaxAnalysers || !p.hw.Analysers[c.Device-1].Fitted {
			return rejTarget, reasonNone
		}
		if c.Arg != 0 && c.Arg != 1 {
			return rejRange, reasonNone
		}
		p.tags.Analyser[c.Device-1].Inhibited = c.Arg == 1
		return ok, reasonNone
	default:
		return rejCode, reasonNone
	}
}

// cmdBank returns the fitted bank a command targets.
func (p *PLC) cmdBank(c contract.Cmd) (*bankRT, contract.CmdResult) {
	if c.Bank < 1 || c.Bank > contract.MaxBanks || p.bank[c.Bank-1] == nil {
		return nil, rejTarget
	}
	return p.bank[c.Bank-1], ok
}

func (p *PLC) cmdSetMode(c contract.Cmd) (contract.CmdResult, int32) {
	b, res := p.cmdBank(c)
	if b == nil {
		return res, reasonNone
	}
	mode := contract.BankMode(c.Arg)
	if float32(mode) != c.Arg || mode < contract.ModeAuto || mode > contract.ModeStopped {
		return rejRange, reasonNone
	}
	manual := func(m contract.BankMode) bool { return m == contract.ModeManual || m == contract.ModeMaintenance }

	switch {
	case manual(mode):
		if b.state == contract.StateHazTrip {
			return rejPermissive, contract.ReasonHazPowerOff
		}
		if !p.tags.System.AppHeartbeatOK {
			return rejPermissive, contract.ReasonNoAppHeartbeat
		}
		if !manual(b.mode) {
			p.enterManual(b)
			b.maintUser, b.maintSinceUs = c.User, p.now.UnixMicro()
		}
		b.mode = mode
	case mode == contract.ModeAuto && manual(b.mode):
		p.manualReturn(b)
	case mode == contract.ModeStopped && manual(b.mode):
		p.clearOverrides(b)
		b.mode = mode
	default:
		b.mode = mode // runBank applies Auto↔Stopped transitions
	}
	return ok, reasonNone
}

func (p *PLC) cmdSampleNow(c contract.Cmd) (contract.CmdResult, int32) {
	b, res := p.cmdBank(c)
	if b == nil {
		return res, reasonNone
	}
	if c.Point < 1 || c.Point > contract.MaxPoints || p.hw.Topology.PointBank[c.Point-1] != b.num {
		return rejTarget, reasonNone
	}
	if !p.tags.ParamActive.Point[c.Point-1].Enabled {
		return rejTarget, contract.ReasonPointDisabled
	}
	if b.state != contract.StateSampling && b.state != contract.StateHolding {
		return rejMode, reasonNone
	}
	// Jump now; the base sequence carries on from where it was afterwards.
	b.state = contract.StateSampling
	b.seq.mark(c.Point, b.pts)
	b.selectPoint(c.Point)
	return ok, reasonNone
}

// deviceForCmd returns the fitted device a command targets, and its bank.
func (p *PLC) deviceForCmd(c contract.Cmd) (*contract.Device, *bankRT, contract.CmdResult) {
	if c.Device < 1 || c.Device > contract.MaxDevices {
		return nil, nil, rejTarget
	}
	d := &p.tags.Device[c.Device-1]
	if d.Kind == int32(contract.DeviceNone) || d.Bank < 1 { // site devices aren't operated by hand
		return nil, nil, rejTarget
	}
	return d, p.bank[d.Bank-1], ok
}

func manualMode(b *bankRT) bool {
	return b.mode == contract.ModeManual || b.mode == contract.ModeMaintenance
}

// cmdSetDevice operates one device in Manual/Maintenance, subject to the
// interlocks:
//   - only one gas source into the sample line at a time (tubes, cal gases,
//     reference air, bag in, crossover);
//   - the sample pump only runs with a route open through the sample inlet;
//   - an inhibited device can't be energised;
//   - nothing operates while the bank is tripped or on a route.
func (p *PLC) cmdSetDevice(c contract.Cmd) (contract.CmdResult, int32) {
	d, b, res := p.deviceForCmd(c)
	if d == nil {
		return res, reasonNone
	}
	if !manualMode(b) {
		return rejMode, reasonNone
	}
	if b.route != 0 {
		return rejMode, contract.ReasonRouteActive
	}
	if !p.hazOK() {
		return rejPermissive, contract.ReasonHazPowerOff
	}
	if c.Arg != 0 && c.Arg != 1 {
		return rejRange, reasonNone
	}
	on := c.Arg == 1
	if on && d.Inhibited {
		return rejPermissive, contract.ReasonInhibited
	}
	if on {
		if reason := p.interlock(b, int(c.Device-1)); reason != 0 {
			return rejPermissive, reason
		}
	}
	d.Cmd = on
	d.ManualOverride = true
	return ok, reasonNone
}

// interlock checks energising device idx in bank b against the interlocks,
// returning the refusal reason or 0.
func (p *PLC) interlock(b *bankRT, idx int) int32 {
	bd := p.bd(b)
	cmd := func(i int) bool { return i == idx || p.devCmd(i) }
	isSource := func(i int) bool {
		k := contract.DeviceKind(p.tags.Device[i].Kind)
		return k == contract.DevicePointValve || k == contract.DeviceCalZero || k == contract.DeviceCalSpan ||
			k == contract.DeviceRefAir || k == contract.DeviceBagIn || k == contract.DeviceCrossover
	}
	if isSource(idx) {
		sources := 0
		for i := range p.tags.Device {
			if p.tags.Device[i].Bank == b.num && isSource(i) && cmd(i) {
				sources++
			}
		}
		if sources > 1 {
			return contract.ReasonInterlockSources
		}
	}
	if idx == bd.samplePump {
		open := cmd(bd.bagIn) || cmd(bd.crossover) || cmd(bd.gasDev(contract.CalGasAirAnalyserRm)) || cmd(bd.gasDev(contract.CalGasAirPumpRm))
		for _, n := range b.pts {
			open = open || cmd(p.dev.pointValve[n-1])
		}
		if !open || !cmd(bd.sampleInlet) {
			return contract.ReasonNoRoute
		}
	}
	return 0
}

// cmdSetInhibit takes a device out of service (Arg 1) or returns it (0).
// Only in Manual/Maintenance; leaving maintenance returns every device.
func (p *PLC) cmdSetInhibit(c contract.Cmd) (contract.CmdResult, int32) {
	d, b, res := p.deviceForCmd(c)
	if d == nil {
		return res, reasonNone
	}
	if !manualMode(b) {
		return rejMode, reasonNone
	}
	if c.Arg != 0 && c.Arg != 1 {
		return rejRange, reasonNone
	}
	d.Inhibited = c.Arg == 1
	if d.Inhibited {
		d.Cmd = false
	}
	return ok, reasonNone
}

// cmdRoute starts a bag-in, bag-out, GC or cal route.
func (p *PLC) cmdRoute(c contract.Cmd) (contract.CmdResult, int32) {
	b, res := p.cmdBank(c)
	if b == nil {
		return res, reasonNone
	}
	if !p.hazOK() {
		return rejPermissive, contract.ReasonHazPowerOff
	}
	if b.route != 0 {
		return rejMode, contract.ReasonRouteActive
	}
	if !manualMode(b) && b.state != contract.StateSampling && b.state != contract.StateHolding {
		return rejMode, reasonNone
	}
	bd := p.bd(b)
	pointOK := func() bool {
		return c.Point >= 1 && c.Point <= contract.MaxPoints && p.hw.Topology.PointBank[c.Point-1] == b.num
	}
	switch contract.CmdCode(c.Code) {
	case contract.CmdRouteBagIn:
		if bd.bagIn < 0 {
			return rejTarget, contract.ReasonNotFitted
		}
		p.startRoute(b, contract.RouteBagIn, 0)
	case contract.CmdRouteBagOut:
		if bd.bagOut < 0 {
			return rejTarget, contract.ReasonNotFitted
		}
		if !pointOK() {
			return rejTarget, reasonNone
		}
		p.startRoute(b, contract.RouteBagOut, c.Point)
	case contract.CmdRouteToGC:
		if bd.gc < 0 {
			return rejTarget, contract.ReasonNotFitted
		}
		if !pointOK() {
			return rejTarget, reasonNone
		}
		p.startRoute(b, contract.RouteGC, c.Point)
	case contract.CmdStartCalRoute:
		gas := contract.CalGas(c.Arg)
		if float32(gas) != c.Arg || gas < contract.CalGasZero || gas > contract.CalGasAirPumpRm {
			return rejRange, reasonNone
		}
		i := bd.gasDev(gas)
		if i < 0 {
			return rejTarget, contract.ReasonNotFitted
		}
		if p.tags.Device[i].Inhibited {
			return rejPermissive, contract.ReasonInhibited
		}
		p.startRoute(b, contract.RouteCal, int32(gas))
	}
	return ok, reasonNone
}
