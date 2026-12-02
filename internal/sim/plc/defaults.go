package plc

import (
	"time"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

// PLC program constants: part of the PLC program, not parameters.
const (
	ScanPeriod          = 100 * time.Millisecond
	HeartbeatPeriod     = time.Second
	AppHeartbeatTimeout = 15 * time.Second // VERIFY: engineering choice, review with the PLC design
)

// Safe defaults the PLC runs on when its retained parameters are invalid
// but their topology is good: every fitted point enabled in point-number
// order, conservative timings, wide fault bands. RunningDefaults is set
// until the app pushes a valid block. With no valid topology at all the PLC
// is Unconfigured and samples nothing (it can't know what is plumbed).
//
// VERIFY: every value here is a placeholder (PLAN.md §12). The restart purge
// default is deliberately long because the PLC doesn't know tube lengths.
var defaultBank = contract.BankParams{
	FlushS:            60,
	StabiliseS:        20,
	ReadWindowS:       10,
	RestartPurgeS:     7200,
	RestartStabiliseS: 300,
	ManualTimeoutS:    1800,
	SampleFlowMinLpm:  0.5,
	SampleFlowDelayS:  15,
}

var defaultTube = contract.PointParams{
	Priority:        1,
	PurgeFlowMinLpm: 0.2,
	PurgeFlowMaxLpm: 10,
	PurgeVacMinKPa:  1,
	PurgeVacMaxKPa:  95,
	TubeFaultDelayS: 300,
}

// defaultParams keeps a block's topology and replaces everything else with
// safe defaults: every fitted point enabled in point-number order, default
// timings and bands. ConfigVersion 0 means "no app config". Last-resort
// limits are off: the PLC has no limits of its own to fall back on
// (PLAN.md §12).
func defaultParams(topo *contract.Params) contract.Params {
	var p contract.Params
	p.Site.Options = topo.Site.Options
	for i := range topo.Bank {
		t := &topo.Bank[i]
		if !t.Fitted {
			continue
		}
		b := defaultBank
		b.Fitted, b.AnalyserFitted, b.Options, b.CrossoverBank, b.PurgePumps = true, t.AnalyserFitted, t.Options, t.CrossoverBank, t.PurgePumps
		p.Bank[i] = b
		for order, n := range topo.Topology().BankPoints(int32(i + 1)) {
			pp := defaultTube
			pp.Enabled = true
			pp.SeqOrder = int32(order + 1)
			pp.Fitted, pp.Bank, pp.PurgeGroup = true, int32(i+1), topo.Point[n-1].PurgeGroup
			p.Point[n-1] = pp
		}
	}
	return p
}

func secs(s int32) time.Duration { return time.Duration(s) * time.Second }
