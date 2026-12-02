package contract

// Command argument conventions (Cmd, CmdCode):
//
//	SetMode            Bank, Arg = BankMode
//	SampleNow          Bank, Point
//	HoldPoint          Bank
//	Resume             Bank
//	SetDevice          Device, Arg = 1 on/open, 0 off/closed (Manual/Maintenance only)
//	RouteToBagPort     Bank, Point (bag out)
//	RouteToGC          Bank, Point
//	StartCalRoute      Bank, Arg = CalGas
//	EndCalRoute        Bank
//	ResetTubeFault     Point
//	WriteParams        commits TBS_ParamStage
//	SetInhibit         Device, Arg 1 = inhibit, 0 = return to service
//	SetAnalyserInhibit Device = analyser number, Arg 1/0
//	RouteBagIn         Bank
//	EndRoute           Bank

// Aliases kept for readability.
const (
	DeviceBagOut   = DeviceBagValve    // the bag-out valve
	CmdRouteBagOut = CmdRouteToBagPort // route a tube to the bag-out port
)
