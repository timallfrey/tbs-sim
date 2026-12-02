package pid

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/timallfrey/tbs-sim/internal/config"
)

func load(t *testing.T, name string) *config.Config {
	t.Helper()
	cfg, err := config.Load(filepath.Join("..", "..", "configs", name+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func node(s *Sheet, id string) *Node {
	for i := range s.Nodes {
		if s.Nodes[i].ID == id {
			return &s.Nodes[i]
		}
	}
	return nil
}

func hasPipe(s *Sheet, from, to string) bool {
	return slices.ContainsFunc(s.Pipes, func(p Pipe) bool { return p.From.Node == from && p.To.Node == to })
}

// Every example config's P&IDs pass the check: every device on screen,
// every symbol bound, every bind valid, every pipe on its ports.
func TestExampleConfigsCheck(t *testing.T) {
	for _, name := range []string{"1x10", "1x40", "2x20", "4x10"} {
		cfg := load(t, name)
		sheets, err := Sheets(cfg)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(sheets) != len(cfg.Site.Banks)+1 {
			t.Errorf("%s: %d sheets", name, len(sheets))
		}
		for _, p := range Check(cfg, sheets) {
			t.Errorf("%s: %s", name, p)
		}
		for _, s := range sheets[1:] {
			count := map[string]int{}
			for _, n := range s.Nodes {
				count[n.Symbol]++
			}
			b := cfg.Bank(s.Bank)
			if count["tube"] != len(cfg.BankPoints(b)) || count["purge_pump"] != len(cfg.PurgeGroups(b)) {
				t.Errorf("%s %s: %d tubes, %d purge pumps", name, s.ID, count["tube"], count["purge_pump"])
			}
			if len(s.Ancillary) > 0 {
				t.Errorf("%s %s: standard devices fell into the ancillary panel: %v", name, s.ID, s.Ancillary)
			}
		}
	}
}

// Equipment a bank doesn't have isn't drawn: the line runs straight through.
func TestOptionsLeftOut(t *testing.T) {
	cfg := load(t, "2x20") // no GC
	s, err := BankSheet(cfg, "A")
	if err != nil {
		t.Fatal(err)
	}
	if node(s, "v-gc") != nil || node(s, "gc") != nil {
		t.Error("GC drawn on a bank without one")
	}
	if !hasPipe(s, "rotameter", "v-bypass") {
		t.Error("line should run straight from the rotameter to the bypass")
	}
	// Write the bank sheet for the HMI's flow-path tests.
	b, _ := json.MarshalIndent(s, "", " ")
	if err := os.WriteFile(filepath.Join("..", "..", "web", "src", "pid", "bank-2x20-A.fixture.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}

	cfg = load(t, "1x10") // no pump-room air
	s, err = BankSheet(cfg, "A")
	if err != nil {
		t.Fatal(err)
	}
	if node(s, "v-air-pr") != nil || node(s, "air-pr") != nil || node(s, "j-air2") != nil {
		t.Error("pump-room air drawn on a bank without it")
	}
	if !hasPipe(s, "j-air1", "j-pt") {
		t.Error("line should run from analyser-room air straight to the vacuum tap")
	}

	cfg = load(t, "2x20")
	cfg.Site.Banks[0].Options = &config.BankOptions{BagPort: ptr(false), Cal: []string{config.CalZero}}
	s, err = BankSheet(cfg, "A")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"v-bagin", "bag-in", "v-bagout", "bag-out", "v-co", "cyl-ch4", "v-air-ar"} {
		if node(s, id) != nil {
			t.Errorf("%s drawn though not fitted", id)
		}
	}
	for _, p := range [][2]string{{"mf-sample-out", "j-pt"}, {"pump", "v-inlet"}, {"v-inlet", "j-zero"}, {"j-zero", "cooler"}} {
		if !hasPipe(s, p[0], p[1]) {
			t.Errorf("no straight-through pipe %s → %s", p[0], p[1])
		}
	}
	if probs := Check(cfg, []*Sheet{s}); len(probs) > 0 {
		for _, p := range probs {
			if !strings.Contains(p.Msg, "on no sheet") || strings.Contains(p.Msg, "A-") || strings.Contains(p.Msg, "PV-P0") || strings.Contains(p.Msg, "PV-P1") {
				t.Errorf("reduced bank: %s", p)
			}
		}
	}
}

// Overrides move nodes and add notes; ones whose node is gone after a
// regeneration are dropped and reported, never an error (PLAN.md §17).
func TestOverridesSurviveRegeneration(t *testing.T) {
	ov := &config.PIDOverrides{
		Nudge: map[string]config.PIDOffset{
			"bank-A/pump":    {DX: 10, DY: -5},
			"bank-B/v-cross": {DX: 5},
			"bank-C/rack":    {DY: 20},
		},
		Annotations: []config.PIDAnnotation{{Sheet: "bank-A", X: 600, Y: 700, Text: "Spare port on P19"}},
		PointOrder:  map[string][]string{"A": {"P03", "P01", "P99"}},
	}
	two := load(t, "2x20")
	two.Site.PID = ov
	a, err := BankSheet(two, "A")
	if err != nil {
		t.Fatal(err)
	}
	if p := node(a, "pump"); p.X != 390 || p.Y != 475 || p.Ports["in"] != (Pt{372, 475}) {
		t.Errorf("nudged pump at %v,%v ports %v", p.X, p.Y, p.Ports)
	}
	if n := node(a, "note-1"); n == nil || n.Label != "Spare port on P19" {
		t.Error("annotation missing")
	}
	if t3, t1 := node(a, "mf-tube-P03"), node(a, "mf-tube-P01"); t3.X >= t1.X {
		t.Error("point order override not applied")
	}
	if len(a.Dropped) != 1 || !strings.Contains(a.Dropped[0], "P99") {
		t.Errorf("dropped %v", a.Dropped)
	}
	if probs := Check(two, []*Sheet{a}); !slices.ContainsFunc(probs, func(p Problem) bool { return strings.Contains(p.Msg, "P99") }) {
		t.Error("check should report the stale override")
	}

	// The same overrides on 4×10: bank A's still apply, bank C's now does,
	// bank B has no crossover so its nudge is dropped.
	four := load(t, "4x10")
	four.Site.PID = ov
	sheets, err := Sheets(four)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sheets {
		switch s.ID {
		case "bank-A":
			if node(s, "pump").X != 390 {
				t.Error("bank A nudge lost on regeneration")
			}
		case "bank-B":
			if len(s.Dropped) != 1 || !strings.Contains(s.Dropped[0], "v-cross") {
				t.Errorf("bank B dropped %v", s.Dropped)
			}
		case "bank-C":
			if node(s, "rack").Y != lineY+20 {
				t.Error("bank C nudge not applied")
			}
		}
	}
}

func TestOverview(t *testing.T) {
	cfg := load(t, "4x10")
	s, err := OverviewSheet(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []string{"A", "B", "C", "D"} {
		n := node(s, "bank-"+b)
		if n == nil || n.Link != "bank-"+b || n.Bind.ID != b {
			t.Errorf("bank block %s: %+v", b, n)
		}
	}
	if n := node(s, "bank-C"); !strings.Contains(n.Label, "10 points · 1 analyser") {
		t.Errorf("bank C label %q", n.Label)
	}
	for _, st := range []string{"plc", "room", "power", "purge"} {
		if node(s, "st-"+st) == nil {
			t.Errorf("no %s status tile", st)
		}
	}
}

func TestCheckFindsProblems(t *testing.T) {
	cfg := load(t, "2x20")
	s, err := BankSheet(cfg, "A")
	if err != nil {
		t.Fatal(err)
	}
	s.Nodes = slices.DeleteFunc(s.Nodes, func(n Node) bool { return n.ID == "pump" })
	node(s, "v-inlet").Bind = nil
	node(s, "v-zero").Bind = &Bind{"device", "B-ZERO"}
	node(s, "cooler").Bind = &Bind{"device", "A-NOPE"}
	s.Pipes[0].Points[0].X += 3
	probs := Check(cfg, []*Sheet{s})
	var msgs []string
	for _, p := range probs {
		msgs = append(msgs, p.Msg)
	}
	all := strings.Join(msgs, "\n")
	for _, want := range []string{"A-SAMPLE-PUMP is on no sheet", "v-inlet (valve2) is not bound", "B-ZERO belongs to bank B", `no device "A-NOPE"`, "doesn't start and end on its ports"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in:\n%s", want, all)
		}
	}
}

func TestRotation(t *testing.T) {
	if p := rotate(Pt{-16, 0}, 90); p != (Pt{0, -16}) {
		t.Errorf("c at 90°: %v", p)
	}
	if p := rotate(Pt{0, 16}, 270); p != (Pt{16, 0}) {
		t.Errorf("b at 270°: %v", p)
	}
}

func ptr[T any](v T) *T { return &v }
