package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/timallfrey/tbs-sim/internal/auth"
	"github.com/timallfrey/tbs-sim/internal/historian"
)

// Site user and station management (PLAN.md §18). A Site Admin manages
// site users below their own level; Engineer accounts are Norditech's and
// only an Engineer manages them. Every change is audited, and each asks for
// the acting user's PIN again.

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return false
	}
	return true
}

func (s *Server) userList(w http.ResponseWriter, r *http.Request) {
	us, err := s.app.Store().ListUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if us == nil {
		us = []historian.User{}
	}
	writeJSON(w, http.StatusOK, us)
}

// mayManage: the actor outranks the target, or is an Engineer.
func mayManage(actor, target *historian.User) bool {
	return auth.Level(actor) > auth.Level(target) || auth.Has(actor, auth.RoleEngineer)
}

// mayGrant: no one grants a role above their own.
func mayGrant(actor *historian.User, roles []string) error {
	for _, r := range roles {
		if auth.Rank(r) > auth.Level(actor) {
			return fmt.Errorf("you can't grant %s: it is above your own role", r)
		}
	}
	return nil
}

var username = func(s string) bool {
	if len(s) < 2 || len(s) > 32 {
		return false
	}
	return strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789._-") == ""
}

type userResult struct {
	User    historian.User `json:"user"`
	TempPIN string         `json:"temp_pin,omitempty"` // shown once; the user must change it at first sign-on
}

// userCreate makes a named account with a one-time PIN.
func (s *Server) userCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Roles       string `json:"roles"`
		PIN         string `json:"pin"` // the acting user's
	}
	if !decode(w, r, &body) {
		return
	}
	actor := userOf(r)
	roles, err := auth.ParseRoles(body.Roles)
	switch {
	case err != nil:
		writeError(w, http.StatusBadRequest, err.Error())
		return
	case !username(body.Username):
		writeError(w, http.StatusBadRequest, "username: 2–32 lower-case letters, digits, . _ -")
		return
	case strings.TrimSpace(body.DisplayName) == "":
		writeError(w, http.StatusBadRequest, "a name is required: accounts are named, never shared")
		return
	}
	if err := mayGrant(actor, roles); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if !s.reauth(w, r, "user-create", body.Username, body.PIN) {
		return
	}
	temp := auth.RandomPIN()
	h, _ := auth.HashPIN(temp)
	u := &historian.User{Username: body.Username, DisplayName: strings.TrimSpace(body.DisplayName), PasswordHash: h, Roles: roles, MustChangePIN: true}
	if err := s.app.Store().CreateUser(r.Context(), u); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, historian.ErrUserExists) {
			status = http.StatusConflict
		}
		writeError(w, status, err.Error())
		return
	}
	s.app.AuditAction(actor, "user-create", u.Username, "created", "roles: "+strings.Join(roles, ", "))
	writeJSON(w, http.StatusCreated, userResult{User: *u, TempPIN: temp})
}

func (s *Server) target(w http.ResponseWriter, r *http.Request) (*historian.User, bool) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad user id")
		return nil, false
	}
	u, err := s.app.Store().UserByID(r.Context(), int32(id))
	if err != nil {
		writeError(w, http.StatusNotFound, "no such user")
		return nil, false
	}
	actor := userOf(r)
	switch {
	case u.ID == actor.ID:
		writeError(w, http.StatusForbidden, "you can't change your own account here: ask another admin (change your PIN from your user menu)")
		return nil, false
	case !mayManage(actor, u):
		writeError(w, http.StatusForbidden, u.Username+" is at or above your level: Engineer accounts are managed by Norditech")
		return nil, false
	}
	return u, true
}

// userUpdate changes a user's name, roles or disabled state.
func (s *Server) userUpdate(w http.ResponseWriter, r *http.Request) {
	u, ok := s.target(w, r)
	if !ok {
		return
	}
	var body struct {
		DisplayName *string `json:"display_name"`
		Roles       *string `json:"roles"`
		Disabled    *bool   `json:"disabled"`
		PIN         string  `json:"pin"`
	}
	if !decode(w, r, &body) {
		return
	}
	actor := userOf(r)
	var changes []string
	next := *u
	if body.DisplayName != nil && strings.TrimSpace(*body.DisplayName) != u.DisplayName {
		next.DisplayName = strings.TrimSpace(*body.DisplayName)
		changes = append(changes, fmt.Sprintf("name %q → %q", u.DisplayName, next.DisplayName))
	}
	if body.Roles != nil {
		roles, err := auth.ParseRoles(*body.Roles)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := mayGrant(actor, roles); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		if !slices.Equal(roles, u.Roles) {
			next.Roles = roles
			changes = append(changes, fmt.Sprintf("roles [%s] → [%s]", strings.Join(u.Roles, ", "), strings.Join(roles, ", ")))
		}
	}
	if body.Disabled != nil && *body.Disabled != u.Disabled {
		next.Disabled = *body.Disabled
		changes = append(changes, map[bool]string{true: "disabled", false: "enabled"}[next.Disabled])
	}
	if len(changes) == 0 {
		writeJSON(w, http.StatusOK, userResult{User: *u})
		return
	}
	if !s.reauth(w, r, "user-update", u.Username, body.PIN) {
		return
	}
	if err := s.app.Store().UpdateUser(r.Context(), &next); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.app.AuditAction(actor, "user-update", u.Username, "changed", strings.Join(changes, "; "))
	writeJSON(w, http.StatusOK, userResult{User: next})
}

// userResetPIN gives a user a one-time PIN they must change at sign-on.
func (s *Server) userResetPIN(w http.ResponseWriter, r *http.Request) {
	u, ok := s.target(w, r)
	if !ok {
		return
	}
	var body struct {
		PIN string `json:"pin"`
	}
	if !decode(w, r, &body) || !s.reauth(w, r, "pin-reset", u.Username, body.PIN) {
		return
	}
	temp := auth.RandomPIN()
	h, _ := auth.HashPIN(temp)
	if err := s.app.Store().SetPIN(r.Context(), u.ID, h, true); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.app.AuditAction(userOf(r), "pin-reset", u.Username, "reset", "one-time PIN issued; sessions ended")
	u.MustChangePIN = true
	writeJSON(w, http.StatusOK, userResult{User: *u, TempPIN: temp})
}

// changePIN: a signed-on user sets their own PIN (old PIN, new PIN). This
// is how a reset account becomes usable again.
func (s *Server) changePIN(w http.ResponseWriter, r *http.Request) {
	u := s.sessionUser(r)
	if u == nil {
		writeError(w, http.StatusUnauthorized, "sign on to do this")
		return
	}
	var body struct {
		Old string `json:"old"`
		New string `json:"new"`
	}
	if !decode(w, r, &body) {
		return
	}
	if err := auth.CheckPIN(u, body.Old); err != nil {
		time.Sleep(300 * time.Millisecond)
		s.app.AuditAction(u, "pin-change", u.Username, "refused: old PIN wrong", "")
		writeError(w, http.StatusUnauthorized, "your current PIN is wrong")
		return
	}
	if body.New == body.Old {
		writeError(w, http.StatusBadRequest, "choose a different PIN")
		return
	}
	h, err := auth.HashPIN(body.New)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.app.Store().SetPIN(r.Context(), u.ID, h, false); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.app.AuditAction(u, "pin-change", u.Username, "changed", "sessions ended")
	// SetPIN ended the sessions: sign this one straight back on.
	tok, err := auth.NewToken()
	if err == nil {
		err = s.app.Store().CreateSession(r.Context(), auth.HashToken(tok), u.ID, time.Now().UTC().Add(s.idle))
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
	u.MustChangePIN = false
	writeJSON(w, http.StatusOK, s.meOf(r, u))
}

func (s *Server) stationList(w http.ResponseWriter, r *http.Request) {
	sts, err := s.app.Store().ListStations(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if sts == nil {
		sts = []historian.Station{}
	}
	writeJSON(w, http.StatusOK, sts)
}

// stationApprove approves the browser the request comes from for control
// actions: the Site Admin does it at the station itself.
func (s *Server) stationApprove(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
		PIN  string `json:"pin"`
	}
	if !decode(w, r, &body) {
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		writeError(w, http.StatusBadRequest, "name the station (e.g. Control room 1)")
		return
	}
	if !s.reauth(w, r, "station-approve", body.Name, body.PIN) {
		return
	}
	tok, err := auth.NewToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	actor := userOf(r)
	st := &historian.Station{Name: strings.TrimSpace(body.Name), TokenHash: auth.HashToken(tok), ApprovedBy: actor.Username, ApprovedAt: time.Now().UTC()}
	if err := s.app.Store().CreateStation(r.Context(), st); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{Name: stationCookie, Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Expires: time.Now().Add(stationLife)})
	s.app.AuditAction(actor, "station-approve", st.Name, "approved", r.RemoteAddr)
	writeJSON(w, http.StatusCreated, st)
}

func (s *Server) stationRevoke(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad station id")
		return
	}
	var body struct {
		PIN string `json:"pin"`
	}
	if !decode(w, r, &body) || !s.reauth(w, r, "station-revoke", "station #"+r.PathValue("id"), body.PIN) {
		return
	}
	if err := s.app.Store().RevokeStation(r.Context(), int32(id), time.Now().UTC()); err != nil {
		writeError(w, http.StatusNotFound, "no such station")
		return
	}
	s.app.AuditAction(userOf(r), "station-revoke", "station #"+r.PathValue("id"), "revoked", "")
	writeJSON(w, http.StatusOK, map[string]string{"result": "revoked"})
}
