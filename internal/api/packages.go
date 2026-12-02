package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/timallfrey/tbs-sim/internal/app"
	"github.com/timallfrey/tbs-sim/internal/auth"
	"github.com/timallfrey/tbs-sim/internal/cfgpkg"
	"github.com/timallfrey/tbs-sim/internal/historian"
)

// Config packages (PLAN.md §15): the only way engineering config changes.
// Every route needs the engineer role.

func (s *Server) packageList(w http.ResponseWriter, r *http.Request) {
	ps, err := s.app.Store().ListPackages(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if ps == nil {
		ps = []historian.ConfigPackage{}
	}
	writeJSON(w, http.StatusOK, ps)
}

// packageImport takes the raw .tbspkg bytes as the request body.
func (s *Server) packageImport(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, cfgpkg.MaxSize))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "package: "+err.Error())
		return
	}
	rec, err := s.app.ImportPackage(r.Context(), userOf(r), data)
	if err != nil {
		writePackageError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, rec)
}

func pkgID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad package id")
		return 0, false
	}
	return id, true
}

func (s *Server) packageDetail(w http.ResponseWriter, r *http.Request) {
	id, ok := pkgID(w, r)
	if !ok {
		return
	}
	d, err := s.app.PackageDetail(r.Context(), id)
	if err != nil {
		writePackageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) packageApprove(w http.ResponseWriter, r *http.Request) {
	id, ok := pkgID(w, r)
	if !ok {
		return
	}
	if err := s.app.ApprovePackage(r.Context(), userOf(r), id); err != nil {
		writePackageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": "approved"})
}

// packageActivate asks for the user's password again: activation changes
// what the PLC runs (PLAN.md §18; a PIN from M5.6).
func (s *Server) packageActivate(w http.ResponseWriter, r *http.Request) {
	id, ok := pkgID(w, r)
	if !ok {
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	u := userOf(r)
	if err := auth.CheckPassword(u, body.Password); err != nil {
		time.Sleep(300 * time.Millisecond)
		s.app.AuditAction(u, "config-activate", "package #"+r.PathValue("id"), "refused: password check failed", "")
		writeError(w, http.StatusUnauthorized, "password check failed: activation not started")
		return
	}
	if err := s.app.ActivatePackage(r.Context(), u, id); err != nil {
		writePackageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": "activated"})
}

func writePackageError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, historian.ErrNotFound):
		writeError(w, http.StatusNotFound, "no such package")
	case errors.Is(err, app.ErrPackageRefused):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, app.ErrPackageState), errors.Is(err, app.ErrNotSafe), errors.Is(err, app.ErrActivating):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeError(w, http.StatusBadGateway, err.Error())
	}
}
