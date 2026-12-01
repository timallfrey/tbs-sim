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
		if errs := p.tags.ParamStage.Validate(&p.hw.Topology); len(errs) > 0 {
			return rejParams, int32(len(errs))
		}
		// Point timings are latched at each point select, so a running read
		// window is never changed.
		p.tags.ParamActive = p.tags.ParamStage
		p.tags.System.RunningDefaults = false
		return ok, reasonNone
	case contract.CmdRouteToBagPort, contract.CmdRouteToGC, contract.CmdStartCalRoute, contract.CmdEndCalRoute:
		return rejCode, contract.ReasonNotImplemented // M5/M6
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

func (p *PLC) cmdSetDevice(c contract.Cmd) (contract.CmdResult, int32) {
	if c.Device < 1 || c.Device > contract.MaxDevices {
		return rejTarget, reasonNone
	}
	d := &p.tags.Device[c.Device-1]
	if d.Kind == int32(contract.DeviceNone) {
		return rejTarget, reasonNone
	}
	b := p.bank[d.Bank-1]
	if b.mode != contract.ModeManual && b.mode != contract.ModeMaintenance {
		return rejMode, reasonNone
	}
	if !p.hazOK() {
		return rejPermissive, contract.ReasonHazPowerOff
	}
	if c.Arg != 0 && c.Arg != 1 {
		return rejRange, reasonNone
	}
	d.Cmd = c.Arg == 1
	d.ManualOverride = true
	return ok, reasonNone
}
