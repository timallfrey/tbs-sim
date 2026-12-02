package layout

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/timallfrey/tbs-sim/internal/config"
)

func load(t *testing.T, cfgName string) (*config.Config, *File) {
	t.Helper()
	cfg, err := config.Load(filepath.Join("..", "..", "configs", cfgName+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := Load(filepath.Join("..", "..", "layouts"), "standard")
	if err != nil {
		t.Fatal(err)
	}
	return cfg, f
}

func TestStandardLayoutResolvesEverywhere(t *testing.T) {
	for _, name := range []string{"1x10", "1x40", "2x20", "4x10"} {
		cfg, f := load(t, name)
		for _, b := range cfg.Site.Banks {
			r, err := Resolve(f, cfg, b.ID)
			if err != nil {
				t.Fatalf("%s bank %s: %v", name, b.ID, err)
			}
			count := map[string]int{}
			for _, n := range r.Nodes {
				count[n.Symbol]++
			}
			nPts := len(cfg.BankPoints(&b))
			if count["tube"] != nPts || count["purge_pump"] != len(cfg.PurgeGroups(&b)) {
				t.Errorf("%s bank %s: %d tubes, %d purge pumps; want %d, %d", name, b.ID, count["tube"], count["purge_pump"], nPts, len(cfg.PurgeGroups(&b)))
			}
			hasGC := count["gc"] > 0
			if want := cfg.Device(b.ID+"-GC") != nil; hasGC != want {
				t.Errorf("%s bank %s: GC drawn %v, fitted %v", name, b.ID, hasGC, want)
			}
			ports := map[string]Pt{}
			for _, n := range r.Nodes {
				for p, pt := range n.Ports {
					ports[n.ID+"."+p] = pt
				}
			}
			for _, p := range r.Pipes {
				if p.Points[0] != ports[p.From.Node+"."+p.From.Port] || p.Points[len(p.Points)-1] != ports[p.To.Node+"."+p.To.Port] {
					t.Errorf("%s bank %s: pipe %s doesn't start/end on its ports", name, b.ID, p.ID)
				}
				for i := 1; i < len(p.Points); i++ {
					a, c := p.Points[i-1], p.Points[i]
					if a.X != c.X && a.Y != c.Y {
						t.Errorf("%s: pipe %s has a diagonal segment", name, p.ID)
					}
				}
			}
		}
	}
}

func TestOptionalGCPassesThrough(t *testing.T) {
	cfg, f := load(t, "2x20") // no GC
	r, err := Resolve(f, cfg, "A")
	if err != nil {
		t.Fatal(err)
	}
	var gc *RNode
	for i := range r.Nodes {
		if r.Nodes[i].ID == "v-gc" {
			gc = &r.Nodes[i]
		}
		if r.Nodes[i].ID == "gc" {
			t.Error("GC sink drawn on a bank without a GC")
		}
	}
	if gc == nil || !gc.Plain || len(gc.Ports) != 2 || gc.Bind != nil {
		t.Fatalf("GC valve should be a plain pass-through: %+v", gc)
	}
	for _, p := range r.Pipes {
		if p.From.Node == "v-gc" && p.From.Port == "a" || p.To.Node == "gc" {
			t.Errorf("pipe to the missing GC kept: %+v", p)
		}
	}
	// Write the resolved layout for the HMI's flow-path tests.
	b, _ := json.MarshalIndent(r, "", " ")
	os.WriteFile(filepath.Join("..", "..", "web", "src", "lib", "layout-2x20-A.fixture.json"), b, 0o644)
}

func TestResolveErrors(t *testing.T) {
	cfg, _ := load(t, "2x20")
	f := &File{Name: "bad", Nodes: []Node{
		{ID: "a", Symbol: "warp_drive"},
		{ID: "b", Symbol: "valve2", Bind: &Bind{Device: "{bank}-NOPE"}},
		{ID: "c", Symbol: "pump", Bind: &Bind{Device: "B-SAMPLE-PUMP"}},                 // another bank's device
		{ID: "d", Symbol: "valve2", Optional: true, Bind: &Bind{Device: "{bank}-NOPE"}}, // dropped, fine
	}, Pipes: []Pipe{{From: "b.a", To: "c.nope"}, {From: "x.a", To: "b.b"}, {From: "d.a", To: "b.b"}}}
	_, err := Resolve(f, cfg, "A")
	for _, want := range []string{"warp_drive", "A-NOPE", "B-SAMPLE-PUMP", `no port "nope"`, `"x.a": unknown node`} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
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
