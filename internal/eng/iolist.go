package eng

import (
	"bytes"
	"encoding/csv"
	"fmt"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/design"
)

// IORow is one IO channel of the standard hardware for this site.
type IORow struct {
	Module  string `json:"module"`
	Channel int    `json:"channel"`
	Signal  string `json:"signal"` // DO, DI, AI, COMMS
	Tag     string `json:"tag"`    // contract tag path
	Device  string `json:"device"` // config ID
	Desc    string `json:"desc"`
	Status  string `json:"status"` // in use, spare, not fitted
}

// Status values.
const (
	IOInUse     = "in use"
	IOSpare     = "spare"      // on a fitted module, unused
	IONotFitted = "not fitted" // module not fitted: inhibited in the program
)

// IOList lists the site's IO by the IO layout rule (PLAN.md §4.2): point IO
// on fixed modules by point number (points_per_io_module each), bank IO on
// fixed modules by bank slot, then site-wide instruments. Unused channels on
// a fitted module are spare; modules the topology doesn't need are listed
// once as not fitted.
func IOList(c *config.Config, d *design.Design) []IORow {
	var rows []IORow
	total := len(c.Site.Points)
	byNum := map[int]*config.Point{}
	for i := range c.Site.Points {
		byNum[c.Site.Points[i].Number] = &c.Site.Points[i]
	}
	per := d.PointsPerIOModule
	modules := (d.MaxPoints + per - 1) / per
	for m := 1; m <= modules; m++ {
		first, last := (m-1)*per+1, min(m*per, d.MaxPoints)
		mod := fmt.Sprintf("PT-M%d (points %d–%d)", m, first, last)
		if first > total {
			rows = append(rows, IORow{Module: mod, Signal: "-", Desc: "module not needed by this topology", Status: IONotFitted})
			continue
		}
		for n := first; n <= last; n++ {
			ch := (n - first) * 3
			p := byNum[n]
			status, id, name := IOSpare, "", fmt.Sprintf("point %d", n)
			if p != nil {
				status, id, name = IOInUse, p.ID, fmt.Sprintf("%s %s (bank %s)", p.ID, p.Name, p.Bank)
			}
			dev := contract.PointValveDevice(int32(n))
			rows = append(rows,
				IORow{mod, ch + 1, "DO", fmt.Sprintf("TBS_Device[%d].Cmd", dev-1), idOr("PV-", id), "select valve, " + name, status},
				IORow{mod, ch + 2, "AI", fmt.Sprintf("TBS_Point[%d].PurgeFlowLpm", n-1), id, "purge flow, " + name, status},
				IORow{mod, ch + 3, "AI", fmt.Sprintf("TBS_Point[%d].PurgeVacuumKPa", n-1), id, "purge vacuum, " + name, status},
			)
		}
	}

	devByNum := map[int]config.PlantDevice{}
	for _, dv := range c.PlantDevices() {
		devByNum[dv.Number] = dv
	}
	instByNum := map[int]config.PlantInstrument{}
	for _, in := range c.PlantInstruments() {
		instByNum[in.Number] = in
	}
	for slot := int32(1); slot <= int32(d.MaxBanks); slot++ {
		var bank *config.Bank
		for i := range c.Site.Banks {
			if c.Site.Banks[i].Number == int(slot) {
				bank = &c.Site.Banks[i]
			}
		}
		if bank == nil {
			rows = append(rows, IORow{Module: fmt.Sprintf("B%d (bank slot %d)", slot, slot), Signal: "-", Desc: "bank slot not used by this topology", Status: IONotFitted})
			continue
		}
		do, di, ai, com := fmt.Sprintf("B%d-DO (bank %s)", slot, bank.ID), fmt.Sprintf("B%d-DI (bank %s)", slot, bank.ID),
			fmt.Sprintf("B%d-AI (bank %s)", slot, bank.ID), fmt.Sprintf("B%d-COM (bank %s)", slot, bank.ID)
		for _, sd := range contract.StandardBankDevices {
			num := contract.BankDeviceNumber(slot, sd.Pos)
			dv, ok := devByNum[int(num)]
			status, id, desc := IOSpare, "", fmt.Sprintf("%v (not fitted: spare)", sd.Kind)
			if ok {
				status, id, desc = IOInUse, dv.ID, dv.Label
			}
			ch := int(sd.Pos) + 1
			rows = append(rows, IORow{do, ch, "DO", fmt.Sprintf("TBS_Device[%d].Cmd", num-1), id, desc, status})
			if sd.HasFb {
				rows = append(rows, IORow{di, ch, "DI", fmt.Sprintf("TBS_Device[%d].Fb", num-1), id, desc + " feedback", status})
			}
		}
		for a := contract.BankAnalog(0); a < contract.AnalogsPerBank; a++ {
			num := contract.BankAnalogNumber(slot, a)
			in, ok := instByNum[int(num)]
			status, id, desc := IOSpare, "", "spare"
			if ok {
				status, id, desc = IOInUse, in.ID, in.Label+" ("+in.Unit+")"
			}
			rows = append(rows, IORow{ai, int(a) + 1, "AI", fmt.Sprintf("TBS_Analog[%d].Value", num-1), id, desc, status})
		}
		for s := int32(1); s <= contract.MaxAnalysersPerBank; s++ {
			num := contract.AnalyserNumber(slot, s)
			status, id, desc := IOSpare, "", fmt.Sprintf("analyser slot %d: spare", s)
			for _, an := range bank.Analysers {
				if an.Number == int(num) {
					status, id, desc = IOInUse, an.ID, fmt.Sprintf("analyser %s %s (%s), Modbus", an.ID, an.Model, an.Range)
				}
			}
			rows = append(rows, IORow{com, int(s), "COMMS", fmt.Sprintf("TBS_Analyser[%d]", num-1), id, desc, status})
		}
	}
	for _, num := range []int{contract.AnalogAnalyserRoomTemp, contract.AnalogElectricalRoomTemp} {
		in := instByNum[num]
		rows = append(rows, IORow{"SITE-AI", num - contract.MaxBanks*contract.AnalogsPerBank, "AI", fmt.Sprintf("TBS_Analog[%d].Value", num-1), in.ID, in.Label, IOInUse})
	}
	// Site outputs: the last-resort beacon/siren (an option).
	b := IORow{"SITE-DO", 1, "DO", fmt.Sprintf("TBS_Device[%d].Cmd", contract.DeviceLRBeaconNumber-1), "", "last-resort beacon/siren (not fitted: spare)", IOSpare}
	if dv, ok := devByNum[contract.DeviceLRBeaconNumber]; ok {
		b.Device, b.Desc, b.Status = dv.ID, dv.Label, IOInUse
	}
	rows = append(rows, b)
	// The site PLC reads TBS_SiteIF (produced tag, not IO).
	rows = append(rows, IORow{"SITE-IF", 1, "COMMS", "TBS_SiteIF", "", "site PLC data set: server alarming lost, last-resort states", IOInUse})
	return rows
}

func idOr(prefix, id string) string {
	if id == "" {
		return ""
	}
	return prefix + id
}

// IOListCSV renders the IO list as CSV for people.
func IOListCSV(rows []IORow) []byte {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	w.Write([]string{"module", "channel", "signal", "tag", "device", "description", "status"})
	for _, r := range rows {
		ch := ""
		if r.Channel > 0 {
			ch = fmt.Sprint(r.Channel)
		}
		w.Write([]string{r.Module, ch, r.Signal, r.Tag, r.Device, r.Desc, r.Status})
	}
	w.Flush()
	return buf.Bytes()
}
