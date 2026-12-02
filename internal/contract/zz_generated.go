// Code generated from contract.yaml by internal/contract/def/gen; DO NOT EDIT.
// Edit contract.yaml and run: go generate ./internal/contract

package contract

import (
	"fmt"
	"math"
)

// ProgramVersion is the standard PLC program version this contract describes.
// The PLC reports it in System.ProgramVersion; packages name the one they need.
const ProgramVersion = 3

// Topology maxima. Nothing else in the code base may assume a smaller system.
const (
	MaxBanks            = 4 // bank slots
	MaxAnalysersPerBank = 2
	MaxAnalysers        = 8 // MaxBanks × MaxAnalysersPerBank
	MaxPoints           = 40
	MaxDevices          = 128
	MaxAnalogs          = 32
	MaxPurgePumps       = 4 // purge pumps per bank slot
	NextPointsLen       = 3
)

// Controller-scope tag names.
const (
	TagSystem       = "TBS_System" // PLC → app
	TagBank         = "TBS_Bank"
	TagAnalyser     = "TBS_Analyser"
	TagPoint        = "TBS_Point"
	TagSiteIF       = "TBS_SiteIF" // PLC → site PLC (the app reads it too)
	TagDevice       = "TBS_Device"
	TagAnalog       = "TBS_Analog"
	TagCmd          = "TBS_Cmd" // app → PLC
	TagCmdAck       = "TBS_CmdAck"
	TagAppHeartbeat = "TBS_AppHeartbeat"
	TagParamStage   = "TBS_ParamStage"  // inert until WriteParams
	TagParamActive  = "TBS_ParamActive" // what the PLC is running
)

// Tags is every controller-scope tag in the contract: what a client sees
// when it reads the whole PLC.
type Tags struct {
	System       System
	Bank         [MaxBanks]Bank
	Analyser     [MaxAnalysers]Analyser
	Point        [MaxPoints]Point
	SiteIF       SiteIF
	Device       [MaxDevices]Device
	Analog       [MaxAnalogs]Analog
	Cmd          Cmd
	CmdAck       CmdAck
	AppHeartbeat int32
	ParamStage   Params
	ParamActive  Params
}

// TagNames maps each controller-scope tag name to its Tags field name.
var TagNames = map[string]string{
	TagSystem:       "System",
	TagBank:         "Bank",
	TagAnalyser:     "Analyser",
	TagPoint:        "Point",
	TagSiteIF:       "SiteIF",
	TagDevice:       "Device",
	TagAnalog:       "Analog",
	TagCmd:          "Cmd",
	TagCmdAck:       "CmdAck",
	TagAppHeartbeat: "AppHeartbeat",
	TagParamStage:   "ParamStage",
	TagParamActive:  "ParamActive",
}

// AppWritable lists the tags the app may write. Everything else is PLC → app.
var AppWritable = map[string]bool{
	TagCmd:          true,
	TagAppHeartbeat: true,
	TagParamStage:   true,
}

// System is TBS_System: whole-system status, PLC → app.
type System struct {
	Heartbeat            int32 // increments every scan cycle (~1 s)
	ClockUs              int64 // PLC wall clock; lets the app check skew against …Us timestamps
	ProgramVersion       int32 // standard program version (ProgramVersion); packages name the one they need
	ConfigVersion        int32 // version of the active parameter block
	ConfigChecksum       int32 // Params.Checksum of the active parameter block
	RunningDefaults      bool  // PLC is sampling on built-in safe defaults (cold start, invalid params)
	Unconfigured         bool  // no valid topology: nothing is sampled until the app pushes a block
	AppHeartbeatOK       bool  // PLC's view of TBS_AppHeartbeat
	RoomHazPowerOK       bool  // room system permits hazardous-side power (read only, never controlled)
	RoomSamplePumpPermit bool  // RLY3.3 state
	RoomFanOK            bool  // RLY3.2 / fan status
	RoomAlarm            int32 // RoomAlarm bits
	HazVoltagePresent    bool  // independent voltage monitor downstream of K2
	UPSOnBattery         bool
	UPSLowBattery        bool
	UPSBypass            bool
	UPSRuntimeMin        float32
	LRAnyActive          bool // a last-resort limit is latched on some point (PLAN.md §19)
	ServerAlarmingLost   bool // the app heartbeat has stopped: full alarm processing is down, only last-resort limits are active
}

// Bank is one element of TBS_Bank: per-bank sequencer status, PLC → app.
type Bank struct {
	Enabled          bool                 // bank slot is fitted (by parameters)
	State            int32                // BankState
	Mode             int32                // BankMode
	Step             int32                // PointStep within the per-point cycle
	CurrentPoint     int32                // point number; 0 = none
	NextPoints       [NextPointsLen]int32 // point numbers; 0 = none
	StepTimerMs      int32                // time in the current step
	SamplePumpRun    bool
	SamplePumpFb     bool
	SampleFlowLpm    float32
	SampleVacuumKPa  float32
	ReadingValid     bool  // within the read window and stable
	FaultWord        int32 // BankFault bits
	CycleCount       int32
	ManualRemainingS int32 // time left before auto-return from Manual/Maintenance
	Result           Reading
	Route            int32 // RouteKind: a special route holding the bank (bag, GC, cal); 0 = none
	RouteArg         int32 // point number (bag out, GC) or CalGas (cal)
	MaintUser        int32 // Cmd.User that took the bank into Manual/Maintenance; 0 = none
	MaintSinceUs     int64 // PLC time the takeover started
}

// Reading is the latched result of the bank's last completed read window.
// The app records a reading when Seq changes, so it never has to catch the
// live values at the right moment and never records the same reading twice.
type Reading struct {
	Seq        int32                      // increments for every completed read window
	Point      int32                      // point number the reading belongs to
	TimeUs     int64                      // PLC clock at the end of the read window (analysis time)
	Valid      bool                       // false if the window was invalidated (trip, inhibit, flow fault)
	Avg        [MaxAnalysersPerBank]Gases // per bank analyser slot
	AnalyserOK [MaxAnalysersPerBank]bool  // slot's analyser was healthy for the whole window
}

// Gases holds one value per analysed gas.
type Gases struct {
	COPpm  float32
	CO2Pct float32
	CH4Pct float32
	O2Pct  float32
}

// Analyser is one element of TBS_Analyser, PLC → app. Analyser number 2(b−1)+s is bank slot b, analyser slot s (§6.6).
type Analyser struct {
	Enabled    bool  // analyser is fitted (by parameters)
	Bank       int32 // bank number
	Slot       int32 // 1 or 2 within the bank; indexes Reading.Avg
	CommsOK    bool
	StatusWord int32 // AnalyserStatus bits, normalised by the PLC
	InCal      bool
	Live       Gases // scaled live values, unaveraged
	Inhibited  bool  // taken out of service (component maintenance): never read
}

// Point is one element of TBS_Point, PLC → app.
type Point struct {
	Enabled        bool  // point is fitted and enabled by parameters
	Bank           int32 // bank number
	PurgeFlowLpm   float32
	PurgeVacuumKPa float32
	TubeFault      bool  // latched until ResetTubeFault
	TubeFaultCode  int32 // TubeFaultCode
	LastSampledUs  int64 // PLC time of the last valid reading
	Selected       bool  // currently switched to its bank's analysers
	LRActive       int32 // LRGas bits: last-resort limits latched on this point
	LRTripCount    int32 // last-resort trips since the PLC started (each gas tripping counts once)
	LRTripUs       int64 // PLC time of the latest trip; 0 = none
	LRTripBits     int32 // LRGas bits that tripped at LRTripUs
	LRTripValue    Gases // the reading that tripped (highest CO/CH4, lowest O2 of the bank's analysers)
	LRClearUs      int64 // PLC time every limit on this point last cleared; 0 = never
}

// SiteIF is TBS_SiteIF: the data set the TBS PLC publishes to the site PLC
// (PLAN.md §19 layer 1). It comes from the PLC alone, so it keeps working
// when the server is down.
type SiteIF struct {
	Heartbeat          int32            // System.Heartbeat
	ServerAlarmingLost bool             // System.ServerAlarmingLost
	LRAnyActive        bool             // System.LRAnyActive
	LRActive           [MaxPoints]int32 // Point[n].LRActive, by point number
}

// Device is one element of TBS_Device: a valve or pump, numbered by the IO layout rule (§6.6).
type Device struct {
	Kind           int32 // DeviceKind; 0 = not fitted
	Bank           int32 // bank number
	Point          int32 // point number for point-select valves; 0 otherwise
	Gas            int32 // CalGas for cal and reference-air valves; 0 otherwise
	Group          int32 // purge pump group (1-based) for purge pumps; 0 otherwise
	Cmd            bool  // commanded (energised / running / open)
	Fb             bool  // feedback: actually energised / running
	HasFb          bool  // device has a feedback input
	Fault          bool  // feedback disagrees with command beyond the fault delay
	ManualOverride bool  // last commanded by a manual SetDevice
	Inhibited      bool  // taken out of service: never energised
}

// Analog is one element of TBS_Analog: an equipment instrument (vacuum,
// flow, temperature), PLC → app. The PLC evaluates its alarm limits.
type Analog struct {
	Kind       int32   // AnalogKind; 0 = not fitted
	Bank       int32   // bank number; 0 = site-wide
	Group      int32   // purge pump group for purge vacuum; 0 otherwise
	Value      float32 // engineering units for the kind
	Quality    int32   // AnalogQuality… bits; 0 = good
	AlarmState int32   // AnalogAlarm: PLC-evaluated
}

// Cmd is TBS_Cmd, app → PLC. The app fills every field, then increments Seq
// last. The PLC acts once per new Seq and echoes it in CmdAck, so a lost or
// duplicated write can never actuate twice or silently do nothing.
type Cmd struct {
	Seq    int32 // app increments per command
	Code   int32 // CmdCode
	Bank   int32 // bank number, where the command needs one
	Point  int32 // point number, where the command needs one
	Device int32 // device number (TBS_Device[Device-1]) for SetDevice
	Arg    float32
	User   int32 // app user id, for the PLC-side log
}

// CmdAck is TBS_CmdAck, PLC → app.
type CmdAck struct {
	Seq    int32 // Seq of the last command the PLC processed
	Result int32 // CmdResult
	Reason int32 // code-specific detail, e.g. which permissive failed
}

// Params is the parameter block (TBS_ParamStage / TBS_ParamActive): the only
// settings the app may change in the PLC, topology included (§4.2). The app
// writes TBS_ParamStage and sends WriteParams. The PLC validates the whole
// block (Validate), and on success copies it to TBS_ParamActive.
type Params struct {
	ConfigVersion int32 // master config version; not covered by Checksum
	Bank          [MaxBanks]BankParams
	Point         [MaxPoints]PointParams
	Site          SiteParams
}

// SiteParams are site-wide options and the last-resort limits' shared settings.
type SiteParams struct {
	Options      int32   // topology: SiteOption bits
	LRHystCOPpm  float32 // last-resort CO clears below its limit minus this
	LRHystCH4Pct float32 // last-resort CH4 clears below its limit minus this
	LRHystO2Pct  float32 // last-resort O2 clears above its limit plus this
	LRMinOnS     int32   // a last-resort limit stays latched at least this long
}

// BankParams are a bank slot's topology, sequencing and fault parameters.
type BankParams struct {
	FlushS            int32                     // analyser line and cell flush per point
	StabiliseS        int32                     // settle time before the read window
	ReadWindowS       int32                     // averaging window
	RestartPurgeS     int32                     // tube purge before resuming after a trip (app-computed)
	RestartStabiliseS int32                     // analyser settle after the restart purge
	ManualTimeoutS    int32                     // auto-return from Manual/Maintenance
	SampleFlowMinLpm  float32                   // sample flow fault threshold
	SampleFlowDelayS  int32                     // sample flow fault delay
	Fitted            bool                      // topology: bank slot in use
	AnalyserFitted    [MaxAnalysersPerBank]bool // topology: per analyser slot; slot 1 must be fitted in a fitted bank
	Options           int32                     // topology: BankOption bits
	CrossoverBank     int32                     // topology: bank the crossover valve joins; 0 = none
	PurgePumps        int32                     // topology: fitted purge pumps, 1..MaxPurgePumps
}

// PointParams are a point's topology, sequencing and tube fault parameters.
type PointParams struct {
	Enabled         bool
	SeqOrder        int32 // 1..n position in the bank's sequence; every fitted point has one
	Priority        int32 // 1 = normal; N ≥ 2 = sampled every N slots instead
	PurgeFlowMinLpm float32
	PurgeFlowMaxLpm float32
	PurgeVacMinKPa  float32
	PurgeVacMaxKPa  float32
	TubeFaultDelayS int32
	Fitted          bool    // topology: a tube is connected to this point number
	Bank            int32   // topology: bank number; each bank's points are one consecutive block
	PurgeGroup      int32   // topology: purge pump 1..PurgePumps of its bank
	LREnabled       bool    // last-resort limits evaluated for this point
	LRApply         int32   // LRGas bits: which last-resort limits apply (from the point's class)
	LRCOHiHiPpm     float32 // trips at or above
	LRCH4HiHiPct    float32 // trips at or above
	LRO2LoLoPct     float32 // trips at or below
}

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

func (v BankState) String() string {
	switch v {
	case 0:
		return "Stopped"
	case 1:
		return "RestartPurge"
	case 2:
		return "RestartStabilise"
	case 3:
		return "Sampling"
	case 4:
		return "Holding"
	case 5:
		return "Manual"
	case 6:
		return "Calibrating"
	case 7:
		return "BagSampling"
	case 8:
		return "GCSampling"
	case 9:
		return "HazTrip"
	case 10:
		return "PumpInhibited"
	case 11:
		return "PowerLost"
	}
	return fmt.Sprintf("BankState(%d)", int32(v))
}

// BankMode is Bank.Mode and the SetMode argument.
type BankMode int32

const (
	ModeAuto        BankMode = 0
	ModeManual      BankMode = 1
	ModeMaintenance BankMode = 2
	ModeStopped     BankMode = 3
)

func (v BankMode) String() string {
	switch v {
	case 0:
		return "Auto"
	case 1:
		return "Manual"
	case 2:
		return "Maintenance"
	case 3:
		return "Stopped"
	}
	return fmt.Sprintf("BankMode(%d)", int32(v))
}

// PointStep is Bank.Step: where the bank is in the per-point cycle.
type PointStep int32

const (
	StepNone      PointStep = 0
	StepSelect    PointStep = 1 // switching valves
	StepFlush     PointStep = 2 // analyser line and cell flush
	StepStabilise PointStep = 3 // waiting for readings to settle
	StepRead      PointStep = 4 // read window: averaging
)

func (v PointStep) String() string {
	switch v {
	case 0:
		return "None"
	case 1:
		return "Select"
	case 2:
		return "Flush"
	case 3:
		return "Stabilise"
	case 4:
		return "Read"
	}
	return fmt.Sprintf("PointStep(%d)", int32(v))
}

// TubeFaultCode is Point.TubeFaultCode.
type TubeFaultCode int32

const (
	TubeFaultNone    TubeFaultCode = 0
	TubeFaultBlocked TubeFaultCode = 1
	TubeFaultLeak    TubeFaultCode = 2
	TubeFaultLowFlow TubeFaultCode = 3
)

func (v TubeFaultCode) String() string {
	switch v {
	case 0:
		return "None"
	case 1:
		return "Blocked"
	case 2:
		return "Leak"
	case 3:
		return "LowFlow"
	}
	return fmt.Sprintf("TubeFaultCode(%d)", int32(v))
}

// DeviceKind is Device.Kind.
type DeviceKind int32

const (
	DeviceNone           DeviceKind = 0
	DevicePointValve     DeviceKind = 1 // manifold point-select valve
	DeviceBagValve       DeviceKind = 2 // route to bag port (bag out)
	DeviceGCValve        DeviceKind = 3 // route to GC pod
	DeviceCalZero        DeviceKind = 4 // zero gas solenoid
	DeviceCalSpan        DeviceKind = 5 // span gas solenoid
	DeviceSamplePump     DeviceKind = 6
	DevicePurgePump      DeviceKind = 7  // serves a group of points (Device.Group)
	DeviceSampleInlet    DeviceKind = 8  // admits the sample line to the gas-select manifold
	DeviceRefAir         DeviceKind = 9  // reference/span air for O2 (Device.Gas: which room)
	DeviceBagIn          DeviceKind = 10 // selects the bag-in port instead of the sample header
	DeviceCrossover      DeviceKind = 11 // connects to the other system's sample header
	DeviceAnalyserBypass DeviceKind = 12 // sends the sample around the analysers
	DeviceCondensatePump DeviceKind = 13
	DeviceCooler         DeviceKind = 14
	DeviceLRBeacon       DeviceKind = 15 // last-resort beacon/siren (site device, Bank 0)
)

func (v DeviceKind) String() string {
	switch v {
	case 0:
		return "None"
	case 1:
		return "PointValve"
	case 2:
		return "BagOut"
	case 3:
		return "GCValve"
	case 4:
		return "CalZero"
	case 5:
		return "CalSpan"
	case 6:
		return "SamplePump"
	case 7:
		return "PurgePump"
	case 8:
		return "SampleInlet"
	case 9:
		return "RefAir"
	case 10:
		return "BagIn"
	case 11:
		return "Crossover"
	case 12:
		return "AnalyserBypass"
	case 13:
		return "CondensatePump"
	case 14:
		return "Cooler"
	case 15:
		return "LRBeacon"
	}
	return fmt.Sprintf("DeviceKind(%d)", int32(v))
}

// CalGas is the StartCalRoute argument and a cal valve's Device.Gas.
type CalGas int32

const (
	CalGasZero          CalGas = 1
	CalGasSpanCO        CalGas = 2
	CalGasSpanCO2       CalGas = 3
	CalGasSpanCH4       CalGas = 4
	CalGasAirAnalyserRm CalGas = 5 // O2 span / reference: analyser-room air
	CalGasAirPumpRm     CalGas = 6 // O2 span / reference: pump-room air
)

func (v CalGas) String() string {
	switch v {
	case 0:
		return "None"
	case 1:
		return "Zero"
	case 2:
		return "SpanCO"
	case 3:
		return "SpanCO2"
	case 4:
		return "SpanCH4"
	case 5:
		return "AirAnalyserRoom"
	case 6:
		return "AirPumpRoom"
	}
	return fmt.Sprintf("CalGas(%d)", int32(v))
}

// RouteKind is Bank.Route.
type RouteKind int32

const (
	RouteNone   RouteKind = 0
	RouteBagIn  RouteKind = 1 // bag-in port to the analysers
	RouteBagOut RouteKind = 2 // a tube to the bag-out port (RouteArg = point)
	RouteGC     RouteKind = 3 // a tube to the GC (RouteArg = point)
	RouteCal    RouteKind = 4 // a cal gas to the analysers (RouteArg = CalGas)
)

func (v RouteKind) String() string {
	switch v {
	case 0:
		return "None"
	case 1:
		return "BagIn"
	case 2:
		return "BagOut"
	case 3:
		return "GC"
	case 4:
		return "Cal"
	}
	return fmt.Sprintf("RouteKind(%d)", int32(v))
}

// AnalogKind is Analog.Kind.
type AnalogKind int32

const (
	AnalogNone        AnalogKind = 0
	AnalogVacuum      AnalogKind = 1 // kPa below atmospheric
	AnalogFlow        AnalogKind = 2 // L/min
	AnalogMassFlow    AnalogKind = 3 // L/h
	AnalogTemperature AnalogKind = 4 // °C
)

func (v AnalogKind) String() string {
	switch v {
	case 0:
		return "None"
	case 1:
		return "Vacuum"
	case 2:
		return "Flow"
	case 3:
		return "MassFlow"
	case 4:
		return "Temperature"
	}
	return fmt.Sprintf("AnalogKind(%d)", int32(v))
}

// AnalogAlarm is Analog.AlarmState.
type AnalogAlarm int32

const (
	AnalogNormal      AnalogAlarm = 0
	AnalogLowWarning  AnalogAlarm = 1
	AnalogHighWarning AnalogAlarm = 2
	AnalogLowAlarm    AnalogAlarm = 3
	AnalogHighAlarm   AnalogAlarm = 4
)

func (v AnalogAlarm) String() string {
	switch v {
	case 0:
		return "Normal"
	case 1:
		return "LowWarning"
	case 2:
		return "HighWarning"
	case 3:
		return "LowAlarm"
	case 4:
		return "HighAlarm"
	}
	return fmt.Sprintf("AnalogAlarm(%d)", int32(v))
}

// CmdCode is Cmd.Code. Argument conventions are in cmd.go.
type CmdCode int32

const (
	CmdNone               CmdCode = 0
	CmdSetMode            CmdCode = 1
	CmdSampleNow          CmdCode = 2
	CmdHoldPoint          CmdCode = 3
	CmdResume             CmdCode = 4
	CmdSetDevice          CmdCode = 5
	CmdRouteToBagPort     CmdCode = 6
	CmdRouteToGC          CmdCode = 7
	CmdStartCalRoute      CmdCode = 8
	CmdEndCalRoute        CmdCode = 9
	CmdResetTubeFault     CmdCode = 10
	CmdWriteParams        CmdCode = 11
	CmdSetInhibit         CmdCode = 12 // Device, Arg 1 = inhibit, 0 = return to service
	CmdSetAnalyserInhibit CmdCode = 13 // Device = analyser number, Arg 1/0
	CmdRouteBagIn         CmdCode = 14 // Bank
	CmdEndRoute           CmdCode = 15 // Bank: end any route (EndCalRoute does the same)
	CmdClearLastResort    CmdCode = 16 // Point: clear its latched last-resort limits; 0 = every point
)

func (v CmdCode) String() string {
	switch v {
	case 0:
		return "None"
	case 1:
		return "SetMode"
	case 2:
		return "SampleNow"
	case 3:
		return "HoldPoint"
	case 4:
		return "Resume"
	case 5:
		return "SetDevice"
	case 6:
		return "RouteToBagPort"
	case 7:
		return "RouteToGC"
	case 8:
		return "StartCalRoute"
	case 9:
		return "EndCalRoute"
	case 10:
		return "ResetTubeFault"
	case 11:
		return "WriteParams"
	case 12:
		return "SetInhibit"
	case 13:
		return "SetAnalyserInhibit"
	case 14:
		return "RouteBagIn"
	case 15:
		return "EndRoute"
	case 16:
		return "ClearLastResort"
	}
	return fmt.Sprintf("CmdCode(%d)", int32(v))
}

// ParseCmdCode returns the value with the given name, as printed by String.
func ParseCmdCode(name string) (CmdCode, bool) {
	switch name {
	case "None":
		return 0, true
	case "SetMode":
		return 1, true
	case "SampleNow":
		return 2, true
	case "HoldPoint":
		return 3, true
	case "Resume":
		return 4, true
	case "SetDevice":
		return 5, true
	case "RouteToBagPort":
		return 6, true
	case "RouteToGC":
		return 7, true
	case "StartCalRoute":
		return 8, true
	case "EndCalRoute":
		return 9, true
	case "ResetTubeFault":
		return 10, true
	case "WriteParams":
		return 11, true
	case "SetInhibit":
		return 12, true
	case "SetAnalyserInhibit":
		return 13, true
	case "RouteBagIn":
		return 14, true
	case "EndRoute":
		return 15, true
	case "ClearLastResort":
		return 16, true
	}
	return 0, false
}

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

func (v CmdResult) String() string {
	switch v {
	case 0:
		return "OK"
	case 1:
		return "RejectedPermissive"
	case 2:
		return "RejectedRange"
	case 3:
		return "RejectedMode"
	case 4:
		return "RejectedCode"
	case 5:
		return "RejectedTarget"
	case 6:
		return "RejectedParams"
	}
	return fmt.Sprintf("CmdResult(%d)", int32(v))
}

// CmdAck.Reason values. For ResultRejectedParams, Reason is instead the number of validation errors.
const (
	ReasonNone             int32 = 0
	ReasonNotImplemented   int32 = 1 // valid code the PLC does not support yet
	ReasonHazPowerOff      int32 = 2 // bank is tripped
	ReasonNoAppHeartbeat   int32 = 3 // manual takeover needs a live app
	ReasonPointDisabled    int32 = 4
	ReasonNoPoint          int32 = 5  // bank has no current point
	ReasonNotRunning       int32 = 6  // command arrived while the PLC was not running; not executed
	ReasonInterlockSources int32 = 7  // would open a second gas source into the sample line
	ReasonNoRoute          int32 = 8  // a pump would run against a closed route (deadhead)
	ReasonInhibited        int32 = 9  // the device is inhibited (out of service)
	ReasonRouteActive      int32 = 10 // a route holds the bank; end it first
	ReasonNotFitted        int32 = 11 // the bank has no such device (e.g. no GC)
	ReasonTopologyBusy     int32 = 12 // WriteParams changes the topology while a bank is not in Auto or holds a route
)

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
	BankFaultDevice        int32 = 1 << 5 // a device in the bank disagrees with its command
)

// Analog quality bits.
const (
	AnalogQualityBad       int32 = 1 << 0 // signal failed or out of the transmitter's range
	AnalogQualityNotActive int32 = 1 << 1 // the plant it measures isn't running: value not meaningful
)

// BankOption bits in BankParams.Options: optional equipment fitted in a bank
// slot (§4.2). The sample pump, purge pumps, sample inlet, analyser bypass,
// cooler and condensate pump are standard in every fitted bank.
const (
	OptionBagIn         int32 = 1 << 0
	OptionBagOut        int32 = 1 << 1
	OptionGC            int32 = 1 << 2 // GC tap
	OptionCrossover     int32 = 1 << 3 // crossover valve to BankParams.CrossoverBank
	OptionCalZero       int32 = 1 << 4
	OptionSpanCO        int32 = 1 << 5
	OptionSpanCO2       int32 = 1 << 6
	OptionSpanCH4       int32 = 1 << 7
	OptionAirAnalyserRm int32 = 1 << 8
	OptionAirPumpRm     int32 = 1 << 9
)

// LRGas bits in PointParams.LRApply, Point.LRActive and Point.LRTripBits.
const (
	LRCO  int32 = 1 << 0 // CO high-high
	LRCH4 int32 = 1 << 1 // CH4 high-high
	LRO2  int32 = 1 << 2 // O2 low-low
)

// SiteOption bits in SiteParams.Options: optional site-wide equipment.
const (
	SiteOptionLRBeacon int32 = 1 << 0 // last-resort beacon/siren output
)

// Word counts of the checksum encoding (PLAN.md §6.5).
const (
	ParamsWords      = 701
	SiteParamsWords  = 5
	BankParamsWords  = 14
	PointParamsWords = 16
)

// Words returns the canonical encoding the checksum is computed over. The PLC
// must produce the same sequence: every member one 32-bit word (BOOL → 0 or 1,
// DINT → its two's complement bits, REAL → its IEEE 754 bits), arrays element
// by element, members in declaration order; members marked words: false in
// contract.yaml are left out.
func (v *Params) Words() []uint32 { return v.appendWords(make([]uint32, 0, ParamsWords)) }

func (v *Params) appendWords(w []uint32) []uint32 {
	for i := range v.Bank {
		w = v.Bank[i].appendWords(w)
	}
	for i := range v.Point {
		w = v.Point[i].appendWords(w)
	}
	w = v.Site.appendWords(w)
	return w
}

func (v *SiteParams) appendWords(w []uint32) []uint32 {
	w = append(w, uint32(v.Options))
	w = append(w, math.Float32bits(v.LRHystCOPpm))
	w = append(w, math.Float32bits(v.LRHystCH4Pct))
	w = append(w, math.Float32bits(v.LRHystO2Pct))
	w = append(w, uint32(v.LRMinOnS))
	return w
}

func (v *BankParams) appendWords(w []uint32) []uint32 {
	w = append(w, uint32(v.FlushS))
	w = append(w, uint32(v.StabiliseS))
	w = append(w, uint32(v.ReadWindowS))
	w = append(w, uint32(v.RestartPurgeS))
	w = append(w, uint32(v.RestartStabiliseS))
	w = append(w, uint32(v.ManualTimeoutS))
	w = append(w, math.Float32bits(v.SampleFlowMinLpm))
	w = append(w, uint32(v.SampleFlowDelayS))
	w = append(w, boolWord(v.Fitted))
	for i := range v.AnalyserFitted {
		w = append(w, boolWord(v.AnalyserFitted[i]))
	}
	w = append(w, uint32(v.Options))
	w = append(w, uint32(v.CrossoverBank))
	w = append(w, uint32(v.PurgePumps))
	return w
}

func (v *PointParams) appendWords(w []uint32) []uint32 {
	w = append(w, boolWord(v.Enabled))
	w = append(w, uint32(v.SeqOrder))
	w = append(w, uint32(v.Priority))
	w = append(w, math.Float32bits(v.PurgeFlowMinLpm))
	w = append(w, math.Float32bits(v.PurgeFlowMaxLpm))
	w = append(w, math.Float32bits(v.PurgeVacMinKPa))
	w = append(w, math.Float32bits(v.PurgeVacMaxKPa))
	w = append(w, uint32(v.TubeFaultDelayS))
	w = append(w, boolWord(v.Fitted))
	w = append(w, uint32(v.Bank))
	w = append(w, uint32(v.PurgeGroup))
	w = append(w, boolWord(v.LREnabled))
	w = append(w, uint32(v.LRApply))
	w = append(w, math.Float32bits(v.LRCOHiHiPpm))
	w = append(w, math.Float32bits(v.LRCH4HiHiPct))
	w = append(w, math.Float32bits(v.LRO2LoLoPct))
	return w
}
