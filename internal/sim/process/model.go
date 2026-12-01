package process

import "time"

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
	noiseFracOfSpan = 0.002 // analyser noise σ as a fraction of range span
	underRangeFrac  = 0.02  // analyser output may read this far below range min
	sensorNoiseFrac = 0.01  // flow/vacuum transmitter noise σ, fraction of reading
	upsFullRuntime  = 60.0  // minutes
	upsLowRuntime   = 10.0  // minutes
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
