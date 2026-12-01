package plc

import (
	"slices"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
)

// Hardware is what the PLC program knows from the hardware build: banks,
// which points and analysers are plumbed to each, and optional modules. It
// deliberately carries nothing app-only (names, tube lengths, ranges).
type Hardware struct {
	Topology  contract.Topology
	Analysers [contract.MaxAnalysers]AnalyserHW
	GCBank    [contract.MaxBanks]bool // bank can route to the GC pod
}

// AnalyserHW is one fitted analyser.
type AnalyserHW struct {
	Fitted bool
	Bank   int32 // bank number
	Slot   int32 // 1 or 2
}

// HardwareFromConfig derives the hardware build from a site config. On a
// real system this is fixed in the PLC program, not read from the app.
func HardwareFromConfig(c *config.Config) *Hardware {
	hw := &Hardware{Topology: *c.Topology()}
	for _, b := range c.Site.Banks {
		for _, a := range b.Analysers {
			hw.Analysers[a.Number-1] = AnalyserHW{Fitted: true, Bank: int32(b.Number), Slot: int32(a.Slot)}
		}
	}
	if c.Site.GCPod != nil {
		for _, id := range c.Site.GCPod.Banks {
			hw.GCBank[c.Bank(id).Number-1] = true
		}
	}
	return hw
}

// bankPoints returns the point numbers plumbed to bank number b, ascending.
func (hw *Hardware) bankPoints(b int32) []int32 {
	var pts []int32
	for i, pb := range hw.Topology.PointBank {
		if pb == b {
			pts = append(pts, int32(i+1))
		}
	}
	return pts
}

// slotAnalyser returns the analyser index (0-based) in bank b's slot s, or -1.
func (hw *Hardware) slotAnalyser(b, s int32) int {
	return slices.IndexFunc(hw.Analysers[:], func(a AnalyserHW) bool {
		return a.Fitted && a.Bank == b && a.Slot == s
	})
}
