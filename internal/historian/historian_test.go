package historian

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func f32(v float32) *float32 { return &v }

// stores returns the in-memory store and, if TBS_TEST_DATABASE_URL is set,
// a Postgres store in a throwaway schema.
func stores(t *testing.T) map[string]Store {
	t.Helper()
	out := map[string]Store{"memory": NewMemory()}
	dsn := os.Getenv("TBS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Log("TBS_TEST_DATABASE_URL not set: skipping Postgres (run scripts/db-setup.sh)")
		return out
	}
	ctx := context.Background()
	schema := fmt.Sprintf("test_%d", rand.Uint32())
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		conn.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		conn.Close(context.Background())
	})
	pg, err := OpenPostgres(ctx, dsn, schema+",public")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	// Migrating twice is a no-op.
	if err := Migrate(ctx, pg.pool); err != nil {
		t.Fatal(err)
	}
	out["postgres"] = pg
	return out
}

func TestReadingsRoundTrip(t *testing.T) {
	for name, s := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			var rs []Reading
			for i := range 3 {
				for slot := 1; slot <= 2; slot++ {
					r := Reading{
						Time: t0.Add(time.Duration(i) * time.Minute), PointID: fmt.Sprintf("P0%d", i%2+1), PointNumber: i%2 + 1,
						BankID: "A", AnalyserID: fmt.Sprintf("A-%d", slot), Slot: slot, AnalyserOK: slot == 2, Valid: true,
						COPpm: f32(float32(i)), O2Pct: f32(20.9), ResultSeq: int32(i + 1), ConfigVersion: 1,
					}
					if slot == 1 {
						r.COPpm, r.O2Pct = nil, nil // analyser not usable
					}
					rs = append(rs, r)
				}
			}
			if err := s.InsertReadings(ctx, rs); err != nil {
				t.Fatal(err)
			}
			got, err := s.Readings(ctx, ReadingQuery{PointID: "P01"})
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 4 || !got[0].Time.Equal(t0.Add(2*time.Minute)) {
				t.Fatalf("got %d readings, newest %v; want 4, newest at +2m", len(got), got[0].Time)
			}
			for _, r := range got {
				if r.Slot == 1 && (r.COPpm != nil || r.AnalyserOK) {
					t.Errorf("slot 1 should be unusable with NULL values: %+v", r)
				}
				if r.Slot == 2 && (r.COPpm == nil || r.O2Pct == nil || *r.O2Pct != 20.9) {
					t.Errorf("slot 2 values lost: %+v", r)
				}
			}
			got, _ = s.Readings(ctx, ReadingQuery{From: t0.Add(time.Minute), To: t0.Add(2 * time.Minute)})
			if len(got) != 2 || got[0].PointID != "P02" {
				t.Errorf("time-filtered: %+v", got)
			}
			if got, _ := s.Readings(ctx, ReadingQuery{Limit: 1}); len(got) != 1 {
				t.Errorf("limit 1 gave %d", len(got))
			}
		})
	}
}

func TestEventsCommandsTubes(t *testing.T) {
	for name, s := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			es := []Event{
				{Time: t0, Source: SourcePLC, Kind: "state", Severity: SeverityInfo, BankID: "A", Message: "state Sampling"},
				{Time: t0.Add(time.Second), Source: SourceApp, Kind: "comms", Severity: SeverityWarning, Message: "PLC comms lost",
					Data: map[string]any{"after_s": 5.0}},
			}
			if err := s.InsertEvents(ctx, es); err != nil {
				t.Fatal(err)
			}
			got, err := s.Events(ctx, EventQuery{})
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 2 || got[0].Kind != "comms" || got[0].Data["after_s"] != 5.0 || got[1].BankID != "A" {
				t.Errorf("events %+v", got)
			}
			if got, _ := s.Events(ctx, EventQuery{Kind: "state"}); len(got) != 1 {
				t.Errorf("kind filter gave %d", len(got))
			}

			c := &Command{SentAt: t0, Seq: 7, Code: "WriteParams", Purpose: "config-push"}
			if err := s.InsertCommand(ctx, c); err != nil || c.ID == 0 {
				t.Fatalf("insert command: id %d err %v", c.ID, err)
			}
			ack := t0.Add(time.Second)
			c.Result, c.AckedAt = "OK", &ack
			if err := s.UpdateCommand(ctx, c); err != nil {
				t.Fatal(err)
			}

			ts := []TubeSample{{Time: t0, PointID: "P01", PurgeFlowLpm: 2, PurgeVacuumKPa: 40}, {Time: t0, PointID: "P02", TubeFault: true, TubeFaultCode: 1}}
			if err := s.InsertTubeSamples(ctx, ts); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPointValues(t *testing.T) {
	for name, s := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			age := float32(600)
			var vs []PointValue
			for i := range 4 {
				vs = append(vs, PointValue{
					Time: t0.Add(time.Duration(i) * time.Minute), PointID: fmt.Sprintf("P0%d", i%2+1), BankID: "A", Valid: true,
					Gases: map[string]GasValue{
						GasCH4: {Value: float32(i), Analyser: "A-LO", Source: "low"},
						GasO2:  {Value: 20, Analyser: "A-HI", Source: "high", Degraded: true},
					},
					CowardZone: "fuel-lean", GasAgeS: &age, ResultSeq: int32(i),
				})
			}
			vs = append(vs, PointValue{Time: t0.Add(time.Hour), PointID: "P03", BankID: "A", CowardZone: "unknown"})
			if err := s.InsertPointValues(ctx, vs); err != nil {
				t.Fatal(err)
			}
			got, err := s.PointValues(ctx, PointValueQuery{PointID: "P02"})
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 2 || got[0].ResultSeq != 3 || got[0].Gases[GasCH4].Value != 3 || !got[0].Gases[GasO2].Degraded ||
				*got[0].GasAgeS != 600 {
				t.Errorf("P02 values %+v", got)
			}
			latest, err := s.LatestPointValues(ctx)
			if err != nil {
				t.Fatal(err)
			}
			byID := map[string]PointValue{}
			for _, v := range latest {
				byID[v.PointID] = v
			}
			if len(latest) != 3 || byID["P01"].ResultSeq != 2 || byID["P02"].ResultSeq != 3 || len(byID["P03"].Gases) != 0 {
				t.Errorf("latest %+v", latest)
			}
		})
	}
}

func TestAlarmStorageAndStatus(t *testing.T) {
	for name, s := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			rec := json.RawMessage(`{"id":"point:P05:co_ppm","severity":"alarm"}`)
			es := []AlarmLogEntry{
				{Time: t0, AlarmID: "point:P05:co_ppm", Transition: "raise", Kind: "level", Severity: "warning", PointID: "P05", BankID: "A", Message: "m1", Record: rec},
				{Time: t0.Add(time.Minute), AlarmID: "point:P05:co_ppm", Transition: "ack", Kind: "level", Severity: "warning", Message: "m1", User: "op", Record: rec},
				{Time: t0.Add(2 * time.Minute), AlarmID: "sys:comms", Transition: "raise", Kind: "comms", Severity: "alarm", Message: "m2", Record: rec},
			}
			if err := s.InsertAlarmLog(ctx, es); err != nil {
				t.Fatal(err)
			}
			got, err := s.AlarmLog(ctx, AlarmLogQuery{AlarmID: "point:P05:co_ppm"})
			if err != nil || len(got) != 2 || got[0].Transition != "ack" || got[0].User != "op" || got[1].PointID != "P05" {
				t.Fatalf("alarm log %+v %v", got, err)
			}

			s.SaveAlarm(ctx, "a", rec, t0)
			s.SaveAlarm(ctx, "b", rec, t0)
			s.SaveAlarm(ctx, "a", json.RawMessage(`{"id":"a2"}`), t0)
			s.DeleteAlarm(ctx, "b")
			cur, err := s.LoadAlarms(ctx)
			if err != nil || len(cur) != 1 || !strings.Contains(string(cur[0]), "a2") {
				t.Fatalf("current %s %v", cur, err)
			}

			if err := s.TouchStatus(ctx, t0); err != nil {
				t.Fatal(err)
			}
			s.SetShutdown(ctx, "UPS low battery", t0.Add(time.Second))
			st, _ := s.LoadStatus(ctx)
			if !st.LastSeen.Equal(t0) || st.ShutdownReason != "UPS low battery" || !st.ShutdownAt.Equal(t0.Add(time.Second)) {
				t.Errorf("status %+v", st)
			}
			s.SetShutdown(ctx, "", time.Time{})
			if st, _ = s.LoadStatus(ctx); st.ShutdownReason != "" || !st.ShutdownAt.IsZero() {
				t.Errorf("cleared status %+v", st)
			}
		})
	}
}
