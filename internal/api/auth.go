package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/timallfrey/tbs-sim/internal/app"
	"github.com/timallfrey/tbs-sim/internal/auth"
	"github.com/timallfrey/tbs-sim/internal/historian"
)

const (
	sessionCookie = "tbs_session"
	stationCookie = "tbs_station"
	stationLife   = 10 * 365 * 24 * time.Hour
	// Sign-on lockout (PLAN.md §18). VERIFY with the sites.
	maxFailures = 5
	lockoutFor  = 15 * time.Minute
)

type ctxKey struct{}

// userOf returns the request's logged-in user (nil for viewers).
func userOf(r *http.Request) *historian.User {
	u, _ := r.Context().Value(ctxKey{}).(*historian.User)
	return u
}

// sessionUser resolves the session cookie, if any. Every request but the
// HMI's background check counts as activity and pushes the inactivity
// timeout back (a sliding session; PLAN.md §18).
func (s *Server) sessionUser(r *http.Request) *historian.User {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil
	}
	h := auth.HashToken(c.Value)
	u, err := s.app.Store().SessionUser(r.Context(), h, time.Now().UTC())
	if err != nil {
		return nil
	}
	if r.URL.Query().Get("poll") == "" {
		s.app.Store().ExtendSession(r.Context(), h, time.Now().UTC().Add(s.idle))
	}
	return u
}

// Station is how the server sees the browser a request came from.
type Station struct {
	Approved bool   `json:"approved"`
	Name     string `json:"name,omitempty"`
	Local    bool   `json:"local,omitempty"` // loopback, counted as approved on the bench (-local-station)
}

// stationOf says whether a request comes from a station approved for
// control actions: a browser holding an approved station token, or (on the
// bench, with -local-station) the server's own machine.
func (s *Server) stationOf(r *http.Request) Station {
	if c, err := r.Cookie(stationCookie); err == nil && c.Value != "" {
		if st, err := s.app.Store().StationByToken(r.Context(), auth.HashToken(c.Value)); err == nil {
			return Station{Approved: true, Name: st.Name}
		}
	}
	if s.localStation && isThisMachine(r) {
		return Station{Approved: true, Name: "this machine (local)", Local: true}
	}
	return Station{}
}

// isThisMachine reports whether a request comes from the server's own
// machine: loopback, or one of its own addresses (a browser on the same PC
// using its network address, e.g. WSL with mirrored networking).
func isThisMachine(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	return ownAddrs.has(ip)
}

// ownAddrs caches the machine's interface addresses (they rarely change).
var ownAddrs = &addrCache{}

type addrCache struct {
	mu  sync.Mutex
	at  time.Time
	ips []net.IP
}

func (c *addrCache) has(ip net.IP) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.at) > 30*time.Second {
		c.ips, c.at = nil, time.Now()
		if addrs, err := net.InterfaceAddrs(); err == nil {
			for _, a := range addrs {
				if n, ok := a.(*net.IPNet); ok {
					c.ips = append(c.ips, n.IP)
				}
			}
		}
	}
	for _, own := range c.ips {
		if own.Equal(ip) {
			return true
		}
	}
	return false
}

// need wraps a handler with a role check: 401 without a session, 403
// without the role. An empty role is viewing, which never needs a login.
func (s *Server) need(role string) func(http.HandlerFunc) http.HandlerFunc {
	return func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			u := s.sessionUser(r)
			if role != "" {
				switch {
				case u == nil:
					writeError(w, http.StatusUnauthorized, "sign on to do this")
					return
				case !auth.Has(u, role):
					writeError(w, http.StatusForbidden, "your account doesn't have the "+role+" role")
					return
				}
			}
			h(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, u)))
		}
	}
}

// control wraps a control action: the role, an approved station, and a PIN
// the user has chosen themselves (PLAN.md §18).
func (s *Server) control(role string) func(http.HandlerFunc) http.HandlerFunc {
	need := s.need(role)
	return func(h http.HandlerFunc) http.HandlerFunc {
		return need(func(w http.ResponseWriter, r *http.Request) {
			u := userOf(r)
			if role == "" && u == nil {
				writeError(w, http.StatusUnauthorized, "sign on to do this")
				return
			}
			if u.MustChangePIN {
				writeError(w, http.StatusForbidden, "choose your own PIN first (your PIN was reset)")
				return
			}
			if !s.stationOf(r).Approved {
				writeError(w, http.StatusForbidden, "this station isn't approved for control actions: viewing only (a site admin can approve it)")
				return
			}
			h(w, r)
		})
	}
}

// reauth checks the PIN a privileged action carries (PLAN.md §18:
// privileged actions ask for the PIN again). It writes the refusal.
func (s *Server) reauth(w http.ResponseWriter, r *http.Request, action, target, pin string) bool {
	u := userOf(r)
	if err := auth.CheckPIN(u, pin); err != nil {
		time.Sleep(300 * time.Millisecond)
		s.app.AuditAction(u, "pin-check", strings.TrimSpace(action+" "+target), "refused: PIN check failed", "")
		writeError(w, http.StatusUnauthorized, "PIN check failed: nothing was done")
		return false
	}
	return true
}

type meResponse struct {
	User        *historian.User `json:"user"`
	Station     Station         `json:"station"`
	IdleTimeout int             `json:"idle_timeout_s"`
}

func (s *Server) meOf(r *http.Request, u *historian.User) meResponse {
	return meResponse{User: u, Station: s.stationOf(r), IdleTimeout: int(s.idle.Seconds())}
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.meOf(r, s.sessionUser(r)))
}

// lockout tracks failed sign-ons per username.
type lockout struct {
	mu    sync.Mutex
	fails map[string][]time.Time
}

func (l *lockout) locked(name string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	var recent []time.Time
	for _, t := range l.fails[name] {
		if now.Sub(t) < lockoutFor {
			recent = append(recent, t)
		}
	}
	l.fails[name] = recent
	return len(recent) >= maxFailures
}

func (l *lockout) fail(name string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fails[name] = append(l.fails[name], now)
}

func (l *lockout) clear(name string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.fails, name)
}

// login signs on with username and PIN.
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		PIN      string `json:"pin"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	name, now := strings.TrimSpace(body.Username), time.Now().UTC()
	if s.locks.locked(name, now) {
		s.app.AuditAction(nil, "sign-on", name, "refused: locked out after repeated failures", "")
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("too many failed sign-ons for %s: try again in %v", name, lockoutFor))
		return
	}
	u, _ := s.app.Store().UserByName(r.Context(), name)
	if err := auth.CheckPIN(u, body.PIN); err != nil {
		time.Sleep(300 * time.Millisecond) // slow down guessing
		s.locks.fail(name, now)
		s.app.AuditAction(nil, "sign-on", name, "refused", "")
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	s.locks.clear(name)
	tok, err := auth.NewToken()
	if err == nil {
		err = s.app.Store().CreateSession(r.Context(), auth.HashToken(tok), u.ID, now.Add(s.idle))
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
	s.app.AuditAction(u, "sign-on", u.Username, "accepted", s.stationOf(r).Name)
	writeJSON(w, http.StatusOK, s.meOf(r, u))
}

// logout ends the session: the station goes back to viewing, never to a
// sign-on screen.
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.app.Store().DeleteSession(r.Context(), auth.HashToken(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, s.meOf(r, nil))
}

// operatorCodes are the commands an Operator may send (PLAN.md §18:
// sample a point now, bag samples). Everything else needs a Technician.
var operatorCodes = map[string]bool{"SampleNow": true, "RouteToBagPort": true, "RouteBagIn": true, "EndRoute": true}

// privilegedMode: taking a bank over, or clearing a last-resort limit,
// asks for the PIN again (and needs a Technician: not in operatorCodes).
func privilegedMode(oc app.OperatorCommand) bool {
	return oc.Code == "SetMode" && (oc.Mode == "manual" || oc.Mode == "maintenance") || oc.Code == "ClearLastResort"
}

// command: POST /api/commands with an app.OperatorCommand. 200 with the
// PLC's result (accepted or refused, with its reason); 400 for a malformed
// request; 504 when the PLC never acknowledged.
func (s *Server) command(w http.ResponseWriter, r *http.Request) {
	var body struct {
		app.OperatorCommand
		PIN string `json:"pin"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	oc := body.OperatorCommand
	if !operatorCodes[oc.Code] && !auth.Has(userOf(r), auth.RoleTechnician) {
		writeError(w, http.StatusForbidden, oc.Code+" needs the technician role")
		return
	}
	if privilegedMode(oc) && !s.reauth(w, r, oc.Code, oc.Bank+oc.Point, body.PIN) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	res, err := s.app.Operate(ctx, userOf(r), oc)
	switch {
	case errors.Is(err, app.ErrBadCommand):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, app.ErrNoAck):
		writeError(w, http.StatusGatewayTimeout, "no acknowledgement from the PLC: the request may not have been carried out")
	case err != nil:
		writeError(w, http.StatusBadGateway, err.Error())
	default:
		writeJSON(w, http.StatusOK, res)
	}
}

func (s *Server) auditLog(w http.ResponseWriter, r *http.Request) {
	q, err := parseQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	es, err := s.app.Store().Audit(r.Context(), q.limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if es == nil {
		es = []historian.AuditEntry{}
	}
	writeJSON(w, http.StatusOK, es)
}

func (s *Server) calibrations(w http.ResponseWriter, r *http.Request) {
	cs, err := s.app.Store().Calibrations(r.Context(), r.URL.Query().Get("bank"), 100)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if cs == nil {
		cs = []historian.Calibration{}
	}
	writeJSON(w, http.StatusOK, cs)
}

func (s *Server) recordCalibration(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Bank     string                        `json:"bank"`
		Gas      string                        `json:"gas"`
		Result   string                        `json:"result"`
		Note     string                        `json:"note"`
		Measured map[string]map[string]float64 `json:"measured"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	c, err := s.app.RecordCalibration(r.Context(), userOf(r), body.Bank, body.Gas, body.Result, body.Note, body.Measured)
	switch {
	case errors.Is(err, app.ErrBadCommand):
		writeError(w, http.StatusBadRequest, err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
	default:
		writeJSON(w, http.StatusOK, c)
	}
}
