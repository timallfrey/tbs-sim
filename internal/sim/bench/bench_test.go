package bench

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/sim"
)

func newCtl(t *testing.T) (*Controller, *sim.Sim) {
	t.Helper()
	cfg, err := config.Load(filepath.Join("..", "..", "..", "configs", "2x20.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	var cur *sim.Sim
	c := New(ctx, Options{Config: cfg, ConfigPath: "configs/2x20.yaml", Scenarios: filepath.Join("..", "..", "..", "scenarios"), FakeApp: true,
		OnSim: func(s *sim.Sim) { cur = s }})
	return c, cur
}

func waitState(t *testing.T, c *Controller, want string) Status {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if st := c.Status(); st.State == want {
			return st
		}
	}
	t.Fatalf("state %q, want %q", c.Status().State, want)
	return Status{}
}

// A run goes to its end and pauses there; a new run replaces it, keeping
// the parameters the app pushed; pause, resume and speed work.
func TestBenchRuns(t *testing.T) {
	c, _ := newCtl(t)
	var cur *sim.Sim
	c.o.OnSim = func(s *sim.Sim) { cur = s }
	if _, err := c.Start(Request{Scenario: "no-such", Speed: 0}, nil); err == nil {
		t.Error("unknown scenario accepted")
	}
	if _, err := c.Start(Request{Speed: 900}, nil); err == nil {
		t.Error("speed 900 accepted")
	}
	st, err := c.Start(Request{Speed: 0, Duration: "20m"}, &sim.Options{})
	if err != nil || st.Run != 1 || st.Scenario != "" || st.DurationS != 1200 {
		t.Fatalf("first run %+v, %v", st, err)
	}
	st = waitState(t, c, "ended")
	if st.ElapsedS < 1199 || st.ElapsedS > 1201 {
		t.Errorf("ended at %v s, want 1200", st.ElapsedS)
	}

	// The app pushes a change (the flush time): the next run keeps it.
	first := cur
	prm := first.PLC().Snapshot().ParamActive
	prm.Bank[0].FlushS = 77
	first.PLC().WriteParamStage(prm)
	first.PLC().WriteCmd(contract.Cmd{Seq: 999, Code: int32(contract.CmdWriteParams)})
	c.Resume()
	time.Sleep(50 * time.Millisecond)
	if got := first.PLC().Snapshot().ParamActive.Bank[0].FlushS; got != 77 {
		t.Fatalf("push not taken: flush %d", got)
	}

	st, err = c.Start(Request{Scenario: "goaf-heating", Speed: 600}, nil)
	if err != nil || st.Run != 2 || st.Scenario != "goaf-heating" || st.DurationS != 12*3600 || st.State != "running" {
		t.Fatalf("second run %+v, %v", st, err)
	}
	if cur == first {
		t.Fatal("no new sim")
	}
	if got := cur.PLC().Snapshot().ParamActive.Bank[0].FlushS; got != 77 {
		t.Errorf("new run's PLC flush %d, want the pushed 77", got)
	}
	if got := c.Pause(); got.State != "paused" {
		t.Errorf("pause: %+v", got)
	}
	at := c.Status().ElapsedS
	time.Sleep(50 * time.Millisecond)
	if c.Status().ElapsedS != at {
		t.Error("clock moved while paused")
	}
	if got, err := c.SetSpeed(120); err != nil || got.Speed != 120 || got.State != "paused" {
		t.Errorf("speed while paused: %+v %v", got, err)
	}
	if got := c.Resume(); got.State != "running" {
		t.Errorf("resume: %+v", got)
	}
}

func TestBenchHandler(t *testing.T) {
	c, _ := newCtl(t)
	if _, err := c.Start(Request{Speed: 60}, &sim.Options{}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(c.Handler())
	t.Cleanup(srv.Close)
	resp, err := http.Get(srv.URL + "/bench")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Status    Status         `json:"status"`
		Scenarios []ScenarioInfo `json:"scenarios"`
	}
	json.NewDecoder(resp.Body).Decode(&got)
	resp.Body.Close()
	names := []string{}
	for _, s := range got.Scenarios {
		names = append(names, s.Name)
	}
	if got.Status.State != "running" || !strings.Contains(strings.Join(names, ","), "goaf-heating") || !strings.Contains(strings.Join(names, ","), "server-lost") {
		t.Errorf("GET /bench: %+v, scenarios %v", got.Status, names)
	}
	resp, err = http.Post(srv.URL+"/bench/run", "application/json", strings.NewReader(`{"scenario":"room-trip","speed":20,"keep_running":true}`))
	if err != nil {
		t.Fatal(err)
	}
	var st Status
	json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if resp.StatusCode != 200 || st.Scenario != "room-trip" || st.DurationS != 0 || !st.KeepRunning {
		t.Errorf("POST /bench/run: %d %+v", resp.StatusCode, st)
	}
	resp, _ = http.Post(srv.URL+"/bench/run", "application/json", strings.NewReader(`{"scenario":"../etc/passwd"}`))
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("path in scenario name: %d", resp.StatusCode)
	}
	resp.Body.Close()
}
