package contract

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

// Command argument conventions:
//
//	SetMode        Bank, Arg = BankMode
//	SampleNow      Bank, Point
//	HoldPoint      Bank
//	Resume         Bank
//	SetDevice      Device, Arg = 1 on/open, 0 off/closed (Manual/Maintenance only)
//	RouteToBagPort Bank, Point
//	RouteToGC      Bank, Point
//	StartCalRoute  Bank, Arg = CalGas
//	EndCalRoute    Bank
//	ResetTubeFault Point
//	WriteParams    commits TBS_ParamStage
