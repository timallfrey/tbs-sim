package pid

import (
	"fmt"

	"github.com/timallfrey/tbs-sim/internal/config"
)

// OverviewSheet generates the site overview: status tiles for the
// site-wide states (PLC comms, room safety system, power and UPS, purge,
// last-resort limits), the last-resort beacon if fitted,
// above one block per bank module, each fed by its tube bundle. A bank
// block links to that bank's sheet.
func OverviewSheet(cfg *config.Config) (*Sheet, error) {
	const (
		tileY, tileW = 60.0, 210.0
		blockY       = 300.0
		blockW, gap  = 300.0, 90.0
		left         = 140.0
	)
	n := len(cfg.Site.Banks)
	tiles := []struct{ id, label string }{
		{"plc", "PLC comms"}, {"room", "Room safety system"}, {"power", "Power and UPS"}, {"purge", "Tube purge"},
		{"lastresort", "Last-resort limits"},
	}
	width := max(left+float64(n)*(blockW+gap)+40, float64(len(tiles))*(tileW+20)+120)
	b := newBuilder("overview", "Site overview", "", width, 520)
	b.node("lbl-site", "label", 20, 22, 0, cfg.Site.Name, nil)
	for i, t := range tiles {
		b.node("st-"+t.id, "status_tile", 20+tileW/2+float64(i)*(tileW+20), tileY+32, 0, t.label, &Bind{"system", t.id})
	}
	// Site devices beside the tiles: the last-resort beacon, when fitted.
	for _, d := range cfg.PlantDevices() {
		if d.Kind == config.DevLRBeacon {
			b.node("beacon", "beacon", 20+float64(len(tiles))*(tileW+20)+30, tileY+32, 0, d.Label, &Bind{"device", d.ID})
		}
	}
	b.node("lbl-banks", "label", 20, blockY-120, 0, "Banks", nil)
	for i := range cfg.Site.Banks {
		bank := &cfg.Site.Banks[i]
		x := left + blockW/2 + float64(i)*(blockW+gap)
		blk := b.node("bank-"+bank.ID, "bank_block", x, blockY, 0, overviewLabel(cfg, bank), &Bind{"bank", bank.ID})
		blk.Link = "bank-" + bank.ID
		bundle := "bundle-" + bank.ID
		b.node(bundle, "tube_bundle", x-blockW/2-50, blockY, 0, fmt.Sprintf("%d tubes", len(cfg.BankPoints(bank))), &Bind{"bank", bank.ID})
		b.pipe(bundle+".out", "bank-"+bank.ID+".in")
	}
	return b.finish(cfg.Site.PID)
}

// overviewLabel summarises a bank module: points, analysers, options.
func overviewLabel(cfg *config.Config, b *config.Bank) string {
	s := fmt.Sprintf("Bank %s · %d points · %d analyser", b.ID, len(cfg.BankPoints(b)), len(b.Analysers))
	if len(b.Analysers) != 1 {
		s += "s"
	}
	return s
}
