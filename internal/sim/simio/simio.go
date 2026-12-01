// Package simio is the sim PLC's IO image: the physical inputs and outputs a
// real controller would have, between the PLC program and the plant.
//
// Each scan, sources fill Inputs from Outputs. The process sim is always the
// first source; real-device drivers (PLAN.md §11) run after it and overwrite
// the inputs they are bound to.
package simio

import (
	"time"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

// Outputs are the PLC's digital outputs: one per device, indexed like
// TBS_Device (device number − 1). True = energised / running.
type Outputs struct {
	Device [contract.MaxDevices]bool
}

// Inputs are the PLC's physical and comms inputs.
type Inputs struct {
	PurgeFlowLpm   [contract.MaxPoints]float32 // tube flow, measured upstream of the point valve
	PurgeVacuumKPa [contract.MaxPoints]float32

	DeviceFb [contract.MaxDevices]bool // feedback per device (for devices that have it)

	SampleFlowLpm   [contract.MaxBanks]float32
	SampleVacuumKPa [contract.MaxBanks]float32

	Analyser [contract.MaxAnalysers]AnalyserIn
	Analog   [contract.MaxAnalogs]AnalogIn // indexed like TBS_Analog

	Room Room
	UPS  UPS
}

// AnalyserIn is what the PLC gets from an analyser over comms.
type AnalyserIn struct {
	CommsOK    bool
	StatusWord int32          // contract.AnalyserStatus… bits
	Values     contract.Gases // scaled engineering values
}

// AnalogIn is an equipment instrument's signal.
type AnalogIn struct {
	Value float32
	Bad   bool // signal failed
}

// Room is the room safety system's status, as dry contacts. Read only.
type Room struct {
	HazPowerOK        bool  // hazardous-side power permitted
	SamplePumpPermit  bool  // RLY3.3 closed
	FanOK             bool  // RLY3.2 / fan running
	Alarm             int32 // contract.RoomAlarm… bits
	HazVoltagePresent bool  // independent voltage monitor downstream of K2
}

// UPS is the UPS status.
type UPS struct {
	OnBattery  bool
	LowBattery bool
	Bypass     bool
	RuntimeMin float32
}

// Image is the whole IO image.
type Image struct {
	In  Inputs
	Out Outputs
}

// Source fills inputs from outputs for one scan.
type Source interface {
	Update(now time.Time, dt time.Duration, out *Outputs, in *Inputs)
}
