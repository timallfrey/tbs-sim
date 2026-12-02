package eng

import (
	"crypto/ed25519"
	"crypto/rand"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/timallfrey/tbs-sim/internal/cfgpkg"
	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/design"
)

func std(t *testing.T) *design.Design {
	t.Helper()
	d, err := design.Get(design.Ref{Name: "TBS-STD", Revision: 1})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func load(t *testing.T, name string) *config.Config {
	t.Helper()
	c, err := config.Load(filepath.Join("..", "..", "configs", name+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Every example config is expressible on the standard design, and the
// spec generates the same config back.
func TestRoundTrip(t *testing.T) {
	d := std(t)
	for _, name := range []string{"1x10", "1x40", "2x20", "4x10"} {
		c := load(t, name)
		s, err := SpecFromConfig(c, d)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		y, err := s.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		s2, err := ParseSpec(y)
		if err != nil {
			t.Fatalf("%s: spec doesn't re-read: %v\n%s", name, err, y)
		}
		g, raw, err := Generate(s2, d)
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, raw)
		}
		if diff := config.Diff(c, g); len(diff) > 0 {
			t.Errorf("%s: generated config differs: %+v", name, diff)
		}
		if strings.Contains(string(raw), ": null") {
			t.Errorf("%s: generated YAML has nulls", name)
		}
	}
}

// The demo's re-spec: 2×20 → 4×10 by changing the banks only. Every point
// keeps its site details; the numbering stays consecutive; the PLC topology
// changes.
func TestRespec(t *testing.T) {
	d := std(t)
	s, err := SpecFromConfig(load(t, "2x20"), d)
	if err != nil {
		t.Fatal(err)
	}
	s.Version = 2
	s.Banks = []SpecBank{
		{ID: "A", Cabinet: "CAB1", Points: 10, Analysers: 2, GCTap: true},
		{ID: "B", Cabinet: "CAB1", Points: 10, Analysers: 2},
		{ID: "C", Cabinet: "CAB2", Points: 10, Analysers: 1},
		{ID: "D", Cabinet: "CAB2", Points: 10, Analysers: 1},
	}
	c, _, err := Generate(s, d)
	if err != nil {
		t.Fatal(err)
	}
	if s.Arrangement() != "4×10" || len(c.Site.Banks) != 4 {
		t.Fatalf("arrangement %s", s.Arrangement())
	}
	p15 := c.Point("P15")
	if p15.Bank != "B" || p15.ManifoldPort != 5 || p15.Number != 15 || p15.Name != load(t, "2x20").Point("P15").Name {
		t.Errorf("P15 after re-spec: %+v", p15)
	}
	if a := c.Bank("D").Analysers; len(a) != 1 || a[0].ID != "D-1" || a[0].Number != 7 {
		t.Errorf("bank D analysers %+v", a)
	}
	prm, err := c.Params()
	if err != nil || !prm.Bank[3].Fitted || prm.Point[39].Bank != 4 {
		t.Errorf("params %v", err)
	}
}

func TestValidate(t *testing.T) {
	d := std(t)
	s, _ := SpecFromConfig(load(t, "2x20"), d)
	s.Banks[1].Points = 25                       // 45 points
	s.Banks[0].Analysers = 3                     // not 1 or 2
	s.Points[3].Tube.LengthM = 20000             // outside the envelope
	s.Points[4].Name = ""                        // required
	s.Points = append(s.Points, s.Points[0])     // duplicate point
	s.Banks = append(s.Banks, SpecBank{ID: "a"}) // bad id, no points
	var msgs []string
	for _, p := range s.Validate(d) {
		msgs = append(msgs, p.String())
	}
	all := strings.Join(msgs, "\n")
	for _, want := range []string{"45 points in all", "banks[0].analysers: 3", "points[3].tube.length_m: 20000 m outside", "points[4].name: point 5 needs a name",
		"point 1 described twice", `banks[2].id: "a"`, "banks[2].points: at least 1"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in:\n%s", want, all)
		}
	}
	if _, _, err := Generate(s, d); err == nil {
		t.Error("generated from an invalid spec")
	}
}

func TestBuildAndExport(t *testing.T) {
	d := std(t)
	s, _ := SpecFromConfig(load(t, "1x10"), d)
	o, err := Build(s, d, "test", "eng", "first install", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	b, err := o.Export(priv)
	if err != nil {
		t.Fatal(err)
	}
	p, err := cfgpkg.Read(b)
	if err == nil {
		err = p.Verify(cfgpkg.Trust{cfgpkg.KeyID(pub): pub})
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfgpkg.Validate(p); err != nil {
		t.Fatal(err)
	}
	if p.Manifest.Design.String() != "TBS-STD rev 1" || p.File(cfgpkg.SpecFile) == nil || p.File(cfgpkg.IOListFile) == nil || p.File(cfgpkg.ChecklistFile) == nil {
		t.Errorf("manifest %+v, files %v", p.Manifest, len(p.Files))
	}
	if !strings.Contains(o.Checklist, "Point 10 P10") || !strings.Contains(o.Checklist, "Cal inlet air_analyser_room") || strings.Contains(o.Checklist, "air_pump_room") {
		t.Errorf("checklist:\n%s", o.Checklist)
	}

	// IO layout rule: 1×10 uses points 1–10, so module 2 has 9 and 10 in
	// use and 11–16 spare; modules 3–5 and bank slots 2–4 aren't fitted.
	status := map[string]string{}
	for _, r := range o.IOList {
		status[r.Module+"/"+r.Tag] = r.Status
	}
	for key, want := range map[string]string{
		"PT-M2 (points 9–16)/TBS_Device[9].Cmd":  IOInUse,
		"PT-M2 (points 9–16)/TBS_Device[10].Cmd": IOSpare,
		"PT-M3 (points 17–24)/":                  IONotFitted,
		"B2 (bank slot 2)/":                      IONotFitted,
		"B1-DO (bank A)/TBS_Device[51].Cmd":      IOSpare, // pump-room air: not fitted in 1x10
		"B1-COM (bank A)/TBS_Analyser[1]":        IOSpare, // single analyser
	} {
		if got := status[key]; got != want {
			t.Errorf("%s: %q, want %q", key, got, want)
		}
	}
}

// The candidate config runs on the bench sim before export.
func TestSimTest(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the sim")
	}
	d := std(t)
	s, _ := SpecFromConfig(load(t, "2x20"), d)
	s.Banks = []SpecBank{{ID: "A", Cabinet: "CAB1", Points: 10, Analysers: 2}, {ID: "B", Cabinet: "CAB1", Points: 10, Analysers: 2},
		{ID: "C", Cabinet: "CAB2", Points: 10, Analysers: 1}, {ID: "D", Cabinet: "CAB2", Points: 10, Analysers: 1}}
	c, _, err := Generate(s, d)
	if err != nil {
		t.Fatal(err)
	}
	r, err := SimTest(c, nil, 4*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Pass || len(r.Banks) != 4 || r.Banks[3].PointsSampled != r.Banks[3].Points {
		t.Errorf("sim test: %+v", r)
	}
}
