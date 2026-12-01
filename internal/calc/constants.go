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

// Coward diagram for methane in air (CH4 % on x, O2 % on y). The explosive
// region is the triangle LEL–UEL–nose; LEL and UEL lie on the air dilution
// line O2 = AirO2Pct × (1 − CH4/100).
// Source: PLAN.md §10 approximate vertices (LEL ~5 %, UEL ~15 % CH4 on the
// air line; nose ~6 % CH4 / ~12 % O2).
// VERIFY: all three vertices, and whether a curved (published) envelope is
// required instead of a triangle.
const (
	CowardLELCH4Pct  = 5.0
	CowardUELCH4Pct  = 15.0
	CowardNoseCH4Pct = 6.0
	CowardNoseO2Pct  = 12.0
)

// Coward inputs are clamped to the physical domain before classifying:
// CH4 below 0 (analyser noise) is taken as 0, and O2 above the air line is
// taken as on it. A methane/air/inert mixture can't hold more O2 than air
// diluted by its methane, so readings above the line are measurement
// tolerance. Without this, fresh air reading 21.0 % O2 would sit above the
// LEL–UEL edge (which lies on the air line) and misclassify as not
// explosive.
// VERIFY: this treatment, and whether readings well above the air line
// (e.g. > 0.5 % O2) should instead be flagged as suspect.

// Range cross-check: when both analysers are usable and the value is inside
// the low-range analyser's span, they should agree within this tolerance.
// Source: none yet; placeholder.
// VERIFY: tolerances per gas, and the overlap region to check in.
const (
	CrossCheckCOPpm  = 20.0
	CrossCheckCO2Pct = 0.1
	CrossCheckCH4Pct = 0.2
	CrossCheckO2Pct  = 0.3
)

// RestartPurgeMargin multiplies the longest tube transit in a bank to give the
// restart purge time (PLAN.md §4: "the longest-tube transit plus a margin").
//
// Source: none yet; placeholder chosen so the purge comfortably exceeds one
// tube volume.
// VERIFY: margin (and whether it should be a factor, a fixed time, or both).
const RestartPurgeMargin = 1.25
