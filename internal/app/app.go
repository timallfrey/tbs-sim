// Package app is the supervisory app's core (the "app" side of the
// PLC/app split, PLAN.md §4): it follows the PLC through plcclient, records
// readings and events in the historian, keeps the PLC's parameters in step
// with the master config, and publishes live state for the HMI.
package app

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/timallfrey/tbs-sim/internal/alarms"
	"github.com/timallfrey/tbs-sim/internal/calc"
	"github.com/timallfrey/tbs-sim/internal/cfgpkg"
	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/live"
	"github.com/timallfrey/tbs-sim/internal/notify"
	"github.com/timallfrey/tbs-sim/internal/plcclient"
	"github.com/timallfrey/tbs-sim/internal/watch"
)

// Options configure the service.
type Options struct {
	Config *config.Config
	PLC    plcclient.Client
	Store  historian.Store
	Hub    *live.Hub
	Log    *slog.Logger

	// Trust is the site's trusted package signing keys (PLAN.md §15).
	Trust cfgpkg.Trust
	// Active is the active config package Config came from (nil in tests
	// that give a bare config).
	Active *historian.ConfigPackage

	// Notify sends alarm notifications (nil = off).
	Notify *notify.Engine

	// GC is the direct-sampling GC's interface (nil = none); GCPoll is how
	// often it's read (default 5 s).
	GC     GCSource
	GCPoll time.Duration

	// AutoPush pushes the master config's parameters whenever the PLC's
	// differ (after a PLC swap, lost retained memory, a new config).
	AutoPush bool

	PLCStaleAfter      time.Duration // heartbeat stall before live values are stale; default 5 s
	HeartbeatPeriod    time.Duration // app heartbeat write period; default 1 s
	CmdTimeout         time.Duration // wait for each command ack; default 5 s
	TubeSampleInterval time.Duration // PLC time between tube samples; default 60 s; < 0 = off
	StatePeriod        time.Duration // min time between live state messages; default 250 ms

	// ShutdownOnLowBattery shuts the app down cleanly once the UPS has
	// reported a low battery for this long (0 = never), calling OnShutdown.
	ShutdownOnLowBattery time.Duration
	OnShutdown           func(reason string)

	Now func() time.Time // wall clock; default time.Now
}

// Service is the running app core.
type Service struct {
	o      Options
	cfg    atomic.Pointer[config.Config] // effective config: the active package's, with operational settings applied
	base   *config.Config                // the active package's own config (s.mu); swapped only by activation
	log    *slog.Logger
	store  historian.Store
	hub    *live.Hub
	plc    plcclient.Client
	cmd    *commander
	writer *writer
	params atomic.Pointer[contract.Params] // desired, from the active config

	mu               sync.Mutex
	tags             contract.Tags
	watch            *watch.Watcher
	connected        bool // transport up
	stale            bool // heartbeat stalled
	everConnected    bool
	commsLostAt      time.Time
	lastHB           int32
	lastHBAt         time.Time
	lastUpdate       time.Time
	nextAppHB        int32
	lastTubeSample   time.Time
	stateVer         uint64
	cfgState         ConfigState
	pushing          bool
	repush           bool   // the desired block changed during a push: push again when it ends
	activating       bool   // a package activation is pushing and verifying
	activationFailed string // last activation failure, until the PLC is back in sync
	pendingSettings  int    // operational setting requests awaiting a second person
	pushedKey        string // params pushed automatically since connect, to avoid loops

	ranges  rangeState                      // range-selection hysteresis per point
	latest  map[string]historian.PointValue // newest reported values per point
	revisit map[string]float64              // approx. seconds between samples per point

	alarms            *alarms.Engine
	trend             map[string][]calc.TrendSample    // recent valid CH4/O2 per point
	traj              map[string]calc.TrajectoryResult // latest projection per point
	samplingSince     map[string]time.Time             // per bank: when it last resumed sampling
	bankSampling      map[string]bool
	lrSeen            map[string]int64 // per point: the latest last-resort trip recorded (PLC µs)
	lrBackfilled      map[string]bool  // per point: its latest trip was recorded after the fact
	lrWatching        bool             // comms were up at the last alarm sync
	startedAt         time.Time
	commsUpAt         time.Time
	lowBatterySince   time.Time
	shutdownRequested bool
	shutdownReason    string
	lastTouch         time.Time
	userNames         map[int32]string
	appHBBadSince     time.Time
}

// New creates the service.
func New(o Options) (*Service, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	def := func(d *time.Duration, v time.Duration) {
		if *d == 0 {
			*d = v
		}
	}
	def(&o.PLCStaleAfter, 5*time.Second)
	def(&o.HeartbeatPeriod, time.Second)
	def(&o.CmdTimeout, 5*time.Second)
	def(&o.TubeSampleInterval, time.Minute)
	def(&o.StatePeriod, 250*time.Millisecond)

	params, err := o.Config.Params()
	if err != nil {
		return nil, fmt.Errorf("master config: %w", err)
	}
	s := &Service{
		o: o, log: o.Log, store: o.Store, hub: o.Hub, plc: o.PLC,
		watch:  watch.New(o.Config),
		ranges: rangeState{}, latest: map[string]historian.PointValue{},
		revisit: revisitEstimates(o.Config, params),
		alarms:  alarms.New(), trend: map[string][]calc.TrendSample{}, traj: map[string]calc.TrajectoryResult{},
		samplingSince: map[string]time.Time{}, bankSampling: map[string]bool{}, lrSeen: map[string]int64{}, lrBackfilled: map[string]bool{},
		userNames: map[int32]string{},
	}
	s.base = o.Config
	s.cfg.Store(o.Config)
	s.params.Store(params)
	lctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.loadSettings(lctx); err != nil {
		return nil, err
	}
	params = s.prm()
	s.revisit = revisitEstimates(s.conf(), params)
	s.watch = watch.New(s.conf())
	s.countPending(lctx)
	s.loadRosters(lctx)
	s.cmd = newCommander(o.PLC, o.Store, o.Log, o.CmdTimeout, o.Now)
	s.writer = newWriter(o.Store, o.Log)
	s.cfgState = ConfigState{
		AppVersion: params.ConfigVersion, AppChecksum: checksumHex(params.Checksum()), AutoPush: o.AutoPush,
		Package: packageInfo(o.Active),
	}
	return s, nil
}

// Config returns the effective config: the active package's, with the
// operational settings applied.
func (s *Service) Config() *config.Config { return s.conf() }

// BaseConfig returns the active package's own config.
func (s *Service) BaseConfig() *config.Config { return s.baseConfig() }

func (s *Service) conf() *config.Config  { return s.cfg.Load() }
func (s *Service) prm() *contract.Params { return s.params.Load() }

// Store returns the historian.
func (s *Service) Store() historian.Store { return s.store }

// Dropped returns how many historian writes have been lost.
func (s *Service) Dropped() int64 { return s.writer.dropped.Load() }

// Run runs the service until ctx ends.
func (s *Service) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	start := func(f func(context.Context)) {
		wg.Add(1)
		go func() { defer wg.Done(); f(ctx) }()
	}
	start(func(ctx context.Context) { s.plc.Run(ctx) })
	start(s.heartbeatLoop)
	start(s.publishLoop)
	if s.o.Notify != nil {
		start(s.o.Notify.Run)
	}
	if s.o.GC != nil {
		start(s.gcLoop)
	}

	// The writer stops last, so the final events reach the historian.
	wctx, stopWriter := context.WithCancel(context.WithoutCancel(ctx))
	writerDone := make(chan struct{})
	go func() { defer close(writerDone); s.writer.run(wctx) }()

	s.startedAt = s.o.Now().UTC()
	s.loadLatest(ctx)
	s.restoreAlarms(ctx)
	s.loadLRSeen(ctx)
	s.recordOutage(ctx)
	s.appEvent(ctx, "app", historian.SeverityInfo, "app started", map[string]any{
		"config_version": s.prm().ConfigVersion, "site": s.conf().Site.Name,
	})
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			s.appEvent(context.WithoutCancel(ctx), "app", historian.SeverityInfo, "app stopped", nil)
			reason, at := s.shutdownReason, s.o.Now().UTC()
			if reason == "" {
				reason = "stopped normally"
			}
			s.writer.enqueue("app status", func(ctx context.Context) error {
				if err := s.store.TouchStatus(ctx, at); err != nil {
					return err
				}
				return s.store.SetShutdown(ctx, reason, at)
			})
			stopWriter()
			<-writerDone
			return nil
		case u := <-s.plc.Updates():
			s.onUpdate(ctx, u)
		case <-tick.C:
			s.checkStale(ctx)
			s.evaluateNotify()
		}
	}
}

// loadLatest restores each point's newest reported values (and the range
// hysteresis behind them) so the HMI shows last-known values, with their
// true age, after a restart.
func (s *Service) loadLatest(ctx context.Context) {
	lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	vs, err := s.store.LatestPointValues(lctx)
	if err != nil {
		s.log.Error("loading latest point values", "err", err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range vs {
		if s.conf().Point(v.PointID) != nil {
			s.latest[v.PointID] = v
		}
	}
	s.ranges.seed(vs)
}

// State returns the current live state.
func (s *Service) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stateLocked()
}

func (s *Service) stateLocked() State {
	st := buildState(s.conf(), s.watch, &s.tags, s.latest, s.revisit)
	sev := map[string]string{}
	for _, a := range s.alarms.List() {
		if a.Point == "" || !a.Active || a.Suppressed != "" || a.Shelved(s.clock()) {
			continue
		}
		if alarms.Rank(a.Severity) > alarms.Rank(alarms.Severity(sev[a.Point])) {
			sev[a.Point] = string(a.Severity)
		}
	}
	for i := range st.Banks {
		if m := st.Banks[i].Maint; m != nil {
			m.User = s.userName(m.UserID)
		}
	}
	for i := range st.Points {
		p := &st.Points[i]
		p.Alarm = sev[p.ID]
		if r, ok := s.traj[p.ID]; ok && r.Valid {
			p.Trajectory = &r
		}
	}
	sys := &s.tags.System
	st.PLC = PLCState{
		Connected: s.connected, CommsOK: s.connected && !s.stale, Heartbeat: sys.Heartbeat,
		Clock: plcTime(sys.ClockUs), AppHeartbeatOK: sys.AppHeartbeatOK, LastUpdate: s.lastUpdate,
		CommsLostSince: s.commsLostAt,
	}
	st.Config = s.cfgState
	return st
}

func (s *Service) changed() { s.stateVer++ }

// onUpdate handles one snapshot. Comms count as up only once the PLC's
// heartbeat is seen moving: a connection to a PLC that isn't scanning (or
// hasn't scanned yet) gives nothing trustworthy to record or act on.
func (s *Service) onUpdate(ctx context.Context, u plcclient.Update) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.o.Now().UTC()

	if !u.Connected {
		if s.connected {
			s.connected = false
			if !s.stale {
				s.commsLost(ctx, now, "connection to PLC lost")
			}
			s.stale = true
		}
		return
	}

	t := u.Tags
	s.lastUpdate = now
	if !s.connected { // transport up; wait for the heartbeat
		s.connected, s.stale = true, true
		s.lastHB, s.lastHBAt = t.System.Heartbeat, now
		s.nextAppHB = t.AppHeartbeat + 1
		s.pushedKey = "" // a different PLC may be on the other end now
	}
	commsUp := false
	if t.System.Heartbeat != s.lastHB {
		s.lastHB, s.lastHBAt = t.System.Heartbeat, now
		if s.stale {
			s.stale, commsUp = false, true
		}
	}
	prev := s.tags.System
	s.tags = t
	s.changed()
	if s.stale {
		return
	}
	if commsUp {
		s.watch.Reset() // new baseline: changes during the outage aren't replayed
		s.cmd.sync(&t)
		s.commsUpAt = now
		s.commsRestored(ctx, now)
		s.checkClockBehind(ctx, plcTime(t.System.ClockUs))
		// Record where each bank is now: it may have changed state unseen.
		for _, b := range s.conf().Site.Banks {
			tb := &t.Bank[b.Number-1]
			ev := historian.Event{
				Time: plcTime(t.System.ClockUs), Source: historian.SourcePLC, Kind: "state", Severity: historian.SeverityInfo, BankID: b.ID,
				Message: fmt.Sprintf("state on comms up: %v, mode %v", contract.BankState(tb.State), contract.BankMode(tb.Mode)),
			}
			s.writer.events(ev)
			s.hub.Publish(live.Message{Type: live.TypeEvent, Data: ev})
		}
	}

	at := plcTime(t.System.ClockUs)
	for _, e := range s.watch.Diff(at, t) {
		s.onWatchEvent(ctx, &t, e)
	}
	s.cmd.observe(t.CmdAck)
	s.tubeSamples(at, &t)

	if commsUp || prev.ConfigVersion != t.System.ConfigVersion ||
		prev.ConfigChecksum != t.System.ConfigChecksum || prev.RunningDefaults != t.System.RunningDefaults ||
		prev.Unconfigured != t.System.Unconfigured || prev.ProgramVersion != t.System.ProgramVersion {
		s.checkConfig(ctx)
	}
	s.syncAlarms()
}

// clockBehindTolerance is how far the newest stored reading may be ahead
// of the PLC clock before it counts as from another timeline.
const clockBehindTolerance = time.Minute

// checkClockBehind handles a PLC clock that is behind readings already
// held: a PLC clock set back, or (on the bench) a sim restarted after a
// sped-up run. Those readings stay in the historian, but they aren't this
// PLC's latest values, so they stop being shown as current. Called with
// s.mu held, on comms up.
func (s *Service) checkClockBehind(ctx context.Context, clock time.Time) {
	var newest historian.PointValue
	for _, v := range s.latest {
		if v.Time.After(newest.Time) {
			newest = v
		}
	}
	behind := newest.Time.Sub(clock)
	if behind <= clockBehindTolerance {
		return
	}
	n := 0
	for id, v := range s.latest {
		if v.Time.After(clock) {
			delete(s.latest, id)
			n++
		}
	}
	s.changed()
	s.appEvent(ctx, "clock", historian.SeverityWarning, fmt.Sprintf(
		"PLC clock is %s behind the newest stored reading (%s at %s UTC). Readings after the PLC clock are from an earlier run or a clock change: they stay in the historian, but %d points' latest values are no longer shown as current.",
		fmtSpan(behind), newest.PointID, newest.Time.UTC().Format("2006-01-02 15:04"), n), map[string]any{"behind_s": behind.Seconds(), "newest": newest.Time})
}

// fmtSpan formats a duration for messages: "3 d 4 h", "5 h 12 min", "8 min".
func fmtSpan(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%d d %d h", int(d.Hours())/24, int(d.Hours())%24)
	case d >= time.Hour:
		return fmt.Sprintf("%d h %d min", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	}
}

// commsLost records the start of a comms gap. Readings are never back-filled.
func (s *Service) commsLost(ctx context.Context, now time.Time, why string) {
	s.commsLostAt = now
	s.changed()
	s.appEvent(ctx, "comms", historian.SeverityWarning, "PLC comms lost: "+why+"; live values are stale", nil)
}

func (s *Service) commsRestored(ctx context.Context, now time.Time) {
	if !s.everConnected {
		s.everConnected = true
		s.appEvent(ctx, "comms", historian.SeverityInfo, "PLC comms established", nil)
		return
	}
	gap := now.Sub(s.commsLostAt)
	s.appEvent(ctx, "comms", historian.SeverityInfo, fmt.Sprintf("PLC comms restored after %v (data gap, not back-filled)", gap.Round(time.Second)),
		map[string]any{"gap_s": gap.Seconds(), "from": s.commsLostAt, "to": now})
	s.commsLostAt = time.Time{}
}

func (s *Service) checkStale(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.o.Now().UTC()
	if s.connected && !s.stale && now.Sub(s.lastHBAt) > s.o.PLCStaleAfter {
		s.stale = true
		s.commsLost(ctx, s.lastHBAt, fmt.Sprintf("PLC heartbeat stalled for %v", s.o.PLCStaleAfter))
	}
	s.syncAlarms()
	if now.Sub(s.lastTouch) >= 10*time.Second {
		s.lastTouch = now
		s.writer.enqueue("app status", func(ctx context.Context) error { return s.store.TouchStatus(ctx, now) })
	}
}

func severity(l slog.Level) string {
	if l >= slog.LevelWarn {
		return historian.SeverityWarning
	}
	return historian.SeverityInfo
}

func (s *Service) onWatchEvent(ctx context.Context, t *contract.Tags, e watch.Event) {
	switch e.Kind {
	case watch.KindPoint:
		return // point selections are in the live state; not worth an event row each
	case watch.KindReading:
		s.onReading(ctx, t, e)
		return
	case watch.KindLastResort:
		return // trips are recorded with their PLC time and provenance (lastresort.go)
	}
	ev := historian.Event{
		Time: e.Time, Source: historian.SourcePLC, Kind: e.Kind, Severity: severity(e.Level),
		BankID: e.Bank, PointID: e.Point, Message: e.Msg,
	}
	s.writer.events(ev)
	s.hub.Publish(live.Message{Type: live.TypeEvent, Data: ev})
}

func (s *Service) onReading(ctx context.Context, t *contract.Tags, e watch.Event) {
	r := e.Reading
	pt := s.conf().Point(e.Point)
	if pt == nil {
		return
	}
	bank := s.conf().Bank(pt.Bank)
	age := gasAge(pt, t.Point[pt.Number-1].PurgeFlowLpm)
	at := plcTime(r.TimeUs)
	msg := ReadingMsg{Time: at, Point: pt.ID, Bank: bank.ID, Valid: r.Valid, Missed: e.Missed, GasAgeS: age}
	var rows []historian.Reading
	for _, a := range bank.Analysers {
		slot := a.Slot - 1
		ok := r.AnalyserOK[slot]
		row := historian.Reading{
			Time: at, PointID: pt.ID, PointNumber: pt.Number, BankID: bank.ID, AnalyserID: a.ID, Slot: a.Slot,
			AnalyserOK: ok, Valid: r.Valid, GasAgeS: age, ResultSeq: r.Seq, ConfigVersion: t.System.ConfigVersion,
		}
		am := AnalyserReadMsg{ID: a.ID, Slot: a.Slot, Range: string(a.Range), OK: ok, Values: map[string]float32{}}
		if ok {
			vals := gasValues(&a, r.Avg[slot])
			am.Values = vals
			for k, v := range vals {
				v := v
				switch k {
				case "co_ppm":
					row.COPpm = &v
				case "co2_pct":
					row.CO2Pct = &v
				case "ch4_pct":
					row.CH4Pct = &v
				case "o2_pct":
					row.O2Pct = &v
				}
			}
		}
		rows = append(rows, row)
		msg.Analysers = append(msg.Analysers, am)
	}
	v := pointValue(bank, pt, r, at, age, s.ranges)
	s.evaluatePoint(pt, &v)
	s.latest[pt.ID] = v
	msg.Value = &v
	s.writer.readings(rows)
	s.writer.pointValues([]historian.PointValue{v})
	s.hub.Publish(live.Message{Type: live.TypeReading, Data: msg})
	if e.Missed > 0 {
		ev := historian.Event{
			Time: at, Source: historian.SourceApp, Kind: "gap", Severity: historian.SeverityWarning, BankID: bank.ID,
			Message: fmt.Sprintf("bank %s: %d reading(s) missed before %s (not back-filled)", bank.ID, e.Missed, pt.ID),
			Data:    map[string]any{"missed": e.Missed, "result_seq": r.Seq},
		}
		s.writer.events(ev)
		s.hub.Publish(live.Message{Type: live.TypeEvent, Data: ev})
	}
}

func (s *Service) tubeSamples(at time.Time, t *contract.Tags) {
	if s.o.TubeSampleInterval < 0 || at.Sub(s.lastTubeSample) < s.o.TubeSampleInterval {
		return
	}
	s.lastTubeSample = at
	var ts []historian.TubeSample
	for _, p := range s.conf().Site.Points {
		tp := &t.Point[p.Number-1]
		ts = append(ts, historian.TubeSample{
			Time: at, PointID: p.ID, PurgeFlowLpm: tp.PurgeFlowLpm, PurgeVacuumKPa: tp.PurgeVacuumKPa,
			TubeFault: tp.TubeFault, TubeFaultCode: int16(tp.TubeFaultCode), Selected: tp.Selected,
		})
	}
	s.writer.tubes(ts)
}

// appEvent records and publishes an app-raised event (app wall clock).
func (s *Service) appEvent(_ context.Context, kind, sev, msg string, data map[string]any) {
	ev := historian.Event{Time: s.o.Now().UTC(), Source: historian.SourceApp, Kind: kind, Severity: sev, Message: msg, Data: data}
	lvl := slog.LevelInfo
	if sev == historian.SeverityWarning {
		lvl = slog.LevelWarn
	}
	s.log.Log(context.Background(), lvl, msg, "kind", kind)
	s.writer.events(ev)
	s.hub.Publish(live.Message{Type: live.TypeEvent, Data: ev})
}

// heartbeatLoop writes TBS_AppHeartbeat while connected.
func (s *Service) heartbeatLoop(ctx context.Context) {
	t := time.NewTicker(s.o.HeartbeatPeriod)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.mu.Lock()
		ok, v := s.connected, s.nextAppHB
		s.nextAppHB++
		s.mu.Unlock()
		if !ok {
			continue
		}
		wctx, cancel := context.WithTimeout(ctx, s.o.HeartbeatPeriod)
		if err := s.plc.WriteAppHeartbeat(wctx, v); err != nil {
			s.log.Debug("app heartbeat write failed", "err", err)
		}
		cancel()
	}
}

// publishLoop sends the live state when it has changed, at most once per StatePeriod.
func (s *Service) publishLoop(ctx context.Context) {
	t := time.NewTicker(s.o.StatePeriod)
	defer t.Stop()
	var sent uint64
	pt := newPatcher()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.mu.Lock()
		ver := s.stateVer
		var st State
		if ver != sent {
			st = s.stateLocked()
		}
		s.mu.Unlock()
		if ver != sent {
			// Clients get a full State on connect; after that, only changes.
			if patch := pt.diff(st); patch != nil {
				s.hub.Publish(live.Message{Type: live.TypeStatePatch, Data: patch})
			}
			sent = ver
		}
	}
}
