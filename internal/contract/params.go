package contract

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"math"
)

// Params is the parameter block (TBS_ParamStage / TBS_ParamActive): the only
// settings the app may change in the PLC. The app writes TBS_ParamStage and
// sends WriteParams. The PLC validates the whole block (Validate), and on
// success copies it to TBS_ParamActive, taking effect at the next point change.
type Params struct {
	ConfigVersion int32 // master config version; not covered by Checksum
	Bank          [MaxBanks]BankParams
	Point         [MaxPoints]PointParams
}

// BankParams are the per-bank sequencing and fault parameters.
type BankParams struct {
	FlushS            int32   // analyser line and cell flush per point
	StabiliseS        int32   // settle time before the read window
	ReadWindowS       int32   // averaging window
	RestartPurgeS     int32   // tube purge before resuming after a trip (app-computed)
	RestartStabiliseS int32   // analyser settle after the restart purge
	ManualTimeoutS    int32   // auto-return from Manual/Maintenance
	SampleFlowMinLpm  float32 // sample flow fault threshold
	SampleFlowDelayS  int32   // sample flow fault delay
}

// PointParams are the per-point sequencing and tube fault parameters.
type PointParams struct {
	Enabled         bool
	SeqOrder        int32 // 1..n position in the bank's sequence; every fitted point has one
	Priority        int32 // 1 = normal; N ≥ 2 = also sampled every N slots
	PurgeFlowMinLpm float32
	PurgeFlowMaxLpm float32
	PurgeVacMinKPa  float32
	PurgeVacMaxKPa  float32
	TubeFaultDelayS int32
}

// Topology is what the PLC program knows from the hardware build. It is not a
// tag; Validate needs it to check a parameter block against the plumbing.
type Topology struct {
	BankFitted [MaxBanks]bool
	PointBank  [MaxPoints]int32 // bank number of each point; 0 = point not fitted
}

// PointsInBank returns the number of fitted points in bank number b.
func (t *Topology) PointsInBank(b int32) int {
	n := 0
	for _, pb := range t.PointBank {
		if pb == b {
			n++
		}
	}
	return n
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
)

// ParamError is one reason a parameter block was rejected.
type ParamError struct {
	Field string // e.g. "Point[3].PurgeFlowMinLpm"
	Msg   string
}

func (e ParamError) Error() string { return e.Field + ": " + e.Msg }

// Validate checks the block against the write guards and the topology. The
// PLC runs this before accepting WriteParams; the app runs it before sending.
func (p *Params) Validate(t *Topology) []ParamError {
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

	for i := range p.Bank {
		if !t.BankFitted[i] {
			continue
		}
		b := &p.Bank[i]
		f := fmt.Sprintf("Bank[%d].", i)
		check(f+"FlushS", float64(b.FlushS), LimitFlushS)
		check(f+"StabiliseS", float64(b.StabiliseS), LimitStabiliseS)
		check(f+"ReadWindowS", float64(b.ReadWindowS), LimitReadWindowS)
		check(f+"RestartPurgeS", float64(b.RestartPurgeS), LimitRestartPurgeS)
		check(f+"RestartStabiliseS", float64(b.RestartStabiliseS), LimitRestartStabiliseS)
		check(f+"ManualTimeoutS", float64(b.ManualTimeoutS), LimitManualTimeoutS)
		check(f+"SampleFlowMinLpm", float64(b.SampleFlowMinLpm), LimitSampleFlowLpm)
		check(f+"SampleFlowDelayS", float64(b.SampleFlowDelayS), LimitFaultDelayS)
	}

	var seen [MaxBanks][MaxPoints + 1]bool // seen[bank][seqOrder]
	for i := range p.Point {
		pt := &p.Point[i]
		f := fmt.Sprintf("Point[%d].", i)
		bank := t.PointBank[i]
		if bank == 0 {
			if pt.Enabled {
				bad(f+"Enabled", "point is not fitted")
			}
			continue
		}
		if bank < 1 || bank > MaxBanks || !t.BankFitted[bank-1] {
			bad(f+"Bank", "topology puts point in unfitted bank %d", bank)
			continue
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
	}
	return errs
}

// BankParamWords and PointParamWords are the number of checksum words per element.
const (
	BankParamWords  = 8
	PointParamWords = 8
	ParamWords      = MaxBanks*BankParamWords + MaxPoints*PointParamWords
)

// Words returns the canonical encoding the checksum is computed over. The PLC
// implementation must produce the same sequence:
//
//   - every member becomes one 32-bit word: BOOL → 0 or 1, DINT → its two's
//     complement bits, REAL → its IEEE 754 bits;
//   - order is Bank[0..3] then Point[0..39], members in declaration order;
//   - ConfigVersion is excluded, so the checksum describes content only.
func (p *Params) Words() []uint32 {
	w := make([]uint32, 0, ParamWords)
	for i := range p.Bank {
		b := &p.Bank[i]
		w = append(w,
			uint32(b.FlushS),
			uint32(b.StabiliseS),
			uint32(b.ReadWindowS),
			uint32(b.RestartPurgeS),
			uint32(b.RestartStabiliseS),
			uint32(b.ManualTimeoutS),
			math.Float32bits(b.SampleFlowMinLpm),
			uint32(b.SampleFlowDelayS),
		)
	}
	for i := range p.Point {
		pt := &p.Point[i]
		w = append(w,
			boolWord(pt.Enabled),
			uint32(pt.SeqOrder),
			uint32(pt.Priority),
			math.Float32bits(pt.PurgeFlowMinLpm),
			math.Float32bits(pt.PurgeFlowMaxLpm),
			math.Float32bits(pt.PurgeVacMinKPa),
			math.Float32bits(pt.PurgeVacMaxKPa),
			uint32(pt.TubeFaultDelayS),
		)
	}
	return w
}

// Checksum is CRC-32 (IEEE 802.3, as in zlib) over Words, each word
// little-endian, reported as a DINT.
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
