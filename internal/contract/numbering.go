package contract

// Fixed numbering: the IO layout rule (PLAN.md §4.2, §6.6). Point IO is fixed
// by point number and bank IO by bank slot, so a device, instrument or
// analyser keeps its number whatever the topology. The standard program
// knows this table; the parameter block only says what is fitted.

// Device numbering.
const (
	BankDeviceBlock = 20            // device numbers per bank slot
	FirstBankDevice = MaxPoints + 1 // bank slot 1's first device
	LastBankDevice  = MaxPoints + MaxBanks*BankDeviceBlock
)

// Site devices follow the bank blocks, each at a fixed number.
const (
	DeviceLRBeaconNumber = LastBankDevice + 1 // last-resort beacon/siren (SiteOptionLRBeacon)
)

// Compile-time check: the bank blocks and site devices fit in TBS_Device.
const _ uint = MaxDevices - DeviceLRBeaconNumber

// BankDevice is a device's position in its bank slot's block.
type BankDevice int32

const (
	BankDevSamplePump BankDevice = 0
	BankDevPurge1     BankDevice = 1 // purge pumps 1..MaxPurgePumps are 1..4
	BankDevInlet      BankDevice = 5
	BankDevZero       BankDevice = 6
	BankDevSpanCO     BankDevice = 7
	BankDevSpanCO2    BankDevice = 8
	BankDevSpanCH4    BankDevice = 9
	BankDevAirAR      BankDevice = 10
	BankDevAirPR      BankDevice = 11
	BankDevBagIn      BankDevice = 12
	BankDevBagOut     BankDevice = 13
	BankDevGC         BankDevice = 14
	BankDevCrossover  BankDevice = 15
	BankDevBypass     BankDevice = 16
	BankDevCondensate BankDevice = 17
	BankDevCooler     BankDevice = 18
	// 19 is spare.
)

// StandardDevice describes one position in a bank slot's device block.
type StandardDevice struct {
	Pos    BankDevice
	Kind   DeviceKind
	Gas    CalGas // cal and reference-air valves
	Group  int32  // purge pumps: 1..MaxPurgePumps
	Option int32  // BankOption bit it needs; 0 = standard in every fitted bank
	HasFb  bool
}

// StandardBankDevices is the standard program's bank device block, in
// position order. Purge pump g is fitted when g ≤ BankParams.PurgePumps.
var StandardBankDevices = []StandardDevice{
	{Pos: BankDevSamplePump, Kind: DeviceSamplePump, HasFb: true},
	{Pos: BankDevPurge1, Kind: DevicePurgePump, Group: 1, HasFb: true},
	{Pos: BankDevPurge1 + 1, Kind: DevicePurgePump, Group: 2, HasFb: true},
	{Pos: BankDevPurge1 + 2, Kind: DevicePurgePump, Group: 3, HasFb: true},
	{Pos: BankDevPurge1 + 3, Kind: DevicePurgePump, Group: 4, HasFb: true},
	{Pos: BankDevInlet, Kind: DeviceSampleInlet, HasFb: true},
	{Pos: BankDevZero, Kind: DeviceCalZero, Gas: CalGasZero, Option: OptionCalZero, HasFb: true},
	{Pos: BankDevSpanCO, Kind: DeviceCalSpan, Gas: CalGasSpanCO, Option: OptionSpanCO, HasFb: true},
	{Pos: BankDevSpanCO2, Kind: DeviceCalSpan, Gas: CalGasSpanCO2, Option: OptionSpanCO2, HasFb: true},
	{Pos: BankDevSpanCH4, Kind: DeviceCalSpan, Gas: CalGasSpanCH4, Option: OptionSpanCH4, HasFb: true},
	{Pos: BankDevAirAR, Kind: DeviceRefAir, Gas: CalGasAirAnalyserRm, Option: OptionAirAnalyserRm, HasFb: true},
	{Pos: BankDevAirPR, Kind: DeviceRefAir, Gas: CalGasAirPumpRm, Option: OptionAirPumpRm, HasFb: true},
	{Pos: BankDevBagIn, Kind: DeviceBagIn, Option: OptionBagIn, HasFb: true},
	{Pos: BankDevBagOut, Kind: DeviceBagOut, Option: OptionBagOut, HasFb: true},
	{Pos: BankDevGC, Kind: DeviceGCValve, Option: OptionGC, HasFb: true},
	{Pos: BankDevCrossover, Kind: DeviceCrossover, Option: OptionCrossover, HasFb: true},
	{Pos: BankDevBypass, Kind: DeviceAnalyserBypass, HasFb: true},
	{Pos: BankDevCondensate, Kind: DeviceCondensatePump, HasFb: true},
	{Pos: BankDevCooler, Kind: DeviceCooler, HasFb: true},
}

// PointValveDevice returns point n's select valve device number (it is n).
func PointValveDevice(point int32) int32 { return point }

// BankDeviceNumber returns the device number of position d in bank slot b.
func BankDeviceNumber(bank int32, d BankDevice) int32 {
	return FirstBankDevice + (bank-1)*BankDeviceBlock + int32(d)
}

// CalGasDevice returns a cal gas's valve position in a bank block.
func CalGasDevice(g CalGas) (BankDevice, bool) {
	for _, d := range StandardBankDevices {
		if d.Gas == g && g != 0 {
			return d.Pos, true
		}
	}
	return 0, false
}

// DeviceFitted reports whether a standard bank device is fitted in bank
// slot b according to the block.
func (p *Params) DeviceFitted(bank int32, d StandardDevice) bool {
	if bank < 1 || bank > MaxBanks || !p.Bank[bank-1].Fitted {
		return false
	}
	bp := &p.Bank[bank-1]
	if d.Kind == DevicePurgePump {
		return d.Group <= bp.PurgePumps
	}
	return d.Option == 0 || bp.Options&d.Option != 0
}

// Analog numbering.
const (
	AnalogsPerBank = 6 // sample vacuum, mass flow, purge vacuum 1..4
	// Site-wide instruments follow the bank blocks.
	AnalogAnalyserRoomTemp   = MaxBanks*AnalogsPerBank + 1
	AnalogElectricalRoomTemp = MaxBanks*AnalogsPerBank + 2
)

// Compile-time check: the analogs fit in TBS_Analog.
const _ uint = MaxAnalogs - AnalogElectricalRoomTemp

// BankAnalog is an instrument's position in its bank slot's block.
type BankAnalog int32

const (
	BankAnSampleVacuum BankAnalog = 0
	BankAnMassFlow     BankAnalog = 1
	BankAnPurgeVacuum1 BankAnalog = 2 // purge vacuum g is 1 + g
)

// BankAnalogNumber returns the analog number of position a in bank slot b.
func BankAnalogNumber(bank int32, a BankAnalog) int32 {
	return (bank-1)*AnalogsPerBank + int32(a) + 1
}

// AnalyserNumber returns the number of analyser slot s (1, 2) in bank slot b.
func AnalyserNumber(bank, slot int32) int32 { return (bank-1)*MaxAnalysersPerBank + slot }
