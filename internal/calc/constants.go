// Package calc holds the safety-relevant calculations. Every domain constant
// lives in this file, with its source and a VERIFY marker until the domain
// team signs it off (CLAUDE.md, PLAN.md §10).
package calc

// Fresh air composition (dry air at sea level).
// Source: standard dry air composition; PLAN.md §10 uses 20.95 % O2 for the
// Coward air line.
// VERIFY: values (and whether a site-specific ambient CO2 is wanted).
const (
	AirO2Pct  = 20.95
	AirCO2Pct = 0.04
)

// RestartPurgeMargin multiplies the longest tube transit in a bank to give the
// restart purge time (PLAN.md §4: "the longest-tube transit plus a margin").
//
// Source: none yet; placeholder chosen so the purge comfortably exceeds one
// tube volume.
// VERIFY: margin (and whether it should be a factor, a fixed time, or both).
const RestartPurgeMargin = 1.25
