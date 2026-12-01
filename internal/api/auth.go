package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/timallfrey/tbs-sim/internal/app"
	"github.com/timallfrey/tbs-sim/internal/auth"
	"github.com/timallfrey/tbs-sim/internal/historian"
)

const (
	sessionCookie = "tbs_session"
	sessionLife   = 12 * time.Hour
)

type ctxKey struct{}

// userOf returns the request's logged-in user (nil for anonymous viewers).
func userOf(r *http.Request) *historian.User {
	u, _ := r.Context().Value(ctxKey{}).(*historian.User)
	return u
}

// sessionUser resolves the session cookie, if any.
func (s *Server) sessionUser(r *http.Request) *historian.User {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil
	}
	u, err := s.app.Store().SessionUser(r.Context(), auth.HashToken(c.Value), time.Now().UTC())
	if err != nil {
		return nil
	}
	return u
}

// need wraps a handler with a role check: 401 without a usable session, 403
// without the role. Anonymous requests may view when PublicView is on.
func (s *Server) need(role string) func(http.HandlerFunc) http.HandlerFunc {
	return func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			u := s.sessionUser(r)
			switch {
			case auth.Has(u, role):
			case u == nil && role == auth.RoleView && s.publicView:
			case u == nil:
				writeError(w, http.StatusUnauthorized, "log in to do this")
				return
			default:
				writeError(w, http.StatusForbidden, "your account doesn't have the "+role+" permission")
				return
			}
			h(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, u)))
		}
	}
}

type meResponse struct {
	User       *historian.User `json:"user"`
	PublicView bool            `json:"public_view"`
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, meResponse{User: s.sessionUser(r), PublicView: s.publicView})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	u, _ := s.app.Store().UserByName(r.Context(), strings.TrimSpace(body.Username))
	if err := auth.CheckPassword(u, body.Password); err != nil {
		time.Sleep(300 * time.Millisecond) // slow down guessing
		s.app.AuditAction(nil, "login", body.Username, "refused", "")
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	tok, err := auth.NewToken()
	if err == nil {
		err = s.app.Store().CreateSession(r.Context(), auth.HashToken(tok), u.ID, time.Now().UTC().Add(sessionLife))
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode,
		MaxAge: int(sessionLife / time.Second), Secure: r.TLS != nil,
	})
	s.app.AuditAction(u, "login", u.Username, "accepted", "")
	writeJSON(w, http.StatusOK, meResponse{User: u, PublicView: s.publicView})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.app.Store().DeleteSession(r.Context(), auth.HashToken(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, meResponse{PublicView: s.publicView})
}

// command: POST /api/commands with an app.OperatorCommand. 200 with the
// PLC's result (accepted or refused, with its reason); 400 for a malformed
// request; 504 when the PLC never acknowledged.
func (s *Server) command(w http.ResponseWriter, r *http.Request) {
	var oc app.OperatorCommand
	if err := json.NewDecoder(r.Body).Decode(&oc); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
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
