//go:build race

package app

// raceEnabled is true under the race detector, which slows everything
// enough to break the end-to-end scenarios' wall-clock timing.
const raceEnabled = true
