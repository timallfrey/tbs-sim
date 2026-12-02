package plc

import (
	"slices"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

// Hardware is the plant the standard program drives, derived from the
// active parameter block's topology (HardwareFromParams): banks, which
// points, analysers, devices and instruments are fitted, and how they're
// plumbed. It carries nothing app-only (names, tube lengths, ranges, alarm
// levels for gases).
type Hardware struct {
	Topology  contract.Topology
	Analysers [contract.MaxAnalysers]AnalyserHW
	Devices   [contract.MaxDevices]DeviceHW // indexed like TBS_Device
	Analogs   [contract.MaxAnalogs]AnalogHW // indexed like TBS_Analog
}

// AnalyserHW is one fitted analyser.
type AnalyserHW struct {
	Fitted bool
	Bank   int32 // bank number
	Slot   int32 // 1 or 2
}

// DeviceHW is one fitted device (Kind 0 = slot unused).
type DeviceHW struct {
	Kind   contract.DeviceKind
	Bank   int32
	Point  int32           // point valves
	Gas    contract.CalGas // cal and reference-air valves
	Group  int32           // purge pumps
	Points []int32         // purge pumps: points served
	Target int32           // crossover: the other bank
	HasFb  bool
}

// AnalogHW is one fitted instrument and its PLC alarm limits.
type AnalogHW struct {
	Kind   contract.AnalogKind
	Bank   int32
	Group  int32
	Role   string // sample_line, mass_flow, purge, analyser_room, electrical_room
	Limits Limits
}

// Limits are an instrument's alarm limits (nil = none).
type Limits struct {
	LowAlarm, LowWarn, HighWarn, HighAlarm *float32
}

// HardwareFromParams derives the plant the standard program drives from
// the topology in a parameter block (PLAN.md §4.2). Numbers follow the IO
// layout rule (contract numbering.go), so the same IO is always the same
// device; anything the block doesn't fit is left as Kind 0 (not fitted),
// never a fault.
func HardwareFromParams(prm *contract.Params) *Hardware {
	hw := &Hardware{Topology: *prm.Topology()}
	for i := range prm.Bank {
		bp := &prm.Bank[i]
		if !bp.Fitted {
			continue
		}
		b := int32(i + 1)
		for s := range int32(contract.MaxAnalysersPerBank) {
			if bp.AnalyserFitted[s] {
				hw.Analysers[contract.AnalyserNumber(b, s+1)-1] = AnalyserHW{Fitted: true, Bank: b, Slot: s + 1}
			}
		}
		for _, sd := range contract.StandardBankDevices {
			if !prm.DeviceFitted(b, sd) {
				continue
			}
			h := DeviceHW{Kind: sd.Kind, Bank: b, Gas: sd.Gas, Group: sd.Group, HasFb: sd.HasFb}
			if sd.Kind == contract.DevicePurgePump {
				for n := range prm.Point {
					if pp := &prm.Point[n]; pp.Fitted && pp.Bank == b && pp.PurgeGroup == sd.Group {
						h.Points = append(h.Points, int32(n+1))
					}
				}
			}
			if sd.Kind == contract.DeviceCrossover {
				h.Target = bp.CrossoverBank
			}
			hw.Devices[contract.BankDeviceNumber(b, sd.Pos)-1] = h
		}
		an := func(a contract.BankAnalog, h AnalogHW) {
			h.Bank, h.Limits = b, defaultLimits[h.Role]
			hw.Analogs[contract.BankAnalogNumber(b, a)-1] = h
		}
		an(contract.BankAnSampleVacuum, AnalogHW{Kind: contract.AnalogVacuum, Role: "sample_line"})
		an(contract.BankAnMassFlow, AnalogHW{Kind: contract.AnalogMassFlow, Role: "mass_flow"})
		for g := range bp.PurgePumps {
			an(contract.BankAnPurgeVacuum1+contract.BankAnalog(g), AnalogHW{Kind: contract.AnalogVacuum, Group: g + 1, Role: "purge"})
		}
	}
	for n := range prm.Point {
		if pp := &prm.Point[n]; pp.Fitted {
			hw.Devices[contract.PointValveDevice(int32(n+1))-1] = DeviceHW{Kind: contract.DevicePointValve, Bank: pp.Bank, Point: int32(n + 1)}
		}
	}
	if prm.Site.Options&contract.SiteOptionLRBeacon != 0 {
		hw.Devices[contract.DeviceLRBeaconNumber-1] = DeviceHW{Kind: contract.DeviceLRBeacon}
	}
	if prm.ValidTopology() {
		// Site-wide instruments are always there once the PLC is configured.
		hw.Analogs[contract.AnalogAnalyserRoomTemp-1] = AnalogHW{Kind: contract.AnalogTemperature, Role: "analyser_room", Limits: defaultLimits["analyser_room"]}
		hw.Analogs[contract.AnalogElectricalRoomTemp-1] = AnalogHW{Kind: contract.AnalogTemperature, Role: "electrical_room", Limits: defaultLimits["electrical_room"]}
	}
	return hw
}

func lim(v float32) *float32 { return &v }

// defaultLimits are the PLC program's equipment alarm limits by role.
// VERIFY: placeholders (PLAN.md §12).
var defaultLimits = map[string]Limits{
	"sample_line":     {HighWarn: lim(70), HighAlarm: lim(85)}, // kPa: pulling against a closed route
	"mass_flow":       {LowWarn: lim(60), LowAlarm: lim(30)},   // L/h while sampling
	"purge":           {HighWarn: lim(85), HighAlarm: lim(92)}, // kPa: header blocked
	"analyser_room":   {LowWarn: lim(10), HighWarn: lim(30), HighAlarm: lim(35)},
	"electrical_room": {HighWarn: lim(35), HighAlarm: lim(40)},
}

// bankPoints returns the point numbers plumbed to bank number b, ascending.
func (hw *Hardware) bankPoints(b int32) []int32 {
	var pts []int32
	for i, pb := range hw.Topology.PointBank {
		if pb == b {
			pts = append(pts, int32(i+1))
		}
	}
	return pts
}

// slotAnalyser returns the analyser index (0-based) in bank b's slot s, or -1.
func (hw *Hardware) slotAnalyser(b, s int32) int {
	return slices.IndexFunc(hw.Analysers[:], func(a AnalyserHW) bool {
		return a.Fitted && a.Bank == b && a.Slot == s
	})
}
