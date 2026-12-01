// Package contract defines tag contract v0: the tags shared between the PLC
// (the bench sim now, a Logix controller later) and the app. See PLAN.md §6.
//
// The types are written so they port directly to Logix UDTs:
//
//   - int32 = DINT, int64 = LINT, float32 = REAL, bool = BOOL. No other kinds.
//   - Arrays are fixed size, sized to the maximum topology (4 banks, 8 analysers,
//     40 points), with Enabled/assignment fields saying what is fitted.
//   - Each Go type maps to a UDT named "TBS_<Type>". Field names are member names.
//   - Arrays are 0-based. Bank, point, analyser and device *numbers* held in DINT
//     fields (CurrentPoint, Analyser.Bank, Cmd.Point, ...) are 1-based; 0 means none.
//     Point number n lives at TBS_Point[n-1].
//   - Units are part of member names (Lpm, KPa, Ppm, Pct, S, Ms, Us).
//   - Vacuum is kPa below atmospheric, as a positive number.
//   - Times (…Us) are PLC wall-clock microseconds since the Unix epoch, UTC.
//
// Every app→PLC action goes through Cmd/CmdAck. The only other tags the app
// writes are AppHeartbeat and the staged parameter block (ParamStage), which has
// no effect until a WriteParams command commits it.
package contract

// Topology maxima. Nothing else in the code base may assume a smaller system.
const (
	MaxBanks            = 4
	MaxAnalysersPerBank = 2
	MaxAnalysers        = MaxBanks * MaxAnalysersPerBank
	MaxPoints           = 40
	MaxDevices          = 128
	MaxAnalogs          = 32
	NextPointsLen       = 3
)

// Controller-scope tag names.
const (
	TagSystem       = "TBS_System"       // System, PLC → app
	TagBank         = "TBS_Bank"         // [MaxBanks]Bank, PLC → app
	TagAnalyser     = "TBS_Analyser"     // [MaxAnalysers]Analyser, PLC → app
	TagPoint        = "TBS_Point"        // [MaxPoints]Point, PLC → app
	TagDevice       = "TBS_Device"       // [MaxDevices]Device, PLC → app
	TagAnalog       = "TBS_Analog"       // [MaxAnalogs]Analog, PLC → app
	TagCmd          = "TBS_Cmd"          // Cmd, app → PLC
	TagCmdAck       = "TBS_CmdAck"       // CmdAck, PLC → app
	TagAppHeartbeat = "TBS_AppHeartbeat" // DINT, app → PLC
	TagParamStage   = "TBS_ParamStage"   // Params, app → PLC (inert until WriteParams)
	TagParamActive  = "TBS_ParamActive"  // Params, PLC → app (what the PLC is running)
)

// Tags is every controller-scope tag in the contract: what a client sees
// when it reads the whole PLC.
type Tags struct {
	System       System
	Bank         [MaxBanks]Bank
	Analyser     [MaxAnalysers]Analyser
	Point        [MaxPoints]Point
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
