package plc

import (
	"slices"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
)

// Hardware is what the PLC program knows from the hardware build: banks,
// which points, analysers, devices and instruments are fitted, and how
// they're plumbed. It deliberately carries nothing app-only (names, tube
// lengths, ranges, alarm levels for gases).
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

var deviceKinds = map[string]contract.DeviceKind{
	config.DevPointValve: contract.DevicePointValve, config.DevSamplePump: contract.DeviceSamplePump,
	config.DevPurgePump: contract.DevicePurgePump, config.DevSampleInlet: contract.DeviceSampleInlet,
	config.DevCalZero: contract.DeviceCalZero, config.DevCalSpan: contract.DeviceCalSpan,
	config.DevRefAir: contract.DeviceRefAir, config.DevBagIn: contract.DeviceBagIn,
	config.DevBagOut: contract.DeviceBagOut, config.DevGC: contract.DeviceGCValve,
	config.DevCrossover: contract.DeviceCrossover, config.DevAnalyserBypass: contract.DeviceAnalyserBypass,
	config.DevCondensate: contract.DeviceCondensatePump, config.DevCooler: contract.DeviceCooler,
}

// CalGasCodes maps config cal gas names to contract codes.
var CalGasCodes = map[string]contract.CalGas{
	config.CalZero: contract.CalGasZero, config.CalSpanCO: contract.CalGasSpanCO,
	config.CalSpanCO2: contract.CalGasSpanCO2, config.CalSpanCH4: contract.CalGasSpanCH4,
	config.CalAirAR: contract.CalGasAirAnalyserRm, config.CalAirPR: contract.CalGasAirPumpRm,
}

var analogKinds = map[string]contract.AnalogKind{
	config.InstVacuum: contract.AnalogVacuum, config.InstMassFlow: contract.AnalogMassFlow,
	config.InstTemperature: contract.AnalogTemperature,
}

// HardwareFromConfig derives the hardware build from a site config. On a
// real system this is fixed in the PLC program, not read from the app.
func HardwareFromConfig(c *config.Config) *Hardware {
	hw := &Hardware{Topology: *c.Topology()}
	bankNum := func(id string) int32 {
		if b := c.Bank(id); b != nil {
			return int32(b.Number)
		}
		return 0
	}
	pointNum := func(id string) int32 {
		if p := c.Point(id); p != nil {
			return int32(p.Number)
		}
		return 0
	}
	for _, b := range c.Site.Banks {
		for _, a := range b.Analysers {
			hw.Analysers[a.Number-1] = AnalyserHW{Fitted: true, Bank: int32(b.Number), Slot: int32(a.Slot)}
		}
	}
	for _, d := range c.PlantDevices() {
		h := DeviceHW{Kind: deviceKinds[d.Kind], Bank: bankNum(d.Bank), Point: pointNum(d.Point),
			Gas: CalGasCodes[d.Gas], Group: int32(d.Group), Target: bankNum(d.Target), HasFb: d.HasFb}
		for _, p := range d.Points {
			h.Points = append(h.Points, pointNum(p))
		}
		hw.Devices[d.Number-1] = h
	}
	for _, in := range c.PlantInstruments() {
		hw.Analogs[in.Number-1] = AnalogHW{Kind: analogKinds[in.Kind], Bank: bankNum(in.Bank), Group: int32(in.Group), Role: in.Role, Limits: defaultLimits[in.Role]}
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
