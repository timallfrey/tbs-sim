package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/timallfrey/tbs-sim/internal/app"
	"github.com/timallfrey/tbs-sim/internal/auth"
	"github.com/timallfrey/tbs-sim/internal/cfgpkg"
	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/gcclient"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/live"
	"github.com/timallfrey/tbs-sim/internal/notify"
	"github.com/timallfrey/tbs-sim/internal/plcclient"
	"github.com/timallfrey/tbs-sim/internal/sim"
	"github.com/timallfrey/tbs-sim/internal/sim/gcserver"
	"github.com/timallfrey/tbs-sim/internal/sim/process"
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
	b := newBench(t)
	return b.base, b.app
}

// pins are the test users' PINs.
var pins = map[string]string{"admin": "519033", "op": "519034", "tech": "519035", "sa": "519036", "eng": "519037"}

func newBench(t *testing.T) *bench { return newBenchAccess(t, 15*time.Minute, true) }

// newBenchAccess runs a bench with a given inactivity timeout, and whether
// loopback counts as an approved station.
func newBenchAccess(t *testing.T, idle time.Duration, localStation bool) *bench {
	return newBenchWith(t, "2x20", idle, localStation, nil)
}

// newBenchWith runs a bench on an example config; setup (if any) prepares
// the plant before the sim starts.
func newBenchWith(t *testing.T, name string, idle time.Duration, localStation bool, setup func(*sim.Sim)) *bench {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	cfg, err := config.Load(filepath.Join("..", "..", "configs", name+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := sim.New(sim.Options{Config: cfg, Start: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	if setup != nil {
		setup(s)
	}
	s.PLC().UseWallClockWatchdog(time.Now)
	ts := tagserver.New(s.PLC(), quiet)
	mux := http.NewServeMux()
	mux.Handle("/", ts)
	mux.Handle("/gc", gcserver.Handler(func() gcserver.GC { return s.Plant().GC() }))
	tsrv := httptest.NewServer(mux)
	t.Cleanup(tsrv.Close)
	t.Cleanup(ts.Close)
	go s.Run(ctx, 600, 0)

	hub := live.NewHub()
	store := historian.NewMemory()
	for _, u := range []struct{ name, roles string }{{"admin", "engineer"}, {"op", "operator"}, {"tech", "technician"}, {"sa", "site_admin"}, {"eng", "engineer"}} {
		h, err := auth.HashPIN(pins[u.name])
		if err != nil {
			t.Fatal(err)
		}
		rs, _ := auth.ParseRoles(u.roles)
		store.CreateUser(context.Background(), &historian.User{Username: u.name, DisplayName: strings.ToUpper(u.name[:1]) + u.name[1:], PasswordHash: h, Roles: rs})
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	outbox := &notify.Outbox{}
	var a *app.Service
	notifier := notify.New(cfg.Site.Name, "http://hmi.test", map[string]notify.Sender{notify.ChannelWebhook: notify.Webhook{}, notify.ChannelSMS: outbox, notify.ChannelEmail: outbox},
		func(r notify.Result) {
			if a != nil {
				a.Notified(r)
			}
		})
	notifier.SetRetry(time.Millisecond)
	a, err = app.New(app.Options{
		Notify: notifier, PLCStaleAfter: 500 * time.Millisecond, GC: &gcclient.Client{URL: tsrv.URL + "/gc"}, GCPoll: 100 * time.Millisecond,
		Config: cfg, Trust: cfgpkg.Trust{cfgpkg.KeyID(pub): pub}, PLC: plcclient.NewSim("ws"+strings.TrimPrefix(tsrv.URL, "http"), quiet),
		Store: store, Hub: hub, Log: quiet, AutoPush: true, StatePeriod: 50 * time.Millisecond, CmdTimeout: 500 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	go a.Run(ctx)
	api := httptest.NewServer(New(a, hub, quiet).WithAccess(idle, localStation).WithOutbox(outbox).Handler())
	t.Cleanup(api.Close)

	for end := time.Now().Add(5 * time.Second); !a.State().PLC.CommsOK; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("app never got comms")
		}
	}
	return &bench{base: api.URL, app: a, sim: s, store: store, key: priv}
}

// client signs on as user (with its PIN from pins) and returns a client
// carrying the session cookie.
func client(t *testing.T, base, user string) *http.Client {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	resp, err := c.Post(base+"/api/auth/login", "application/json", strings.NewReader(`{"username":"`+user+`","pin":"`+pins[user]+`"}`))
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
	b := newBench(t)
	// Viewing never needs a sign-on.
	if code := get(t, b.base+"/api/state", nil); code != http.StatusOK {
		t.Errorf("anonymous state: %d", code)
	}
	var me struct {
		User    *historian.User `json:"user"`
		Station struct{ Approved, Local bool }
	}
	c := client(t, b.base, "op")
	resp, _ := c.Get(b.base + "/api/auth/me")
	json.NewDecoder(resp.Body).Decode(&me)
	resp.Body.Close()
	if me.User == nil || me.User.Username != "op" || me.User.PasswordHash != "" || !me.Station.Approved || !me.Station.Local {
		t.Errorf("me: %+v", me)
	}
	if code := post(t, c, b.base+"/api/commands", `{"code":"HoldPoint","bank":"A"}`, nil); code != http.StatusForbidden {
		t.Errorf("operator sending a technician command: %d, want 403", code)
	}
	if code := post(t, http.DefaultClient, b.base+"/api/commands", `{"code":"SampleNow","bank":"A","point":"P03"}`, nil); code != http.StatusUnauthorized {
		t.Errorf("viewer command: %d, want 401", code)
	}
	if code := post(t, http.DefaultClient, b.base+"/api/auth/login", `{"username":"op","pin":"000000"}`, nil); code != http.StatusUnauthorized {
		t.Errorf("bad PIN: %d", code)
	}
	post(t, c, b.base+"/api/auth/logout", "", nil)
	if resp, _ := c.Get(b.base + "/api/state"); resp.StatusCode != http.StatusOK {
		t.Errorf("after logout the station still views: %d", resp.StatusCode)
	}
	// Lockout after repeated failures.
	for range 5 {
		post(t, http.DefaultClient, b.base+"/api/auth/login", `{"username":"tech","pin":"111222"}`, nil)
	}
	if code := post(t, http.DefaultClient, b.base+"/api/auth/login", `{"username":"tech","pin":"`+pins["tech"]+`"}`, nil); code != http.StatusTooManyRequests {
		t.Errorf("sign-on after 5 failures: %d, want 429", code)
	}
}

// Control only from approved stations; a site admin approves a station from
// the station itself.
func TestStations(t *testing.T) {
	b := newBenchAccess(t, 15*time.Minute, false) // loopback not approved
	tech := client(t, b.base, "tech")
	var e map[string]string
	if code := post(t, tech, b.base+"/api/commands", `{"code":"HoldPoint","bank":"A"}`, &e); code != http.StatusForbidden || !strings.Contains(e["error"], "station") {
		t.Errorf("unapproved station: %d %v", code, e)
	}
	sa := client(t, b.base, "sa")
	if code := post(t, sa, b.base+"/api/stations", `{"name":"Control room 1","pin":"000000"}`, nil); code != http.StatusUnauthorized {
		t.Errorf("approve with a wrong PIN: %d", code)
	}
	if code := post(t, sa, b.base+"/api/stations", `{"name":"Control room 1","pin":"`+pins["sa"]+`"}`, nil); code != http.StatusCreated {
		t.Fatalf("approve: %d", code)
	}
	if code := post(t, sa, b.base+"/api/commands", `{"code":"HoldPoint","bank":"A"}`, nil); code != http.StatusOK {
		t.Errorf("command from the approved station: %d", code)
	}
	if code := post(t, tech, b.base+"/api/commands", `{"code":"HoldPoint","bank":"A"}`, nil); code != http.StatusForbidden {
		t.Errorf("another browser is still not approved: %d", code)
	}
	var sts []historian.Station
	resp, _ := sa.Get(b.base + "/api/stations")
	json.NewDecoder(resp.Body).Decode(&sts)
	resp.Body.Close()
	if len(sts) != 1 || sts[0].ApprovedBy != "sa" {
		t.Fatalf("stations %+v", sts)
	}
	if code := post(t, sa, b.base+fmt.Sprintf("/api/stations/%d/revoke", sts[0].ID), `{"pin":"`+pins["sa"]+`"}`, nil); code != http.StatusOK {
		t.Errorf("revoke: %d", code)
	}
	if code := post(t, sa, b.base+"/api/commands", `{"code":"HoldPoint","bank":"A"}`, nil); code != http.StatusForbidden {
		t.Errorf("revoked station: %d", code)
	}
}

// A site admin creates and resets site users below their level, with a
// one-time PIN; Engineer accounts are out of reach.
func TestUserManagement(t *testing.T) {
	b := newBench(t)
	sa := client(t, b.base, "sa")
	var res struct {
		User    historian.User `json:"user"`
		TempPIN string         `json:"temp_pin"`
	}
	body := func(f string, a ...any) string { return fmt.Sprintf(f, a...) }
	if code := post(t, sa, b.base+"/api/users", body(`{"username":"jo","display_name":"Jo Smith","roles":"engineer","pin":"%s"}`, pins["sa"]), nil); code != http.StatusForbidden {
		t.Errorf("site admin granting engineer: %d", code)
	}
	if code := post(t, sa, b.base+"/api/users", body(`{"username":"jo","display_name":"Jo Smith","roles":"technician","pin":"%s"}`, pins["sa"]), &res); code != http.StatusCreated || res.TempPIN == "" || !res.User.MustChangePIN {
		t.Fatalf("create: %d %+v", code, res)
	}
	pins["jo"] = res.TempPIN
	jo := client(t, b.base, "jo")
	var e map[string]string
	if code := post(t, jo, b.base+"/api/commands", `{"code":"HoldPoint","bank":"A"}`, &e); code != http.StatusForbidden || !strings.Contains(e["error"], "PIN") {
		t.Errorf("control before changing the one-time PIN: %d %v", code, e)
	}
	if code := post(t, jo, b.base+"/api/auth/pin", body(`{"old":"%s","new":"123456"}`, res.TempPIN), nil); code != http.StatusBadRequest {
		t.Errorf("easy PIN accepted: %d", code)
	}
	if code := post(t, jo, b.base+"/api/auth/pin", body(`{"old":"%s","new":"640281"}`, res.TempPIN), nil); code != http.StatusOK {
		t.Fatalf("change PIN: %d", code)
	}
	if code := post(t, jo, b.base+"/api/commands", `{"code":"HoldPoint","bank":"A"}`, nil); code != http.StatusOK {
		t.Errorf("control after choosing a PIN: %d", code)
	}
	var us []historian.User
	resp, _ := sa.Get(b.base + "/api/users")
	json.NewDecoder(resp.Body).Decode(&us)
	resp.Body.Close()
	id := func(name string) int32 {
		for _, u := range us {
			if u.Username == name {
				return u.ID
			}
		}
		t.Fatalf("no user %s", name)
		return 0
	}
	if code := post(t, sa, b.base+fmt.Sprintf("/api/users/%d", id("eng")), body(`{"disabled":true,"pin":"%s"}`, pins["sa"]), nil); code != http.StatusForbidden {
		t.Errorf("site admin disabling an engineer: %d", code)
	}
	if code := post(t, sa, b.base+fmt.Sprintf("/api/users/%d/reset-pin", id("jo")), body(`{"pin":"%s"}`, pins["sa"]), &res); code != http.StatusOK || res.TempPIN == "" {
		t.Errorf("reset: %d", code)
	}
	if resp, _ := jo.Get(b.base + "/api/auth/me"); resp != nil {
		var m struct{ User *historian.User }
		json.NewDecoder(resp.Body).Decode(&m)
		resp.Body.Close()
		if m.User != nil {
			t.Error("a reset should end the user's sessions")
		}
	}
	if code := post(t, sa, b.base+fmt.Sprintf("/api/users/%d", id("jo")), body(`{"roles":"operator","disabled":true,"pin":"%s"}`, pins["sa"]), nil); code != http.StatusOK {
		t.Errorf("update: %d", code)
	}
	audit, _ := b.store.Audit(context.Background(), 100)
	var acts []string
	for _, a := range audit {
		acts = append(acts, a.Action)
	}
	for _, want := range []string{"user-create", "pin-change", "pin-reset", "user-update", "sign-on"} {
		if !strings.Contains(strings.Join(acts, " "), want) {
			t.Errorf("audit lacks %s", want)
		}
	}
}

// A station goes back to viewing after the inactivity timeout.
func TestIdleTimeout(t *testing.T) {
	b := newBenchAccess(t, 400*time.Millisecond, true)
	c := client(t, b.base, "op")
	time.Sleep(600 * time.Millisecond)
	resp, _ := c.Get(b.base + "/api/auth/me?poll=1")
	var m struct{ User *historian.User }
	json.NewDecoder(resp.Body).Decode(&m)
	resp.Body.Close()
	if m.User != nil {
		t.Error("session survived the inactivity timeout")
	}
	if code := get(t, b.base+"/api/state", nil); code != http.StatusOK {
		t.Error("viewing after timeout")
	}
}

func TestOperatorCommandsAndAudit(t *testing.T) {
	b := newBench(t)
	op := client(t, b.base, "tech")
	var res app.CommandResult
	cmd := func(body string) int {
		res = app.CommandResult{}
		return post(t, op, b.base+"/api/commands", body, &res)
	}

	if code := cmd(`{"code":"SetMode","bank":"A","mode":"maintenance","pin":"` + pins["tech"] + `"}`); code != http.StatusBadRequest {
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
	if code := cmd(`{"code":"SetMode","bank":"A","mode":"maintenance","reason":"zero check","pin":"000000"}`); code != http.StatusUnauthorized {
		t.Errorf("takeover without the PIN again: %d", code)
	}
	if code := cmd(`{"code":"SetMode","bank":"A","mode":"maintenance","reason":"zero check","pin":"` + pins["tech"] + `"}`); code != http.StatusOK || !res.Accepted {
		t.Fatalf("takeover: %d %+v", code, res)
	}
	var st app.State
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if st = b.app.State(); st.Banks[0].Maint != nil && st.Banks[0].Maint.User == "Tech" {
			break
		}
	}
	if m := st.Banks[0].Maint; m == nil || m.User != "Tech" || st.Banks[0].Mode != "Maintenance" {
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
		if e.Action == "SetMode" && (e.Reason != "zero check" || e.Username != "tech" || e.ToState != "Maintenance") {
			t.Errorf("takeover audit %+v", e)
		}
	}
	if results["SetMode"] != "accepted" || !strings.HasPrefix(results["SetDevice"], "refused: Interlock") ||
		results["StartCalRoute"] != "accepted" || !strings.HasPrefix(results["EndRoute"], "timed out") {
		t.Errorf("audit results %v", results)
	}
}

// Config packages over HTTP: engineer only, and activation asks for the
// PIN again.
func TestPackageAPI(t *testing.T) {
	b := newBench(t)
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
	if code := post(t, eng, b.base+"/api/packages/1/activate", `{"pin":"`+pins["eng"]+`"}`, nil); code != http.StatusConflict {
		t.Errorf("activate unapproved: %d", code)
	}
	if code := post(t, eng, b.base+"/api/packages/1/approve", "", nil); code != http.StatusOK {
		t.Fatalf("approve: %d", code)
	}
	if code := post(t, eng, b.base+"/api/packages/1/activate", `{"pin":"000000"}`, nil); code != http.StatusUnauthorized {
		t.Errorf("activate with a wrong PIN: %d", code)
	}
	for end := time.Now().Add(5 * time.Second); !b.app.State().PLC.AppHeartbeatOK; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no app heartbeat")
		}
	}
	if code := post(t, eng, b.base+"/api/packages/1/activate", `{"pin":"`+pins["eng"]+`"}`, nil); code != http.StatusOK {
		t.Fatalf("activate: %d", code)
	}
	var idx struct {
		Sheets []struct{ ID string } `json:"sheets"`
	}
	if get(t, b.base+"/api/pid", &idx); len(idx.Sheets) != 5 {
		t.Errorf("P&ID after activation: %d sheets, want overview + 4 banks", len(idx.Sheets))
	}
}

// Operational settings over HTTP: by role; a second person approves, with
// their PIN.
func TestSettingsAPI(t *testing.T) {
	b := newBench(t)
	op, tech, sa := client(t, b.base, "op"), client(t, b.base, "tech"), client(t, b.base, "sa")
	if code := post(t, op, b.base+"/api/settings", `{"kind":"point_priority","target":"P07","value":2,"reason":"x"}`, nil); code != http.StatusForbidden {
		t.Errorf("operator setting: %d", code)
	}
	if code := post(t, tech, b.base+"/api/settings", `{"kind":"alarm_level","target":"default/graham/warning","value":0.7,"reason":"x"}`, nil); code != http.StatusForbidden {
		t.Errorf("technician alarm level: %d", code)
	}
	if code := post(t, tech, b.base+"/api/settings", `{"kind":"point_priority","target":"P07","value":2}`, nil); code != http.StatusUnprocessableEntity {
		t.Errorf("no reason: %d", code)
	}
	if code := post(t, tech, b.base+"/api/settings", `{"kind":"point_priority","target":"P07","value":2,"reason":"watch it"}`, nil); code != http.StatusOK {
		t.Errorf("priority: %d", code)
	}
	var req historian.OpRequest
	if code := post(t, tech, b.base+"/api/settings", `{"kind":"point_enabled","target":"P05","value":0,"reason":"tube damaged"}`, &req); code != http.StatusAccepted || req.State != "pending" {
		t.Fatalf("disable: %d %+v", code, req)
	}
	url := fmt.Sprintf("%s/api/settings/requests/%d/approve", b.base, req.ID)
	if code := post(t, tech, url, `{"pin":"`+pins["tech"]+`"}`, nil); code != http.StatusForbidden {
		t.Errorf("technician approving: %d", code)
	}
	if code := post(t, sa, url, `{"pin":"000000"}`, nil); code != http.StatusUnauthorized {
		t.Errorf("approve with a wrong PIN: %d", code)
	}
	if code := post(t, sa, url, `{"pin":"`+pins["sa"]+`","note":"ok"}`, nil); code != http.StatusOK {
		t.Errorf("approve: %d", code)
	}
	var v app.SettingsView
	if get(t, b.base+"/api/settings", &v); len(v.Requests) != 2 || v.Requests[0].State != "applied" || v.Requests[0].DecidedBy != "sa" {
		t.Errorf("settings view requests %+v", v.Requests)
	}
	for _, p := range v.Points {
		if p.ID == "P05" && (p.Enabled || !p.BaseEnabled) {
			t.Errorf("P05 %+v", p)
		}
	}
}

// Notifications: a roster's webhook hears about an alarm with a respond
// link; the link acknowledges it as the remote contact; the mine interface
// shows alarm states and priorities; a failing delivery is itself an alarm.
func TestNotifications(t *testing.T) {
	b := newBench(t)
	got := make(chan notify.Message, 8)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m notify.Message
		json.NewDecoder(r.Body).Decode(&m)
		got <- m
	}))
	defer hook.Close()
	sa := client(t, b.base, "sa")
	rosters := fmt.Sprintf(`{"reason":"night shift","rosters":[{"name":"Shift","min_severity":"alarm","tiers":[
		{"after_min":0,"contacts":[{"name":"Control room","channel":"webhook","address":"%s"}]},
		{"after_min":30,"contacts":[{"name":"Undermanager","channel":"sms","address":"+61400000000"}]}]}]}`, hook.URL)
	if code := post(t, client(t, b.base, "tech"), b.base+"/api/notify/rosters", rosters, nil); code != http.StatusForbidden {
		t.Errorf("technician setting rosters: %d", code)
	}
	if code := post(t, sa, b.base+"/api/notify/rosters", `{"reason":"x","rosters":[{"name":"R","min_severity":"loud","tiers":[]}]}`, nil); code != http.StatusUnprocessableEntity {
		t.Errorf("invalid rosters: %d", code)
	}
	if code := post(t, sa, b.base+"/api/notify/rosters", rosters, nil); code != http.StatusOK {
		t.Fatalf("set rosters: %d", code)
	}

	// The PLC link drops: comms-lost alarm → the control room's webhook.
	b.sim.Halt(true)
	var m notify.Message
	select {
	case m = <-got:
	case <-time.After(10 * time.Second):
		t.Fatal("no notification for the comms-lost alarm")
	}
	if m.AlarmID != "sys:comms" || m.Contact.Name != "Control room" || !strings.HasPrefix(m.RespondURL, "http://hmi.test/respond/") {
		t.Fatalf("message %+v", m)
	}
	var mi struct {
		Highest int `json:"highest_priority"`
		Alarms  []struct {
			ID, State string
			Priority  int
		} `json:"alarms"`
	}
	// sys:comms is an alarm: priority 2 (1 is the PLC's last-resort limits).
	if get(t, b.base+"/api/interface", &mi); mi.Highest != 2 || len(mi.Alarms) == 0 {
		t.Errorf("mine interface %+v", mi)
	}

	// The respond link: GET shows it, POST acknowledges in the contact's name.
	path := strings.TrimPrefix(m.RespondURL, "http://hmi.test")
	resp, _ := http.Get(b.base + path)
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(page), "PLC comms lost") || !strings.Contains(string(page), "Control room") {
		t.Errorf("respond page:\n%s", page)
	}
	resp, _ = http.Post(b.base+path, "application/x-www-form-urlencoded", nil)
	page, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(page), "Acknowledged, responding") {
		t.Errorf("respond POST:\n%s", page)
	}
	for _, a := range b.app.Alarms() {
		if a.ID == "sys:comms" && (!a.Acked || a.AckedBy != "remote: Control room") {
			t.Errorf("comms alarm after remote ack: %+v", a)
		}
	}
	if resp, _ := http.Post(b.base+path, "application/x-www-form-urlencoded", nil); resp.StatusCode != http.StatusGone {
		t.Errorf("respond link reused: %d", resp.StatusCode)
	}
	b.sim.Halt(false)
	for end := time.Now().Add(5 * time.Second); !b.app.State().PLC.CommsOK && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}

	// A contact that can't be reached is an alarm.
	hook.Close()
	if code := post(t, sa, b.base+"/api/notify/test", `{"roster":"Shift"}`, nil); code != http.StatusOK {
		t.Fatalf("test send: %d", code)
	}
	var failed bool
	for end := time.Now().Add(5 * time.Second); !failed && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		for _, a := range b.app.Alarms() {
			failed = failed || strings.HasPrefix(a.ID, "sys:notify:") && strings.Contains(a.Message, "Control room")
		}
	}
	if !failed {
		t.Error("no alarm for the failed notification")
	}
	var ob []notify.OutboxEntry
	resp, _ = sa.Get(b.base + "/api/notify/outbox")
	json.NewDecoder(resp.Body).Decode(&ob)
	resp.Body.Close()
	if len(ob) == 0 || !strings.Contains(ob[0].To, "Undermanager") {
		t.Errorf("outbox %+v (the test send reaches the SMS contact through the bench outbox)", ob)
	}
}

// The bag sample flow (PLAN.md §9): route, fill, label, lab result (entry
// and CSV), indicators and the cross-check; cancelling ends the route.
func TestBagSamples(t *testing.T) {
	b := newBench(t)
	op, tech := client(t, b.base, "op"), client(t, b.base, "tech")
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if st := b.app.State(); st.PLC.AppHeartbeatOK && len(b.app.State().Points) > 0 {
			if _, ok := mustLatest(b, "P09"); ok {
				break
			}
		}
	}
	var smp historian.Sample
	if code := post(t, op, b.base+"/api/samples", `{"point":"P09","note":"heating watch"}`, &smp); code != http.StatusCreated || smp.State != "routing" || !strings.HasPrefix(smp.ID, "BS-") {
		t.Fatalf("request: %d %+v", code, smp)
	}
	var d app.SampleDetail
	waitRoute := func(want bool) {
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			if get(t, b.base+"/api/samples/"+smp.ID, &d); d.RouteHolds == want {
				return
			}
		}
		t.Fatalf("route holds %v, want %v", d.RouteHolds, want)
	}
	waitRoute(true)
	if code := post(t, op, b.base+"/api/samples/"+smp.ID+"/filled", `{}`, &smp); code != http.StatusOK || smp.State != "filled" || smp.FilledAt == nil {
		t.Fatalf("fill: %d %+v", code, smp)
	}
	waitRoute(false)

	resp, _ := http.Get(b.base + "/api/samples/" + smp.ID + "/label")
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(page), smp.ID) || !strings.Contains(string(page), "data:image/png;base64,") || !strings.Contains(string(page), "102 Goaf Seal") {
		t.Errorf("label page missing parts")
	}

	result := `{"lab_id":"LAB-1","analysed_at":"2026-12-02T10:00:00Z","gases":{"h2_pct":0.05,"co_ppm":12,"co2_pct":0.6,"ch4_pct":1.5,"o2_pct":20.2,"n2_pct":76.8,"ar_pct":0.9,"c2h4_ppm":0}}`
	if code := post(t, op, b.base+"/api/samples/"+smp.ID+"/results", result, nil); code != http.StatusForbidden {
		t.Errorf("operator entering lab results: %d", code)
	}
	if code := post(t, tech, b.base+"/api/samples/"+smp.ID+"/results", `{"analysed_at":"2026-12-02T10:00:00Z","gases":{"xenon_pct":1}}`, nil); code != http.StatusUnprocessableEntity {
		t.Errorf("unknown gas: %d", code)
	}
	var rv app.ResultView
	if code := post(t, tech, b.base+"/api/samples/"+smp.ID+"/results", result, &rv); code != http.StatusCreated {
		t.Fatalf("result: %d", code)
	}
	if !rv.Indicators.Explosive.H2Measured || !rv.SumOK || len(rv.CrossCheck) == 0 {
		t.Errorf("result view %+v", rv)
	}

	csv := "sample_id,lab_id,analysed_at,co_ppm,ch4_pct,o2_pct\n" + smp.ID + ",LAB-2,2026-12-02 21:30,15,1.6,20.1\nBS-000000-999,LAB-3,2026-12-02 11:30,1,1,20\n"
	req, _ := http.NewRequest(http.MethodPost, b.base+"/api/lab/import?file=lab.csv", strings.NewReader(csv))
	resp, err := tech.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var rows []app.ImportRow
	json.NewDecoder(resp.Body).Decode(&rows)
	resp.Body.Close()
	if len(rows) != 2 || !rows[0].OK || rows[1].OK || !strings.Contains(rows[1].Error, "no sample") {
		t.Errorf("import rows %+v", rows)
	}
	var pl []app.ResultView
	if get(t, b.base+"/api/points/P09/lab", &pl); len(pl) != 2 || pl[0].LabID != "LAB-2" || pl[0].Indicators.Explosive.H2Measured {
		t.Errorf("point lab %+v", pl)
	}

	// Cancel: the route ends.
	var c historian.Sample
	if code := post(t, op, b.base+"/api/samples", `{"point":"P03"}`, &c); code != http.StatusCreated {
		t.Fatalf("second request: %d", code)
	}
	smp = c
	waitRoute(true)
	if code := post(t, op, b.base+"/api/samples/"+c.ID+"/cancel", `{"reason":"bag split"}`, nil); code != http.StatusOK {
		t.Errorf("cancel: %d", code)
	}
	waitRoute(false)
}

func mustLatest(b *bench, point string) (any, bool) {
	for _, p := range b.app.State().Points {
		if p.ID == point && p.LastSampled != nil {
			return p.LastSampled, true
		}
	}
	return nil, false
}

// Direct GC (PLAN.md §9): the PLC routes the tube to the bank's GC tap, the
// GC's analysis comes back on its own interface and is recorded against the
// GC sample as gc_direct, once; an analysis no sample can account for is
// not recorded.
func TestGCSamples(t *testing.T) {
	b := newBenchWith(t, "4x10", 15*time.Minute, true, func(s *sim.Sim) {
		s.Plant().SetSource("P09", process.NewSource(process.Composition{COPpm: 90, CO2Pct: 1.0, CH4Pct: 1.8, O2Pct: 19.4, H2Ppm: 300, C2H4Ppm: 2, C2H6Ppm: 5}))
	})
	op := client(t, b.base, "op")
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if _, ok := mustLatest(b, "P09"); ok && b.app.State().PLC.AppHeartbeatOK {
			break
		}
	}
	if code := post(t, op, b.base+"/api/samples", `{"point":"P11","kind":"gc"}`, nil); code != http.StatusUnprocessableEntity {
		t.Errorf("GC sample on bank B (no GC tap): %d", code)
	}
	var smp historian.Sample
	if code := post(t, op, b.base+"/api/samples", `{"point":"P09","kind":"gc"}`, &smp); code != http.StatusCreated || smp.State != "analysing" || !strings.HasPrefix(smp.ID, "GS-") {
		t.Fatalf("request: %d %+v", code, smp)
	}
	var d app.SampleDetail
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if get(t, b.base+"/api/samples/"+smp.ID, &d); len(d.Results) > 0 {
			break
		}
	}
	if len(d.Results) != 1 || d.State != "resulted" {
		t.Fatalf("no GC result: %+v", d)
	}
	r := d.Results[0]
	if r.Source != historian.SourceGC || r.EnteredBy != "gc" || !strings.HasPrefix(r.LabID, "GC-T1-") || !r.Indicators.Explosive.H2Measured || !r.Indicators.C2H4.Valid || r.Indicators.C2H4.Value != 1 {
		t.Errorf("GC result %+v", r)
	}
	if h2 := r.Gases["h2_pct"]; h2 < 0.025 || h2 > 0.035 {
		t.Errorf("H2 %g %%, want about 0.03", h2)
	}
	if !d.RouteHolds {
		t.Error("the GC route ended on its own")
	}
	if code := post(t, op, b.base+"/api/samples/"+smp.ID+"/end-route", `{}`, nil); code != http.StatusOK {
		t.Fatalf("end route: %d", code)
	}
	if get(t, b.base+"/api/samples/"+smp.ID, &d); d.RouteHolds {
		t.Error("route still holds after end-route")
	}

	// Collected again (server restart): not recorded twice.
	res, _ := b.sim.Plant().GC().Results(0)
	for _, g := range res {
		b.app.RecordGC(context.Background(), gcclient.Result{Seq: g.Seq, Tap: g.Tap, InjectedAt: g.InjectedAt, AnalysedAt: g.AnalysedAt, Gases: g.Gases}, false)
	}
	// An analysis from bank B's tap: no GC sample there.
	b.app.RecordGC(context.Background(), gcclient.Result{Seq: 99, Tap: 2, InjectedAt: res[0].InjectedAt, AnalysedAt: res[0].AnalysedAt, Gases: res[0].Gases}, false)
	if rs, _ := b.store.LabResults(context.Background(), smp.ID); len(rs) != 1 {
		t.Errorf("%d results after collecting again", len(rs))
	}
	if rs, _ := b.store.PointLabResults(context.Background(), "P11", 10); len(rs) != 0 {
		t.Errorf("unmatched analysis recorded: %+v", rs)
	}
}

// Clearing a PLC last-resort latch goes through the handshake, needs a
// Technician, their PIN again and a reason, and is audited.
func TestClearLastResort(t *testing.T) {
	b := newBench(t)
	op, tech := client(t, b.base, "op"), client(t, b.base, "tech")
	for end := time.Now().Add(5 * time.Second); !b.app.State().PLC.AppHeartbeatOK; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no app heartbeat at the PLC")
		}
	}
	body := func(pin, reason string) string {
		return `{"code":"ClearLastResort","point":"P31","pin":"` + pin + `","reason":"` + reason + `"}`
	}
	if code := post(t, op, b.base+"/api/commands", body(pins["op"], "checked"), nil); code != http.StatusForbidden {
		t.Errorf("operator: %d", code)
	}
	if code := post(t, tech, b.base+"/api/commands", body("000000", "checked"), nil); code != http.StatusUnauthorized {
		t.Errorf("wrong PIN: %d", code)
	}
	if code := post(t, tech, b.base+"/api/commands", body(pins["tech"], ""), nil); code != http.StatusBadRequest {
		t.Errorf("no reason: %d", code)
	}
	var res app.CommandResult
	if code := post(t, tech, b.base+"/api/commands", body(pins["tech"], "gas checked by hand"), &res); code != http.StatusOK || !res.Accepted {
		t.Fatalf("clear: %d %+v", code, res)
	}
	var audit []historian.AuditEntry
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		audit, _ = b.store.Audit(context.Background(), 50)
		if slices.ContainsFunc(audit, func(e historian.AuditEntry) bool { return e.Action == "ClearLastResort" && e.Result == "accepted" }) {
			return
		}
	}
	t.Errorf("clear not audited: %+v", audit)
}

// The bench page (PoC): the server passes requests to the bench sim; no
// sign-on needed; a run can clear the history first, which keeps users and
// the audit log.
func TestBenchPage(t *testing.T) {
	b := newBench(t)
	var got []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.Path+" "+string(body))
		if strings.Contains(string(body), "nope") {
			w.WriteHeader(http.StatusUnprocessableEntity)
			w.Write([]byte(`{"error":"no scenario \"nope\""}`))
			return
		}
		w.Write([]byte(`{"status":{"state":"running","scenario":"room-trip"},"scenarios":[{"name":"room-trip"}]}`))
	}))
	t.Cleanup(fake.Close)
	api := httptest.NewServer(New(b.app, live.NewHub(), quiet).WithBench(fake.URL + "/bench").Handler())
	t.Cleanup(api.Close)
	noBench := httptest.NewServer(New(b.app, live.NewHub(), quiet).Handler())
	t.Cleanup(noBench.Close)

	var info struct {
		Available bool            `json:"available"`
		Bench     json.RawMessage `json:"bench"`
	}
	if get(t, noBench.URL+"/api/bench", &info); info.Available {
		t.Error("bench available without -bench")
	}
	if get(t, api.URL+"/api/bench", &info); !info.Available || !strings.Contains(string(info.Bench), "room-trip") {
		t.Errorf("bench info %+v", info)
	}

	b.store.InsertEvents(context.Background(), []historian.Event{{Time: time.Now(), Source: "app", Kind: "marker", Severity: "info", Message: "before the clear"}})
	anon := http.DefaultClient
	run := func(c *http.Client, body string) int { return post(t, c, api.URL+"/api/bench/run", body, nil) }
	if code := run(anon, `{"scenario":"nope","speed":20,"clear_history":true}`); code != http.StatusUnprocessableEntity {
		t.Errorf("unknown scenario: %d", code)
	}
	if es, _ := b.store.Events(context.Background(), historian.EventQuery{Kind: "marker"}); len(es) != 1 {
		t.Fatal("history cleared although the sim refused the run")
	}
	if code := run(anon, `{"scenario":"room-trip","speed":20,"keep_running":true,"clear_history":true}`); code != http.StatusOK {
		t.Fatalf("run: %d", code)
	}
	if n := len(got); n == 0 || !strings.Contains(got[n-1], `POST /bench/run {"duration":"","keep_running":true,"scenario":"room-trip","speed":20}`) {
		t.Errorf("sim got %v", got)
	}
	if es, _ := b.store.Events(context.Background(), historian.EventQuery{Kind: "marker"}); len(es) != 0 {
		t.Error("history not cleared")
	}
	if es, _ := b.store.Events(context.Background(), historian.EventQuery{Kind: "history"}); len(es) != 1 || !strings.Contains(es[0].Message, "cleared by bench page") {
		t.Errorf("clear event %+v", es)
	}
	for end := time.Now().Add(2 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		audit, _ := b.store.Audit(context.Background(), 50)
		if slices.ContainsFunc(audit, func(e historian.AuditEntry) bool {
			return e.Action == "bench-run" && e.Username == "bench page" && strings.Contains(e.Result, "history cleared")
		}) {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("audit %+v", audit)
		}
	}
	if code := post(t, anon, api.URL+"/api/bench/speed", `{"speed":120}`, nil); code != http.StatusOK || !strings.Contains(got[len(got)-1], `POST /bench/speed {"speed":120}`) {
		t.Errorf("speed: %d, sim got %v", code, got[len(got)-1])
	}
}

// A browser on the server's own machine counts as local whether it uses
// loopback or one of the machine's own addresses (WSL mirrored networking);
// another machine doesn't.
func TestThisMachine(t *testing.T) {
	req := func(addr string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = addr
		return r
	}
	if !isThisMachine(req("127.0.0.1:5000")) || !isThisMachine(req("[::1]:5000")) {
		t.Error("loopback not local")
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && n.IP.To4() != nil {
			if !isThisMachine(req(net.JoinHostPort(n.IP.String(), "5000"))) {
				t.Errorf("own address %s not local", n.IP)
			}
		}
	}
	if isThisMachine(req("203.0.113.9:5000")) {
		t.Error("another machine counted as local")
	}
}
