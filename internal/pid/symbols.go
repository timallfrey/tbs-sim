package pid

// Pt is a position in layout units (SVG user units; y grows downwards).
type Pt struct {
	X float64 `json:"x" yaml:"x"`
	Y float64 `json:"y" yaml:"y"`
}

// Rule says which ports a symbol connects, and when. When is "always",
// "on" (the bound device's reported state is energised/running) or "off".
// Directed rules pass flow only from the first port to the second (pumps).
type Rule struct {
	When     string      `json:"when"`
	Connect  [][2]string `json:"connect"`
	Directed bool        `json:"directed,omitempty"`
}

// Symbol is a catalogue entry.
type Symbol struct {
	Name    string        `json:"name"`
	W, H    float64       `json:"-"`
	Size    [2]float64    `json:"size"`
	Ports   map[string]Pt `json:"ports"` // unrotated, relative to the node's centre
	Rules   []Rule        `json:"rules,omitempty"`
	Source  string        `json:"source,omitempty"`  // gas enters here: tube, cal, air, bag, other
	Sink    string        `json:"sink,omitempty"`    // gas leaves here: analysers, gc, bag-out, purge, vent, other
	Medium  string        `json:"medium,omitempty"`  // "liquid": not on the gas path
	Binds   []string      `json:"binds,omitempty"`   // bind kinds it accepts
	Dynamic bool          `json:"dynamic,omitempty"` // ports come from the node (headers)
}

func sym(name string, w, h float64, ports map[string]Pt) *Symbol {
	return &Symbol{Name: name, Size: [2]float64{w, h}, Ports: ports}
}

// Catalogue is every symbol the renderer knows.
var Catalogue = func() map[string]*Symbol {
	c := map[string]*Symbol{}
	add := func(s *Symbol) { c[s.Name] = s }

	// Tube inlet from a sample point (gas source).
	t := sym("tube", 22, 22, map[string]Pt{"out": {0, 11}})
	t.Source, t.Binds = "tube", []string{"point"}
	t.Rules = []Rule{{When: "always"}}
	add(t)

	// 2-way solenoid valve: a↔b when energised.
	v2 := sym("valve2", 32, 22, map[string]Pt{"a": {-16, 0}, "b": {16, 0}})
	v2.Rules, v2.Binds = []Rule{{When: "on", Connect: [][2]string{{"a", "b"}}}}, []string{"device"}
	add(v2)

	// 3-way solenoid valve: common↔a energised, common↔b de-energised.
	v3 := sym("valve3", 32, 32, map[string]Pt{"c": {-16, 0}, "a": {16, 0}, "b": {0, 16}})
	v3.Rules = []Rule{{When: "on", Connect: [][2]string{{"c", "a"}}}, {When: "off", Connect: [][2]string{{"c", "b"}}}}
	v3.Binds = []string{"device"}
	add(v3)

	// Pump: in→out while running.
	p := sym("pump", 36, 36, map[string]Pt{"in": {-18, 0}, "out": {18, 0}})
	p.Rules, p.Binds = []Rule{{When: "on", Connect: [][2]string{{"in", "out"}}, Directed: true}}, []string{"device"}
	add(p)

	// Purge pump: pulls a purge header and exhausts to vent.
	pp := sym("purge_pump", 36, 36, map[string]Pt{"in": {-18, 0}, "out": {18, 0}})
	pp.Rules, pp.Binds = []Rule{{When: "on", Connect: [][2]string{{"in", "out"}}, Directed: true}}, []string{"device"}
	add(pp)

	// Condensate pump (liquid side, not on the gas path).
	cp := sym("condensate_pump", 26, 26, map[string]Pt{"in": {0, -13}, "out": {0, 13}})
	cp.Medium, cp.Binds = "liquid", []string{"device"}
	add(cp)

	// Gas cooler: gas passes through; condensate leaves at the drain.
	co := sym("cooler", 56, 28, map[string]Pt{"in": {-28, 0}, "out": {28, 0}, "drain": {0, 14}})
	co.Rules, co.Binds = []Rule{{When: "always", Connect: [][2]string{{"in", "out"}}}}, []string{"device"}
	add(co)

	// Inline flow elements.
	fm := sym("flowmeter", 28, 28, map[string]Pt{"in": {-14, 0}, "out": {14, 0}})
	fm.Rules, fm.Binds = []Rule{{When: "always", Connect: [][2]string{{"in", "out"}}}}, []string{"instrument", ""}
	add(fm)
	ro := sym("rotameter", 20, 34, map[string]Pt{"in": {-10, 0}, "out": {10, 0}})
	ro.Rules = []Rule{{When: "always", Connect: [][2]string{{"in", "out"}}}}
	add(ro)

	// Instrument readout (vacuum, temperature, ...): display only; "tap" is
	// for a signal line to the pipe it measures.
	g := sym("gauge", 64, 30, map[string]Pt{"tap": {0, 15}})
	g.Binds = []string{"instrument"}
	add(g)

	// Sources and sinks.
	cy := sym("cylinder", 26, 50, map[string]Pt{"out": {0, -25}})
	cy.Source, cy.Binds = "cal", []string{"calgas"}
	cy.Rules = []Rule{{When: "always"}}
	add(cy)
	ai := sym("air_inlet", 26, 22, map[string]Pt{"out": {13, 0}})
	ai.Source, ai.Binds = "air", []string{"calgas"}
	ai.Rules = []Rule{{When: "always"}}
	add(ai)
	bi := sym("bag_in", 26, 26, map[string]Pt{"out": {0, -13}})
	bi.Source = "bag"
	bi.Rules = []Rule{{When: "always"}}
	add(bi)
	bo := sym("bag_out", 26, 26, map[string]Pt{"in": {0, 13}})
	bo.Sink = "bag-out"
	add(bo)
	gc := sym("gc", 60, 40, map[string]Pt{"in": {-30, 0}})
	gc.Sink = "gc"
	add(gc)
	ve := sym("vent", 22, 22, map[string]Pt{"in": {0, 11}})
	ve.Sink = "vent"
	add(ve)
	dr := sym("drain", 18, 18, map[string]Pt{"in": {0, -9}})
	dr.Medium = "liquid"
	add(dr)
	os := sym("offsheet", 70, 24, map[string]Pt{"p": {-35, 0}})
	os.Source, os.Sink, os.Binds = "other", "other", []string{"bank", ""}
	add(os)

	// Analyser rack: the analysers are the sink; gas exhausts at out.
	ar := sym("analyser_rack", 200, 120, map[string]Pt{"in": {-100, 0}, "out": {100, 0}})
	ar.Sink, ar.Binds = "analysers", []string{"bank"}
	ar.Rules = []Rule{{When: "always", Connect: [][2]string{{"in", "out"}}}}
	add(ar)

	// Plumbing: junctions and headers connect all their ports.
	j := sym("junction", 6, 6, map[string]Pt{"n": {0, 0}, "e": {0, 0}, "s": {0, 0}, "w": {0, 0}})
	j.Rules = []Rule{{When: "always"}}
	add(j)
	h := sym("header", 0, 0, map[string]Pt{})
	h.Dynamic, h.Rules = true, []Rule{{When: "always"}}
	add(h)

	// Site overview: a bank module summarised as one block, and status
	// tiles for the site-wide states (room, power, UPS, PLC comms, purge).
	bb := sym("bank_block", 300, 170, map[string]Pt{"in": {-150, 0}})
	bb.Binds = []string{"bank"}
	add(bb)
	st := sym("status_tile", 190, 64, map[string]Pt{})
	st.Binds = []string{"system"}
	add(st)
	// The last-resort beacon/siren: a site device with no gas path.
	bc := sym("beacon", 40, 40, map[string]Pt{})
	bc.Binds = []string{"device"}
	add(bc)
	bundle := sym("tube_bundle", 60, 26, map[string]Pt{"out": {30, 0}})
	bundle.Binds = []string{"bank"}
	add(bundle)

	// Text: section labels and engineer annotations.
	add(sym("label", 0, 0, map[string]Pt{}))
	add(sym("annotation", 0, 0, map[string]Pt{}))
	return c
}()
