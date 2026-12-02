package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/live"
	"github.com/timallfrey/tbs-sim/internal/plcclient"
	"github.com/timallfrey/tbs-sim/internal/sim"
	"github.com/timallfrey/tbs-sim/internal/sim/tagserver"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// bench is a sim behind a tag server, with an app connected to it.
type bench struct {
	t     *testing.T
	cfg   *config.Config
	sim   *sim.Sim
	ts    *tagserver.Server
	srv   *httptest.Server
	app   *Service
	store *historian.Memory
	hub   *live.Hub

	simMu     sync.Mutex
	simCancel context.CancelFunc
	ctx       context.Context
}

func newBench(t *testing.T, defaults, autoPush bool) *bench {
	t.Helper()
	return newBenchStore(t, defaults, autoPush, historian.NewMemory())
}

// newBenchStore is newBench with a given (possibly pre-filled) store.
func newBenchStore(t *testing.T, defaults, autoPush bool, store *historian.Memory) *bench {
	t.Helper()
	return newBenchWith(t, sim.Options{Defaults: defaults}, autoPush, store)
}

// newBenchWith runs the 2x20 config with the given sim options.
func newBenchWith(t *testing.T, so sim.Options, autoPush bool, store *historian.Memory) *bench {
	t.Helper()
	cfg, err := config.Load(filepath.Join("..", "..", "configs", "2x20.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	so.Config, so.Start = cfg, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, err := sim.New(so)
	if err != nil {
		t.Fatal(err)
	}
	s.PLC().UseWallClockWatchdog(time.Now)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	b := &bench{t: t, cfg: cfg, sim: s, store: store, hub: live.NewHub(), ctx: ctx}
	b.ts = tagserver.New(s.PLC(), quiet)
	b.srv = httptest.NewServer(b.ts)
	t.Cleanup(b.srv.Close)
	t.Cleanup(b.ts.Close)
	b.resumeSim()

	b.app, err = New(Options{
		Config: cfg, PLC: plcclient.NewSim("ws"+strings.TrimPrefix(b.srv.URL, "http"), quiet),
		Store: b.store, Hub: b.hub, Log: quiet, AutoPush: autoPush,
		PLCStaleAfter: 500 * time.Millisecond, StatePeriod: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	go b.app.Run(ctx)
	return b
}

// resumeSim runs the sim at 600× until pauseSim.
func (b *bench) resumeSim() {
	b.simMu.Lock()
	defer b.simMu.Unlock()
	ctx, cancel := context.WithCancel(b.ctx)
	b.simCancel = cancel
	go b.sim.Run(ctx, 600, 0)
}

func (b *bench) pauseSim() {
	b.simMu.Lock()
	defer b.simMu.Unlock()
	b.simCancel()
}

func (b *bench) waitFor(what string, max time.Duration, cond func() bool) {
	b.t.Helper()
	for end := time.Now().Add(max); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if cond() {
			return
		}
	}
	es, _ := b.store.Events(context.Background(), historian.EventQuery{})
	for _, e := range es {
		b.t.Logf("event %v %s %s: %s", e.Time, e.Source, e.Kind, e.Message)
	}
	b.t.Fatalf("timed out after %v waiting for %s", max, what)
}

func (b *bench) hasEvent(kind, substr string) bool {
	es, _ := b.store.Events(context.Background(), historian.EventQuery{Kind: kind})
	for _, e := range es {
		if strings.Contains(e.Message, substr) {
			return true
		}
	}
	return false
}

// A swapped PLC has no topology: the app sees it unconfigured, pushes the
// site's block (topology included), and the PLC starts its restart sequence.
func TestBlankPLCConfiguredByApp(t *testing.T) {
	b := newBenchWith(t, sim.Options{Blank: true}, true, historian.NewMemory())
	b.waitFor("config pushed and in sync", 5*time.Second, func() bool {
		cs := b.app.State().Config
		return cs.InSync && !cs.Unconfigured && cs.ProgramVersion == contract.ProgramVersion
	})
	if !b.hasEvent("config", "unconfigured") {
		t.Error("no event for the unconfigured PLC")
	}
	tg := b.sim.PLC().Snapshot()
	if !tg.Bank[1].Enabled || tg.Point[20].Bank != 2 {
		t.Errorf("PLC topology after push: bank 2 %v, point 21 in bank %d", tg.Bank[1].Enabled, tg.Point[20].Bank)
	}
}

func TestAutoPushAndRecording(t *testing.T) {
	b := newBench(t, true, true) // PLC starts on safe defaults
	sub := b.hub.Subscribe(4096)

	// In sync is confirmed by the PLC's next update, which can land just
	// before the push records its own result: wait for both.
	b.waitFor("config pushed and in sync", 5*time.Second, func() bool {
		cs := b.app.State().Config
		cmds := b.store.Commands()
		return cs.InSync && cs.LastPushResult != "" && len(cmds) == 1 && (cmds[0].Result != "" || cmds[0].Error != "")
	})
	st := b.app.State()
	if st.Config.PLCVersion != 1 || st.Config.RunningDefaults || st.Config.LastPushResult != "OK" {
		t.Errorf("config state %+v", st.Config)
	}
	if !b.hasEvent("config", "running on safe defaults") || !b.hasEvent("config", "pushed") {
		t.Error("missing config mismatch/push events")
	}
	if b.hasEvent("state", "Stopped") || b.hasEvent("system", "RoomHazPowerOK") {
		t.Error("events from a zero baseline: app diffed before the PLC was scanning")
	}
	cmds := b.store.Commands()
	if len(cmds) != 1 || cmds[0].Code != "WriteParams" || cmds[0].Result != "OK" || cmds[0].Purpose != "config-push" {
		t.Errorf("commands %+v", cmds)
	}

	// Readings arrive with one row per analyser.
	b.waitFor("readings", 5*time.Second, func() bool {
		rs, _ := b.store.Readings(context.Background(), historian.ReadingQuery{})
		return len(rs) >= 8
	})
	rs, _ := b.store.Readings(context.Background(), historian.ReadingQuery{})
	for _, r := range rs {
		if !r.Valid || !r.AnalyserOK || r.CH4Pct == nil || r.GasAgeS == nil || r.ConfigVersion != 1 {
			t.Errorf("reading row %+v", r)
			break
		}
	}
	b.waitFor("tube samples", 5*time.Second, func() bool { return len(b.store.TubeSamples()) >= 40 })

	// The live feed carried state, readings and events.
	seen := map[string]int{}
	for done := false; !done; {
		select {
		case m := <-sub.C:
			var env struct{ Type string }
			json.Unmarshal(m, &env)
			seen[env.Type]++
		default:
			done = true
		}
	}
	if seen[live.TypeStatePatch] == 0 || seen[live.TypeReading] < 4 || seen[live.TypeEvent] == 0 {
		t.Errorf("live feed message counts %v", seen)
	}
	if !st.PLC.CommsOK || len(st.Banks) != 2 || len(st.Points) != 40 || len(st.Analysers) != 4 {
		t.Errorf("state: comms %v, %d banks, %d points, %d analysers", st.PLC.CommsOK, len(st.Banks), len(st.Points), len(st.Analysers))
	}
}

func TestCommsLossAndHeartbeatStall(t *testing.T) {
	b := newBench(t, false, true)
	b.waitFor("comms", 5*time.Second, func() bool { return b.app.State().PLC.CommsOK })
	b.waitFor("PLC sees app heartbeat", 5*time.Second, func() bool { return b.app.State().PLC.AppHeartbeatOK })

	// PLC stops scanning but the connection stays up: heartbeat stall.
	b.pauseSim()
	b.waitFor("stale", 3*time.Second, func() bool { return !b.app.State().PLC.CommsOK })
	if st := b.app.State(); !st.PLC.Connected || !b.hasEvent("comms", "heartbeat stalled") {
		t.Errorf("stall: connected %v; want connected with a heartbeat-stalled event", st.PLC.Connected)
	}
	b.resumeSim()
	b.waitFor("restored", 3*time.Second, func() bool { return b.app.State().PLC.CommsOK })
	if !b.hasEvent("comms", "restored after") {
		t.Error("no comms restored event")
	}

	// Connection drops: lost, then reconnects by itself.
	b.ts.Close()
	b.waitFor("disconnected", 3*time.Second, func() bool { return !b.app.State().PLC.Connected })
	b.waitFor("reconnected", 5*time.Second, func() bool { return b.app.State().PLC.CommsOK })
	if !b.hasEvent("comms", "connection to PLC lost") {
		t.Error("no connection lost event")
	}
}

func TestStopRecordsFinalEvent(t *testing.T) {
	cfg, err := config.Load(filepath.Join("..", "..", "configs", "2x20.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	store := historian.NewMemory()
	a, err := New(Options{Config: cfg, PLC: plcclient.NewSim("ws://127.0.0.1:1/none", quiet), Store: store, Hub: live.NewHub(), Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- a.Run(ctx) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	es, _ := store.Events(context.Background(), historian.EventQuery{Kind: "app"})
	if len(es) != 2 || es[0].Message != "app stopped" {
		t.Errorf("app events %+v, want started then stopped", es)
	}
}

func TestManualPushWhenAutoPushOff(t *testing.T) {
	b := newBench(t, true, false)
	b.waitFor("mismatch seen", 5*time.Second, func() bool { return b.app.State().Config.Mismatch != "" })
	time.Sleep(300 * time.Millisecond)
	if st := b.app.State(); st.Config.InSync || len(b.store.Commands()) != 0 {
		t.Fatalf("auto-push off but config pushed: %+v", st.Config)
	}
	ack, err := b.app.PushConfig(context.Background(), "test")
	if err != nil || contract.CmdResult(ack.Result) != contract.ResultOK {
		t.Fatalf("push: %+v %v", ack, err)
	}
	b.waitFor("in sync", 3*time.Second, func() bool { return b.app.State().Config.InSync })
}

// fakePLC accepts writes and acknowledges commands only when told to.
type fakePLC struct {
	mu     sync.Mutex
	writes []contract.Cmd
	ackFn  func(contract.Cmd) bool
	c      *commander
}

func (f *fakePLC) Run(ctx context.Context) error                          { <-ctx.Done(); return nil }
func (f *fakePLC) Updates() <-chan plcclient.Update                       { return nil }
func (f *fakePLC) WriteAppHeartbeat(context.Context, int32) error         { return nil }
func (f *fakePLC) WriteParamStage(context.Context, contract.Params) error { return nil }
func (f *fakePLC) WriteCmd(_ context.Context, c contract.Cmd) error {
	f.mu.Lock()
	f.writes = append(f.writes, c)
	ack := f.ackFn(c)
	f.mu.Unlock()
	if ack {
		go f.c.observe(contract.CmdAck{Seq: c.Seq})
	}
	return nil
}

func TestCommanderHandshake(t *testing.T) {
	store := historian.NewMemory()
	f := &fakePLC{}
	c := newCommander(f, store, quiet, 100*time.Millisecond, time.Now)
	f.c = c

	// Seq continues from what the PLC has seen.
	c.sync(&contract.Tags{Cmd: contract.Cmd{Seq: 41}, CmdAck: contract.CmdAck{Seq: 40}})
	f.ackFn = func(contract.Cmd) bool { return true }
	ack, err := c.send(context.Background(), contract.Cmd{Code: int32(contract.CmdHoldPoint), Bank: 1}, "test")
	if err != nil || ack.Seq != 42 {
		t.Fatalf("ack %+v err %v, want seq 42", ack, err)
	}

	// No ack: the same Seq is rewritten once, then the send fails.
	f.ackFn = func(contract.Cmd) bool { return false }
	_, err = c.send(context.Background(), contract.Cmd{Code: int32(contract.CmdResume), Bank: 1}, "test")
	if err == nil || !strings.Contains(err.Error(), "no acknowledgement") {
		t.Fatalf("err %v, want no ack", err)
	}
	if n := len(f.writes); n != 3 || f.writes[1].Seq != 43 || f.writes[2].Seq != 43 {
		t.Errorf("writes %+v, want seq 42 then 43 twice", f.writes)
	}
	cmds := store.Commands()
	if len(cmds) != 2 || cmds[0].Result != "OK" || cmds[1].Error == "" || cmds[1].AckedAt != nil {
		t.Errorf("recorded commands %+v", cmds)
	}
}

// A PLC clock behind stored readings (a sim restarted after a sped-up run)
// is reported, and the future-dated values stop showing as current.
func TestPLCClockBehindHistory(t *testing.T) {
	store := historian.NewMemory()
	future := time.Date(2026, 1, 6, 7, 20, 0, 0, time.UTC) // the bench sim starts on 1 January
	if err := store.InsertPointValues(context.Background(), []historian.PointValue{{Time: future, PointID: "P05", BankID: "A", Valid: true, CowardZone: "fuel-lean"}}); err != nil {
		t.Fatal(err)
	}
	b := newBenchStore(t, false, true, store)
	b.waitFor("clock event", 5*time.Second, func() bool { return b.hasEvent("clock", "behind the newest stored reading (P05") })
	for _, p := range b.app.State().Points {
		if p.ID == "P05" && p.Latest != nil && p.Latest.Time.Equal(future) {
			t.Errorf("P05 still shows the future-dated reading as latest")
		}
	}
}
