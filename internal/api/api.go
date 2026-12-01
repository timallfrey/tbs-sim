// Package api is the HMI's HTTP API: REST under /api, the live feed at
// /ws/live. No authentication yet (users and roles arrive with the
// maintenance HMI, M5), so it is bench/LAN only.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/gorilla/websocket"

	"github.com/timallfrey/tbs-sim/internal/app"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/live"
)

// Server serves the API for one app service.
type Server struct {
	app *app.Service
	hub *live.Hub
	log *slog.Logger
	up  websocket.Upgrader
}

// New returns an API server.
func New(a *app.Service, hub *live.Hub, log *slog.Logger) *Server {
	s := &Server{app: a, hub: hub, log: log}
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
	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("GET /api/state", s.state)
	mux.HandleFunc("GET /api/config", s.config)
	mux.HandleFunc("POST /api/config/push", s.pushConfig)
	mux.HandleFunc("GET /api/readings", s.readings)
	mux.HandleFunc("GET /api/events", s.events)
	mux.HandleFunc("GET /ws/live", s.live)
	return s.logRequests(mux)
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
	ack, err := s.app.PushConfig(ctx, "operator request")
	switch {
	case errors.Is(err, app.ErrPushInProgress):
		writeError(w, http.StatusConflict, err.Error())
	case err != nil:
		writeError(w, http.StatusBadGateway, err.Error())
	default:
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
		write(live.Message{Type: live.TypeState, Data: s.app.State()}) != nil {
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
