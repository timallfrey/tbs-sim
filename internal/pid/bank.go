package pid

import (
	"errors"
	"fmt"
	"slices"

	"github.com/timallfrey/tbs-sim/internal/config"
)

// Bank module geometry (drawing units; y grows downwards). The sample line
// runs left to right at lineY from the manifold to the analysers.
const (
	bankW, bankH = 1620.0, 720.0
	lineY        = 480.0

	mfX, mfY, mfWidth = 110.0, 60.0, 1230.0
	sampleY           = 150.0 // sample header
	sampleOutX        = 60.0  // where the header turns down to the sample line
	purgeY, purgeStep = 190.0, 18.0
	pumpX             = 1440.0
	pumpY, pumpStep   = 190.0, 56.0
)

// BankSheet generates the P&ID of one bank module: the manifold with its
// point valves and purge groups, the sample line (bag in, reference air,
// vacuum, crossover, sample pump), gas select (inlet, zero and spans),
// conditioning (bag out, cooler, mass flow, rotameter, GC tap, bypass) and
// the analyser rack. Equipment the bank doesn't have is left out and the
// line runs straight through.
func BankSheet(cfg *config.Config, bankID string) (*Sheet, error) {
	bank := cfg.Bank(bankID)
	if bank == nil {
		return nil, fmt.Errorf("unknown bank %q", bankID)
	}
	devs := map[string]bool{}
	for _, d := range cfg.PlantDevices() {
		if d.Bank == bank.ID {
			devs[d.ID] = true
		}
	}
	has := func(suffix string) bool { return devs[bank.ID+"-"+suffix] }
	dev := func(suffix string) *Bind { return device(bank.ID + "-" + suffix) }
	inst := func(suffix string) *Bind { return instrument(bank.ID + "-" + suffix) }

	b := newBuilder("bank-"+bank.ID, "Bank "+bank.ID, bank.ID, bankW, bankH)
	if err := b.manifold(cfg, bank); err != nil {
		return nil, err
	}

	// Section labels.
	b.node("lbl-manifold", "label", mfX, 22, 0, "Sample point manifold · bank "+bank.ID, nil)
	b.node("lbl-line", "label", 20, 440, 0, "Sample line", nil)
	b.node("lbl-select", "label", 500, 440, 0, "Gas select", nil)
	b.node("lbl-cond", "label", 830, 440, 0, "Conditioning", nil)
	b.node("lbl-analysers", "label", 1250, 400, 0, "Analysers", nil)
	b.node("lbl-env", "label", 1250, 610, 0, "Environment", nil)

	// The sample line is a chain of inline elements. Each link runs from the
	// previous element's outlet to the next one's inlet; an element that
	// isn't fitted simply isn't in the chain.
	line := &chain{b: b, out: "mf-sample-out.s", outVia: []Pt{{sampleOutX, lineY}}}

	// Sample line: header or bag in, reference air, sample vacuum, crossover, pump.
	if has("BAG-IN") {
		// Valve3 at 180°: c right (line on), a left (bag), b up (header).
		b.node("v-bagin", "valve3", 60, 480, 180, "Bag in", dev("BAG-IN"))
		b.node("bag-in", "bag_in", 20, 545, 0, "Bag in", nil)
		b.pipe("v-bagin.a", "bag-in.out", Pt{20, 480})
		line.outVia = nil // the header drops straight onto the valve
		line.add("v-bagin.b", "v-bagin.c")
	}
	if has("AIR-AR") {
		b.node("j-air1", "junction", 130, lineY, 0, "", nil)
		b.node("v-air-ar", "valve2", 130, 530, 90, "", dev("AIR-AR"))
		b.node("air-ar", "air_inlet", 85, 585, 0, "Analyser-room air", &Bind{"calgas", config.CalAirAR})
		b.pipe("air-ar.out", "v-air-ar.b", Pt{130, 585})
		b.pipe("v-air-ar.a", "j-air1.s")
		line.add("j-air1.w", "j-air1.e")
	}
	if has("AIR-PR") {
		b.node("j-air2", "junction", 190, lineY, 0, "", nil)
		b.node("v-air-pr", "valve2", 190, 530, 90, "", dev("AIR-PR"))
		b.node("air-pr", "air_inlet", 160, 615, 0, "Pump-room air", &Bind{"calgas", config.CalAirPR})
		b.pipe("air-pr.out", "v-air-pr.b", Pt{190, 615})
		b.pipe("v-air-pr.a", "j-air2.s")
		line.add("j-air2.w", "j-air2.e")
	}
	b.node("j-pt", "junction", 250, lineY, 0, "", nil)
	b.node("pt-sample", "gauge", 250, 410, 0, "Sample vacuum", inst("PT-SAMPLE"))
	b.pipeKind("signal", "pt-sample.tap", "j-pt.n")
	line.add("j-pt.w", "j-pt.e")
	if has("CROSSOVER") {
		b.node("j-cross", "junction", 310, lineY, 0, "", nil)
		b.node("v-cross", "valve2", 310, 530, 90, "Crossover", dev("CROSSOVER"))
		b.node("os-cross", "offsheet", 345, 585, 0, "Bank "+bank.Plant.Crossover, &Bind{"bank", bank.Plant.Crossover})
		b.pipe("v-cross.a", "j-cross.s")
		b.pipe("v-cross.b", "os-cross.p", Pt{310, 585})
		line.add("j-cross.w", "j-cross.e")
	}
	b.node("pump", "pump", 380, lineY, 0, "Sample pump", dev("SAMPLE-PUMP"))
	line.add("pump.in", "pump.out")

	// Gas select: sample inlet, zero and span cylinders.
	b.node("v-inlet", "valve2", 450, lineY, 0, "Sample inlet", dev("SAMPLE-INLET"))
	line.add("v-inlet.a", "v-inlet.b")
	for _, c := range []struct{ j, v, cyl, suffix, gas, label string }{
		{"j-zero", "v-zero", "cyl-zero", "ZERO", config.CalZero, "Zero"},
		{"j-co", "v-co", "cyl-co", "SPAN-CO", config.CalSpanCO, "CO span"},
		{"j-co2", "v-co2", "cyl-co2", "SPAN-CO2", config.CalSpanCO2, "CO2 span"},
		{"j-ch4", "v-ch4", "cyl-ch4", "SPAN-CH4", config.CalSpanCH4, "CH4 span"},
	} {
		x := map[string]float64{"ZERO": 530, "SPAN-CO": 590, "SPAN-CO2": 650, "SPAN-CH4": 710}[c.suffix]
		if !has(c.suffix) {
			continue
		}
		b.node(c.j, "junction", x, lineY, 0, "", nil)
		b.node(c.v, "valve2", x, 540, 90, "", dev(c.suffix))
		b.node(c.cyl, "cylinder", x, 600, 0, c.label, &Bind{"calgas", c.gas})
		b.pipe(c.cyl+".out", c.v+".b")
		b.pipe(c.v+".a", c.j+".s")
		line.add(c.j+".w", c.j+".e")
	}

	// Conditioning: bag out, cooler and condensate, flow, GC select, bypass.
	if has("BAG-OUT") {
		// Valve3 at 270°: c down (from the line), a up (bag), b right.
		b.node("v-bagout", "valve3", 790, 464, 270, "Bag out", dev("BAG-OUT"))
		b.node("bag-out", "bag_out", 790, 395, 0, "Bag out", nil)
		b.pipe("v-bagout.a", "bag-out.in")
		line.add("v-bagout.c", "v-bagout.b")
		line.outVia = []Pt{{830, 464}, {830, lineY}}
	}
	b.node("cooler", "cooler", 880, lineY, 0, "Gas cooler", dev("COOLER"))
	b.node("condensate", "condensate_pump", 880, 545, 0, "Condensate", dev("CONDENSATE"))
	b.node("drain", "drain", 880, 600, 0, "Drain", nil)
	b.pipeKind("liquid", "cooler.drain", "condensate.in")
	b.pipeKind("liquid", "condensate.out", "drain.in")
	line.add("cooler.in", "cooler.out")
	b.node("fm-mass", "flowmeter", 960, lineY, 0, "", inst("FT-MASS"))
	b.node("ft-mass", "gauge", 960, 410, 0, "Mass flow", inst("FT-MASS"))
	b.pipeKind("signal", "ft-mass.tap", "fm-mass.in", Pt{960, 440}, Pt{940, 440})
	line.add("fm-mass.in", "fm-mass.out")
	b.node("rotameter", "rotameter", 1030, lineY, 0, "Flow", nil)
	line.add("rotameter.in", "rotameter.out")
	if has("GC") {
		b.node("v-gc", "valve3", 1100, 464, 270, "GC", dev("GC"))
		b.node("gc", "gc", 1160, 395, 0, "GC", nil)
		b.pipe("v-gc.a", "gc.in", Pt{1100, 395})
		line.add("v-gc.c", "v-gc.b")
		line.outVia = []Pt{{1160, 464}, {1160, lineY}}
	}
	b.node("v-bypass", "valve3", 1200, 464, 270, "Bypass", dev("BYPASS"))
	b.node("vent-bypass", "vent", 1200, 400, 0, "", nil)
	b.pipe("v-bypass.a", "vent-bypass.in")
	line.add("v-bypass.c", "v-bypass.b")
	line.outVia = []Pt{{1230, 464}, {1230, lineY}}
	b.node("rack", "analyser_rack", 1350, lineY, 0, "", &Bind{"bank", bank.ID})
	b.node("vent-rack", "vent", 1490, 430, 0, "", nil)
	line.add("rack.in", "rack.out")
	b.pipe("rack.out", "vent-rack.in", Pt{1490, lineY})

	// Environment.
	b.node("tt-ar", "gauge", 1290, 665, 0, "Analyser room", instrument("TT-ANALYSER-ROOM"))
	b.node("tt-er", "gauge", 1420, 665, 0, "Electrical room", instrument("TT-ELECTRICAL-ROOM"))

	s, err := b.finish(cfg.Site.PID)
	if err != nil {
		return nil, err
	}
	// Anything of the bank's the module didn't draw goes in the ancillary
	// panel, so every device is on screen by construction.
	drawn := map[string]bool{}
	for _, n := range s.Nodes {
		if n.Bind != nil {
			drawn[n.Bind.Kind+":"+n.Bind.ID] = true
		}
	}
	for _, d := range cfg.PlantDevices() {
		if d.Bank == bank.ID && !drawn["device:"+d.ID] {
			s.Ancillary = append(s.Ancillary, Bind{"device", d.ID})
		}
	}
	for _, in := range cfg.PlantInstruments() {
		if in.Bank == bank.ID && !drawn["instrument:"+in.ID] {
			s.Ancillary = append(s.Ancillary, Bind{"instrument", in.ID})
		}
	}
	return s, nil
}

// chain links inline elements along the sample line.
type chain struct {
	b      *builder
	out    string // previous element's outlet
	outVia []Pt   // route from that outlet back onto the line
}

func (c *chain) add(in, out string) {
	c.b.pipe(c.out, in, c.outVia...)
	c.out, c.outVia = out, nil
}

// manifold draws the sample-point manifold: a tube and a 3-way point valve
// per point, the sample header ending at "mf-sample-out", and per purge
// group a purge header running to its purge pump, vacuum gauge and vent.
func (b *builder) manifold(cfg *config.Config, bank *config.Bank) error {
	pts := cfg.BankPoints(bank)
	slices.SortFunc(pts, func(a, b *config.Point) int { return a.ManifoldPort - b.ManifoldPort })
	if ov := cfg.Site.PID; ov != nil && len(ov.PointOrder[bank.ID]) > 0 {
		pts = orderPoints(pts, ov.PointOrder[bank.ID], &b.s.Dropped, bank.ID)
	}
	if len(pts) == 0 {
		return errors.New("bank has no points")
	}
	groups := cfg.PurgeGroups(bank)
	groupOf := map[string]int{}
	for gi, grp := range groups {
		for _, id := range grp {
			groupOf[id] = gi + 1
		}
	}
	sp := mfWidth / float64(len(pts))
	b.node("mf-sample-out", "junction", sampleOutX, sampleY, 0, "", nil)
	prevSample := "mf-sample-out.e"
	prevPurge := map[int]string{}
	for i, p := range pts {
		x := mfX + sp*(float64(i)+0.5)
		tube, valve, js, jp := "mf-tube-"+p.ID, "mf-pv-"+p.ID, "mf-js-"+p.ID, "mf-jp-"+p.ID
		// Valve at 90°: common at the top (from the tube), a (energised: to
		// the sample header) at the bottom, b (purge) on the left.
		b.node(tube, "tube", x, mfY, 0, p.ID, &Bind{"point", p.ID})
		b.node(valve, "valve3", x, mfY+46, 90, "", device("PV-"+p.ID))
		b.node(js, "junction", x, sampleY, 0, "", nil)
		b.pipe(tube+".out", valve+".c")
		b.pipe(valve+".a", js+".n")
		b.pipe(prevSample, js+".w")
		prevSample = js + ".e"

		grp := groupOf[p.ID]
		b.node(jp, "junction", x-16, purgeY+float64(grp-1)*purgeStep, 0, "", nil)
		b.pipe(valve+".b", jp+".n")
		if prev, ok := prevPurge[grp]; ok {
			b.pipe(prev, jp+".w")
		}
		prevPurge[grp] = jp + ".e"
	}
	for gi := range groups {
		grp := gi + 1
		py := purgeY + float64(gi)*purgeStep
		y := pumpY + float64(gi)*pumpStep
		pump, vent, gauge := fmt.Sprintf("mf-purge-%d", grp), fmt.Sprintf("mf-purge-vent-%d", grp), fmt.Sprintf("mf-purge-pt-%d", grp)
		b.node(pump, "purge_pump", pumpX, y, 0, fmt.Sprintf("Purge %d", grp), device(fmt.Sprintf("%s-PURGE-%d", bank.ID, grp)))
		b.node(vent, "vent", pumpX+60, y-24, 0, "", nil)
		b.node(gauge, "gauge", pumpX+110, y+4, 0, "", instrument(fmt.Sprintf("%s-PT-PURGE-%d", bank.ID, grp)))
		if prev, ok := prevPurge[grp]; ok {
			b.pipe(prev, pump+".in", Pt{pumpX - 50, py}, Pt{pumpX - 50, y})
		}
		b.pipe(pump+".out", vent+".in", Pt{pumpX + 60, y})
		b.pipeKind("signal", gauge+".tap", pump+".in", Pt{pumpX + 110, y + 30}, Pt{pumpX - 30, y + 30})
	}
	return nil
}

// orderPoints applies a point-order override: listed points first in that
// order, then any the list doesn't name, in port order. Listed IDs that
// aren't in the bank any more are reported as dropped.
func orderPoints(pts []*config.Point, order []string, dropped *[]string, bank string) []*config.Point {
	byID := map[string]*config.Point{}
	for _, p := range pts {
		byID[p.ID] = p
	}
	var out []*config.Point
	used := map[string]bool{}
	for _, id := range order {
		if p := byID[id]; p != nil && !used[id] {
			out = append(out, p)
			used[id] = true
		} else if p == nil {
			*dropped = append(*dropped, fmt.Sprintf("point_order %s: %s not in the bank", bank, id))
		}
	}
	for _, p := range pts {
		if !used[p.ID] {
			out = append(out, p)
		}
	}
	return out
}
