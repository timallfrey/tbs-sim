package app

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/timallfrey/tbs-sim/internal/alarms"
	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/live"
	"github.com/timallfrey/tbs-sim/internal/plcclient"
	"github.com/timallfrey/tbs-sim/internal/sim"
	"github.com/timallfrey/tbs-sim/internal/sim/scenario"
	"github.com/timallfrey/tbs-sim/internal/sim/tagserver"
)

// The server is killed mid-heating (scenario server-lost): the PLC tells
// the site PLC that server alarming is lost, its last-resort CO limit
// trips on its own, and the restarted server records the trip from the
// PLC's state, at the PLC's trip time, as a critical alarm marked as
// recorded afterwards. Readings from the gap are never back-filled.
func TestScenarioServerLost(t *testing.T) {
	if testing.Short() {
		t.Skip("scenario run skipped in -short mode")
	}
	if raceEnabled {
		t.Skip("end-to-end scenario timing is wall-clock based; skipped under -race")
	}
	t.Parallel()
	sc, err := scenario.Load(filepath.Join("..", "..", "scenarios", "server-lost.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(sc.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var ts *tagserver.Server
	s, err := sim.New(sim.Options{Config: cfg, Scenario: sc, Start: start, OnComms: func(up bool) { ts.SetAvailable(up) }})
	if err != nil {
		t.Fatal(err)
	}
	// The PLC's heartbeat watchdog on a clock 10× wall time, so its 15 s
	// timeout passes in 1.5 s (the app beats every 100 ms, 1 s on it).
	base := time.Now()
	s.PLC().UseWallClockWatchdog(func() time.Time { return base.Add(10 * time.Since(base)) })
	ts = tagserver.New(s.PLC(), quiet)
	srv := httptest.NewServer(ts)
	t.Cleanup(srv.Close)
	t.Cleanup(ts.Close)
	store := historian.NewMemory()

	startApp := func() (*Service, func()) {
		a, err := New(Options{
			Config: cfg, PLC: plcclient.NewSim("ws"+strings.TrimPrefix(srv.URL, "http"), quiet).WithInterval(10 * time.Millisecond),
			Store: store, Hub: live.NewHub(), Log: quiet, AutoPush: true, TubeSampleInterval: -1,
			PLCStaleAfter: time.Second, HeartbeatPeriod: 100 * time.Millisecond,
		})
		if err != nil {
			t.Fatal(err)
		}
		actx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); a.Run(actx) }()
		return a, func() { stop(); <-done }
	}
	waitComms := func(a *Service) {
		for end := time.Now().Add(5 * time.Second); !a.State().PLC.CommsOK || !a.State().PLC.AppHeartbeatOK; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("app never got comms")
			}
		}
	}
	runTo := func(at time.Duration, speed float64) {
		if err := s.Run(ctx, speed, at-s.Elapsed()); err != nil {
			t.Fatal(err)
		}
	}
	a1, kill := startApp()
	warm, stopWarm := context.WithCancel(ctx)
	warmDone := make(chan struct{})
	go func() { defer close(warmDone); s.Run(warm, 1, 0) }()
	waitComms(a1)
	stopWarm()
	<-warmDone

	// The heating builds; the server raises its normal CO alarm.
	runTo(49*time.Minute, 600)
	time.Sleep(200 * time.Millisecond)
	if _, ok := a1.AlarmByID(alarms.PointID("P31", "co_ppm")); !ok {
		t.Error("no normal CO alarm at P31 before the server was lost")
	}
	p31 := cfg.Point("P31").Number - 1

	// The server is killed (and the link drops at 50 min).
	kill()
	runTo(70*time.Minute, 600)
	tg := s.PLC().Snapshot()
	if !tg.System.ServerAlarmingLost || !tg.SiteIF.ServerAlarmingLost {
		t.Fatalf("server gone 20 min: ServerAlarmingLost %v, site IF %v", tg.System.ServerAlarmingLost, tg.SiteIF.ServerAlarmingLost)
	}
	if tg.Point[p31].LRActive != 0 {
		t.Fatalf("last-resort already tripped at 70 min")
	}

	// The CO climbs past its last-resort limit with no server running.
	runTo(130*time.Minute, 600)
	tg = s.PLC().Snapshot()
	pt := tg.Point[p31]
	if pt.LRActive != contract.LRCO || !tg.System.LRAnyActive || tg.SiteIF.LRActive[p31] != contract.LRCO || !tg.SiteIF.LRAnyActive {
		t.Fatalf("no last-resort CO trip at P31 by 2h10: %+v, any %v", pt, tg.System.LRAnyActive)
	}
	trip := plcTime(pt.LRTripUs)
	if pt.LRTripValue.COPpm < 200 {
		t.Errorf("tripped on %.0f ppm, limit 200", pt.LRTripValue.COPpm)
	}

	// The link returns at 2h15; the server starts again, with the PLC
	// running behind it.
	runTo(140*time.Minute, 600)
	go s.Run(ctx, 60, 0)
	a2, _ := startApp()
	waitComms(a2)
	time.Sleep(500 * time.Millisecond)

	al, ok := a2.AlarmByID(alarms.PointID("P31", "last-resort"))
	if !ok || !al.Active || al.Severity != alarms.Critical || !al.RaisedAt.Equal(trip) || !strings.Contains(al.Message, "CO high-high") {
		t.Fatalf("restarted server's last-resort alarm %+v (listed %v), want critical, raised at the PLC's trip %v", al, ok, trip)
	}
	var raise []historian.AlarmLogEntry
	for end := time.Now().Add(2 * time.Second); len(raise) == 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		log, _ := store.AlarmLog(context.Background(), historian.AlarmLogQuery{Limit: 10000})
		for _, e := range log {
			if e.AlarmID == al.ID && e.Transition == alarms.TRaise {
				raise = append(raise, e)
			}
		}
	}
	if len(raise) != 1 || !raise[0].Time.Equal(trip) || !strings.Contains(raise[0].Note, "recorded from the PLC's state") {
		t.Errorf("alarm log raise %+v, want one at the trip time, noted as recorded afterwards", raise)
	}
	evs, _ := store.Events(context.Background(), historian.EventQuery{Kind: EventLastResort})
	if len(evs) != 1 || !evs[0].Time.Equal(trip) || evs[0].Data["backfilled"] != true || !strings.Contains(evs[0].Message, "the server wasn't watching") {
		t.Errorf("last-resort events %+v", evs)
	}
	if err := a2.AlarmAction(al.ID, "shelve", "tester", time.Hour, "test"); err == nil {
		t.Error("a last-resort alarm was shelved")
	}
	if tg := s.PLC().Snapshot(); tg.System.ServerAlarmingLost || !a2.State().LastResort.AnyActive || a2.State().LastResort.Points != 1 {
		t.Errorf("with the server back: lost %v, state %+v", tg.System.ServerAlarmingLost, a2.State().LastResort)
	}
	if lr := pointState(a2.State(), "P31").LastResort; !lr.Enabled || lr.COPpm == nil || *lr.COPpm != 200 || len(lr.Active) != 1 || lr.TrippedAt == nil {
		t.Errorf("P31 last-resort state %+v", lr)
	}
	// The trip is recorded; the readings from the gap are not.
	vs, _ := store.PointValues(context.Background(), historian.PointValueQuery{From: start.Add(51 * time.Minute), To: start.Add(139 * time.Minute), Limit: 10000})
	if len(vs) != 0 {
		t.Errorf("%d values recorded from the gap (back-filled?)", len(vs))
	}
}

func pointState(st State, id string) PointState {
	for _, p := range st.Points {
		if p.ID == id {
			return p
		}
	}
	return PointState{}
}
