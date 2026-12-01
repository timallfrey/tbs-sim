package sim

import (
	"time"

	"github.com/timallfrey/tbs-sim/internal/watch"
)

// KindScenario marks a scenario event firing; other kinds come from watch.
const KindScenario = "scenario"

// Event is a watch event plus the sim time it happened at.
type Event struct {
	watch.Event
	Elapsed time.Duration
}

// Summary returns a one-line-per-bank status view.
func (s *Sim) Summary() []string { return s.watch.Summary(s.plc.Snapshot()) }
