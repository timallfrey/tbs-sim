package historian

import (
	"context"
	"encoding/json"
	"errors"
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

func TestUsersSessionsAudit(t *testing.T) {
	for name, s := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			if n, _ := s.CountUsers(ctx); n != 0 {
				t.Fatalf("%d users at start", n)
			}
			u := &User{Username: "tim", DisplayName: "Tim", PasswordHash: "x", Roles: []string{"operator", "technician"}}
			if err := s.CreateUser(ctx, u); err != nil || u.ID == 0 {
				t.Fatalf("create: %v id %d", err, u.ID)
			}
			if err := s.CreateUser(ctx, &User{Username: "tim", DisplayName: "dup", PasswordHash: "y"}); !errors.Is(err, ErrUserExists) {
				t.Errorf("duplicate: %v", err)
			}
			got, err := s.UserByName(ctx, "tim")
			if err != nil || got.ID != u.ID || len(got.Roles) != 2 || got.Roles[1] != "technician" {
				t.Fatalf("by name %+v %v", got, err)
			}
			if _, err := s.UserByName(ctx, "nobody"); !errors.Is(err, ErrNotFound) {
				t.Errorf("missing user: %v", err)
			}

			s.CreateSession(ctx, "h1", u.ID, t0.Add(time.Hour))
			if su, err := s.SessionUser(ctx, "h1", t0); err != nil || su.Username != "tim" {
				t.Errorf("session %+v %v", su, err)
			}
			if _, err := s.SessionUser(ctx, "h1", t0.Add(2*time.Hour)); !errors.Is(err, ErrNotFound) {
				t.Errorf("expired session: %v", err)
			}
			s.DeleteSession(ctx, "h1")
			if _, err := s.SessionUser(ctx, "h1", t0); !errors.Is(err, ErrNotFound) {
				t.Errorf("deleted session: %v", err)
			}

			// Extending a session moves its expiry (inactivity timeout).
			s.CreateSession(ctx, "h3", u.ID, t0.Add(time.Minute))
			s.ExtendSession(ctx, "h3", t0.Add(time.Hour))
			if _, err := s.SessionUser(ctx, "h3", t0.Add(30*time.Minute)); err != nil {
				t.Errorf("extended session: %v", err)
			}

			// A PIN reset ends the user's sessions and can require a change.
			s.CreateSession(ctx, "h2", u.ID, t0.Add(time.Hour))
			if err := s.SetPIN(ctx, u.ID, "new-hash", true); err != nil {
				t.Fatal(err)
			}
			if got, _ := s.UserByID(ctx, u.ID); got.PasswordHash != "new-hash" || !got.MustChangePIN {
				t.Errorf("after SetPIN: %+v", got)
			}
			if _, err := s.SessionUser(ctx, "h2", t0); !errors.Is(err, ErrNotFound) {
				t.Errorf("session survived a PIN change: %v", err)
			}
			if err := s.SetPIN(ctx, 9999, "x", false); !errors.Is(err, ErrNotFound) {
				t.Errorf("unknown user: %v", err)
			}

			// Roles change and disabling ends sessions.
			s.CreateSession(ctx, "h4", u.ID, t0.Add(time.Hour))
			if err := s.UpdateUser(ctx, &User{ID: u.ID, DisplayName: "Tim A", Roles: []string{"site_admin"}, Disabled: true}); err != nil {
				t.Fatal(err)
			}
			if us, _ := s.ListUsers(ctx); len(us) != 1 || us[0].DisplayName != "Tim A" || us[0].Roles[0] != "site_admin" || !us[0].Disabled {
				t.Errorf("list after update %+v", us)
			}
			if _, err := s.SessionUser(ctx, "h4", t0); !errors.Is(err, ErrNotFound) {
				t.Errorf("disabled user's session: %v", err)
			}

			// Stations.
			st := &Station{Name: "Control room 1", TokenHash: "th", ApprovedBy: "tim", ApprovedAt: t0}
			if err := s.CreateStation(ctx, st); err != nil || st.ID == 0 {
				t.Fatal(err)
			}
			if got, err := s.StationByToken(ctx, "th"); err != nil || got.Name != "Control room 1" {
				t.Errorf("station %+v %v", got, err)
			}
			if err := s.RevokeStation(ctx, st.ID, t0.Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			if _, err := s.StationByToken(ctx, "th"); !errors.Is(err, ErrNotFound) {
				t.Errorf("revoked station still approved: %v", err)
			}
			if sts, _ := s.ListStations(ctx); len(sts) != 1 || sts[0].RevokedAt == nil {
				t.Errorf("stations %+v", sts)
			}

			e := &AuditEntry{Time: t0, UserID: u.ID, Username: "tim", Action: "SetDevice", Target: "A-ZERO", FromState: "closed", ToState: "open",
				Result: "refused: interlock", Reason: "zero check", Detail: map[string]any{"seq": 4.0}}
			if err := s.InsertAudit(ctx, e); err != nil || e.ID == 0 {
				t.Fatal(err)
			}
			as, err := s.Audit(ctx, 10)
			if err != nil || len(as) != 1 || as[0].Target != "A-ZERO" || as[0].Detail["seq"] != 4.0 || as[0].Reason != "zero check" {
				t.Errorf("audit %+v %v", as, err)
			}

			c := &Calibration{Time: t0, BankID: "A", Gas: "span_ch4", Expected: map[string]float64{"ch4_pct": 4},
				Measured: map[string]map[string]float64{"A-HI": {"ch4_pct": 3.97}}, Result: "accepted", UserName: "tim"}
			if err := s.InsertCalibration(ctx, c); err != nil {
				t.Fatal(err)
			}
			cs, err := s.Calibrations(ctx, "A", 10)
			if err != nil || len(cs) != 1 || cs[0].Measured["A-HI"]["ch4_pct"] != 3.97 {
				t.Errorf("calibrations %+v %v", cs, err)
			}
			if cs, _ := s.Calibrations(ctx, "B", 10); len(cs) != 0 {
				t.Error("bank filter")
			}
		})
	}
}

func TestConfigPackages(t *testing.T) {
	for name, s := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			if _, err := s.ActivePackage(ctx); !errors.Is(err, ErrNotFound) {
				t.Fatalf("no active package yet: %v", err)
			}
			add := func(hash string, v int) *ConfigPackage {
				p := &ConfigPackage{Hash: hash, SiteID: "bench-mine", ConfigVersion: v, Design: "TBS-STD rev 1", ProgramVersion: 2,
					ParamsChecksum: "be00f556", KeyID: "k1", State: PkgImported, ImportedBy: "eng", ImportedAt: t0,
					Manifest: json.RawMessage(`{"format":1}`), Data: []byte("zip-" + hash)}
				if err := s.AddPackage(ctx, p); err != nil {
					t.Fatal(err)
				}
				return p
			}
			a, b := add("h1", 1), add("h2", 2)
			if err := s.AddPackage(ctx, &ConfigPackage{Hash: "h1", State: PkgImported, Manifest: json.RawMessage(`{}`), ImportedAt: t0, Data: []byte("x")}); !errors.Is(err, ErrDuplicatePackage) {
				t.Errorf("duplicate import: %v", err)
			}
			if err := s.ApprovePackage(ctx, a.ID, "eng", t0.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			if err := s.ActivatePackage(ctx, a.ID, "eng", t0.Add(2*time.Minute)); err != nil {
				t.Fatal(err)
			}
			s.ApprovePackage(ctx, b.ID, "eng2", t0.Add(3*time.Minute))
			if err := s.ActivatePackage(ctx, b.ID, "eng2", t0.Add(4*time.Minute)); err != nil {
				t.Fatal(err)
			}
			act, err := s.ActivePackage(ctx)
			if err != nil || act.ID != b.ID || string(act.Data) != "zip-h2" || act.ActivatedBy != "eng2" || !act.ActivatedAt.Equal(t0.Add(4*time.Minute)) {
				t.Fatalf("active %+v %v", act, err)
			}
			list, _ := s.ListPackages(ctx)
			if len(list) != 2 || list[0].ID != b.ID || list[1].State != PkgSuperseded || list[1].ApprovedAt != nil || list[0].Data != nil {
				t.Errorf("list %+v", list)
			}
			if _, err := s.Package(ctx, 999); !errors.Is(err, ErrNotFound) {
				t.Errorf("missing package: %v", err)
			}
		})
	}
}

func TestOpSettings(t *testing.T) {
	for name, s := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			set := func(k, v string) {
				if err := s.SetOpSetting(ctx, OpSetting{Key: k, Value: json.RawMessage(v), SetBy: "tim", SetAt: t0, Reason: "test"}); err != nil {
					t.Fatal(err)
				}
			}
			set("point/P05/enabled", "false")
			set("point/P05/priority", "4")
			set("point/P05/priority", "2") // replaces
			ops, err := s.OpSettings(ctx)
			if err != nil || len(ops) != 2 {
				t.Fatalf("settings %+v %v", ops, err)
			}
			for _, o := range ops {
				if o.Key == "point/P05/priority" && string(o.Value) != "2" {
					t.Errorf("priority %s", o.Value)
				}
			}
			s.DeleteOpSetting(ctx, "point/P05/enabled")
			if ops, _ := s.OpSettings(ctx); len(ops) != 1 {
				t.Errorf("after delete %+v", ops)
			}
			r := &OpRequest{Key: "alarm/default/co_ppm/warning", Old: json.RawMessage("30"), New: json.RawMessage("25"), Reason: "heating watch",
				RequestedBy: "tim", RequestedAt: t0, State: ReqPending}
			if err := s.AddOpRequest(ctx, r); err != nil || r.ID == 0 {
				t.Fatal(err)
			}
			if err := s.DecideOpRequest(ctx, r.ID, ReqApplied, "jo", t0.Add(time.Minute), "ok"); err != nil {
				t.Fatal(err)
			}
			got, err := s.OpRequest(ctx, r.ID)
			if err != nil || got.State != ReqApplied || got.DecidedBy != "jo" || string(got.New) != "25" || !got.DecidedAt.Equal(t0.Add(time.Minute)) {
				t.Errorf("request %+v %v", got, err)
			}
			if rs, _ := s.OpRequests(ctx, 10); len(rs) != 1 {
				t.Errorf("requests %+v", rs)
			}
		})
	}
}

func TestSamples(t *testing.T) {
	for name, s := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			sm := &Sample{ID: "BS-260101-001", Kind: SampleBag, PointID: "P09", BankID: "A", State: SampleRouting, RequestedBy: "op", RequestedAt: t0}
			if err := s.AddSample(ctx, sm); err != nil {
				t.Fatal(err)
			}
			if err := s.AddSample(ctx, sm); !errors.Is(err, ErrSampleExists) {
				t.Errorf("duplicate: %v", err)
			}
			at := t0.Add(5 * time.Minute)
			sm.State, sm.FilledBy, sm.FilledAt, sm.AtFill = SampleFilled, "op", &at, json.RawMessage(`{"point_id":"P09"}`)
			if err := s.UpdateSample(ctx, sm); err != nil {
				t.Fatal(err)
			}
			got, err := s.Sample(ctx, sm.ID)
			if err != nil || got.State != SampleFilled || !got.FilledAt.Equal(at) || string(got.AtFill) == "" {
				t.Fatalf("sample %+v %v", got, err)
			}
			r := &LabResult{SampleID: sm.ID, Source: SourceLab, LabID: "LAB-77", AnalysedAt: t0.Add(time.Hour), Gases: map[string]float64{"h2_pct": 0.05, "co_ppm": 120},
				EnteredBy: "tech", EnteredAt: t0.Add(2 * time.Hour)}
			if err := s.AddLabResult(ctx, r); err != nil || r.ID == 0 {
				t.Fatal(err)
			}
			if err := s.AddLabResult(ctx, &LabResult{SampleID: "BS-NOPE", Source: SourceLab, AnalysedAt: t0, Gases: map[string]float64{}, EnteredAt: t0}); !errors.Is(err, ErrNotFound) {
				t.Errorf("result for an unknown sample: %v", err)
			}
			if rs, _ := s.LabResults(ctx, sm.ID); len(rs) != 1 || rs[0].Gases["h2_pct"] != 0.05 {
				t.Errorf("results %+v", rs)
			}
			if rs, _ := s.PointLabResults(ctx, "P09", 10); len(rs) != 1 || rs[0].LabID != "LAB-77" {
				t.Errorf("point results %+v", rs)
			}
			if ls, _ := s.SamplesList(ctx, "", "BS-260101-", 10); len(ls) != 1 {
				t.Errorf("list by prefix %+v", ls)
			}
		})
	}
}

// ClearHistory (bench) empties the history and keeps users, packages and
// the audit log.
func TestClearHistory(t *testing.T) {
	for name, s := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			if err := s.InsertEvents(ctx, []Event{{Time: t0, Source: "app", Kind: "k", Severity: "info", Message: "m"}}); err != nil {
				t.Fatal(err)
			}
			if err := s.InsertReadings(ctx, []Reading{{Time: t0, PointID: "P01", PointNumber: 1, BankID: "A", AnalyserID: "A-LO", Slot: 1}}); err != nil {
				t.Fatal(err)
			}
			u := &User{Username: "keeper", DisplayName: "K", PasswordHash: "x"}
			if err := s.CreateUser(ctx, u); err != nil {
				t.Fatal(err)
			}
			if err := s.InsertAudit(ctx, &AuditEntry{Time: t0, Username: "keeper", Action: "a"}); err != nil {
				t.Fatal(err)
			}
			if err := s.ClearHistory(ctx); err != nil {
				t.Fatal(err)
			}
			es, _ := s.Events(ctx, EventQuery{})
			rs, _ := s.Readings(ctx, ReadingQuery{})
			if len(es) != 0 || len(rs) != 0 {
				t.Errorf("after clear: %d events, %d readings", len(es), len(rs))
			}
			au, _ := s.Audit(ctx, 10)
			if _, err := s.UserByName(ctx, "keeper"); err != nil || len(au) != 1 {
				t.Errorf("user %v, audit %d: should be kept", err, len(au))
			}
		})
	}
}
