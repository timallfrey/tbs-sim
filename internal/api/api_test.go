package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/timallfrey/tbs-sim/internal/app"
	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/live"
	"github.com/timallfrey/tbs-sim/internal/plcclient"
	"github.com/timallfrey/tbs-sim/internal/sim"
	"github.com/timallfrey/tbs-sim/internal/sim/tagserver"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// setup runs sim → tag server → app → API and returns the API's base URL.
func setup(t *testing.T) (string, *app.Service) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	cfg, err := config.Load(filepath.Join("..", "..", "configs", "2x20.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := sim.New(sim.Options{Config: cfg, Start: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	s.PLC().UseWallClockWatchdog(time.Now)
	ts := tagserver.New(s.PLC(), quiet)
	tsrv := httptest.NewServer(ts)
	t.Cleanup(tsrv.Close)
	t.Cleanup(ts.Close)
	go s.Run(ctx, 600, 0)

	hub := live.NewHub()
	a, err := app.New(app.Options{
		Config: cfg, PLC: plcclient.NewSim("ws"+strings.TrimPrefix(tsrv.URL, "http"), quiet),
		Store: historian.NewMemory(), Hub: hub, Log: quiet, AutoPush: true, StatePeriod: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	go a.Run(ctx)
	api := httptest.NewServer(New(a, hub, quiet).Handler())
	t.Cleanup(api.Close)

	for end := time.Now().Add(5 * time.Second); !a.State().PLC.CommsOK; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("app never got comms")
		}
	}
	return api.URL, a
}

func get(t *testing.T, url string, v any) int {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if v != nil {
		if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
			t.Fatalf("%s: %v", url, err)
		}
	}
	return resp.StatusCode
}

func TestREST(t *testing.T) {
	base, _ := setup(t)

	var health map[string]any
	if get(t, base+"/api/health", &health); health["status"] != "ok" || health["plc_comms_ok"] != true {
		t.Errorf("health %v", health)
	}
	var st app.State
	if get(t, base+"/api/state", &st); len(st.Banks) != 2 || st.Points[0].ID != "P01" || st.Points[0].Name != "Main Intake" {
		t.Errorf("state banks %d, first point %+v", len(st.Banks), st.Points[0])
	}
	var cfg map[string]any
	if get(t, base+"/api/config", &cfg); cfg["version"] != 1.0 {
		t.Errorf("config version %v", cfg["version"])
	}
	site := cfg["site"].(map[string]any)
	if pts := site["points"].([]any); len(pts) != 40 || pts[0].(map[string]any)["manifold_port"] != 1.0 {
		t.Errorf("config JSON should use the YAML field names: %v", pts[0])
	}

	// Readings for one point, once some exist.
	var rs []historian.Reading
	for end := time.Now().Add(5 * time.Second); len(rs) == 0 && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		get(t, base+"/api/readings?point=P01", &rs)
	}
	if len(rs) == 0 || rs[0].PointID != "P01" {
		t.Errorf("readings for P01: %+v", rs)
	}
	var es []historian.Event
	if get(t, base+"/api/events?kind=comms&limit=5", &es); len(es) == 0 || es[0].Kind != "comms" {
		t.Errorf("events: %+v", es)
	}

	for _, bad := range []struct {
		path string
		code int
	}{
		{"/api/readings?point=P99", http.StatusNotFound},
		{"/api/readings?from=yesterday", http.StatusBadRequest},
		{"/api/events?limit=-1", http.StatusBadRequest},
		{"/api/nope", http.StatusNotFound},
	} {
		var e map[string]any
		if code := get(t, base+bad.path, nil); code != bad.code {
			t.Errorf("%s: status %d, want %d (%v)", bad.path, code, bad.code, e)
		}
	}

	var vs []historian.PointValue
	for end := time.Now().Add(5 * time.Second); len(vs) == 0 && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		get(t, base+"/api/values?point=P05", &vs)
	}
	if len(vs) == 0 || vs[0].PointID != "P05" || vs[0].Gases[historian.GasCH4].Analyser == "" {
		t.Errorf("values for P05: %+v", vs)
	}
	var cw struct {
		Triangle []struct {
			CH4 float64 `json:"ch4_pct"`
			O2  float64 `json:"o2_pct"`
		} `json:"triangle"`
	}
	if get(t, base+"/api/coward", &cw); len(cw.Triangle) != 3 || cw.Triangle[0].CH4 != 5 {
		t.Errorf("coward %+v", cw)
	}

	resp, err := http.Post(base+"/api/config/push", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("config push status %d", resp.StatusCode)
	}
}

func TestLiveFeed(t *testing.T) {
	base, _ := setup(t)
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(base, "http")+"/ws/live", http.Header{"Origin": {"http://localhost:5173"}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))

	var types []string
	seen := map[string]bool{}
	for !(seen[live.TypeReading] && seen[live.TypeState]) || len(types) < 3 {
		var m struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		}
		if err := conn.ReadJSON(&m); err != nil {
			t.Fatalf("after %v: %v", types, err)
		}
		types = append(types, m.Type)
		seen[m.Type] = true
		if m.Type == live.TypeReading {
			var r app.ReadingMsg
			json.Unmarshal(m.Data, &r)
			if r.Point == "" || len(r.Analysers) != 2 || !r.Valid {
				t.Errorf("reading message %s", m.Data)
			}
		}
	}
	if types[0] != live.TypeHello || types[1] != live.TypeState {
		t.Errorf("feed starts %v, want hello then state", types[:2])
	}

	// Cross-origin pages that aren't local are refused.
	_, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(base, "http")+"/ws/live", http.Header{"Origin": {"http://evil.example"}})
	if err == nil || resp.StatusCode != http.StatusForbidden {
		t.Errorf("foreign origin: err %v", err)
	}
}

func TestHubCutsOffSlowSubscribers(t *testing.T) {
	h := live.NewHub()
	slow := h.Subscribe(2)
	for i := range 5 {
		h.Publish(live.Message{Type: "x", Data: i})
	}
	n := 0
	for range slow.C {
		n++
	}
	if n != 2 || h.Subscribers() != 0 {
		t.Errorf("slow subscriber got %d then stayed subscribed: %d", n, h.Subscribers())
	}
}
