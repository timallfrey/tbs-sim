package api

import (
	"net/http"

	"github.com/timallfrey/tbs-sim/internal/pid"
)

type pidIndex struct {
	Sheets   []pidSheetInfo `json:"sheets"`
	Problems []pid.Problem  `json:"problems"`
}

type pidSheetInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Bank string `json:"bank,omitempty"`
}

// pidList lists the P&ID sheets generated from the active config, and the
// result of the binding check (PLAN.md §17).
func (s *Server) pidList(w http.ResponseWriter, r *http.Request) {
	cfg := s.app.Config()
	sheets, err := pid.Sheets(cfg)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "P&ID generation failed: "+err.Error())
		return
	}
	out := pidIndex{Problems: pid.Check(cfg, sheets)}
	if out.Problems == nil {
		out.Problems = []pid.Problem{}
	}
	for _, sh := range sheets {
		out.Sheets = append(out.Sheets, pidSheetInfo{sh.ID, sh.Name, sh.Bank})
	}
	writeJSON(w, http.StatusOK, out)
}

// pidSheet serves one generated P&ID sheet ("overview" or "bank-<ID>").
func (s *Server) pidSheet(w http.ResponseWriter, r *http.Request) {
	cfg := s.app.Config()
	sheets, err := pid.Sheets(cfg)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "P&ID generation failed: "+err.Error())
		return
	}
	for _, sh := range sheets {
		if sh.ID == r.PathValue("sheet") {
			writeJSON(w, http.StatusOK, sh)
			return
		}
	}
	writeError(w, http.StatusNotFound, "no P&ID sheet "+r.PathValue("sheet"))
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
