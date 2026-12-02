package contract

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"math"
)

// Topology is a convenience view of the topology members of a parameter
// block (PLAN.md §4.2): which bank slots are fitted and which bank each
// point number belongs to.
type Topology struct {
	BankFitted [MaxBanks]bool
	PointBank  [MaxPoints]int32 // bank number of each point; 0 = point not fitted
}

// Topology returns the block's topology view.
func (p *Params) Topology() *Topology {
	var t Topology
	for i := range p.Bank {
		t.BankFitted[i] = p.Bank[i].Fitted
	}
	for i := range p.Point {
		if p.Point[i].Fitted {
			t.PointBank[i] = p.Point[i].Bank
		}
	}
	return &t
}

// PointsInBank returns the number of fitted points in bank number b.
func (t *Topology) PointsInBank(b int32) int { return len(t.BankPoints(b)) }

// BankPoints returns the point numbers in bank number b, ascending.
func (t *Topology) BankPoints(b int32) []int32 {
	var pts []int32
	for i, pb := range t.PointBank {
		if pb == b {
			pts = append(pts, int32(i+1))
		}
	}
	return pts
}

// SameTopology reports whether two blocks describe the same plant: the
// same fitted banks, analysers, options, crossovers, purge pumps, point
// assignments and site options. Changing the topology of a running PLC has its own rule
// (PLAN.md §12): every bank in Auto, then a full restart.
func (p *Params) SameTopology(q *Params) bool {
	for i := range p.Bank {
		a, b := &p.Bank[i], &q.Bank[i]
		if a.Fitted != b.Fitted || a.AnalyserFitted != b.AnalyserFitted || a.Options != b.Options ||
			a.CrossoverBank != b.CrossoverBank || a.PurgePumps != b.PurgePumps {
			return false
		}
	}
	for i := range p.Point {
		a, b := &p.Point[i], &q.Point[i]
		if a.Fitted != b.Fitted || a.Bank != b.Bank || a.PurgeGroup != b.PurgeGroup {
			return false
		}
	}
	return p.Site.Options == q.Site.Options
}

// HasOption reports whether bank number b has an optional item fitted.
func (p *Params) HasOption(b int32, option int32) bool {
	if b < 1 || b > MaxBanks {
		return false
	}
	bp := &p.Bank[b-1]
	return bp.Fitted && bp.Options&option != 0
}

// Limit is an inclusive range a parameter must fall in for the PLC to accept it.
type Limit struct{ Min, Max float64 }

// Contains reports whether v is within the limit.
func (l Limit) Contains(v float64) bool { return v >= l.Min && v <= l.Max }

func (l Limit) String() string { return fmt.Sprintf("[%g, %g]", l.Min, l.Max) }

// PLC write guards. These are sanity bounds that stop a corrupt or absurd
// write, not recommended process values.
// VERIFY: bounds to be reviewed with the domain team (PLAN.md §12).
var (
	LimitFlushS            = Limit{1, 3600}
	LimitStabiliseS        = Limit{0, 3600}
	LimitReadWindowS       = Limit{1, 600}
	LimitRestartPurgeS     = Limit{0, 21600}
	LimitRestartStabiliseS = Limit{0, 3600}
	LimitManualTimeoutS    = Limit{60, 14400}
	LimitSampleFlowLpm     = Limit{0, 20}
	LimitPurgeFlowLpm      = Limit{0, 20}
	LimitVacuumKPa         = Limit{0, 101}
	LimitFaultDelayS       = Limit{0, 3600}
	LimitPriority          = Limit{1, MaxPoints}
	// Last-resort limits (PLAN.md §19): bounds a limit can be set to at all.
	LimitLRCOPpm   = Limit{1, 10000}
	LimitLRCH4Pct  = Limit{0.1, 100}
	LimitLRO2Pct   = Limit{1, 20.9}
	LimitLRHystCO  = Limit{0, 1000}
	LimitLRHystCH4 = Limit{0, 10}
	LimitLRHystO2  = Limit{0, 5}
	LimitLRMinOnS  = Limit{0, 3600}
)

// AllLRGases is every LRGas bit; AllSiteOptions every SiteOption bit.
const (
	AllLRGases     = LRCO | LRCH4 | LRO2
	AllSiteOptions = SiteOptionLRBeacon
)

// AllOptions is every BankOption bit.
const AllOptions = OptionBagIn | OptionBagOut | OptionGC | OptionCrossover | OptionCalZero |
	OptionSpanCO | OptionSpanCO2 | OptionSpanCH4 | OptionAirAnalyserRm | OptionAirPumpRm

// ParamError is one reason a parameter block was rejected.
type ParamError struct {
	Field string // e.g. "Point[3].PurgeFlowMinLpm"
	Msg   string
}

func (e ParamError) Error() string { return e.Field + ": " + e.Msg }

// Validate checks the block against the write guards and its own topology.
// The PLC runs this before accepting WriteParams; the app runs it before
// sending. Values of unfitted banks and points other than their topology
// are ignored.
func (p *Params) Validate() []ParamError {
	var errs []ParamError
	bad := func(field, format string, args ...any) {
		errs = append(errs, ParamError{field, fmt.Sprintf(format, args...)})
	}
	check := func(field string, v float64, l Limit) {
		if math.IsNaN(v) || !l.Contains(v) {
			bad(field, "%g outside %s", v, l)
		}
	}

	if p.ConfigVersion < 1 {
		bad("ConfigVersion", "must be >= 1")
	}
	t := p.Topology()
	if t.BankFitted == [MaxBanks]bool{} {
		bad("Bank", "no bank fitted")
	}

	for i := range p.Bank {
		b := &p.Bank[i]
		f := fmt.Sprintf("Bank[%d].", i)
		if !b.Fitted {
			continue
		}
		check(f+"FlushS", float64(b.FlushS), LimitFlushS)
		check(f+"StabiliseS", float64(b.StabiliseS), LimitStabiliseS)
		check(f+"ReadWindowS", float64(b.ReadWindowS), LimitReadWindowS)
		check(f+"RestartPurgeS", float64(b.RestartPurgeS), LimitRestartPurgeS)
		check(f+"RestartStabiliseS", float64(b.RestartStabiliseS), LimitRestartStabiliseS)
		check(f+"ManualTimeoutS", float64(b.ManualTimeoutS), LimitManualTimeoutS)
		check(f+"SampleFlowMinLpm", float64(b.SampleFlowMinLpm), LimitSampleFlowLpm)
		check(f+"SampleFlowDelayS", float64(b.SampleFlowDelayS), LimitFaultDelayS)
		if !b.AnalyserFitted[0] {
			bad(f+"AnalyserFitted", "a fitted bank needs an analyser in slot 1")
		}
		if b.PurgePumps < 1 || b.PurgePumps > MaxPurgePumps {
			bad(f+"PurgePumps", "%d outside [1, %d]", b.PurgePumps, MaxPurgePumps)
		}
		if b.Options&^AllOptions != 0 {
			bad(f+"Options", "unknown option bits %#x", b.Options&^AllOptions)
		}
		cross := b.CrossoverBank
		switch {
		case b.Options&OptionCrossover == 0 && cross != 0:
			bad(f+"CrossoverBank", "set without the crossover option")
		case b.Options&OptionCrossover != 0 && (cross < 1 || cross > MaxBanks || cross == int32(i+1) || !p.Bank[cross-1].Fitted):
			bad(f+"CrossoverBank", "%d is not another fitted bank", cross)
		}
		if t.PointsInBank(int32(i+1)) == 0 {
			bad(f+"Fitted", "a fitted bank needs at least one point")
		}
	}

	var seen [MaxBanks][MaxPoints + 1]bool // seen[bank][seqOrder]
	var lastBank int32
	for i := range p.Point {
		pt := &p.Point[i]
		f := fmt.Sprintf("Point[%d].", i)
		if !pt.Fitted {
			if pt.Enabled {
				bad(f+"Enabled", "point is not fitted")
			}
			if pt.Bank != 0 {
				bad(f+"Bank", "unfitted point assigned to bank %d", pt.Bank)
			}
			continue
		}
		bank := pt.Bank
		if bank < 1 || bank > MaxBanks || !p.Bank[bank-1].Fitted {
			bad(f+"Bank", "point in unfitted bank %d", bank)
			continue
		}
		// Each bank's points are one block, banks in order (the IO layout rule).
		if bank < lastBank {
			bad(f+"Bank", "bank %d after bank %d: each bank's points must be one consecutive block, in bank order", bank, lastBank)
		}
		lastBank = max(lastBank, bank)
		if g := pt.PurgeGroup; g < 1 || g > p.Bank[bank-1].PurgePumps {
			bad(f+"PurgeGroup", "%d outside bank %d's purge pumps [1, %d]", g, bank, p.Bank[bank-1].PurgePumps)
		}
		n := t.PointsInBank(bank)
		if pt.SeqOrder < 1 || int(pt.SeqOrder) > n {
			bad(f+"SeqOrder", "%d outside [1, %d]", pt.SeqOrder, n)
		} else if seen[bank-1][pt.SeqOrder] {
			bad(f+"SeqOrder", "%d used twice in bank %d", pt.SeqOrder, bank)
		} else {
			seen[bank-1][pt.SeqOrder] = true
		}
		check(f+"Priority", float64(pt.Priority), LimitPriority)
		check(f+"PurgeFlowMinLpm", float64(pt.PurgeFlowMinLpm), LimitPurgeFlowLpm)
		check(f+"PurgeFlowMaxLpm", float64(pt.PurgeFlowMaxLpm), LimitPurgeFlowLpm)
		if pt.PurgeFlowMinLpm > pt.PurgeFlowMaxLpm {
			bad(f+"PurgeFlowMinLpm", "greater than PurgeFlowMaxLpm")
		}
		check(f+"PurgeVacMinKPa", float64(pt.PurgeVacMinKPa), LimitVacuumKPa)
		check(f+"PurgeVacMaxKPa", float64(pt.PurgeVacMaxKPa), LimitVacuumKPa)
		if pt.PurgeVacMinKPa > pt.PurgeVacMaxKPa {
			bad(f+"PurgeVacMinKPa", "greater than PurgeVacMaxKPa")
		}
		check(f+"TubeFaultDelayS", float64(pt.TubeFaultDelayS), LimitFaultDelayS)
		if pt.LREnabled {
			if pt.LRApply == 0 || pt.LRApply&^AllLRGases != 0 {
				bad(f+"LRApply", "%#x: last-resort limits enabled with no (or unknown) gases", pt.LRApply)
			}
			if pt.LRApply&LRCO != 0 {
				check(f+"LRCOHiHiPpm", float64(pt.LRCOHiHiPpm), LimitLRCOPpm)
			}
			if pt.LRApply&LRCH4 != 0 {
				check(f+"LRCH4HiHiPct", float64(pt.LRCH4HiHiPct), LimitLRCH4Pct)
			}
			if pt.LRApply&LRO2 != 0 {
				check(f+"LRO2LoLoPct", float64(pt.LRO2LoLoPct), LimitLRO2Pct)
			}
		}
	}

	st := &p.Site
	if st.Options&^AllSiteOptions != 0 {
		bad("Site.Options", "unknown option bits %#x", st.Options&^AllSiteOptions)
	}
	check("Site.LRHystCOPpm", float64(st.LRHystCOPpm), LimitLRHystCO)
	check("Site.LRHystCH4Pct", float64(st.LRHystCH4Pct), LimitLRHystCH4)
	check("Site.LRHystO2Pct", float64(st.LRHystO2Pct), LimitLRHystO2)
	check("Site.LRMinOnS", float64(st.LRMinOnS), LimitLRMinOnS)
	return errs
}

// LRApplies returns the last-resort limits that apply to point n (1-based).
func (p *Params) LRApplies(n int32) int32 {
	if n < 1 || n > MaxPoints {
		return 0
	}
	pt := &p.Point[n-1]
	if !pt.Fitted || !pt.LREnabled {
		return 0
	}
	return pt.LRApply & AllLRGases
}

// ValidTopology reports whether the block's topology alone is usable: the
// PLC keeps a retained topology whose timings are bad (running on default
// timings), but without a valid topology it can sample nothing.
func (p *Params) ValidTopology() bool {
	q := *p
	q.ConfigVersion = 1
	for i := range q.Bank {
		if q.Bank[i].Fitted {
			q.Bank[i] = withTopology(defaultBankValues, &q.Bank[i])
		}
	}
	q.Site = SiteParams{Options: p.Site.Options}
	var order [MaxBanks + 1]int32
	for i := range q.Point {
		if pt := q.Point[i]; pt.Fitted {
			q.Point[i] = defaultPointValues
			q.Point[i].Fitted, q.Point[i].Bank, q.Point[i].PurgeGroup = true, pt.Bank, pt.PurgeGroup
			if pt.Bank >= 1 && pt.Bank <= MaxBanks {
				order[pt.Bank]++
				q.Point[i].SeqOrder = order[pt.Bank] // sequence order isn't topology
			}
		}
	}
	return len(q.Validate()) == 0
}

// Values that pass the write guards, used only by ValidTopology to judge
// the topology on its own.
var (
	defaultBankValues  = BankParams{FlushS: 1, ReadWindowS: 1, ManualTimeoutS: 60}
	defaultPointValues = PointParams{Priority: 1}
)

func withTopology(v BankParams, t *BankParams) BankParams {
	v.Fitted, v.AnalyserFitted, v.Options, v.CrossoverBank, v.PurgePumps = t.Fitted, t.AnalyserFitted, t.Options, t.CrossoverBank, t.PurgePumps
	return v
}

// Checksum is CRC-32 (IEEE 802.3, as in zlib) over Words, each word
// little-endian, reported as a DINT. ConfigVersion is not covered, so the
// checksum describes content only.
func (p *Params) Checksum() int32 {
	words := p.Words()
	buf := make([]byte, 4*len(words))
	for i, w := range words {
		binary.LittleEndian.PutUint32(buf[4*i:], w)
	}
	return int32(crc32.ChecksumIEEE(buf))
}

func boolWord(b bool) uint32 {
	if b {
		return 1
	}
	return 0
}
