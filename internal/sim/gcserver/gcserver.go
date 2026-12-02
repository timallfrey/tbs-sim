// Package gcserver serves the bench GC's analyses over the PoC GC protocol
// (documented in internal/gcclient): GET /gc?after=N.
package gcserver

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/timallfrey/tbs-sim/internal/sim/process"
)

// GC is what the server needs from the bench GC.
type GC interface {
	Results(after int64) ([]process.GCResult, int64)
}

// Handler serves a GC's analyses. boot identifies this run of the GC.
func Handler(gc GC) http.Handler {
	boot := strconv.FormatInt(time.Now().UnixNano(), 36)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "GET only", http.StatusMethodNotAllowed)
			return
		}
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		res, latest := gc.Results(after)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"boot": boot, "latest": latest, "results": res})
	})
}
