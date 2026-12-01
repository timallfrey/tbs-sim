package calc

import (
	"errors"
	"math"
	"time"
)

// TubeVolumeL returns the internal volume of a tube in litres.
func TubeVolumeL(lengthM, boreMM float64) float64 {
	r := boreMM / 2                         // mm
	return math.Pi * r * r * lengthM / 1000 // mm²·m = 1e-6 m³ = 1e-3 L
}

// TubeTransit returns the time for gas to travel the full length of a tube:
// internal volume divided by purge flow.
//
// Assumes plug flow at the stated volumetric flow along the whole tube, with
// no correction for the gas expanding as tube pressure falls toward the
// vacuum end.
// VERIFY: whether a compressibility/vacuum correction is needed, and at what
// conditions the purge flow is measured.
func TubeTransit(lengthM, boreMM, purgeFlowLpm float64) (time.Duration, error) {
	if !(lengthM > 0) || !(boreMM > 0) {
		return 0, errors.New("tube length and bore must be positive")
	}
	if !(purgeFlowLpm > 0) {
		return 0, errors.New("purge flow must be positive")
	}
	minutes := TubeVolumeL(lengthM, boreMM) / purgeFlowLpm
	return time.Duration(minutes * float64(time.Minute)), nil
}

// RestartPurge returns the purge time needed after a trip, given the longest
// tube transit in the bank, rounded up to a whole second.
func RestartPurge(longestTransit time.Duration) time.Duration {
	d := time.Duration(float64(longestTransit) * RestartPurgeMargin)
	return (d + time.Second - 1).Truncate(time.Second)
}
