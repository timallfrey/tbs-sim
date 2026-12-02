package alarms

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/timallfrey/tbs-sim/internal/calc"
	"github.com/timallfrey/tbs-sim/internal/config"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func f(v float64) *float64 { return &v }

var profile = &config.AlarmProfile{
	Levels: map[string]config.MetricLevels{
		"co_ppm": {Warning: &config.Limit{Above: f(30), Deadband: 2}, Alarm: &config.Limit{Above: f(50), Deadband: 2}},
		"o2_pct": {Warning: &config.Limit{Below: f(19.5), Deadband: 0.1}, Alarm: &config.Limit{Below: f(19.0)}},
	},
	Coward:     &config.CowardAlarms{Warning: []string{"fuel-rich"}, Alarm: []string{"explosive"}},
	Trajectory: &config.TrajectoryAlarm{HorizonH: 12},
}

func reading(co, o2 float64) PointInput {
	return PointInput{Point: "P01", Bank: "A", Valid: true, Values: map[string]float64{"co_ppm": co, "o2_pct": o2}, Zone: calc.ZoneFuelLean}
}

func kinds(ts []Transition) []string {
	var out []string
	for _, t := range ts {
		out = append(out, t.Kind+":"+t.Alarm.ID)
	}
	return out
}

func eq(a, b []string) bool { return strings.Join(a, ",") == strings.Join(b, ",") }

func TestLevelLifecycle(t *testing.T) {
	e := New()
	co := PointID("P01", "co_ppm")
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }

	if ts := e.EvaluatePoint(at(0), reading(5, 20.9), profile); len(ts) != 0 {
		t.Fatalf("normal reading raised %v", kinds(ts))
	}
	ts := e.EvaluatePoint(at(1), reading(35, 20.9), profile)
	if !eq(kinds(ts), []string{"raise:" + co}) || ts[0].Alarm.Severity != Warning {
		t.Fatalf("35 ppm: %v", kinds(ts))
	}
	if !strings.Contains(ts[0].Alarm.Message, "P01 CO 35.0 ppm ≥ 30.0 ppm") {
		t.Errorf("message %q", ts[0].Alarm.Message)
	}
	e.Ack(at(2), co, "op")
	// Escalation needs a fresh ack.
	ts = e.EvaluatePoint(at(3), reading(55, 20.9), profile)
	if a, _ := e.Get(co); !eq(kinds(ts), []string{"escalate:" + co}) || a.Acked || a.Severity != Alarm {
		t.Fatalf("escalate: %v %+v", kinds(ts), a)
	}
	// Deadband: 49 is still within 2 ppm of the alarm limit. The value
	// changes, so the alarm is republished (an update), not re-raised.
	ts = e.EvaluatePoint(at(4), reading(49, 20.9), profile)
	if a, _ := e.Get(co); a.Severity != Alarm || !eq(kinds(ts), []string{"update:" + co}) || !strings.Contains(a.Message, "49.0") {
		t.Errorf("49 ppm in deadband: %s %v %q", a.Severity, kinds(ts), a.Message)
	}
	if ts = e.EvaluatePoint(at(4), reading(49, 20.9), profile); len(ts) != 0 {
		t.Errorf("same value again: %v", kinds(ts))
	}
	ts = e.EvaluatePoint(at(5), reading(45, 20.9), profile)
	if !eq(kinds(ts), []string{"deescalate:" + co}) {
		t.Errorf("45 ppm: %v", kinds(ts))
	}
	// Clears unacknowledged: stays listed until acked, then back to normal.
	ts = e.EvaluatePoint(at(6), reading(10, 20.9), profile)
	if !eq(kinds(ts), []string{"clear:" + co}) || len(e.List()) != 1 {
		t.Fatalf("clear: %v, %d listed", kinds(ts), len(e.List()))
	}
	ts, _ = e.Ack(at(7), co, "op")
	if !eq(kinds(ts), []string{"ack:" + co, "normal:" + co}) || len(e.List()) != 0 {
		t.Errorf("ack after clear: %v", kinds(ts))
	}
	if _, err := e.Ack(at(8), co, "op"); !errors.Is(err, ErrUnknown) {
		t.Errorf("ack of normal alarm: %v", err)
	}
}

func TestLowLimitsInvalidAndMissing(t *testing.T) {
	e := New()
	o2 := PointID("P01", "o2_pct")
	e.EvaluatePoint(t0, reading(0, 18.8), profile)
	if a, ok := e.Get(o2); !ok || a.Severity != Alarm || !strings.Contains(a.Message, "≤ 19.0") {
		t.Fatalf("O2 18.8: %+v", a)
	}
	// An invalid reading changes nothing, nor does a missing value.
	bad := reading(0, 20.9)
	bad.Valid = false
	if ts := e.EvaluatePoint(t0, bad, profile); len(ts) != 0 {
		t.Errorf("invalid reading acted: %v", kinds(ts))
	}
	missing := reading(0, 0)
	delete(missing.Values, "o2_pct")
	if ts := e.EvaluatePoint(t0, missing, profile); len(ts) != 0 {
		t.Errorf("missing O2 acted: %v", kinds(ts))
	}
	// Recovering through the warning band with its deadband: 19.55 is
	// still within 0.1 of the 19.5 warning limit.
	e.EvaluatePoint(t0, reading(0, 19.55), profile)
	if a, _ := e.Get(o2); !a.Active || a.Severity != Warning {
		t.Errorf("19.55: %+v", a)
	}
	e.EvaluatePoint(t0, reading(0, 19.7), profile)
	if a, _ := e.Get(o2); a.Active {
		t.Errorf("19.7 still active: %+v", a)
	}
}

func TestCowardAndTrajectory(t *testing.T) {
	e := New()
	in := reading(0, 20.9)
	in.Zone = calc.ZoneFuelRich
	in.Trajectory = &calc.TrajectoryResult{Valid: true, EntersExplosive: true, ETA: 3 * time.Hour, CH4PerHour: -1, O2PerHour: 0.8}
	ts := e.EvaluatePoint(t0, in, profile)
	if !eq(kinds(ts), []string{"raise:point:P01:coward", "raise:point:P01:trajectory"}) {
		t.Fatalf("%v", kinds(ts))
	}
	if a, _ := e.Get(PointID("P01", "trajectory")); !strings.Contains(a.Message, "about 3.0 h") {
		t.Errorf("trajectory message %q", a.Message)
	}
	in.Zone = calc.ZoneExplosive
	in.Trajectory = &calc.TrajectoryResult{Valid: true}
	ts = e.EvaluatePoint(t0.Add(time.Minute), in, profile)
	if !eq(kinds(ts), []string{"escalate:point:P01:coward", "clear:point:P01:trajectory"}) {
		t.Errorf("into explosive: %v", kinds(ts))
	}
	// Unknown zone leaves the zone alarm alone.
	in.Zone = calc.ZoneUnknown
	if ts = e.EvaluatePoint(t0.Add(2*time.Minute), in, profile); len(ts) != 0 {
		t.Errorf("unknown zone acted: %v", kinds(ts))
	}
}

func TestConditionsShelveSuppress(t *testing.T) {
	e := New()
	comms := Record{ID: "sys:comms", Kind: KindComms, Severity: Alarm, Message: "PLC comms lost"}
	tube := Record{ID: "point:P07:tube", Kind: KindTube, Severity: Warning, Point: "P07", Message: "tube P07 Blocked"}
	all := []string{KindComms, KindTube}

	ts := e.SyncConditions(t0, all, []Record{tube}, nil)
	if !eq(kinds(ts), []string{"raise:point:P07:tube"}) {
		t.Fatalf("%v", kinds(ts))
	}
	// Comms lost: only comms kinds synced, tube alarm frozen as it was.
	ts = e.SyncConditions(t0, []string{KindComms}, []Record{comms}, nil)
	if !eq(kinds(ts), []string{"raise:sys:comms"}) {
		t.Fatalf("comms down: %v", kinds(ts))
	}
	// Back: tube fault has been reset meanwhile, comms clears.
	ts = e.SyncConditions(t0.Add(time.Minute), all, nil, nil)
	if !eq(kinds(ts), []string{"clear:point:P07:tube", "clear:sys:comms"}) {
		t.Errorf("restore: %v", kinds(ts))
	}

	// Shelving: hides annunciation until it expires.
	e.SyncConditions(t0, all, []Record{tube}, nil)
	if _, err := e.Shelve(t0, tube.ID, "op", 30*time.Second, "nuisance"); !errors.Is(err, ErrShelveTime) {
		t.Errorf("30 s shelve: %v", err)
	}
	e.Shelve(t0, tube.ID, "op", time.Hour, "known blockage")
	if a, _ := e.Get(tube.ID); !a.Shelved(t0.Add(59*time.Minute)) || a.ShelveReason != "known blockage" {
		t.Errorf("shelved: %+v", a)
	}
	if ts = e.Tick(t0.Add(30 * time.Minute)); len(ts) != 0 {
		t.Errorf("tick before expiry: %v", kinds(ts))
	}
	if ts = e.Tick(t0.Add(time.Hour)); !eq(kinds(ts), []string{"unshelve:" + tube.ID}) {
		t.Errorf("expiry: %v", kinds(ts))
	}

	// Suppression: a suppressed alarm that clears needs no ack.
	ts = e.Suppress(t0, func(r Record) string {
		if r.Kind == KindTube {
			return "bank A tripped"
		}
		return ""
	})
	if !eq(kinds(ts), []string{"suppress:" + tube.ID}) {
		t.Fatalf("suppress: %v", kinds(ts))
	}
	ts = e.SyncConditions(t0, all, nil, nil)
	if !eq(kinds(ts), []string{"clear:" + tube.ID, "normal:" + tube.ID}) {
		t.Errorf("suppressed clear: %v", kinds(ts))
	}
}

func TestListOrder(t *testing.T) {
	e := New()
	e.SyncConditions(t0, []string{KindTube}, []Record{
		{ID: "a", Kind: KindTube, Severity: Warning},
		{ID: "b", Kind: KindTube, Severity: Alarm},
		{ID: "c", Kind: KindTube, Severity: Alarm},
	}, nil)
	e.Ack(t0, "c", "op")
	var ids []string
	for _, r := range e.List() {
		ids = append(ids, r.ID)
	}
	if !eq(ids, []string{"b", "a", "c"}) {
		t.Errorf("order %v: unacked first, then severity", ids)
	}
}

func TestSuppressedAtRaise(t *testing.T) {
	e := New()
	stale := Record{ID: "point:P01:stale", Kind: KindStale, Severity: Warning, Bank: "A", Point: "P01"}
	why := func(Record) string { return "bank A: room trip" }
	ts := e.SyncConditions(t0, []string{KindStale}, []Record{stale}, why)
	if len(ts) != 1 || ts[0].Kind != TRaise || ts[0].Alarm.Suppressed != "bank A: room trip" {
		t.Fatalf("raise under suppression: %+v", ts)
	}
	ts = e.SyncConditions(t0, []string{KindStale}, nil, why)
	if !eq(kinds(ts), []string{"clear:" + stale.ID, "normal:" + stale.ID}) {
		t.Errorf("suppressed alarm clearing: %v", kinds(ts))
	}
}

// Last-resort alarms (PLAN.md §19): critical, raised at the PLC's trip time
// even when first seen later, back-filled as cleared-unacknowledged when
// they tripped and cleared unseen, and never shelved.
func TestLastResortAlarms(t *testing.T) {
	e := New()
	now := t0.Add(2 * time.Hour)
	trip := t0.Add(80 * time.Minute)
	spec := Record{ID: "point:P31:last-resort", Kind: KindLastResort, Severity: Critical, Point: "P31", Message: "LAST RESORT P31",
		RaisedAt: trip, Note: "recorded from the PLC's state"}
	ts := e.SyncConditions(now, []string{KindLastResort}, []Record{spec}, nil)
	if len(ts) != 1 || ts[0].Kind != TRaise || !ts[0].Time.Equal(trip) || !ts[0].Alarm.RaisedAt.Equal(trip) || ts[0].Note == "" {
		t.Fatalf("raise %+v", ts)
	}
	if _, err := e.Shelve(now, spec.ID, "op", time.Hour, "noisy"); err != ErrNoShelve {
		t.Errorf("shelve: %v", err)
	}
	if Rank(Critical) <= Rank(Alarm) {
		t.Error("critical doesn't outrank alarm")
	}
	// Already raised: a back-fill does nothing.
	if ts := e.Backfill(spec, trip, nil); len(ts) != 0 {
		t.Errorf("backfill over a live alarm: %+v", ts)
	}

	// Tripped and cleared while unseen: raised then cleared at the PLC's
	// times, and kept until acknowledged.
	e2 := New()
	cleared := t0.Add(95 * time.Minute)
	ts = e2.Backfill(Record{ID: "point:P02:last-resort", Kind: KindLastResort, Severity: Critical, Point: "P02", Condition: true}, trip, &cleared)
	if len(ts) != 2 || ts[0].Kind != TRaise || !ts[0].Time.Equal(trip) || ts[1].Kind != TClear || !ts[1].Time.Equal(cleared) {
		t.Fatalf("backfill transitions %+v", ts)
	}
	if a, ok := e2.Get("point:P02:last-resort"); !ok || a.Active || a.Acked {
		t.Errorf("after backfill: %+v (listed %v), want cleared-unacknowledged", a, ok)
	}
}
