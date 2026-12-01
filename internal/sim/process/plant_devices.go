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
	cfg   config.PlantDevice
	pump  bool
	on    bool
	t     time.Duration
	stuck bool
}

// bankPlant indexes a bank's devices (-1 = none).
type bankPlant struct {
	samplePump, inlet, bagIn, bagOut, gc, crossover, bypass int
	crossTarget                                             int // 0-based bank, -1 = none
	gas                                                     map[string]int
	purge                                                   []int
}

func (p *Plant) buildDevices() {
	for i := range p.purgeFor {
		p.purgeFor[i], p.pointValve[i] = -1, -1
	}
	for i := range p.bankDev {
		p.bankDev[i] = bankPlant{samplePump: -1, inlet: -1, bagIn: -1, bagOut: -1, gc: -1, crossover: -1, bypass: -1, crossTarget: -1, gas: map[string]int{}}
	}
	for _, d := range p.cfg.PlantDevices() {
		i := d.Number - 1
		dev := &device{cfg: d, pump: d.Kind == config.DevSamplePump || d.Kind == config.DevPurgePump || d.Kind == config.DevCondensate}
		p.devs[i] = dev
		b := p.cfg.Bank(d.Bank).Number - 1
		bp := &p.bankDev[b]
		switch d.Kind {
		case config.DevPointValve:
			p.pointValve[p.cfg.Point(d.Point).Number-1] = i
		case config.DevPurgePump:
			bp.purge = append(bp.purge, i)
			for _, id := range d.Points {
				p.purgeFor[p.cfg.Point(id).Number-1] = i
			}
		case config.DevSamplePump:
			bp.samplePump = i
		case config.DevSampleInlet:
			bp.inlet = i
		case config.DevCalZero, config.DevCalSpan, config.DevRefAir:
			bp.gas[d.Gas] = i
		case config.DevBagIn:
			bp.bagIn = i
		case config.DevBagOut:
			bp.bagOut = i
		case config.DevGC:
			bp.gc = i
		case config.DevCrossover:
			bp.crossover = i
			bp.crossTarget = p.cfg.Bank(d.Target).Number - 1
		case config.DevAnalyserBypass:
			bp.bypass = i
		}
	}
}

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
		if d.cfg.Kind == config.DevSamplePump {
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
	for _, d := range p.devs {
		if d != nil && d.cfg.ID == id {
			d.stuck = stuck
			return nil
		}
	}
	return fmt.Errorf("unknown device %q", id)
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

// calGas is a bank's cylinder or reference-air composition.
func (p *Plant) calGas(b int, name string) Composition {
	c, _ := p.cfg.CalGas(&p.cfg.Site.Banks[b], name)
	return Composition{COPpm: c[config.CO], CO2Pct: c[config.CO2], CH4Pct: c[config.CH4], O2Pct: c[config.O2]}
}
