package contract

import "fmt"

// Enum values are part of the contract: never renumber, only append.

// BankState is Bank.State. See PLAN.md §7.1.
type BankState int32

const (
	StateStopped          BankState = 0
	StateRestartPurge     BankState = 1  // restart sequence: purging tubes
	StateRestartStabilise BankState = 2  // restart sequence: analysers settling
	StateSampling         BankState = 3  // normal per-point cycle
	StateHolding          BankState = 4  // HoldPoint: staying on the current point
	StateManual           BankState = 5  // Manual or Maintenance mode
	StateCalibrating      BankState = 6  // cal gas routed to the analysers
	StateBagSampling      BankState = 7  // tube routed to the bag port
	StateGCSampling       BankState = 8  // tube routed to the GC pod
	StateHazTrip          BankState = 9  // room system has cut hazardous-side power
	StatePumpInhibited    BankState = 10 // room system has opened RLY3.3, haz still powered
	StatePowerLost        BankState = 11 // UPS exhausted / cold start
)

var bankStateNames = [...]string{
	"Stopped", "RestartPurge", "RestartStabilise", "Sampling", "Holding", "Manual",
	"Calibrating", "BagSampling", "GCSampling", "HazTrip", "PumpInhibited", "PowerLost",
}

func (s BankState) String() string { return enumName(bankStateNames[:], int32(s), "BankState") }

// BankMode is Bank.Mode and the SetMode argument.
type BankMode int32

const (
	ModeAuto        BankMode = 0
	ModeManual      BankMode = 1
	ModeMaintenance BankMode = 2
	ModeStopped     BankMode = 3
)

var bankModeNames = [...]string{"Auto", "Manual", "Maintenance", "Stopped"}

func (m BankMode) String() string { return enumName(bankModeNames[:], int32(m), "BankMode") }

// PointStep is Bank.Step: where the bank is in the per-point cycle.
type PointStep int32

const (
	StepNone      PointStep = 0
	StepSelect    PointStep = 1 // switching valves
	StepFlush     PointStep = 2 // analyser line and cell flush
	StepStabilise PointStep = 3 // waiting for readings to settle
	StepRead      PointStep = 4 // read window: averaging
)

var pointStepNames = [...]string{"None", "Select", "Flush", "Stabilise", "Read"}

func (s PointStep) String() string { return enumName(pointStepNames[:], int32(s), "PointStep") }

// RoomAlarm bits in System.RoomAlarm.
const (
	RoomAlarmVentFail     int32 = 1 << 0
	RoomAlarmFlammable    int32 = 1 << 1
	RoomAlarmToxic        int32 = 1 << 2
	RoomAlarmO2Deficiency int32 = 1 << 3
)

// Analyser status bits in Analyser.StatusWord. The PLC's analyser comms layer
// normalises each device's own status bits to these.
const (
	AnalyserStatusFault       int32 = 1 << 0 // device reports a fault; values not usable
	AnalyserStatusMaintenance int32 = 1 << 1 // device in maintenance/cal mode
	AnalyserStatusOutOfRange  int32 = 1 << 2 // at least one value clamped at range limit
)

// BankFault bits in Bank.FaultWord.
const (
	BankFaultPumpNoFb      int32 = 1 << 0 // sample pump commanded, no feedback
	BankFaultSampleFlowLow int32 = 1 << 1 // sample flow below threshold with pump running
	BankFaultValveNoFb     int32 = 1 << 2 // a valve commanded but no feedback
	BankFaultAnalyser      int32 = 1 << 3 // at least one of the bank's analysers faulted
	BankFaultNoAnalyser    int32 = 1 << 4 // no usable analyser in the bank
)

// TubeFaultCode is Point.TubeFaultCode.
type TubeFaultCode int32

const (
	TubeFaultNone    TubeFaultCode = 0
	TubeFaultBlocked TubeFaultCode = 1
	TubeFaultLeak    TubeFaultCode = 2
	TubeFaultLowFlow TubeFaultCode = 3
)

var tubeFaultNames = [...]string{"None", "Blocked", "Leak", "LowFlow"}

func (c TubeFaultCode) String() string { return enumName(tubeFaultNames[:], int32(c), "TubeFaultCode") }

// DeviceKind is Device.Kind.
type DeviceKind int32

const (
	DeviceNone       DeviceKind = 0
	DevicePointValve DeviceKind = 1 // manifold point-select valve
	DeviceBagValve   DeviceKind = 2 // route to bag port
	DeviceGCValve    DeviceKind = 3 // route to GC pod
	DeviceCalZero    DeviceKind = 4 // zero gas solenoid
	DeviceCalSpan    DeviceKind = 5 // span gas solenoid
	DeviceSamplePump DeviceKind = 6
	DevicePurgePump  DeviceKind = 7
)

var deviceKindNames = [...]string{
	"None", "PointValve", "BagValve", "GCValve", "CalZero", "CalSpan", "SamplePump", "PurgePump",
}

func (k DeviceKind) String() string { return enumName(deviceKindNames[:], int32(k), "DeviceKind") }

// CalGas is the StartCalRoute argument.
type CalGas int32

const (
	CalGasZero CalGas = 1
	CalGasSpan CalGas = 2
)

// CmdCode is Cmd.Code.
type CmdCode int32

const (
	CmdNone           CmdCode = 0
	CmdSetMode        CmdCode = 1
	CmdSampleNow      CmdCode = 2
	CmdHoldPoint      CmdCode = 3
	CmdResume         CmdCode = 4
	CmdSetDevice      CmdCode = 5
	CmdRouteToBagPort CmdCode = 6
	CmdRouteToGC      CmdCode = 7
	CmdStartCalRoute  CmdCode = 8
	CmdEndCalRoute    CmdCode = 9
	CmdResetTubeFault CmdCode = 10
	CmdWriteParams    CmdCode = 11
)

var cmdCodeNames = [...]string{
	"None", "SetMode", "SampleNow", "HoldPoint", "Resume", "SetDevice", "RouteToBagPort",
	"RouteToGC", "StartCalRoute", "EndCalRoute", "ResetTubeFault", "WriteParams",
}

func (c CmdCode) String() string { return enumName(cmdCodeNames[:], int32(c), "CmdCode") }

// CmdResult is CmdAck.Result.
type CmdResult int32

const (
	ResultOK                 CmdResult = 0
	ResultRejectedPermissive CmdResult = 1 // a permissive is not met
	ResultRejectedRange      CmdResult = 2 // an argument is out of range
	ResultRejectedMode       CmdResult = 3 // not allowed in the bank's current mode/state
	ResultRejectedCode       CmdResult = 4 // unknown command code
	ResultRejectedTarget     CmdResult = 5 // bank/point/device not fitted or not valid
	ResultRejectedParams     CmdResult = 6 // staged parameter block failed validation
)

var cmdResultNames = [...]string{
	"OK", "RejectedPermissive", "RejectedRange", "RejectedMode", "RejectedCode",
	"RejectedTarget", "RejectedParams",
}

func (r CmdResult) String() string { return enumName(cmdResultNames[:], int32(r), "CmdResult") }

// CmdAck.Reason values. For ResultRejectedParams, Reason is instead the
// number of validation errors.
const (
	ReasonNone           int32 = 0
	ReasonNotImplemented int32 = 1 // valid code the PLC does not support yet
	ReasonHazPowerOff    int32 = 2 // bank is tripped
	ReasonNoAppHeartbeat int32 = 3 // manual takeover needs a live app
	ReasonPointDisabled  int32 = 4
	ReasonNoPoint        int32 = 5 // bank has no current point
	ReasonNotRunning     int32 = 6 // command arrived while the PLC was not running; not executed
)

// ParseCmdCode returns the code with the given name, as printed by String.
func ParseCmdCode(name string) (CmdCode, bool) {
	for i, n := range cmdCodeNames {
		if n == name {
			return CmdCode(i), true
		}
	}
	return 0, false
}

func enumName(names []string, v int32, typ string) string {
	if v >= 0 && int(v) < len(names) {
		return names[v]
	}
	return fmt.Sprintf("%s(%d)", typ, v)
}
