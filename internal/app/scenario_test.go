package app

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/timallfrey/tbs-sim/internal/alarms"
	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/live"
	"github.com/timallfrey/tbs-sim/internal/plcclient"
	"github.com/timallfrey/tbs-sim/internal/sim"
	"github.com/timallfrey/tbs-sim/internal/sim/scenario"
	"github.com/timallfrey/tbs-sim/internal/sim/tagserver"
)

// scenarioRun is a whole scenario played through sim → tag server →
// client → app at accelerated speed, with everything the app recorded.
type scenarioRun struct {
	t        *testing.T
	app      *Service
	store    *historian.Memory
	start    time.Time
	mu       sync.Mutex
	shutdown []string
}

// playScenario runs a scenario to its end. staleAfter is the app's
// heartbeat-stall threshold in wall time; at speed × it covers
// staleAfter × speed of sim time.
func playScenario(t *testing.T, name string, speed float64, staleAfter time.Duration) *scenarioRun {
	t.Helper()
	if testing.Short() {
		t.Skip("scenario run skipped in -short mode")
	}
	if raceEnabled {
		t.Skip("end-to-end scenario timing is wall-clock based; skipped under -race (unit and integration tests cover races)")
	}
	sc, err := scenario.Load(filepath.Join("..", "..", "scenarios", name+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(sc.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	var ts *tagserver.Server
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, err := sim.New(sim.Options{Config: cfg, Scenario: sc, Start: start, OnComms: func(up bool) { ts.SetAvailable(up) }})
	if err != nil {
		t.Fatal(err)
	}
	s.PLC().UseWallClockWatchdog(time.Now)
	ts = tagserver.New(s.PLC(), quiet)
	srv := httptest.NewServer(ts)
	t.Cleanup(srv.Close)
	t.Cleanup(ts.Close)

	r := &scenarioRun{t: t, store: historian.NewMemory(), start: start}
	r.app, err = New(Options{
		Config: cfg, PLC: plcclient.NewSim("ws"+strings.TrimPrefix(srv.URL, "http"), quiet).WithInterval(10 * time.Millisecond),
		Store: r.store, Hub: live.NewHub(), Log: quiet, AutoPush: true, TubeSampleInterval: -1,
		PLCStaleAfter: staleAfter, ShutdownOnLowBattery: 50 * time.Millisecond,
		OnShutdown: func(reason string) { r.mu.Lock(); r.shutdown = append(r.shutdown, reason); r.mu.Unlock() },
	})
	if err != nil {
		t.Fatal(err)
	}
	go r.app.Run(ctx)
	// Comms count as up once the app sees the PLC heartbeat move, so run
	// the sim at real time until then, then at scenario speed.
	warm, stopWarm := context.WithCancel(ctx)
	warmDone := make(chan struct{})
	go func() { defer close(warmDone); s.Run(warm, 1, 0) }()
	for end := time.Now().Add(5 * time.Second); !r.app.State().PLC.CommsOK; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("app never got comms")
		}
	}
	stopWarm()
	<-warmDone
	if err := s.Run(ctx, speed, sc.Duration.D()-s.Elapsed()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond) // let the app and writer catch up
	return r
}

type logEntry struct {
	historian.AlarmLogEntry
	rec alarms.Record
	at  time.Duration // since scenario start (PLC clock)
}

// log returns the alarm log oldest first.
func (r *scenarioRun) log() []logEntry {
	es, _ := r.store.AlarmLog(context.Background(), historian.AlarmLogQuery{Limit: 10000})
	slices.Reverse(es)
	out := make([]logEntry, len(es))
	for i, e := range es {
		out[i] = logEntry{AlarmLogEntry: e, at: e.Time.Sub(r.start)}
		json.Unmarshal(e.Record, &out[i].rec)
	}
	return out
}

// raised returns the raise/escalate entries, optionally only annunciated ones.
func (r *scenarioRun) raised(annunciatedOnly bool) []logEntry {
	var out []logEntry
	for _, e := range r.log() {
		if (e.Transition == alarms.TRaise || e.Transition == alarms.TEscalate) && (!annunciatedOnly || e.rec.Suppressed == "") {
			out = append(out, e)
		}
	}
	return out
}

func (r *scenarioRun) find(id, transition string) []logEntry {
	var out []logEntry
	for _, e := range r.log() {
		if e.AlarmID == id && e.Transition == transition {
			out = append(out, e)
		}
	}
	return out
}

func (r *scenarioRun) event(kind, substr string) bool {
	es, _ := r.store.Events(context.Background(), historian.EventQuery{Kind: kind, Limit: 10000})
	for _, e := range es {
		if strings.Contains(e.Message, substr) {
			return true
		}
	}
	return false
}

// expectOnlyAnnunciated fails if any annunciated raise is outside allowed IDs.
func (r *scenarioRun) expectOnlyAnnunciated(allowed ...string) {
	r.t.Helper()
	for _, e := range r.raised(true) {
		if !slices.Contains(allowed, e.AlarmID) {
			r.t.Errorf("unexpected annunciated alarm at %v: %s (%s)", e.at.Round(time.Second), e.AlarmID, e.Message)
		}
	}
}

func (r *scenarioRun) valuesAfter(point string, after time.Duration) int {
	vs, _ := r.store.PointValues(context.Background(), historian.PointValueQuery{PointID: point, From: r.start.Add(after), Limit: 10000})
	return len(vs)
}

func TestScenarioNormalRaisesNothing(t *testing.T) {
	t.Parallel()
	r := playScenario(t, "normal", 1200, time.Second)
	r.expectOnlyAnnunciated()
	if n := len(r.raised(false)); n != 0 {
		t.Errorf("%d alarms raised (even suppressed) in normal operation", n)
	}
}

func TestScenarioRoomTrip(t *testing.T) {
	t.Parallel()
	r := playScenario(t, "room-trip", 1200, time.Second)
	r.expectOnlyAnnunciated("sys:room-trip")
	trip := r.find("sys:room-trip", alarms.TRaise)
	clear := r.find("sys:room-trip", alarms.TClear)
	if len(trip) != 1 || len(clear) != 1 || trip[0].at < 20*time.Minute || clear[0].at < 40*time.Minute {
		t.Fatalf("room trip raised %d (%v), cleared %d", len(trip), trip, len(clear))
	}
	// The fan stopping is explained by the trip: recorded, never annunciated.
	if fan := r.find("sys:room-fan", alarms.TRaise); len(fan) != 1 || fan[0].rec.Suppressed == "" {
		t.Errorf("fan alarm %+v, want one suppressed raise", fan)
	}
	for _, want := range []string{"Sampling → HazTrip", "HazTrip → RestartPurge", "RestartPurge → RestartStabilise", "RestartStabilise → Sampling"} {
		if !r.event("state", want) {
			t.Errorf("no %q state event", want)
		}
	}
	if r.valuesAfter("P02", 3*time.Hour) == 0 {
		t.Error("sampling did not resume after the restart")
	}
}

func TestScenarioPumpInhibit(t *testing.T) {
	t.Parallel()
	r := playScenario(t, "pump-inhibit", 1200, time.Second)
	r.expectOnlyAnnunciated("sys:pump-inhibit")
	if got := r.find("sys:pump-inhibit", alarms.TRaise); len(got) != 1 || got[0].rec.Severity != alarms.Warning {
		t.Errorf("pump inhibit raises %+v", got)
	}
	if len(r.find("sys:pump-inhibit", alarms.TClear)) != 1 {
		t.Error("pump inhibit never cleared")
	}
	if !r.event("state", "→ PumpInhibited") || r.valuesAfter("P02", 40*time.Minute) == 0 {
		t.Error("inhibit state missing, or sampling did not resume")
	}
}

func TestScenarioMainsFailure(t *testing.T) {
	t.Parallel()
	r := playScenario(t, "mains-failure", 600, time.Second)
	r.expectOnlyAnnunciated("sys:ups", "sys:comms")
	if len(r.find("sys:ups", alarms.TRaise)) != 1 || len(r.find("sys:ups", alarms.TEscalate)) != 1 {
		t.Errorf("UPS alarm: want one raise (on battery) and one escalation (low battery): %+v", r.find("sys:ups", ""))
	}
	r.mu.Lock()
	shutdown := slices.Clone(r.shutdown)
	r.mu.Unlock()
	if len(shutdown) != 1 || shutdown[0] != "UPS battery low" {
		t.Errorf("shutdown requests %v, want one for the low battery", shutdown)
	}
	// The PLC losing power is seen as comms loss, then a cold start.
	if len(r.find("sys:comms", alarms.TRaise)) != 1 || len(r.find("sys:comms", alarms.TClear)) != 1 {
		t.Error("PLC power loss should raise and then clear one comms alarm")
	}
	// The PLC came back already in its restart purge, unseen by the app:
	// the reconnect records that state.
	if !r.event("comms", "restored after") || !r.event("state", "state on comms up: RestartPurge") || !r.event("state", "RestartPurge → RestartStabilise") {
		t.Error("missing comms-restored gap event or the cold-start restart sequence")
	}
	if r.valuesAfter("P02", 3*time.Hour+30*time.Minute) == 0 {
		t.Error("sampling did not resume after power returned")
	}
}

func TestScenarioUPSBypass(t *testing.T) {
	t.Parallel()
	r := playScenario(t, "ups-bypass", 1200, time.Second)
	r.expectOnlyAnnunciated("sys:ups-bypass")
	raised, cleared := r.find("sys:ups-bypass", alarms.TRaise), r.find("sys:ups-bypass", alarms.TClear)
	if len(raised) != 1 || len(cleared) != 1 || cleared[0].at-raised[0].at < 55*time.Minute {
		t.Fatalf("bypass alarm raised %d, cleared %d", len(raised), len(cleared))
	}
	// Cleared but never acknowledged: it stays listed until someone does.
	a, ok := r.app.AlarmByID("sys:ups-bypass")
	if !ok || a.Active || a.Acked {
		t.Fatalf("after clearing: %+v (listed %v), want cleared-unacknowledged", a, ok)
	}
	if err := r.app.AlarmAction("sys:ups-bypass", "ack", "tester", 0, ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.app.AlarmByID("sys:ups-bypass"); ok {
		t.Error("acknowledged cleared alarm still listed")
	}
	var acks []logEntry
	for end := time.Now().Add(2 * time.Second); len(acks) == 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		acks = r.find("sys:ups-bypass", alarms.TAck) // written via the async historian queue
	}
	if len(acks) != 1 || acks[0].User != "tester" {
		t.Errorf("ack not logged with the user: %+v", acks)
	}
}

func TestScenarioCommsLost(t *testing.T) {
	t.Parallel()
	r := playScenario(t, "comms-lost", 600, time.Second)
	r.expectOnlyAnnunciated("sys:comms")
	if len(r.find("sys:comms", alarms.TRaise)) != 1 || len(r.find("sys:comms", alarms.TClear)) != 1 {
		t.Errorf("comms alarm log %+v", r.find("sys:comms", ""))
	}
	if !r.event("comms", "connection to PLC lost") || !r.event("comms", "not back-filled") {
		t.Error("missing comms lost / gap events")
	}
	// Nothing recorded from inside the outage; recording resumes after.
	vs, _ := r.store.PointValues(context.Background(), historian.PointValueQuery{From: r.start.Add(21 * time.Minute), To: r.start.Add(34 * time.Minute)})
	if len(vs) != 0 {
		t.Errorf("%d values recorded during the outage (back-filled?)", len(vs))
	}
	if r.valuesAfter("", 40*time.Minute) == 0 {
		t.Error("recording did not resume")
	}
}

func TestScenarioSealedArea(t *testing.T) {
	t.Parallel()
	r := playScenario(t, "sealed-area", 2400, time.Second)
	traj := r.find(alarms.PointID("P23", "trajectory"), alarms.TRaise)
	zone := r.find(alarms.PointID("P23", "coward"), alarms.TRaise)
	if len(traj) == 0 || len(zone) == 0 {
		t.Fatalf("trajectory raises %d, explosive raises %d", len(traj), len(zone))
	}
	if zone[0].rec.Severity != alarms.Alarm || !strings.Contains(zone[0].Message, "explosive") {
		t.Errorf("zone alarm %+v", zone[0])
	}
	if lead := zone[0].at - traj[0].at; lead < time.Hour {
		t.Errorf("trajectory warned only %v before the explosive alarm (at %v)", lead, zone[0].at.Round(time.Minute))
	}
	t.Logf("trajectory warning at %v, explosive at %v", traj[0].at.Round(time.Minute), zone[0].at.Round(time.Minute))
	r.expectOnlyAnnunciated(alarms.PointID("P23", "trajectory"), alarms.PointID("P23", "coward"))
}

// The demo scenario raises every kind of gas alarm on bank A, and nothing
// else.
func TestScenarioExplosiveDemo(t *testing.T) {
	t.Parallel()
	r := playScenario(t, "explosive-demo", 2400, time.Second)
	want := []struct {
		point, metric string
		severity      alarms.Severity
	}{
		{"P05", "coward", alarms.Alarm},  // seal breach
		{"P06", "coward", alarms.Alarm},  // seal drifting in
		{"P02", "ch4_pct", alarms.Alarm}, // methane build-up
		{"P03", "co_ppm", alarms.Alarm},  // heating
		{"P03", "graham", alarms.Alarm},
	}
	var ids []string
	for _, w := range want {
		id := alarms.PointID(w.point, w.metric)
		ids = append(ids, id)
		var top alarms.Severity
		var at time.Duration
		for _, e := range r.log() {
			if e.AlarmID != id {
				continue
			}
			if top != alarms.Alarm {
				top, at = e.rec.Severity, e.at
			}
		}
		if top != w.severity {
			t.Errorf("%s: reached %q, want %q", id, top, w.severity)
		} else {
			t.Logf("%s %s at %v", id, top, at.Round(time.Minute))
		}
	}
	// Related alarms on the same points are fine: CO2 with the heating,
	// zone and trajectory warnings as the mixtures move.
	ids = append(ids, alarms.PointID("P03", "co2_pct"), alarms.PointID("P02", "coward"), alarms.PointID("P06", "trajectory"), alarms.PointID("P05", "trajectory"), alarms.PointID("P02", "trajectory"))
	r.expectOnlyAnnunciated(ids...)
}
