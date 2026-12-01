package api

import "net/http"

// layout serves a bank's System Maintenance mimic layout (Phase C).
func (s *Server) layout(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, "no layout for bank "+r.PathValue("bank"))
}
