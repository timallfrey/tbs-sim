package api

import (
	"net/http"

	"github.com/timallfrey/tbs-sim/internal/layout"
)

// WithLayouts sets the directory layout files are read from.
func (s *Server) WithLayouts(dir string) *Server {
	s.layoutDir = dir
	return s
}

// layout serves a bank's System Maintenance mimic layout, resolved for that
// bank (generators expanded, binds checked, optional equipment settled).
func (s *Server) layout(w http.ResponseWriter, r *http.Request) {
	cfg := s.app.Config()
	b := cfg.Bank(r.PathValue("bank"))
	if b == nil {
		writeError(w, http.StatusNotFound, "unknown bank "+r.PathValue("bank"))
		return
	}
	name := b.Layout
	if name == "" {
		name = "standard"
	}
	dir := s.layoutDir
	if dir == "" {
		dir = "layouts"
	}
	f, err := layout.Load(dir, name)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	res, err := layout.Resolve(f, cfg, b.ID)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "layout "+name+" doesn't fit bank "+b.ID+": "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// calGases serves a bank's cal gases and their expected compositions.
func (s *Server) calGases(w http.ResponseWriter, r *http.Request) {
	gs, err := s.app.CalGases(r.PathValue("bank"))
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, gs)
}
