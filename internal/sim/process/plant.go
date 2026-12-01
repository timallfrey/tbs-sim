// Package process is the simulated plant (PLAN.md §8): tubes with real
// transit, purge and sample pumps, the analyser line, analysers, the room
// safety system's status contacts and the UPS. It turns PLC outputs into
// PLC inputs each scan.
package process

import (
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/sim/simio"
)

// Room is the scriptable room safety system. The sim only reports its
// status; nothing here models its logic.
type Room struct {
	HazPowerOK       bool
	SamplePumpPermit bool
	FanOK            bool
	Alarm            int32 // contract.RoomAlarm… bits
	// HazVoltageOverride forces the independent voltage monitor, e.g. to
	// simulate a monitor fault. nil = follows HazPowerOK.
	HazVoltageOverride *bool
}

// UPS is the scriptable UPS.
type UPS struct {
	MainsOK    bool
	Bypass     bool
	RuntimeMin float64
}

// Plant is the whole simulated plant.
type Plant struct {
	cfg *config.Config
	rng *rand.Rand

	Room Room
	UPS  UPS

	tubes     [contract.MaxPoints]*tube
	analysers [contract.MaxAnalysers]*analyser
	lines     [contract.MaxBanks]*sampleLine

	devs        [contract.MaxDevices]*device
	pointValve  [contract.MaxPoints]int
	purgeFor    [contract.MaxPoints]int
	bankDev     [contract.MaxBanks]bankPlant
	instruments []config.PlantInstrument
	bagGas      [contract.MaxBanks]Composition
}

// New builds a plant for a site config. Every point starts with fresh air,
// every tube as if it had been purging normally, and every analyser running.
func New(cfg *config.Config, seed uint64, start time.Time) *Plant {
	p := &Plant{
		cfg:  cfg,
		rng:  rand.New(rand.NewPCG(seed, seed^0x5eed)),
		Room: Room{HazPowerOK: true, SamplePumpPermit: true, FanOK: true},
		UPS:  UPS{MainsOK: true, RuntimeMin: upsFullRuntime},
	}
	for _, pt := range cfg.Site.Points {
		b := cfg.Bank(pt.Bank)
		p.tubes[pt.Number-1] = newTube(b.Number-1, pt.Tube.LengthM, pt.Tube.BoreMM, pt.Tube.PurgeFlowLpm, NewSource(Air), start)
	}
	p.buildDevices()
	p.instruments = cfg.PlantInstruments()
	for _, b := range cfg.Site.Banks {
		// A bag of return air from a goaf area, until a scenario says otherwise.
		p.bagGas[b.Number-1] = Composition{COPpm: 25, CO2Pct: 0.8, CH4Pct: 1.2, O2Pct: 19.8}
		p.lines[b.Number-1] = &sampleLine{out: Air}
		for _, a := range b.Analysers {
			p.analysers[a.Number-1] = &analyser{cfg: a, bank: b.Number - 1, cond: AnalyserNormal, cell: Air, powered: true}
		}
	}
	return p
}

// Source returns the gas source at a point.
func (p *Plant) Source(pointID string) (*Source, error) {
	t, err := p.tube(pointID)
	if err != nil {
		return nil, err
	}
	return t.src, nil
}

// SetSource replaces the gas source at a point.
func (p *Plant) SetSource(pointID string, s *Source) error {
	t, err := p.tube(pointID)
	if err != nil {
		return err
	}
	t.src = s
	return nil
}

// SetTube sets a tube's condition. leakFrac applies to leaks; 0 = default.
func (p *Plant) SetTube(pointID string, c TubeCondition, leakFrac float64) error {
	t, err := p.tube(pointID)
	if err != nil {
		return err
	}
	t.cond = c
	t.leakFrac = leakFrac
	if t.leakFrac == 0 {
		t.leakFrac = defaultLeakFrac
	}
	return nil
}

// SetAnalyser sets an analyser's condition.
func (p *Plant) SetAnalyser(id string, c AnalyserCondition) error {
	a, err := p.analyser(id)
	if err != nil {
		return err
	}
	a.cond = c
	return nil
}

// SetAnalyserDrift starts drift at the given rates per hour from now.
func (p *Plant) SetAnalyserDrift(id string, perHour GasValues, now time.Time) error {
	a, err := p.analyser(id)
	if err != nil {
		return err
	}
	a.drift = perHour.Apply(Composition{})
	a.driftSince = now
	return nil
}

func (p *Plant) tube(pointID string) (*tube, error) {
	pt := p.cfg.Point(pointID)
	if pt == nil {
		return nil, fmt.Errorf("unknown point %q", pointID)
	}
	return p.tubes[pt.Number-1], nil
}

func (p *Plant) analyser(id string) (*analyser, error) {
	for _, b := range p.cfg.Site.Banks {
		for _, a := range b.Analysers {
			if a.ID == id {
				return p.analysers[a.Number-1], nil
			}
		}
	}
	return nil, fmt.Errorf("unknown analyser %q", id)
}

// sampleLine is a bank's manifold → analyser line: a transport delay.
type sampleLine struct {
	fifo []timedGas
	out  Composition
}

type timedGas struct {
	t time.Time
	g Composition
}

func (l *sampleLine) step(now time.Time, in Composition) Composition {
	l.fifo = append(l.fifo, timedGas{now, in})
	cut := now.Add(-lineDelay)
	i := 0
	for i < len(l.fifo) && !l.fifo[i].t.After(cut) {
		l.out = l.fifo[i].g
		i++
	}
	l.fifo = l.fifo[i:]
	return l.out
}

// Powered reports whether the building has power: mains, or UPS runtime left.
func (p *Plant) Powered() bool { return p.UPS.MainsOK || p.UPS.RuntimeMin > 0 }

// Update implements simio.Source.
func (p *Plant) Update(now time.Time, dt time.Duration, out *simio.Outputs, in *simio.Inputs) {
	building := p.Powered()
	powered := p.Room.HazPowerOK && building // K1/K2 follow the room system, which needs power too
	permit := p.Room.SamplePumpPermit && building
	p.stepDevices(dt, &out.Device, &in.DeviceFb, powered, permit)

	// Tubes: a selected tube is pulled by its bank's sample pump (through
	// the sample inlet), the rest by their group's purge pump.
	var selFlow, selVac [contract.MaxBanks]float64
	var selGas [contract.MaxBanks]Composition
	var anySel [contract.MaxBanks]bool
	for n, t := range p.tubes {
		if t == nil {
			continue
		}
		bp := &p.bankDev[t.bank]
		selected := p.on(p.pointValve[n])
		running := p.on(p.purgeFor[n])
		if selected {
			running = p.on(bp.samplePump) && p.on(bp.inlet)
		}
		t.step(now, dt, running)
		in.PurgeFlowLpm[n] = p.sensor(t.flow)
		in.PurgeVacuumKPa[n] = p.sensor(t.vac)
		if selected && running {
			b := t.bank
			total := selFlow[b] + t.flow
			if total > 0 {
				selGas[b] = Mix(selGas[b], t.endGas(), t.flow/total)
			}
			selFlow[b] = total
			selVac[b] = max(selVac[b], t.vac)
			anySel[b] = true
		}
	}

	// Sample lines: what reaches each bank's analysers.
	var lineOut [contract.MaxBanks]Composition
	var massFlow [contract.MaxBanks]float64
	for b, l := range p.lines {
		if l == nil {
			continue
		}
		bp := &p.bankDev[b]
		pump, inlet := p.on(bp.samplePump), p.on(bp.inlet)
		hb := b // header feeding this bank's pump
		if p.on(bp.crossover) && bp.crossTarget >= 0 {
			hb = bp.crossTarget
		}
		gas, flow, vac := Air, 0.0, 0.0
		switch {
		case pump && inlet && p.on(bp.bagIn):
			gas, flow, vac = p.bagGas[b], bagFlowLpm, 8
		case pump && inlet && (p.on(bp.g(config.CalAirAR)) || p.on(bp.g(config.CalAirPR))):
			name := config.CalAirAR
			if !p.on(bp.g(config.CalAirAR)) {
				name = config.CalAirPR
			}
			gas, flow, vac = p.calGas(b, name), airFlowLpm, 5
		case pump && inlet && anySel[hb]:
			gas, flow, vac = selGas[hb], selFlow[hb], selVac[hb]
		case pump:
			vac = deadheadVacKPa // pulling against a closed route
		}
		// Cylinders are pressurised: they flow with or without the pump.
		for _, name := range []string{config.CalZero, config.CalSpanCO, config.CalSpanCO2, config.CalSpanCH4} {
			if i := bp.g(name); p.on(i) {
				c := p.calGas(b, name)
				if flow > 0 {
					gas = Mix(gas, c, calFlowLpm/(flow+calFlowLpm))
				} else {
					gas = c
				}
				flow += calFlowLpm
			}
		}
		in.SampleFlowLpm[b] = p.sensor(flow)
		in.SampleVacuumKPa[b] = p.sensor(vac)
		massFlow[b] = flow * 60
		// Bag out, the GC and the analyser bypass take the gas away from the
		// analysers, which then see room air.
		if flow == 0 || p.on(bp.bagOut) || p.on(bp.gc) || p.on(bp.bypass) {
			gas = Air
		}
		lineOut[b] = l.step(now, gas)
	}

	// Equipment instruments.
	for _, inst := range p.instruments {
		i := inst.Number - 1
		var v float64
		switch inst.Role {
		case "sample_line":
			v = float64(in.SampleVacuumKPa[p.cfg.Bank(inst.Bank).Number-1])
		case "mass_flow":
			v = massFlow[p.cfg.Bank(inst.Bank).Number-1]
		case "purge":
			bp := &p.bankDev[p.cfg.Bank(inst.Bank).Number-1]
			if inst.Group <= len(bp.purge) && p.on(bp.purge[inst.Group-1]) {
				var sum float64
				var n int
				for pt, pump := range p.purgeFor {
					if pump == bp.purge[inst.Group-1] && p.tubes[pt] != nil {
						sum += p.tubes[pt].vac
						n++
					}
				}
				if n > 0 {
					v = sum / float64(n)
				}
			}
		case "analyser_room":
			v = 24.9 + p.rng.NormFloat64()*0.05
		case "electrical_room":
			v = 23.7 + p.rng.NormFloat64()*0.05
		}
		in.Analog[i] = simio.AnalogIn{Value: float32(v)}
	}

	// Analysers.
	for i, a := range p.analysers {
		if a != nil {
			a.step(now, dt, powered, lineOut[a.bank], p.rng, &in.Analyser[i])
		}
	}

	// Room status contacts.
	hv := powered
	if p.Room.HazVoltageOverride != nil {
		hv = *p.Room.HazVoltageOverride
	}
	in.Room = simio.Room{
		HazPowerOK:        p.Room.HazPowerOK && building,
		SamplePumpPermit:  p.Room.SamplePumpPermit && building,
		FanOK:             p.Room.FanOK && building,
		Alarm:             p.Room.Alarm,
		HazVoltagePresent: hv && building,
	}

	// UPS.
	if p.UPS.MainsOK {
		p.UPS.RuntimeMin = upsFullRuntime
	} else {
		p.UPS.RuntimeMin = max(0, p.UPS.RuntimeMin-dt.Minutes())
	}
	in.UPS = simio.UPS{
		OnBattery:  !p.UPS.MainsOK,
		LowBattery: !p.UPS.MainsOK && p.UPS.RuntimeMin < upsLowRuntime,
		Bypass:     p.UPS.Bypass,
		RuntimeMin: float32(p.UPS.RuntimeMin),
	}
}

// sensor adds transmitter noise to a reading.
func (p *Plant) sensor(v float64) float32 {
	if v == 0 {
		return 0
	}
	return float32(max(0, v*(1+p.rng.NormFloat64()*sensorNoiseFrac)))
}
