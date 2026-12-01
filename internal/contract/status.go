package contract

// System is TBS_System: whole-system status, PLC → app.
type System struct {
	Heartbeat       int32 // increments every scan cycle (~1 s)
	ClockUs         int64 // PLC wall clock; lets the app check skew against …Us timestamps
	ConfigVersion   int32 // version of the active parameter block
	ConfigChecksum  int32 // Params.Checksum of the active parameter block
	RunningDefaults bool  // PLC is sampling on built-in safe defaults (cold start, invalid params)
	AppHeartbeatOK  bool  // PLC's view of TBS_AppHeartbeat

	// Room safety system: read only, never controlled.
	RoomHazPowerOK       bool  // room system permits hazardous-side power
	RoomSamplePumpPermit bool  // RLY3.3 state
	RoomFanOK            bool  // RLY3.2 / fan status
	RoomAlarm            int32 // RoomAlarm bits
	HazVoltagePresent    bool  // independent voltage monitor downstream of K2

	UPSOnBattery  bool
	UPSLowBattery bool
	UPSBypass     bool
	UPSRuntimeMin float32

	LocalAlarm int32 // last-resort PLC alarms (decision pending, PLAN.md §12)
}

// Bank is one element of TBS_Bank: per-bank sequencer status, PLC → app.
type Bank struct {
	Enabled          bool                 // bank is fitted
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
}

// Reading is the latched result of the bank's last completed read window.
// The app records a reading when Seq changes, so it never has to catch the
// live values at the right moment and never records the same reading twice.
type Reading struct {
	Seq        int32                      // increments for every completed read window
	Point      int32                      // point number the reading belongs to
	TimeUs     int64                      // PLC clock at the end of the read window (analysis time)
	Valid      bool                       // false if the window was invalidated (trip, inhibit, flow fault)
	Avg        [MaxAnalysersPerBank]Gases // per bank analyser slot, in config order
	AnalyserOK [MaxAnalysersPerBank]bool  // slot's analyser was healthy for the whole window
}

// Gases holds one value per analysed gas.
type Gases struct {
	COPpm  float32
	CO2Pct float32
	CH4Pct float32
	O2Pct  float32
}

// Analyser is one element of TBS_Analyser, PLC → app.
type Analyser struct {
	Enabled    bool  // analyser is fitted
	Bank       int32 // bank number
	Slot       int32 // 1 or 2 within the bank; indexes Reading.Avg
	CommsOK    bool
	StatusWord int32 // analyser status / maintenance / fault bits (device specific)
	InCal      bool
	Live       Gases // scaled live values, unaveraged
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
}

// Device is one element of TBS_Device: a valve or pump for the P&ID view.
type Device struct {
	Kind           int32 // DeviceKind; 0 = not fitted
	Bank           int32 // bank number; 0 = shared
	Point          int32 // point number for point-select valves; 0 otherwise
	Cmd            bool
	Fb             bool
	HasFb          bool // device has a feedback input
	Fault          bool
	ManualOverride bool // last commanded by a manual SetDevice
}
