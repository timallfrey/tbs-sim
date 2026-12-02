package process

import (
	"fmt"
	"time"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
)

// Device actuation model.
const (
	valveStroke = 400 * time.Millisecond  // solenoid valve travel
	pumpSpinUp  = 1500 * time.Millisecond // pump start/stop
	bagFlowLpm  = 2.0
	airFlowLpm  = 2.0
)

// device is one plant device's actual state, following its output with a
// stroke/spin-up delay unless stuck.
type device struct {
	kind  contract.DeviceKind
	pump  bool
	on    bool
	t     time.Duration
	stuck bool
}

// bankPlant indexes a bank slot's devices (TBS_Device indexes; -1 = none).
type bankPlant struct {
	samplePump, inlet, bagIn, bagOut, gc, crossover, bypass int
	crossTarget                                             int // 0-based bank, -1 = none
	gas                                                     map[string]int
	purge                                                   []int
}

// calGasNames maps contract cal gases to config names.
var calGasNames = map[contract.CalGas]string{
	contract.CalGasZero: config.CalZero, contract.CalGasSpanCO: config.CalSpanCO, contract.CalGasSpanCO2: config.CalSpanCO2,
	contract.CalGasSpanCH4: config.CalSpanCH4, contract.CalGasAirAnalyserRm: config.CalAirAR, contract.CalGasAirPumpRm: config.CalAirPR,
}

// buildDevices fits the bench with the full standard hardware (PLAN.md
// §16.3): a select valve for every point number and every device of the
// standard bank block in all four bank slots, numbered by the IO layout
// rule. The PLC's parameters decide which of them are in use; the rest sit
// idle, never faulted.
func (p *Plant) buildDevices() {
	for n := range contract.MaxPoints {
		p.devs[contract.PointValveDevice(int32(n+1))-1] = &device{kind: contract.DevicePointValve}
	}
	for b := range contract.MaxBanks {
		bp := bankPlant{crossTarget: -1, gas: map[string]int{}}
		for _, sd := range contract.StandardBankDevices {
			i := int(contract.BankDeviceNumber(int32(b+1), sd.Pos)) - 1
			p.devs[i] = &device{kind: sd.Kind, pump: sd.Kind == contract.DeviceSamplePump || sd.Kind == contract.DevicePurgePump || sd.Kind == contract.DeviceCondensatePump}
			switch sd.Kind {
			case contract.DevicePurgePump:
				bp.purge = append(bp.purge, i)
			case contract.DeviceSamplePump:
				bp.samplePump = i
			case contract.DeviceSampleInlet:
				bp.inlet = i
			case contract.DeviceCalZero, contract.DeviceCalSpan, contract.DeviceRefAir:
				bp.gas[calGasNames[sd.Gas]] = i
			case contract.DeviceBagIn:
				bp.bagIn = i
			case contract.DeviceBagOut:
				bp.bagOut = i
			case contract.DeviceGCValve:
				bp.gc = i
			case contract.DeviceCrossover:
				bp.crossover = i
			case contract.DeviceAnalyserBypass:
				bp.bypass = i
			}
		}
		p.bankDev[b] = bp
	}
}

// Replumb connects the bench's tubes, purge pumps and crossovers the way a
// parameter block's topology says. It stands in for a technician
// re-plumbing the bench when a new arrangement is activated, so only
// parameters change between 2×20 and 4×10. Sim only: a real plant is
// plumbed by hand, and the PLC never re-plumbs anything (PLAN.md §16.3).
// A tube whose point isn't fitted is left disconnected: nothing pulls it.
func (p *Plant) Replumb(prm *contract.Params) {
	for n, t := range p.tubes {
		p.purgeFor[n] = -1
		if t == nil {
			continue
		}
		pp := &prm.Point[n]
		if !pp.Fitted || pp.Bank < 1 || pp.Bank > contract.MaxBanks || pp.PurgeGroup < 1 || pp.PurgeGroup > contract.MaxPurgePumps {
			t.bank = -1
			continue
		}
		t.bank = int(pp.Bank) - 1
		p.purgeFor[n] = int(contract.BankDeviceNumber(pp.Bank, contract.BankDevPurge1+contract.BankDevice(pp.PurgeGroup-1))) - 1
	}
	for b := range p.bankDev {
		p.bankDev[b].crossTarget = -1
		if bp := &prm.Bank[b]; bp.Fitted && bp.Options&contract.OptionCrossover != 0 && bp.CrossoverBank >= 1 {
			p.bankDev[b].crossTarget = int(bp.CrossoverBank) - 1
		}
	}
	p.plumbing = *prm
}

// Plumbing returns the topology the bench is plumbed for.
func (p *Plant) Plumbing() contract.Params { return p.plumbing }

// g returns a bank's cal or reference-air valve, or -1.
func (bp *bankPlant) g(name string) int {
	if i, ok := bp.gas[name]; ok {
		return i
	}
	return -1
}

// on is a device's actual state (false for -1).
func (p *Plant) on(i int) bool { return i >= 0 && p.devs[i] != nil && p.devs[i].on }

// stepDevices moves each device toward its output. Everything in the
// analyser room needs hazardous-side power; the sample pump also needs the
// room system's permit (RLY3.3).
func (p *Plant) stepDevices(dt time.Duration, out *[contract.MaxDevices]bool, fb *[contract.MaxDevices]bool, powered, permit bool) {
	for i, d := range p.devs {
		if d == nil {
			continue
		}
		target := out[i] && powered
		if d.kind == contract.DeviceSamplePump {
			target = target && permit
		}
		switch {
		case d.stuck:
		case target == d.on:
			d.t = 0
		default:
			d.t += dt
			delay := valveStroke
			if d.pump {
				delay = pumpSpinUp
			}
			if d.t >= delay {
				d.on, d.t = target, 0
			}
		}
		fb[i] = d.on
	}
}

// SetDeviceStuck freezes (or frees) a device at its current state, e.g. a
// seized valve or a pump that won't start.
func (p *Plant) SetDeviceStuck(id string, stuck bool) error {
	d := p.cfg.Device(id)
	if d == nil || p.devs[d.Number-1] == nil {
		return fmt.Errorf("unknown device %q", id)
	}
	p.devs[d.Number-1].stuck = stuck
	return nil
}

// SetBagGas sets what's in the bag connected to a bank's bag-in port.
func (p *Plant) SetBagGas(bankID string, v GasValues) error {
	b := p.cfg.Bank(bankID)
	if b == nil {
		return fmt.Errorf("unknown bank %q", bankID)
	}
	p.bagGas[b.Number-1] = v.Apply(p.bagGas[b.Number-1])
	return nil
}

// calGas is a bank slot's cylinder or reference-air composition: the bench
// config's for that bank, or the defaults for a slot it doesn't describe.
func (p *Plant) calGas(b int, name string) Composition {
	bank := &config.Bank{}
	for i := range p.cfg.Site.Banks {
		if p.cfg.Site.Banks[i].Number == b+1 {
			bank = &p.cfg.Site.Banks[i]
		}
	}
	c, _ := p.cfg.CalGas(bank, name)
	return Composition{COPpm: c[config.CO], CO2Pct: c[config.CO2], CH4Pct: c[config.CH4], O2Pct: c[config.O2]}
}
