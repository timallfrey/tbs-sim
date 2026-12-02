package sim

import (
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/sim/process"
)

// routeRig runs the 2x20 sim with a stand-in app and sends commands.
type routeRig struct {
	t   *testing.T
	s   *Sim
	cfg *config.Config
	seq int32
}

func newRouteRig(t *testing.T) *routeRig { return newRouteRigFor(t, "2x20") }

func newRouteRigFor(t *testing.T, name string) *routeRig {
	cfg, err := config.Load(filepath.Join("..", "..", "configs", name+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Config: cfg, Start: t0, FakeApp: true})
	if err != nil {
		t.Fatal(err)
	}
	r := &routeRig{t: t, s: s, cfg: cfg}
	r.run(5 * time.Second)
	return r
}

func (r *routeRig) run(d time.Duration) {
	r.t.Helper()
	if err := r.s.RunFor(d); err != nil {
		r.t.Fatal(err)
	}
}

func (r *routeRig) cmd(c contract.Cmd) contract.CmdAck {
	r.t.Helper()
	r.seq++
	c.Seq = r.seq
	r.s.PLC().WriteCmd(c)
	r.run(200 * time.Millisecond)
	ack := r.s.PLC().Snapshot().CmdAck
	if ack.Seq != c.Seq {
		r.t.Fatalf("no ack for %v", contract.CmdCode(c.Code))
	}
	return ack
}

func (r *routeRig) ok(c contract.Cmd) {
	r.t.Helper()
	if a := r.cmd(c); contract.CmdResult(a.Result) != contract.ResultOK {
		r.t.Fatalf("%v: %v reason %d", contract.CmdCode(c.Code), contract.CmdResult(a.Result), a.Reason)
	}
}

// hi returns bank A's high-range analyser (A-HI, analyser 2) live values.
func (r *routeRig) hi() contract.Gases { return r.s.PLC().Snapshot().Analyser[1].Live }

func near32(a float32, b, tol float64) bool { return math.Abs(float64(a)-b) <= tol }

func TestPlantRoutesReachTheAnalysers(t *testing.T) {
	r := newRouteRig(t)
	bankA := int32(1)
	cal := func(g contract.CalGas) {
		r.ok(contract.Cmd{Code: int32(contract.CmdStartCalRoute), Bank: bankA, Arg: float32(g)})
		r.run(90 * time.Second) // line transport + cell response
	}
	end := func() { r.ok(contract.Cmd{Code: int32(contract.CmdEndRoute), Bank: bankA}) }

	cal(contract.CalGasZero)
	if g := r.hi(); !near32(g.CH4Pct, 0, 0.5) || !near32(g.O2Pct, 0, 0.3) || !near32(g.COPpm, 0, 60) {
		t.Errorf("zero gas reads %+v", g)
	}
	end()
	cal(contract.CalGasSpanCH4)
	if g := r.hi(); !near32(g.CH4Pct, 4.0, 0.4) || !near32(g.O2Pct, 0, 0.3) {
		t.Errorf("CH4 span reads %+v, want 4.0 %% CH4", g)
	}
	end()
	cal(contract.CalGasAirAnalyserRm)
	if g := r.hi(); !near32(g.O2Pct, 20.95, 0.3) {
		t.Errorf("reference air reads %+v", g)
	}
	end()

	r.s.Plant().SetBagGas("A", process.GasValues{CH4Pct: ptr(2.5), O2Pct: ptr(18.0)})
	r.ok(contract.Cmd{Code: int32(contract.CmdRouteBagIn), Bank: bankA})
	r.run(90 * time.Second)
	if g := r.hi(); !near32(g.CH4Pct, 2.5, 0.4) || !near32(g.O2Pct, 18.0, 0.3) {
		t.Errorf("bag in reads %+v, want the bag's 2.5 %% CH4 / 18 %% O2", g)
	}
	end()

	// Bag out: P05's tube is drawn through to the bag-out port.
	r.run(90 * time.Second)
	r.ok(contract.Cmd{Code: int32(contract.CmdRouteBagOut), Bank: bankA, Point: 5})
	r.run(60 * time.Second)
	tg := r.s.PLC().Snapshot()
	if tg.Bank[0].SampleFlowLpm < 1 || !tg.Point[4].Selected {
		t.Errorf("bag out: flow %.2f, P05 selected %v", tg.Bank[0].SampleFlowLpm, tg.Point[4].Selected)
	}
	end()

	// Instruments: room temperature, mass flow while sampling.
	r.run(2 * time.Minute)
	tg = r.s.PLC().Snapshot()
	var temp, mass contract.Analog
	for _, in := range r.cfg.PlantInstruments() {
		switch in.ID {
		case "TT-ANALYSER-ROOM":
			temp = tg.Analog[in.Number-1]
		case "A-FT-MASS":
			mass = tg.Analog[in.Number-1]
		}
	}
	if !near32(temp.Value, 24.9, 0.5) || temp.Quality != 0 || mass.Value < 60 || mass.AlarmState != 0 {
		t.Errorf("instruments: room %+v, mass flow %+v", temp, mass)
	}
}

func TestStuckPumpFaults(t *testing.T) {
	r := newRouteRig(t)
	if err := r.s.Plant().SetDeviceStuck("A-CONDENSATE", true); err != nil {
		t.Fatal(err)
	}
	// Stuck while running: take maintenance and command it off.
	for i := 0; i < 3; i++ {
		r.run(time.Second) // the stand-in app's heartbeat reaches the PLC
	}
	r.ok(contract.Cmd{Code: int32(contract.CmdSetMode), Bank: 1, Arg: float32(contract.ModeMaintenance)})
	dev := r.cfg.Device("A-CONDENSATE")
	r.ok(contract.Cmd{Code: int32(contract.CmdSetDevice), Device: int32(dev.Number), Arg: 0})
	r.run(10 * time.Second)
	tg := r.s.PLC().Snapshot()
	if d := tg.Device[dev.Number-1]; !d.Fault || d.Cmd || !d.Fb || tg.Bank[0].FaultWord&contract.BankFaultDevice == 0 {
		t.Errorf("stuck condensate pump: %+v, bank faults %b", d, tg.Bank[0].FaultWord)
	}
}

func ptr(v float64) *float64 { return &v }

// The bench GC analyses the tube routed to its tap, once per route, and
// reports what the analysers can't see (H2, C2s) with N2 as the balance.
func TestGCAnalysesTheRoutedTube(t *testing.T) {
	r := newRouteRigFor(t, "4x10") // GC pod on bank A
	src := process.NewSource(process.Composition{COPpm: 120, CO2Pct: 1.2, CH4Pct: 2.0, O2Pct: 18.5, H2Ppm: 400, C2H4Ppm: 3, C2H6Ppm: 6})
	if err := r.s.Plant().SetSource("P01", src); err != nil {
		t.Fatal(err)
	}
	r.run(10 * time.Minute) // the tube fills with the new gas
	if res, _ := r.s.Plant().GC().Results(0); len(res) != 0 {
		t.Fatalf("GC analysed with nothing routed: %+v", res)
	}
	if a := r.cmd(contract.Cmd{Code: int32(contract.CmdRouteToGC), Bank: 2, Point: 11}); contract.CmdResult(a.Result) == contract.ResultOK {
		t.Error("bank B has no GC tap but the route was accepted")
	}
	r.ok(contract.Cmd{Code: int32(contract.CmdRouteToGC), Bank: 1, Point: 1})
	routed := r.s.Now()
	r.run(10 * time.Minute) // flush, inject, run; the route still holds
	res, latest := r.s.Plant().GC().Results(0)
	if len(res) != 1 || latest != 1 {
		t.Fatalf("want one analysis per route, got %d: %+v", len(res), res)
	}
	g := res[0]
	if g.Tap != 1 || g.InjectedAt.Before(routed) || g.AnalysedAt.Sub(g.InjectedAt) < time.Minute {
		t.Errorf("result %+v (routed at %s)", g, routed)
	}
	for k, want := range map[string]float64{"co_ppm": 120, "co2_pct": 1.2, "ch4_pct": 2.0, "o2_pct": 18.5, "h2_pct": 0.04, "c2h4_ppm": 3, "c2h6_ppm": 6, "n2_pct": 78.29} {
		if math.Abs(g.Gases[k]-want) > 0.05*want+0.02 {
			t.Errorf("%s = %g, want about %g", k, g.Gases[k], want)
		}
	}
	if _, ok := g.Gases["ar_pct"]; ok {
		t.Error("the GC reports argon in the N2 balance, not on its own")
	}
	if more, _ := r.s.Plant().GC().Results(1); len(more) != 0 {
		t.Errorf("results after seq 1: %+v", more)
	}
	r.ok(contract.Cmd{Code: int32(contract.CmdEndRoute), Bank: 1})
	r.run(time.Minute)
	r.ok(contract.Cmd{Code: int32(contract.CmdRouteToGC), Bank: 1, Point: 1})
	r.run(5 * time.Minute)
	if res, _ := r.s.Plant().GC().Results(1); len(res) != 1 {
		t.Errorf("a second route gives a second analysis: %+v", res)
	}
}
