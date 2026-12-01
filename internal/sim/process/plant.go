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
	for _, b := range cfg.Site.Banks {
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
	var purgeOn, sampleOn [contract.MaxBanks]bool
	for b := range contract.MaxBanks {
		purgeOn[b] = powered && out.PurgePump[b]
		sampleOn[b] = powered && p.Room.SamplePumpPermit && out.SamplePump[b]
		in.PurgePumpFb[b] = purgeOn[b]
		in.SamplePumpFb[b] = sampleOn[b]
	}

	// Tubes.
	var selFlow, selVac [contract.MaxBanks]float64
	var selGas [contract.MaxBanks]Composition
	var anySel [contract.MaxBanks]bool
	for n, t := range p.tubes {
		if t == nil {
			continue
		}
		selected := out.PointValve[n]
		running := purgeOn[t.bank]
		if selected {
			running = sampleOn[t.bank]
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

	// Sample lines.
	var lineOut [contract.MaxBanks]Composition
	for b, l := range p.lines {
		if l == nil {
			continue
		}
		gas, flow, vac := Air, 0.0, 0.0 // no flow: the analysers see room air
		switch {
		case !sampleOn[b]:
		case anySel[b]:
			gas, flow, vac = selGas[b], selFlow[b], selVac[b]
		case out.CalZero[b]:
			gas, flow = zeroGas, calFlowLpm
		case out.CalSpan[b]:
			gas, flow = spanGas, calFlowLpm
		default:
			vac = deadheadVacKPa
		}
		in.SampleFlowLpm[b] = p.sensor(flow)
		in.SampleVacuumKPa[b] = p.sensor(vac)
		lineOut[b] = l.step(now, gas)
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
