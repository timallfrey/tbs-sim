package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/timallfrey/tbs-sim/internal/app"
	"github.com/timallfrey/tbs-sim/internal/auth"
	"github.com/timallfrey/tbs-sim/internal/historian"
)

// Operational settings (PLAN.md §15.1). Anyone may see them; changes need
// the kind's role at an approved station; approvals need a Site Admin who
// isn't the requester, and their PIN again.

func (s *Server) settingsView(w http.ResponseWriter, r *http.Request) {
	v, err := s.app.Settings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) settingChange(w http.ResponseWriter, r *http.Request) {
	var ch app.SettingChange
	if !decode(w, r, &ch) {
		return
	}
	if role := app.SettingRole(ch.Kind); !auth.Has(userOf(r), role) {
		writeError(w, http.StatusForbidden, "this setting needs the "+role+" role")
		return
	}
	req, err := s.app.RequestSetting(r.Context(), userOf(r), ch)
	if err != nil {
		writeSettingError(w, err)
		return
	}
	status := http.StatusOK
	if req.State == historian.ReqPending {
		status = http.StatusAccepted // waiting for a second person
	}
	writeJSON(w, status, req)
}

func (s *Server) settingDecide(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad request id")
			return
		}
		var body struct {
			PIN  string `json:"pin"`
			Note string `json:"note"`
		}
		if !decode(w, r, &body) {
			return
		}
		u := userOf(r)
		req, err := s.app.Store().OpRequest(r.Context(), id)
		if err != nil {
			writeError(w, http.StatusNotFound, "no such request")
			return
		}
		mine := req.RequestedBy == u.Username
		if (approve || !mine) && !auth.Has(u, auth.RoleSiteAdmin) {
			writeError(w, http.StatusForbidden, "approving or rejecting needs the site_admin role")
			return
		}
		if approve && !mine && !s.reauth(w, r, "setting-approve", req.Key, body.PIN) {
			return
		}
		if err := s.app.DecideSetting(r.Context(), u, id, approve, body.Note); err != nil {
			writeSettingError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"result": "done"})
	}
}

func writeSettingError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, app.ErrSecondPerson):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, app.ErrBadSetting):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, historian.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}
