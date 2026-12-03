// Package sim runs the bench simulator: the sim PLC scanning against the
// process sim, driven by a scenario, on a simulated clock that can run at
// real time, accelerated, or flat out.
package sim

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/sim/plc"
	"github.com/timallfrey/tbs-sim/internal/sim/process"
	"github.com/timallfrey/tbs-sim/internal/sim/scenario"
	"github.com/timallfrey/tbs-sim/internal/sim/simio"
	"github.com/timallfrey/tbs-sim/internal/watch"
)

// Options configure a run.
type Options struct {
	Config   *config.Config
	Scenario *scenario.Scenario // nil = fresh air everywhere, no events
	Start    time.Time          // sim clock at t = 0; zero = now
	Seed     uint64             // used when there is no scenario

	// Cold starts the PLC with the restart sequence instead of sampling.
	// A scenario's own start setting applies when this is false.
	Cold bool
	// Defaults starts the PLC on safe default timings: its retained block
	// keeps the config's topology but its values are lost.
	Defaults bool
	// Blank starts the PLC with no retained block at all, as after a PLC
	// swap: it is Unconfigured and samples nothing until the app pushes one.
	Blank bool
	// Retained, if set and valid, is the PLC's retained parameter block
	// instead of the config's: a new bench run keeps what the app pushed.
	Retained *contract.Params
	// FakeApp keeps the app heartbeat alive, standing in for the app until
	// one connects (M2). Without it, manual mode is refused, as it should be.
	FakeApp bool

	// OnEvent receives every change the watcher sees.
	OnEvent func(Event)
	// OnComms is called when a scenario takes the PLC's comms down or up.
	OnComms func(up bool)
}

// Sim is one simulator run.
type Sim struct {
	cfg   *config.Config
	scen  *scenario.Scenario
	plc   *plc.PLC
	plant *process.Plant
	img   simio.Image
	srcs  []simio.Source

	start, now time.Time
	next       int         // next scenario event
	halted     atomic.Bool // set from other goroutines (Halt) and scenario events
	cmdSeq     int32
	appHB      int32
	appHBAcc   time.Duration
	fakeApp    bool

	clock   atomic.Int64 // plant clock (UnixNano), readable while the sim runs
	watch   *watch.Watcher
	onEvent func(Event)
	onComms func(up bool)
}

// New builds a run.
func New(o Options) (*Sim, error) {
	if o.Start.IsZero() {
		o.Start = time.Now().UTC().Truncate(time.Second)
	}
	seed, warm := o.Seed, !o.Cold
	if o.Scenario != nil {
		if err := o.Scenario.Validate(o.Config); err != nil {
			return nil, fmt.Errorf("scenario %s does not fit site %q: %w", o.Scenario.Name, o.Config.Site.Name, err)
		}
		seed = o.Scenario.Seed
		warm = warm && o.Scenario.Warm()
	}

	// The PLC's retained memory holds the config's parameter block, unless
	// the run starts as if after a PLC swap.
	params, err := o.Config.Params()
	if err != nil {
		return nil, err
	}
	if o.Retained != nil && len(o.Retained.Validate()) == 0 {
		r := *o.Retained
		params = &r
	}
	switch {
	case o.Blank:
		params = nil
	case o.Defaults:
		params.ConfigVersion = 0 // fails validation; the topology survives
	}

	s := &Sim{
		cfg:     o.Config,
		scen:    o.Scenario,
		plc:     plc.New(params, warm),
		plant:   process.New(o.Config, seed, o.Start),
		start:   o.Start,
		now:     o.Start,
		fakeApp: o.FakeApp,
		onEvent: o.OnEvent,
		onComms: o.OnComms,
	}
	s.srcs = []simio.Source{s.plant} // drivers will follow the plant (M7)
	if s.scen != nil {
		if err := s.scen.Install(s.plant, s.start); err != nil {
			return nil, err
		}
	}
	s.watch = watch.New(o.Config)
	return s, nil
}

// Halt stops (or resumes) PLC scanning, like a controller in program mode.
// It is safe to call while the sim runs.
func (s *Sim) Halt(h bool) { s.halted.Store(h) }

// Plant returns the simulated plant, for bench tools and tests.
func (s *Sim) Plant() *process.Plant { return s.plant }

// PLC returns the sim PLC, e.g. for a tag server.
func (s *Sim) PLC() *plc.PLC { return s.plc }

// Clock returns the plant clock; safe to call while the sim runs.
func (s *Sim) Clock() time.Time {
	if n := s.clock.Load(); n != 0 {
		return time.Unix(0, n).UTC()
	}
	return s.start
}

// Begin returns the plant time at t = 0.
func (s *Sim) Begin() time.Time { return s.start }

// Now returns the sim clock.
func (s *Sim) Now() time.Time { return s.now }

// Elapsed returns sim time since the start.
func (s *Sim) Elapsed() time.Duration { return s.now.Sub(s.start) }

// Step runs one PLC scan period.
func (s *Sim) Step() error {
	dt := plc.ScanPeriod
	if err := s.fireEvents(); err != nil {
		return err
	}
	for _, src := range s.srcs {
		src.Update(s.now, dt, &s.img.Out, &s.img.In)
	}
	// The PLC runs only while the building has power (mains or UPS).
	switch powered := s.plant.Powered(); {
	case !powered && s.plc.Powered():
		s.plc.PowerOff()
		s.emit(Event{Event: watch.Event{Time: s.now, Kind: KindScenario, Msg: "UPS exhausted: PLC and plant lose power"}, Elapsed: s.Elapsed()})
	case powered && !s.plc.Powered():
		s.plc.PowerOn()
		s.emit(Event{Event: watch.Event{Time: s.now, Kind: KindScenario, Msg: "power restored: PLC cold start"}, Elapsed: s.Elapsed()})
	}
	if s.fakeApp {
		s.appHBAcc += dt
		if s.appHBAcc >= time.Second {
			s.appHBAcc = 0
			s.appHB++
			s.plc.WriteAppHeartbeat(s.appHB)
		}
	}
	if !s.halted.Load() { // a halted PLC keeps its outputs and tags but doesn't scan
		s.plc.Scan(s.now, dt, &s.img.In, &s.img.Out)
	}
	s.now = s.now.Add(dt)
	s.clock.Store(s.now.UnixNano())
	tags := s.plc.Snapshot()
	s.followTopology(&tags)
	for _, e := range s.watch.Diff(s.now, tags) {
		s.emit(Event{Event: e, Elapsed: s.Elapsed()})
	}
	return nil
}

// followTopology re-plumbs the bench when the PLC takes a new topology, as
// a technician would re-plumb a real bench (PLAN.md §16.3). Sim only.
func (s *Sim) followTopology(tags *plc.Tags) {
	active := &tags.ParamActive
	plumbed := s.plant.Plumbing()
	if tags.System.Unconfigured || active.SameTopology(&plumbed) || !active.ValidTopology() {
		return
	}
	s.plant.Replumb(active)
	t := active.Topology()
	var banks []string
	for b := range contract.MaxBanks {
		if n := t.PointsInBank(int32(b + 1)); n > 0 {
			banks = append(banks, fmt.Sprintf("%d×%d", b+1, n))
		}
	}
	s.emit(Event{Event: watch.Event{Time: s.now, Kind: KindScenario,
		Msg: "bench re-plumbed for the PLC's new topology (bank×points: " + strings.Join(banks, ", ") + "); sim only"}, Elapsed: s.Elapsed()})
}

func (s *Sim) fireEvents() error {
	if s.scen == nil {
		return nil
	}
	for s.next < len(s.scen.Events) && !s.start.Add(s.scen.Events[s.next].At.D()).After(s.now) {
		e := &s.scen.Events[s.next]
		s.next++
		if err := e.ApplyPlant(s.plant, s.now); err != nil {
			return fmt.Errorf("scenario event at %v: %w", e.At.D(), err)
		}
		if e.PLC != nil {
			s.halted.Store(e.PLC.Halt)
		}
		if e.Comms != nil && s.onComms != nil {
			s.onComms(!e.Comms.Down)
		}
		if e.Cmd != nil {
			cmd, err := e.Cmd.Resolve(s.cfg)
			if err != nil {
				return err
			}
			s.cmdSeq++
			cmd.Seq = s.cmdSeq
			s.plc.WriteCmd(cmd)
		}
		if e.Gas == nil || e.Note != "" {
			s.emit(Event{Event: watch.Event{Time: s.now, Kind: KindScenario, Msg: e.Describe()}, Elapsed: s.Elapsed()})
		}
	}
	return nil
}

func (s *Sim) emit(e Event) {
	if s.onEvent != nil {
		s.onEvent(e)
	}
}

// RunFor runs d of sim time as fast as possible.
func (s *Sim) RunFor(d time.Duration) error {
	for end := s.now.Add(d); s.now.Before(end); {
		if err := s.Step(); err != nil {
			return err
		}
	}
	return nil
}

// Run runs until ctx ends or d of sim time has passed (d ≤ 0 = forever),
// paced at speed × real time. speed ≤ 0 runs flat out.
func (s *Sim) Run(ctx context.Context, speed float64, d time.Duration) error {
	end := time.Time{}
	if d > 0 {
		end = s.now.Add(d)
	}
	done := func() bool { return !end.IsZero() && !s.now.Before(end) }
	if speed <= 0 {
		for !done() {
			if err := ctx.Err(); err != nil {
				return nil
			}
			if err := s.Step(); err != nil {
				return err
			}
		}
		return nil
	}

	const tick = 20 * time.Millisecond
	t := time.NewTicker(tick)
	defer t.Stop()
	realStart, simStart := time.Now(), s.now
	for !done() {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		target := simStart.Add(time.Duration(float64(time.Since(realStart)) * speed))
		for s.now.Before(target) && !done() {
			if err := s.Step(); err != nil {
				return err
			}
		}
	}
	return nil
}
