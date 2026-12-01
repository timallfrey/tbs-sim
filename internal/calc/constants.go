// Package calc holds the safety-relevant calculations. Every domain constant
// lives in this file, with its source and a VERIFY marker until the domain
// team signs it off (CLAUDE.md, PLAN.md §10).
package calc

// RestartPurgeMargin multiplies the longest tube transit in a bank to give the
// restart purge time (PLAN.md §4: "the longest-tube transit plus a margin").
//
// Source: none yet; placeholder chosen so the purge comfortably exceeds one
// tube volume.
// VERIFY: margin (and whether it should be a factor, a fixed time, or both).
const RestartPurgeMargin = 1.25
