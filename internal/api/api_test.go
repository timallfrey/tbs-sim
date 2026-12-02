package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/timallfrey/tbs-sim/internal/app"
	"github.com/timallfrey/tbs-sim/internal/auth"
	"github.com/timallfrey/tbs-sim/internal/cfgpkg"
	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/live"
	"github.com/timallfrey/tbs-sim/internal/plcclient"
	"github.com/timallfrey/tbs-sim/internal/sim"
	"github.com/timallfrey/tbs-sim/internal/sim/tagserver"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// bench is sim → tag server → app → API.
type bench struct {
	base  string
	app   *app.Service
	sim   *sim.Sim
	store *historian.Memory
	key   ed25519.PrivateKey // trusted package signing key
}

// setup runs a bench (public view on) and returns the API's base URL.
func setup(t *testing.T) (string, *app.Service) {
	b := newBench(t, true)
	return b.base, b.app
}

func newBench(t *testing.T, publicView bool) *bench {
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
	store := historian.NewMemory()
	for _, u := range []struct{ name, roles string }{{"admin", "admin"}, {"op", "operate"}, {"viewer", "view"}, {"eng", "engineer"}} {
		h, _ := auth.HashPassword("password-" + u.name)
		rs, _ := auth.ParseRoles(u.roles)
		store.CreateUser(context.Background(), &historian.User{Username: u.name, DisplayName: strings.ToUpper(u.name[:1]) + u.name[1:], PasswordHash: h, Roles: rs})
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	a, err := app.New(app.Options{
		Config: cfg, Trust: cfgpkg.Trust{cfgpkg.KeyID(pub): pub}, PLC: plcclient.NewSim("ws"+strings.TrimPrefix(tsrv.URL, "http"), quiet),
		Store: store, Hub: hub, Log: quiet, AutoPush: true, StatePeriod: 50 * time.Millisecond, CmdTimeout: 500 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	go a.Run(ctx)
	api := httptest.NewServer(New(a, hub, quiet).WithPublicView(publicView).Handler())
	t.Cleanup(api.Close)

	for end := time.Now().Add(5 * time.Second); !a.State().PLC.CommsOK; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("app never got comms")
		}
	}
	return &bench{base: api.URL, app: a, sim: s, store: store, key: priv}
}

// client logs in as user (password "password-<user>") and returns a client
// carrying the session cookie.
func client(t *testing.T, base, user string) *http.Client {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	resp, err := c.Post(base+"/api/auth/login", "application/json", strings.NewReader(`{"username":"`+user+`","password":"password-`+user+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login %s: %d", user, resp.StatusCode)
	}
	return c
}

func post(t *testing.T, c *http.Client, url, body string, out any) int {
	t.Helper()
	resp, err := c.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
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
	var lay struct {
		Bank  string `json:"bank"`
		Nodes []struct {
			ID string `json:"id"`
		} `json:"nodes"`
	}
	if code := get(t, base+"/api/pid/bank-B", &lay); code != http.StatusOK || lay.Bank != "B" || len(lay.Nodes) < 60 {
		t.Errorf("P&ID bank B: %d bank %q, %d nodes", code, lay.Bank, len(lay.Nodes))
	}
	if code := get(t, base+"/api/pid/bank-Z", nil); code != http.StatusNotFound {
		t.Errorf("P&ID of an unknown bank: %d", code)
	}
	var idx struct {
		Sheets   []struct{ ID string } `json:"sheets"`
		Problems []any                 `json:"problems"`
	}
	if code := get(t, base+"/api/pid", &idx); code != http.StatusOK || len(idx.Sheets) != 3 || idx.Sheets[0].ID != "overview" || len(idx.Problems) != 0 {
		t.Errorf("P&ID index: %d %+v", code, idx)
	}
	var gases []struct {
		Name     string             `json:"name"`
		Expected map[string]float64 `json:"expected"`
	}
	if code := get(t, base+"/api/calgases/A", &gases); code != http.StatusOK || len(gases) != 6 || gases[1].Name != "span_co" || gases[1].Expected["co_ppm"] != 800 {
		t.Errorf("cal gases A: %d %+v", code, gases)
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

	if code := post(t, http.DefaultClient, base+"/api/config/push", "", nil); code != http.StatusUnauthorized {
		t.Errorf("anonymous config push: %d, want 401", code)
	}
	if code := post(t, client(t, base, "op"), base+"/api/config/push", "", nil); code != http.StatusForbidden {
		t.Errorf("operator config push: %d, want 403", code)
	}
	if code := post(t, client(t, base, "admin"), base+"/api/config/push", "", nil); code != http.StatusOK {
		t.Errorf("admin config push: %d", code)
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

func TestAuthAndRoles(t *testing.T) {
	b := newBench(t, false) // no public view
	if code := get(t, b.base+"/api/state", nil); code != http.StatusUnauthorized {
		t.Errorf("anonymous state without public view: %d", code)
	}
	var me struct {
		User *historian.User `json:"user"`
	}
	c := client(t, b.base, "viewer")
	resp, _ := c.Get(b.base + "/api/auth/me")
	json.NewDecoder(resp.Body).Decode(&me)
	resp.Body.Close()
	if me.User == nil || me.User.Username != "viewer" || me.User.PasswordHash != "" {
		t.Errorf("me: %+v", me.User)
	}
	if resp, _ := c.Get(b.base + "/api/state"); resp.StatusCode != http.StatusOK {
		t.Errorf("viewer state: %d", resp.StatusCode)
	}
	if code := post(t, c, b.base+"/api/commands", `{"code":"HoldPoint","bank":"A"}`, nil); code != http.StatusForbidden {
		t.Errorf("viewer command: %d, want 403", code)
	}
	if code := post(t, http.DefaultClient, b.base+"/api/auth/login", `{"username":"op","password":"nope-nope"}`, nil); code != http.StatusUnauthorized {
		t.Errorf("bad password: %d", code)
	}
	post(t, c, b.base+"/api/auth/logout", "", nil)
	if resp, _ := c.Get(b.base + "/api/state"); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("after logout: %d", resp.StatusCode)
	}
}

func TestOperatorCommandsAndAudit(t *testing.T) {
	b := newBench(t, true)
	op := client(t, b.base, "op")
	var res app.CommandResult
	cmd := func(body string) int {
		res = app.CommandResult{}
		return post(t, op, b.base+"/api/commands", body, &res)
	}

	if code := cmd(`{"code":"SetMode","bank":"A","mode":"maintenance"}`); code != http.StatusBadRequest {
		t.Errorf("takeover without a reason: %d", code)
	}
	if code := cmd(`{"code":"WriteParams","bank":"A"}`); code != http.StatusBadRequest {
		t.Errorf("WriteParams via commands: %d", code)
	}
	for end := time.Now().Add(5 * time.Second); !b.app.State().PLC.AppHeartbeatOK; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("PLC never saw the app heartbeat")
		}
	}
	if code := cmd(`{"code":"SetMode","bank":"A","mode":"maintenance","reason":"zero check"}`); code != http.StatusOK || !res.Accepted {
		t.Fatalf("takeover: %d %+v", code, res)
	}
	var st app.State
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if st = b.app.State(); st.Banks[0].Maint != nil && st.Banks[0].Maint.User == "Op" {
			break
		}
	}
	if m := st.Banks[0].Maint; m == nil || m.User != "Op" || st.Banks[0].Mode != "Maintenance" {
		t.Errorf("maintenance banner data %+v mode %s", m, st.Banks[0].Mode)
	}
	// The bank was sampling a point (its valve still open): opening zero gas is refused.
	if code := cmd(`{"code":"SetDevice","device":"A-ZERO","arg":1}`); code != http.StatusOK || res.Accepted || !strings.Contains(res.Message, "another gas source") || !strings.Contains(res.Message, "(PV-P") || len(res.Blocking) != 1 || !strings.HasPrefix(res.Blocking[0], "PV-P") {
		t.Errorf("interlocked request: %d %+v", code, res)
	}
	if code := cmd(`{"code":"StartCalRoute","bank":"A","gas":"span_ch4"}`); code != http.StatusOK || !res.Accepted {
		t.Errorf("cal route: %d %+v", code, res)
	}
	// A halted PLC never acknowledges: the request times out (504), audited.
	b.sim.Halt(true)
	if code := cmd(`{"code":"EndRoute","bank":"A"}`); code != http.StatusGatewayTimeout {
		t.Errorf("halted PLC: %d, want 504", code)
	}
	b.sim.Halt(false)

	var audit []historian.AuditEntry
	for end := time.Now().Add(3 * time.Second); len(audit) < 4 && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		audit, _ = b.store.Audit(context.Background(), 50)
	}
	results := map[string]string{}
	for _, e := range audit {
		results[e.Action] = e.Result
		if e.Action == "SetMode" && (e.Reason != "zero check" || e.Username != "op" || e.ToState != "Maintenance") {
			t.Errorf("takeover audit %+v", e)
		}
	}
	if results["SetMode"] != "accepted" || !strings.HasPrefix(results["SetDevice"], "refused: Interlock") ||
		results["StartCalRoute"] != "accepted" || !strings.HasPrefix(results["EndRoute"], "timed out") {
		t.Errorf("audit results %v", results)
	}
}

// Config packages over HTTP: engineer only, and activation asks for the
// password again.
func TestPackageAPI(t *testing.T) {
	b := newBench(t, true)
	raw, _ := os.ReadFile(filepath.Join("..", "..", "configs", "4x10.yaml"))
	raw = bytes.Replace(raw, []byte("\nversion: 1\n"), []byte("\nversion: 2\n"), 1)
	m, files, err := cfgpkg.Contents(raw, cfgpkg.Manifest{Tool: "test", CreatedAt: time.Now().UTC()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := cfgpkg.Build(m, files, b.key)
	if err != nil {
		t.Fatal(err)
	}
	upload := func(c *http.Client) int {
		resp, err := c.Post(b.base+"/api/packages", "application/octet-stream", bytes.NewReader(pkg))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := upload(http.DefaultClient); code != http.StatusUnauthorized {
		t.Errorf("anonymous upload: %d", code)
	}
	if code := upload(client(t, b.base, "op")); code != http.StatusForbidden {
		t.Errorf("operator upload: %d", code)
	}
	eng := client(t, b.base, "eng")
	if code := upload(eng); code != http.StatusCreated {
		t.Fatalf("engineer upload: %d", code)
	}
	if code := upload(eng); code != http.StatusUnprocessableEntity {
		t.Errorf("duplicate upload: %d", code)
	}
	if code := get(t, b.base+"/api/packages", nil); code != http.StatusUnauthorized {
		t.Errorf("anonymous list: %d", code)
	}
	resp, _ := eng.Get(b.base + "/api/packages/1")
	var d app.PackageDetail
	json.NewDecoder(resp.Body).Decode(&d)
	resp.Body.Close()
	if d.Package.State != "imported" || len(d.Changes) == 0 || d.Manifest.ConfigVersion != 2 {
		t.Errorf("detail %+v", d)
	}
	if code := post(t, eng, b.base+"/api/packages/1/activate", `{"password":"password-eng"}`, nil); code != http.StatusConflict {
		t.Errorf("activate unapproved: %d", code)
	}
	if code := post(t, eng, b.base+"/api/packages/1/approve", "", nil); code != http.StatusOK {
		t.Fatalf("approve: %d", code)
	}
	if code := post(t, eng, b.base+"/api/packages/1/activate", `{"password":"nope"}`, nil); code != http.StatusUnauthorized {
		t.Errorf("activate with a wrong password: %d", code)
	}
	for end := time.Now().Add(5 * time.Second); !b.app.State().PLC.AppHeartbeatOK; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no app heartbeat")
		}
	}
	if code := post(t, eng, b.base+"/api/packages/1/activate", `{"password":"password-eng"}`, nil); code != http.StatusOK {
		t.Fatalf("activate: %d", code)
	}
	var idx struct {
		Sheets []struct{ ID string } `json:"sheets"`
	}
	if get(t, b.base+"/api/pid", &idx); len(idx.Sheets) != 5 {
		t.Errorf("P&ID after activation: %d sheets, want overview + 4 banks", len(idx.Sheets))
	}
}
