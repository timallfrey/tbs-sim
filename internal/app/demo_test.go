package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/timallfrey/tbs-sim/internal/cfgpkg"
	"github.com/timallfrey/tbs-sim/internal/design"
	"github.com/timallfrey/tbs-sim/internal/eng"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/live"
	"github.com/timallfrey/tbs-sim/internal/pid"
	"github.com/timallfrey/tbs-sim/internal/plcclient"
	"github.com/timallfrey/tbs-sim/internal/sim"
	"github.com/timallfrey/tbs-sim/internal/sim/scenario"
	"github.com/timallfrey/tbs-sim/internal/sim/tagserver"
)

// The M5.5 demo story (PLAN.md §16.3), end to end with no code changes:
//
//  1. spec a 2×20 system and export a signed package (Engineering Tool);
//  2. the site server installs it and follows the bench sim running the
//     goaf heating scenario;
//  3. re-spec the same site as 4×10 and export a new package;
//  4. import it on the server, review the diff, approve, activate;
//  5. the sim PLC takes the new parameters, the bench re-plumbs, and the
//     app follows: four banks, P31 now on bank D, read by analyser D-1.
func TestDemoStory(t *testing.T) {
	if testing.Short() {
		t.Skip("end to end")
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	trust := cfgpkg.Trust{cfgpkg.KeyID(pub): pub}
	d, err := design.Get(design.Ref{Name: "TBS-STD", Revision: 1})
	if err != nil {
		t.Fatal(err)
	}

	// 1. The Engineering Tool: the bench-mine spec (2×20), exported.
	raw, err := os.ReadFile(filepath.Join("..", "..", "specs", "bench-mine.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	spec, err := eng.ParseSpec(raw)
	if err != nil {
		t.Fatal(err)
	}
	export := func(s *eng.Spec, note string) []byte {
		t.Helper()
		o, err := eng.Build(s, d, "test", "eng", note, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		b, err := o.Export(key)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	first := export(spec, "first install")

	// 2. The site server installs it; the bench runs the heating.
	store := historian.NewMemory()
	cfg, act, err := LoadActive(ctx, store, trust, first, quiet, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	sc, err := scenario.Load(filepath.Join("..", "..", "scenarios", "goaf-heating.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := sim.New(sim.Options{Config: cfg, Scenario: sc, Start: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	s.PLC().UseWallClockWatchdog(time.Now)
	ts := tagserver.New(s.PLC(), quiet)
	srv := httptest.NewServer(ts)
	t.Cleanup(srv.Close)
	t.Cleanup(ts.Close)
	go s.Run(ctx, 600, 24*time.Hour)
	a, err := New(Options{
		Config: cfg, Active: act, Trust: trust, Store: store, Hub: live.NewHub(), Log: quiet, AutoPush: true,
		PLC:           plcclient.NewSim("ws"+strings.TrimPrefix(srv.URL, "http"), quiet),
		PLCStaleAfter: 500 * time.Millisecond, StatePeriod: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	go a.Run(ctx)
	b := &bench{t: t, store: store, app: a}
	b.waitFor("in sync on the 2×20 package", 5*time.Second, func() bool {
		st := a.State()
		return st.Config.InSync && st.PLC.AppHeartbeatOK && st.Config.Package != nil && st.Config.Package.Design == "TBS-STD rev 1"
	})
	b.waitFor("P31 read on bank B", 15*time.Second, func() bool { return strings.HasPrefix(analyserOf(store, "P31"), "B-") })

	// 3. Re-spec the same site as 4×10: only the banks change.
	spec.Version = 2
	spec.Banks = []eng.SpecBank{
		{ID: "A", Cabinet: "CAB1", Points: 10, Analysers: 2, GCTap: true},
		{ID: "B", Cabinet: "CAB1", Points: 10, Analysers: 2},
		{ID: "C", Cabinet: "CAB2", Points: 10, Analysers: 1},
		{ID: "D", Cabinet: "CAB2", Points: 10, Analysers: 1},
	}
	second := export(spec, "re-spec as 4×10")

	// 4. Import, review, approve, activate.
	eng7 := &historian.User{ID: 7, Username: "eng"}
	rec, err := a.ImportPackage(ctx, eng7, second)
	if err != nil {
		t.Fatal(err)
	}
	detail, err := a.PackageDetail(ctx, rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	var saw []string
	for _, c := range detail.Changes {
		if c.Item == "Arrangement" || c.Item == "P31 bank and port" {
			saw = append(saw, c.From+" → "+c.To)
		}
	}
	if len(saw) != 2 || saw[0] != "2×20 → 4×10" || saw[1] != "bank B port 11 (point 31) → bank D port 1 (point 31)" {
		t.Errorf("diff headline: %v", saw)
	}
	if err := a.ApprovePackage(ctx, eng7, rec.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.ActivatePackage(ctx, eng7, rec.ID); err != nil {
		t.Fatal(err)
	}

	// 5. The PLC, the bench and the app follow.
	tg := s.PLC().Snapshot()
	if !tg.Bank[3].Enabled || tg.Point[30].Bank != 4 || !tg.Analyser[6].Enabled || tg.Analyser[7].Enabled {
		t.Errorf("PLC: bank 4 %v, P31 bank %d, analysers D-1 %v D-slot2 %v", tg.Bank[3].Enabled, tg.Point[30].Bank, tg.Analyser[6].Enabled, tg.Analyser[7].Enabled)
	}
	st := a.State()
	if len(st.Banks) != 4 || st.Config.Package.Version != 2 || !st.Config.InSync {
		t.Fatalf("app: %d banks, %+v", len(st.Banks), st.Config)
	}
	sheets, err := pid.Sheets(a.Config())
	if err != nil || len(sheets) != 5 {
		t.Errorf("P&ID: %d sheets, %v", len(sheets), err)
	}
	b.waitFor("P31 read by D-1 after the restart purge", 30*time.Second, func() bool { return analyserOf(store, "P31") == "D-1" })
}

// analyserOf is the analyser behind a point's newest reading row (a
// two-analyser bank stores a row per analyser).
func analyserOf(store *historian.Memory, point string) string {
	rs, _ := store.Readings(context.Background(), historian.ReadingQuery{PointID: point, Limit: 1})
	if len(rs) == 0 {
		return ""
	}
	return rs[0].AnalyserID
}
