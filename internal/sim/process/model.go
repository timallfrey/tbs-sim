package process

import (
	"fmt"
	"time"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
)

// Sim model parameters. These shape how the simulated plant behaves; they
// are not domain values and nothing outside the sim uses them.
const (
	flowLag         = 5 * time.Second  // tube/sample flow and vacuum response
	lineDelay       = 15 * time.Second // manifold → analyser cell transport
	cellLag         = 8 * time.Second  // analyser first-order response
	analyserBoot    = 20 * time.Second // comms return after power restore
	historyStep     = time.Second      // tube volume history resolution
	baseVacuumKPa   = 15               // nominal tube vacuum = base + perKm × length
	vacuumPerKmKPa  = 8
	deadheadVacKPa  = 85 // sample pump running with no route open
	calFlowLpm      = 1.5
	noiseFracOfSpan = 0.002             // analyser noise σ as a fraction of range span
	underRangeFrac  = 0.02              // analyser output may read this far below range min
	sensorNoiseFrac = 0.01              // flow/vacuum transmitter noise σ, fraction of reading
	upsFullRuntime  = 60.0              // minutes
	upsLowRuntime   = 10.0              // minutes
	gcFlushTime     = 90 * time.Second  // GC loop flush before it injects
	gcRunTime       = 150 * time.Second // GC injection → result
	gcNoiseFrac     = 0.01              // GC noise σ, fraction of reading
)

// Tube fault models.
const (
	blockedFlowFactor = 0.03
	blockedVacKPa     = 92
	leakFlowFactor    = 1.3
	leakVacKPa        = 2
	defaultLeakFrac   = 0.3 // fraction of air drawn in at the leak
	lowFlowFactor     = 0.15
	lowFlowVacFactor  = 1.1
)

// spanGas is the simulated span cylinder.
var spanGas = Composition{COPpm: 800, CO2Pct: 1.6, CH4Pct: 4.0, O2Pct: 0}

// zeroGas is the simulated zero cylinder (nitrogen).
var zeroGas = Composition{}

// benchAnalyser is the analyser fitted in a slot the bench's site config
// doesn't describe: a full-scale unit, so gas outside a low range never
// clamps on a slot only the PLC's new topology uses. Sim only.
func benchAnalyser(number int32) config.Analyser {
	return config.Analyser{
		ID: fmt.Sprintf("bench-analyser-%d", number), Model: "S715", Range: config.RangeSingle,
		Gases: map[config.Gas]config.GasRange{
			config.CO:  {Min: 0, Max: 10000, Unit: config.PPM},
			config.CO2: {Min: 0, Max: 20, Unit: config.Percent},
			config.CH4: {Min: 0, Max: 100, Unit: config.Percent},
			config.O2:  {Min: 0, Max: 25, Unit: config.Percent},
		},
		Number: int(number), Slot: int(number-1)%contract.MaxAnalysersPerBank + 1,
	}
}
