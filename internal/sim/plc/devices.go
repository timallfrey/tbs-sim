package plc

import (
	"time"

	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/sim/simio"
)

// DeviceFaultDelay is how long a device's feedback may disagree with its
// command before the PLC flags it faulted (valves stroke, pumps spin up).
const DeviceFaultDelay = 5 * time.Second

// AnalogAlarmDelay is how long an instrument must stay beyond a limit
// before the PLC raises its alarm (flows take a few seconds to establish
// after a pump starts). VERIFY: on-delay (PLAN.md §12).
const AnalogAlarmDelay = 10 * time.Second

// bankDevs gives the TBS_Device index of each of a bank's devices; -1 = none.
type bankDevs struct {
	samplePump, sampleInlet, bagIn, bagOut, gc, crossover, bypass, condensate, cooler int
	gas                                                                               map[contract.CalGas]int // zero, spans and reference air, by cal gas
	purge                                                                             []int
}

// deviceMap indexes the hardware's devices.
type deviceMap struct {
	pointValve [contract.MaxPoints]int // -1 = none
	purgeFor   [contract.MaxPoints]int // purge pump serving each point; -1 = none
	bank       [contract.MaxBanks]bankDevs
	beacon     int // last-resort beacon; -1 = none
	faultT     [contract.MaxDevices]time.Duration
	analogPend [contract.MaxAnalogs]contract.AnalogAlarm // limit state waiting out the on-delay
	analogT    [contract.MaxAnalogs]time.Duration
}

func (p *PLC) buildDevices() {
	d := &p.dev
	d.beacon = -1
	for i := range d.pointValve {
		d.pointValve[i], d.purgeFor[i] = -1, -1
	}
	for i := range d.bank {
		d.bank[i] = bankDevs{samplePump: -1, sampleInlet: -1, bagIn: -1, bagOut: -1, gc: -1, crossover: -1, bypass: -1,
			condensate: -1, cooler: -1, gas: map[contract.CalGas]int{}}
	}
	for i, h := range p.hw.Devices {
		if h.Kind == contract.DeviceNone {
			continue
		}
		p.tags.Device[i] = contract.Device{Kind: int32(h.Kind), Bank: h.Bank, Point: h.Point, Gas: int32(h.Gas), Group: h.Group, HasFb: h.HasFb}
		if h.Bank == 0 { // site devices
			if h.Kind == contract.DeviceLRBeacon {
				d.beacon = i
			}
			continue
		}
		bd := &d.bank[h.Bank-1]
		switch h.Kind {
		case contract.DevicePointValve:
			d.pointValve[h.Point-1] = i
		case contract.DevicePurgePump:
			bd.purge = append(bd.purge, i)
			for _, n := range h.Points {
				d.purgeFor[n-1] = i
			}
		case contract.DeviceSamplePump:
			bd.samplePump = i
		case contract.DeviceSampleInlet:
			bd.sampleInlet = i
		case contract.DeviceCalZero, contract.DeviceCalSpan, contract.DeviceRefAir:
			bd.gas[h.Gas] = i
		case contract.DeviceBagIn:
			bd.bagIn = i
		case contract.DeviceBagOut:
			bd.bagOut = i
		case contract.DeviceGCValve:
			bd.gc = i
		case contract.DeviceCrossover:
			bd.crossover = i
		case contract.DeviceAnalyserBypass:
			bd.bypass = i
		case contract.DeviceCondensatePump:
			bd.condensate = i
		case contract.DeviceCooler:
			bd.cooler = i
		}
	}
	for i, a := range p.hw.Analogs {
		if a.Kind != contract.AnalogNone {
			p.tags.Analog[i] = contract.Analog{Kind: int32(a.Kind), Bank: a.Bank, Group: a.Group}
		}
	}
}

func (p *PLC) bd(b *bankRT) *bankDevs { return &p.dev.bank[b.num-1] }

// gasDev returns the valve for a cal gas or reference air, or -1.
func (bd *bankDevs) gasDev(g contract.CalGas) int {
	if i, ok := bd.gas[g]; ok {
		return i
	}
	return -1
}

// setDev commands a device. An inhibited device is never energised.
func (p *PLC) setDev(idx int, on bool) {
	if idx >= 0 {
		d := &p.tags.Device[idx]
		d.Cmd = on && !d.Inhibited
	}
}

func (p *PLC) devCmd(idx int) bool { return idx >= 0 && p.tags.Device[idx].Cmd }

// devOn is the device's actual state: feedback if it has one, else command.
func (p *PLC) devOn(idx int) bool {
	if idx < 0 {
		return false
	}
	if p.tags.Device[idx].HasFb {
		return p.in.DeviceFb[idx]
	}
	return p.tags.Device[idx].Cmd
}

// autoOutputs drives a bank's devices for automatic sampling: purge pumps,
// cooler and condensate pump on; only `point` routed to the sample header,
// through the sample inlet to the analysers; every other route closed.
func (p *PLC) autoOutputs(b *bankRT, point int32, samplePump bool) {
	d := p.bd(b)
	for _, n := range b.pts {
		p.setDev(p.dev.pointValve[n-1], n == point)
	}
	p.setDev(d.samplePump, samplePump)
	for _, i := range d.purge {
		p.setDev(i, true)
	}
	p.setDev(d.sampleInlet, true)
	for _, i := range d.gas {
		p.setDev(i, false)
	}
	for _, i := range []int{d.bagIn, d.bagOut, d.gc, d.crossover, d.bypass} {
		p.setDev(i, false)
	}
	p.setDev(d.condensate, true)
	p.setDev(d.cooler, true)
	p.clearOverrides(b)
}

// routeOutputs drives the bank for its active route.
func (p *PLC) routeOutputs(b *bankRT) {
	d := p.bd(b)
	switch contract.RouteKind(b.route) {
	case contract.RouteBagIn:
		p.autoOutputs(b, 0, true)
		p.setDev(d.bagIn, true)
	case contract.RouteBagOut:
		p.autoOutputs(b, b.routeArg, true)
		p.setDev(d.bagOut, true)
	case contract.RouteGC:
		p.autoOutputs(b, b.routeArg, true)
		p.setDev(d.gc, true)
	case contract.RouteCal:
		gas := contract.CalGas(b.routeArg)
		air := gas == contract.CalGasAirAnalyserRm || gas == contract.CalGasAirPumpRm
		// Cylinders are pressurised: no pump, sample inlet shut. Room air is
		// drawn in by the sample pump through the inlet.
		p.autoOutputs(b, 0, air)
		p.setDev(d.sampleInlet, air)
		p.setDev(d.gasDev(gas), true)
	}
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

// clearInhibits returns a bank's devices to service (leaving maintenance).
func (p *PLC) clearInhibits(b *bankRT) {
	for idx := range p.tags.Device {
		if p.tags.Device[idx].Bank == b.num {
			p.tags.Device[idx].Inhibited = false
		}
	}
}

func (p *PLC) writeOutputs(out *simio.Outputs) {
	for i := range p.tags.Device {
		out.Device[i] = p.tags.Device[i].Cmd && !p.tags.Device[i].Inhibited
	}
}

// deviceFeedback reads feedback and flags devices whose feedback disagrees
// with their command for longer than DeviceFaultDelay. Nothing is judged
// while the hazardous side is unpowered, nor the sample pump while the room
// system inhibits it: those states explain the mismatch.
func (p *PLC) deviceFeedback() {
	powered := p.hazOK()
	for i := range p.tags.Device {
		d := &p.tags.Device[i]
		if d.Kind == int32(contract.DeviceNone) || !d.HasFb {
			continue
		}
		d.Fb = p.in.DeviceFb[i]
		explained := !powered || d.Kind == int32(contract.DeviceSamplePump) && !p.in.Room.SamplePumpPermit
		if d.Cmd != d.Fb && !explained {
			p.dev.faultT[i] += p.dt
		} else {
			p.dev.faultT[i] = 0
		}
		d.Fault = p.dev.faultT[i] >= DeviceFaultDelay
	}
}

// bankDeviceFault reports whether any device in the bank is faulted.
func (p *PLC) bankDeviceFault(b *bankRT) bool {
	for i := range p.tags.Device {
		if d := &p.tags.Device[i]; d.Bank == b.num && d.Fault {
			return true
		}
	}
	return false
}

// analogs copies instrument inputs and evaluates their PLC alarm limits.
// A reading whose plant isn't running is flagged NotActive and not
// alarmed (no sample flow with the pump off is expected, not a fault).
func (p *PLC) analogs() {
	powered := p.hazOK()
	for i, h := range p.hw.Analogs {
		if h.Kind == contract.AnalogNone {
			continue
		}
		a := &p.tags.Analog[i]
		in := p.in.Analog[i]
		a.Value, a.Quality = in.Value, 0
		if in.Bad {
			a.Quality |= contract.AnalogQualityBad
		}
		active := true
		if h.Bank > 0 {
			bd := &p.dev.bank[h.Bank-1]
			switch h.Role {
			case "sample_line":
				active = powered && p.devOn(bd.samplePump)
			case "mass_flow":
				b := p.bank[h.Bank-1]
				active = powered && (p.devOn(bd.samplePump) && p.devOn(bd.sampleInlet) || b != nil && contract.RouteKind(b.route) == contract.RouteCal)
			case "purge":
				active = powered && h.Group >= 1 && int(h.Group) <= len(bd.purge) && p.devOn(bd.purge[h.Group-1])
			}
		}
		if !active {
			a.Quality |= contract.AnalogQualityNotActive
		}
		raw := contract.AnalogNormal
		v, l := in.Value, h.Limits
		switch {
		case a.Quality != 0:
		case l.HighAlarm != nil && v >= *l.HighAlarm:
			raw = contract.AnalogHighAlarm
		case l.LowAlarm != nil && v <= *l.LowAlarm:
			raw = contract.AnalogLowAlarm
		case l.HighWarn != nil && v >= *l.HighWarn:
			raw = contract.AnalogHighWarning
		case l.LowWarn != nil && v <= *l.LowWarn:
			raw = contract.AnalogLowWarning
		}
		// On-delay: a limit state must persist before it's raised; back to
		// normal clears at once.
		if raw != p.dev.analogPend[i] {
			p.dev.analogPend[i], p.dev.analogT[i] = raw, 0
		} else {
			p.dev.analogT[i] += p.dt
		}
		switch {
		case raw == contract.AnalogNormal:
			a.AlarmState = int32(contract.AnalogNormal)
		case p.dev.analogT[i] >= AnalogAlarmDelay:
			a.AlarmState = int32(raw)
		}
	}
}
