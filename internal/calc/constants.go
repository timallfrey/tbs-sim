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

// Fire indicators (PLAN.md §10). N2 is taken by difference when not
// measured: N2 = 100 − O2 − CO2 − CH4 − CO (argon included, an
// assumption). O2 deficiency = (AirO2Pct / AirN2Pct) × N2 − O2, the classic
// 0.265 × N2 − O2.
// Source: standard mine-fire ratio definitions.
// VERIFY: formulas, the by-difference N2 assumption, whether Young's ratio
// uses CO2 in excess of fresh air (as here), and the validity thresholds.
const (
	AirN2Pct = 100 - AirO2Pct - AirCO2Pct // by difference, argon included

	// Ratios built on O2 deficiency are meaningless when the deficiency is
	// tiny (noise dominates): below this they are reported as not valid.
	FireRatioMinO2DeficiencyPct = 0.3
	// CO/CO2 needs some CO2 above fresh air to mean anything.
	FireRatioMinCO2ExcessPct = 0.05
)

// Trajectory toward the explosive zone (PLAN.md §10): a straight-line fit
// over a point's recent CH4/O2 readings, projected forward.
// Source: none; simple and explainable by design.
// VERIFY: minimum samples and span, and default horizons (set per alarm
// profile in the site config).
const (
	TrajectoryMinSamples    = 5
	TrajectoryMinSpanMin    = 30
	TrajectoryWindowSamples = 8 // fit over a point's last N valid readings
)

// RestartPurgeMargin multiplies the longest tube transit in a bank to give the
// restart purge time (PLAN.md §4: "the longest-tube transit plus a margin").
//
// Source: none yet; placeholder chosen so the purge comfortably exceeds one
// tube volume.
// VERIFY: margin (and whether it should be a factor, a fixed time, or both).
const RestartPurgeMargin = 1.25

// Combined combustibles (PLAN.md §10, "Ellicott"): the explosive triangle
// of a CH4 + CO + H2 mixture in air, from each gas's lower and upper
// explosive limits in air (% fuel) and its nose (the least O2 that can
// support an explosion, with the fuel % there), mixed by Le Chatelier's
// rule. Each gas's limits are on the air line; the nose is a point.
// Source: approximate values from the flammability literature for each
// gas in air at ambient conditions (CH4 as for the Coward triangle above).
// VERIFY: every value, the mixing rule (including Le Chatelier for the
// nose O2), and the domain team's preferred published method.
const (
	LELCOPct  = 12.5
	UELCOPct  = 74.0
	NoseCOPct = 13.5
	NoseCOO2  = 5.6

	LELH2Pct  = 4.0
	UELH2Pct  = 75.0
	NoseH2Pct = 4.2
	NoseH2O2  = 5.0
)

// Lab and GC results (PLAN.md §9, M6).
// Source: none yet; placeholders.
// VERIFY: all of these with the domain team and the lab.
const (
	// C2H4PresentPpm: ethylene at or above this is "present", a sign of
	// heating well advanced (it doesn't come from coal at low temperature).
	C2H4PresentPpm = 1.0
	// LabSumTolerancePct: a lab analysis whose gases don't add up to
	// 100 % within this is flagged (missing a gas, or a typing error).
	LabSumTolerancePct = 2.0
	// Lab versus analyser at fill: flagged when they differ by more than
	// the absolute tolerance or the fraction of the lab value, whichever
	// is larger.
	LabCheckCOPpm    = 5.0
	LabCheckCO2Pct   = 0.05
	LabCheckCH4Pct   = 0.1
	LabCheckO2Pct    = 0.3
	LabCheckFraction = 0.10
)
