package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/timallfrey/tbs-sim/internal/historian"
)

// The bench page (PoC only, PLAN.md §20): the HMI can see what the bench
// sim is running and start another scenario on it, optionally clearing
// the history first, so demos start clean. The server only passes requests
// to tbs-sim's bench API (its -bench URL); the app core knows nothing of
// it, and on a real PLC there's no bench and no page.

// WithBench sets tbs-sim's bench API URL ("" = no bench page).
func (s *Server) WithBench(url string) *Server {
	s.benchURL = strings.TrimSuffix(url, "/")
	return s
}

var benchHTTP = &http.Client{Timeout: 20 * time.Second}

// benchCall sends a request to the bench and returns its JSON answer.
func (s *Server) benchCall(ctx context.Context, method, path string, body any) (json.RawMessage, int, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.benchURL+path, rd)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := benchHTTP.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("bench sim not reachable: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(b, &e) == nil && e.Error != "" {
			return nil, resp.StatusCode, fmt.Errorf("bench sim: %s", e.Error)
		}
		return nil, resp.StatusCode, fmt.Errorf("bench sim answered %s", resp.Status)
	}
	return b, resp.StatusCode, nil
}

// benchInfo: GET /api/bench. {"available": false} without a bench sim.
func (s *Server) benchInfo(w http.ResponseWriter, r *http.Request) {
	if s.benchURL == "" {
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "error": "no bench sim configured (tbs-server -bench)"})
		return
	}
	b, _, err := s.benchCall(r.Context(), http.MethodGet, "", nil)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"available": true, "bench": b})
}

// benchRun: POST /api/bench/run. No sign-on needed: it's the PoC bench
// (audited as the signed-on user, or "bench page"). The sim switches
// first, then the history is cleared, so nothing from the old run lands
// after the clear.
func (s *Server) benchRun(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Scenario     string  `json:"scenario"`
		Speed        float64 `json:"speed"`
		Duration     string  `json:"duration"`
		KeepRunning  bool    `json:"keep_running"`
		ClearHistory bool    `json:"clear_history"`
	}
	if !decode(w, r, &body) {
		return
	}
	if s.benchURL == "" {
		writeError(w, http.StatusNotFound, "no bench sim configured")
		return
	}
	what := body.Scenario
	if what == "" {
		what = "fresh air"
	}
	user := benchUser(r)
	b, code, err := s.benchCall(r.Context(), http.MethodPost, "/run", map[string]any{
		"scenario": body.Scenario, "speed": body.Speed, "duration": body.Duration, "keep_running": body.KeepRunning,
	})
	if err != nil {
		s.app.AuditAction(user, "bench-run", what, "refused: "+err.Error(), "")
		if code == 0 {
			code = http.StatusBadGateway
		}
		writeError(w, code, err.Error())
		return
	}
	result := fmt.Sprintf("started at %g×", body.Speed)
	if body.ClearHistory {
		if err := s.app.ClearHistory(r.Context(), user, "new bench run: "+what); err != nil {
			s.app.AuditAction(user, "bench-run", what, result+"; history not cleared: "+err.Error(), "")
			writeError(w, http.StatusInternalServerError, "the sim started, but the history wasn't cleared: "+err.Error())
			return
		}
		result += ", history cleared"
	}
	s.app.AuditAction(user, "bench-run", what, result, "")
	writeJSON(w, http.StatusOK, map[string]any{"status": b, "cleared": body.ClearHistory})
}

// benchControl: POST /api/bench/{pause,resume,speed}.
func (s *Server) benchControl(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.benchURL == "" {
			writeError(w, http.StatusNotFound, "no bench sim configured")
			return
		}
		var body any
		detail := ""
		if action == "speed" {
			var sp struct {
				Speed float64 `json:"speed"`
			}
			if !decode(w, r, &sp) {
				return
			}
			body, detail = sp, fmt.Sprintf("%g×", sp.Speed)
		}
		b, code, err := s.benchCall(r.Context(), http.MethodPost, "/"+action, body)
		if err != nil {
			if code == 0 {
				code = http.StatusBadGateway
			}
			writeError(w, code, err.Error())
			return
		}
		s.app.AuditAction(benchUser(r), "bench-"+action, "bench sim", strings.TrimSpace("done "+detail), "")
		writeJSON(w, http.StatusOK, map[string]any{"status": b})
	}
}

// benchUser is who used the bench page: the signed-on user, else "bench page".
func benchUser(r *http.Request) *historian.User {
	if u := userOf(r); u != nil {
		return u
	}
	return &historian.User{Username: "bench page"}
}
