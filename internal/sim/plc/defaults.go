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

// Safe defaults the PLC runs on when its retained parameters are missing or
// invalid (cold start, PLC swap): every fitted point enabled in point-number
// order, conservative timings, wide fault bands. RunningDefaults is set
// until the app pushes a valid block.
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

// defaultParams builds the safe-default block for a hardware build.
// ConfigVersion 0 means "no app config".
func defaultParams(hw *Hardware) contract.Params {
	var p contract.Params
	for i, fitted := range hw.Topology.BankFitted {
		if !fitted {
			continue
		}
		p.Bank[i] = defaultBank
		for order, n := range hw.bankPoints(int32(i + 1)) {
			pp := defaultTube
			pp.Enabled = true
			pp.SeqOrder = int32(order + 1)
			p.Point[n-1] = pp
		}
	}
	return p
}

func secs(s int32) time.Duration { return time.Duration(s) * time.Second }
