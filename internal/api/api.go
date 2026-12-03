// Package api is the HMI's HTTP API: REST under /api, the live feed at
// /ws/live. Users log in for a session cookie; roles gate what they may do
// (operator, technician, site_admin, engineer). Anyone may view without
// logging in (control-room wall displays); operating always needs a login.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/timallfrey/tbs-sim/internal/alarms"
	"github.com/timallfrey/tbs-sim/internal/app"
	"github.com/timallfrey/tbs-sim/internal/auth"
	"github.com/timallfrey/tbs-sim/internal/calc"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/live"
	"github.com/timallfrey/tbs-sim/internal/notify"
)

// Server serves the API for one app service.
type Server struct {
	app          *app.Service
	hub          *live.Hub
	log          *slog.Logger
	up           websocket.Upgrader
	webDir       string
	idle         time.Duration // inactivity timeout of a session
	localStation bool          // loopback requests count as an approved station (bench)
	locks        *lockout
	outbox       *notify.Outbox
	benchURL     string // tbs-sim's bench API (PoC); "" = no bench page
}

// WithAccess sets the inactivity timeout and whether the server's own
// machine counts as an approved station (bench; off behind a reverse proxy).
func (s *Server) WithAccess(idle time.Duration, localStation bool) *Server {
	s.idle, s.localStation = idle, localStation
	return s
}

// New returns an API server.
func New(a *app.Service, hub *live.Hub, log *slog.Logger) *Server {
	s := &Server{app: a, hub: hub, log: log, idle: 15 * time.Minute, localStation: true, locks: &lockout{fails: map[string][]time.Time{}}}
	s.up = websocket.Upgrader{CheckOrigin: checkOrigin}
	return s
}

// checkOrigin allows same-host pages and any localhost origin (the Vite dev
// server proxies from another port).
func checkOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Host == r.Host {
		return true
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Handler returns the routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	// Viewing never needs a login (PLAN.md §18). Control actions need the
	// role, an approved station and the user's own PIN.
	view := s.need("")
	operator, technician := s.control(auth.RoleOperator), s.control(auth.RoleTechnician)
	siteAdmin, engineer := s.control(auth.RoleSiteAdmin), s.control(auth.RoleEngineer)
	signedOn := s.need(auth.RoleOperator)
	technicianOrAbove := technician // settings: the kind's own role is checked per request
	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("POST /api/auth/login", s.login)
	mux.HandleFunc("POST /api/auth/logout", s.logout)
	mux.HandleFunc("GET /api/auth/me", s.me)
	mux.HandleFunc("POST /api/auth/pin", s.changePIN)
	mux.HandleFunc("GET /api/state", view(s.state))
	mux.HandleFunc("GET /api/config", view(s.config))
	mux.HandleFunc("POST /api/config/push", siteAdmin(s.pushConfig))
	mux.HandleFunc("GET /api/readings", view(s.readings))
	mux.HandleFunc("GET /api/events", view(s.events))
	mux.HandleFunc("GET /api/values", view(s.values))
	mux.HandleFunc("GET /api/coward", view(s.coward))
	mux.HandleFunc("GET /api/alarms", view(s.alarmList))
	mux.HandleFunc("GET /api/alarms/log", view(s.alarmLog))
	mux.HandleFunc("POST /api/alarms/{id}/{action}", operator(s.alarmAction))
	mux.HandleFunc("POST /api/commands", operator(s.command)) // technician codes checked per command
	mux.HandleFunc("GET /api/audit", signedOn(s.auditLog))
	mux.HandleFunc("GET /api/calibrations", view(s.calibrations))
	mux.HandleFunc("POST /api/calibrations", technician(s.recordCalibration))
	mux.HandleFunc("GET /api/packages", s.need(auth.RoleEngineer)(s.packageList))
	mux.HandleFunc("POST /api/packages", engineer(s.packageImport))
	mux.HandleFunc("GET /api/packages/{id}", s.need(auth.RoleEngineer)(s.packageDetail))
	mux.HandleFunc("POST /api/packages/{id}/approve", engineer(s.packageApprove))
	mux.HandleFunc("POST /api/packages/{id}/activate", engineer(s.packageActivate))
	mux.HandleFunc("GET /api/users", s.need(auth.RoleSiteAdmin)(s.userList))
	mux.HandleFunc("POST /api/users", siteAdmin(s.userCreate))
	mux.HandleFunc("POST /api/users/{id}", siteAdmin(s.userUpdate))
	mux.HandleFunc("POST /api/users/{id}/reset-pin", siteAdmin(s.userResetPIN))
	mux.HandleFunc("GET /api/stations", s.need(auth.RoleSiteAdmin)(s.stationList))
	mux.HandleFunc("POST /api/stations", s.need(auth.RoleSiteAdmin)(s.stationApprove)) // approving this browser needs no approved station
	mux.HandleFunc("POST /api/stations/{id}/revoke", siteAdmin(s.stationRevoke))
	mux.HandleFunc("GET /api/settings", view(s.settingsView))
	mux.HandleFunc("POST /api/settings", technicianOrAbove(s.settingChange))
	mux.HandleFunc("POST /api/settings/requests/{id}/approve", siteAdmin(s.settingDecide(true)))
	mux.HandleFunc("POST /api/settings/requests/{id}/reject", technicianOrAbove(s.settingDecide(false)))
	mux.HandleFunc("GET /api/notify/rosters", s.need(auth.RoleSiteAdmin)(s.rosterList))
	mux.HandleFunc("POST /api/notify/rosters", siteAdmin(s.rosterSet))
	mux.HandleFunc("POST /api/notify/test", siteAdmin(s.rosterTest))
	mux.HandleFunc("GET /api/notify/outbox", s.need(auth.RoleSiteAdmin)(s.outboxList))
	mux.HandleFunc("GET /respond/{token}", s.respond) // a notification's link: the token is the credential
	mux.HandleFunc("POST /respond/{token}", s.respond)
	mux.HandleFunc("GET /api/interface", view(s.mineInterface))
	mux.HandleFunc("GET /api/bench", view(s.benchInfo)) // PoC bench page (bench.go)
	// Bench controls need no sign-on (PoC bench convenience, PLAN.md §20).
	mux.HandleFunc("POST /api/bench/run", view(s.benchRun))
	mux.HandleFunc("POST /api/bench/pause", view(s.benchControl("pause")))
	mux.HandleFunc("POST /api/bench/resume", view(s.benchControl("resume")))
	mux.HandleFunc("POST /api/bench/speed", view(s.benchControl("speed")))
	mux.HandleFunc("GET /api/samples", view(s.sampleList))
	mux.HandleFunc("POST /api/samples", operator(s.sampleRequest))
	mux.HandleFunc("GET /api/samples/{id}", view(s.sampleDetail))
	mux.HandleFunc("POST /api/samples/{id}/filled", operator(s.sampleFill))
	mux.HandleFunc("POST /api/samples/{id}/cancel", operator(s.sampleCancel))
	mux.HandleFunc("POST /api/samples/{id}/end-route", operator(s.sampleEndRoute))
	mux.HandleFunc("POST /api/samples/{id}/results", technician(s.sampleResult))
	mux.HandleFunc("GET /api/samples/{id}/label", view(s.sampleLabel))
	mux.HandleFunc("POST /api/lab/import", technician(s.labImport))
	mux.HandleFunc("GET /api/points/{id}/lab", view(s.pointLab))
	mux.HandleFunc("GET /api/pid", view(s.pidList))
	mux.HandleFunc("GET /api/pid/{sheet}", view(s.pidSheet))
	mux.HandleFunc("GET /api/calgases/{bank}", view(s.calGases))
	mux.HandleFunc("GET /ws/live", view(s.live))
	if s.webDir != "" {
		mux.Handle("GET /", spa(s.webDir))
	}
	return s.logRequests(mux)
}

// spa serves a built single-page app: real files as-is, anything else
// (client-side routes) as index.html.
func spa(dir string) http.Handler {
	files := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := filepath.Join(dir, filepath.Clean("/"+r.URL.Path))
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			http.ServeFile(w, r, filepath.Join(dir, "index.html"))
			return
		}
		files.ServeHTTP(w, r)
	})
}

// WithWeb serves the built HMI from dir at /.
func (s *Server) WithWeb(dir string) *Server {
	s.webDir = dir
	return s
}

func (s *Server) values(w http.ResponseWriter, r *http.Request) {
	q, err := parseQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	point := r.URL.Query().Get("point")
	if point != "" && s.app.Config().Point(point) == nil {
		writeError(w, http.StatusNotFound, "unknown point "+point)
		return
	}
	vs, err := s.app.Store().PointValues(r.Context(), historian.PointValueQuery{PointID: point, From: q.from, To: q.to, Limit: q.limit})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if vs == nil {
		vs = []historian.PointValue{}
	}
	writeJSON(w, http.StatusOK, vs)
}

func (s *Server) alarmList(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.app.Alarms())
}

func (s *Server) alarmLog(w http.ResponseWriter, r *http.Request) {
	q, err := parseQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	es, err := s.app.Store().AlarmLog(r.Context(), historian.AlarmLogQuery{AlarmID: r.URL.Query().Get("id"), From: q.from, To: q.to, Limit: q.limit})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if es == nil {
		es = []historian.AlarmLogEntry{}
	}
	writeJSON(w, http.StatusOK, es)
}

// alarmAction: POST /api/alarms/{id}/ack|shelve|unshelve with an optional
// JSON body {"minutes": ..., "reason": ...}, as the logged-in user.
func (s *Server) alarmAction(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Minutes float64 `json:"minutes"`
		Reason  string  `json:"reason"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "body: "+err.Error())
			return
		}
	}
	user := userOf(r).Username
	action := r.PathValue("action")
	if action == "shelve" && strings.TrimSpace(body.Reason) == "" {
		writeError(w, http.StatusBadRequest, "shelving needs a reason")
		return
	}
	err := s.app.AlarmAction(r.PathValue("id"), action, user, time.Duration(body.Minutes*float64(time.Minute)), body.Reason)
	switch {
	case errors.Is(err, alarms.ErrUnknown):
		writeError(w, http.StatusNotFound, err.Error())
	case err != nil:
		writeError(w, http.StatusConflict, err.Error())
	default:
		a, _ := s.app.AlarmByID(r.PathValue("id"))
		writeJSON(w, http.StatusOK, a)
	}
}

// coward describes the Coward diagram so the HMI draws exactly what calc
// classifies against.
func (s *Server) coward(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"triangle":     calc.CowardTriangle(),
		"regions":      calc.CowardRegions(),
		"fresh_air":    calc.FreshAir,
		"pure_methane": calc.PureMethane,
		"zones": []map[string]string{
			{"id": string(calc.ZoneExplosive), "label": "Explosive"},
			{"id": string(calc.ZoneFuelRich), "label": "Fuel-rich", "description": "Not explosive; becomes explosive if air is added"},
			{"id": string(calc.ZoneFuelLean), "label": "Fuel-lean", "description": "Not explosive; becomes explosive if methane is added"},
			{"id": string(calc.ZoneInert), "label": "Not explosive", "description": "Cannot become explosive by adding air or methane"},
			{"id": string(calc.ZoneUnknown), "label": "Unknown", "description": "CH4 or O2 not available, or reading invalid"},
		},
		"note": "Methane–air only. CO and H2 are not included; combined combustibles (Ellicott) come with lab/GC results.",
	})
}

func (s *Server) logRequests(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		h.ServeHTTP(w, r)
		s.log.Debug("http", "method", r.Method, "path", r.URL.Path, "dur", time.Since(start))
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	st := s.app.State()
	status := "ok"
	if !st.PLC.CommsOK || s.app.Dropped() > 0 {
		status = "degraded"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":            status,
		"plc_connected":     st.PLC.Connected,
		"plc_comms_ok":      st.PLC.CommsOK,
		"config_in_sync":    st.Config.InSync,
		"historian_dropped": s.app.Dropped(),
		"live_clients":      s.hub.Subscribers(),
	})
}

func (s *Server) state(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.app.State())
}

func (s *Server) config(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.app.Config())
}

func (s *Server) pushConfig(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	u := userOf(r)
	ack, err := s.app.PushConfig(ctx, "requested by "+u.Username)
	switch {
	case errors.Is(err, app.ErrPushInProgress):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, app.ErrProgramVersion):
		s.app.AuditAction(u, "config-push", "PLC", "refused: "+err.Error(), "")
		writeError(w, http.StatusConflict, err.Error())
	case err != nil:
		s.app.AuditAction(u, "config-push", "PLC", "failed: "+err.Error(), "")
		writeError(w, http.StatusBadGateway, err.Error())
	default:
		s.app.AuditAction(u, "config-push", "PLC", "accepted", "")
		writeJSON(w, http.StatusOK, map[string]any{"result": "OK", "seq": ack.Seq})
	}
}

type queryParams struct {
	from, to time.Time
	limit    int
}

func parseQuery(r *http.Request) (queryParams, error) {
	var q queryParams
	var err error
	v := r.URL.Query()
	if s := v.Get("from"); s != "" {
		if q.from, err = time.Parse(time.RFC3339, s); err != nil {
			return q, errors.New("from: want RFC 3339 time")
		}
	}
	if s := v.Get("to"); s != "" {
		if q.to, err = time.Parse(time.RFC3339, s); err != nil {
			return q, errors.New("to: want RFC 3339 time")
		}
	}
	if s := v.Get("limit"); s != "" {
		if q.limit, err = strconv.Atoi(s); err != nil || q.limit < 1 {
			return q, errors.New("limit: want a positive integer")
		}
	}
	return q, nil
}

func (s *Server) readings(w http.ResponseWriter, r *http.Request) {
	q, err := parseQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	point := r.URL.Query().Get("point")
	if point != "" && s.app.Config().Point(point) == nil {
		writeError(w, http.StatusNotFound, "unknown point "+point)
		return
	}
	rs, err := s.app.Store().Readings(r.Context(), historian.ReadingQuery{PointID: point, From: q.from, To: q.to, Limit: q.limit})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if rs == nil {
		rs = []historian.Reading{}
	}
	writeJSON(w, http.StatusOK, rs)
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	q, err := parseQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	es, err := s.app.Store().Events(r.Context(), historian.EventQuery{Kind: r.URL.Query().Get("kind"), From: q.from, To: q.to, Limit: q.limit})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if es == nil {
		es = []historian.Event{}
	}
	writeJSON(w, http.StatusOK, es)
}

// live serves the WebSocket feed: hello, a state snapshot, then every hub
// message. A client that falls behind is disconnected with a close reason
// and should reconnect (getting a fresh snapshot).
func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	conn, err := s.up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	sub := s.hub.Subscribe(256)
	defer s.hub.Unsubscribe(sub)

	write := func(v any) error {
		conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteJSON(v)
	}
	cfg := s.app.Config()
	if write(live.Message{Type: live.TypeHello, Data: map[string]any{"site": cfg.Site.Name, "config_version": cfg.Version}}) != nil ||
		write(live.Message{Type: live.TypeState, Data: s.app.State()}) != nil ||
		write(live.Message{Type: live.TypeAlarms, Data: s.app.Alarms()}) != nil {
		return
	}

	// The feed is one-way; reading just notices when the client goes.
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()
	ping := time.NewTicker(30 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-gone:
			return
		case <-ping.C:
			if conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
				return
			}
		case b, ok := <-sub.C:
			if !ok {
				conn.WriteControl(websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "client too slow; reconnect"), time.Now().Add(time.Second))
				return
			}
			conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if conn.WriteMessage(websocket.TextMessage, b) != nil {
				return
			}
		}
	}
}
