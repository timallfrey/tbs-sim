package config

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

const base = `
version: 3
site:
  name: Test Mine
  cabinets:
    - {id: CAB1, name: Cabinet 1}
  banks:
    - id: A
      cabinet: CAB1
      manifold_ports: 4
      analysers:
        - id: A-LO
          model: S715
          range: low
          gases:
            CO:  {min: 0, max: 1000, unit: ppm}
            CH4: {min: 0, max: 5, unit: "%"}
            O2:  {min: 0, max: 25, unit: "%"}
        - id: A-HI
          model: S715
          range: high
          gases:
            CO:  {min: 0, max: 10000, unit: ppm}
            CH4: {min: 0, max: 100, unit: "%"}
            O2:  {min: 0, max: 25, unit: "%"}
      range_switch:
        CO:  {to_high: 900, to_low: 800}
        CH4: {to_high: 4.5, to_low: 4.0}
        O2:  {use: low}
      timing: {flush_s: 60, stabilise_s: 20, read_window_s: 10, restart_stabilise_s: 300, manual_timeout_s: 1800}
      faults:
        sample_flow_min_lpm: 1
        sample_flow_delay_s: 15
        tube: {purge_flow_min_lpm: 0.5, purge_flow_max_lpm: 5, purge_vacuum_min_kpa: 5, purge_vacuum_max_kpa: 80, delay_s: 120}
  points:
    - {id: P1, name: One,   bank: A, manifold_port: 1, tube: {length_m: 4200, bore_mm: 6.35, purge_flow_lpm: 2}}
    - {id: P2, name: Two,   bank: A, manifold_port: 2, tube: {length_m: 1000, bore_mm: 6.35, purge_flow_lpm: 2}, priority: 3}
    - {id: P4, name: Four,  bank: A, manifold_port: 4, tube: {length_m: 9000, bore_mm: 6.35, purge_flow_lpm: 2}, enabled: false,
       tube_faults: {purge_vacuum_max_kpa: 90}}
  interface_consumers:
    - {id: SITE1, kind: stub}
`

func parseBase(t *testing.T) *Config {
	t.Helper()
	c, err := Parse([]byte(base))
	if err != nil {
		t.Fatalf("base config: %v", err)
	}
	return c
}

func ptr[T any](v T) *T { return &v }

func TestExampleConfigs(t *testing.T) {
	want := map[string]struct{ banks, analysers, points int }{
		"1x10.yaml": {1, 1, 10},
		"1x40.yaml": {1, 2, 40},
		"2x20.yaml": {2, 4, 40},
		"4x10.yaml": {4, 6, 40},
	}
	checksums := map[int32]string{}
	for name, w := range want {
		t.Run(name, func(t *testing.T) {
			c, err := Load(filepath.Join("..", "..", "configs", name))
			if err != nil {
				t.Fatal(err)
			}
			nA := 0
			for _, b := range c.Site.Banks {
				nA += len(b.Analysers)
			}
			if len(c.Site.Banks) != w.banks || nA != w.analysers || len(c.Site.Points) != w.points {
				t.Errorf("got %d banks, %d analysers, %d points; want %v",
					len(c.Site.Banks), nA, len(c.Site.Points), w)
			}
			p, err := c.Params()
			if err != nil {
				t.Fatal(err)
			}
			if prev, dup := checksums[p.Checksum()]; dup {
				t.Errorf("same parameter checksum as %s", prev)
			}
			checksums[p.Checksum()] = name
		})
	}
}

func TestPointNumbering2x20(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "configs", "2x20.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for id, num := range map[string]int{"P01": 1, "P20": 20, "P21": 21, "P40": 40} {
		if got := c.Point(id).Number; got != num {
			t.Errorf("%s number = %d, want %d", id, got, num)
		}
	}
	p, err := c.Params()
	if err != nil {
		t.Fatal(err)
	}
	// Bank B's explicit sequence interleaves odd then even points.
	for num, seq := range map[int]int32{21: 1, 23: 2, 39: 10, 22: 11, 40: 20} {
		if got := p.Point[num-1].SeqOrder; got != seq {
			t.Errorf("point %d SeqOrder = %d, want %d", num, got, seq)
		}
	}
	if p.Point[39].Enabled {
		t.Error("P40 should be disabled")
	}
	if topo := c.Topology(); topo.PointBank[20] != 2 || topo.PointBank[19] != 1 {
		t.Errorf("topology bank of points 20/21 = %d/%d, want 1/2", topo.PointBank[19], topo.PointBank[20])
	}
}

func TestAnalyserNumbering4x10(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "configs", "4x10.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	// Fixed by bank slot (PLAN.md §6.6): bank D slot 1 is 2×3+1 = 7, even
	// though bank C before it has only one analyser.
	d := c.Bank("D")
	if d.Number != 4 || d.Analysers[0].Number != 7 || d.Analysers[0].Slot != 1 {
		t.Errorf("bank D number %d, analyser number %d slot %d; want 4, 7, 1",
			d.Number, d.Analysers[0].Number, d.Analysers[0].Slot)
	}
	if hi := c.Bank("B").Analysers[1]; hi.Number != 4 || hi.Slot != 2 {
		t.Errorf("B-HI number %d slot %d; want 4, 2", hi.Number, hi.Slot)
	}
}

func TestParams(t *testing.T) {
	c := parseBase(t)
	p, err := c.Params()
	if err != nil {
		t.Fatal(err)
	}
	if p.ConfigVersion != 3 {
		t.Errorf("ConfigVersion = %d, want 3", p.ConfigVersion)
	}
	b := p.Bank[0]
	if b.FlushS != 60 || b.ManualTimeoutS != 1800 || b.SampleFlowMinLpm != 1 {
		t.Errorf("bank params not copied: %+v", b)
	}
	// Longest *enabled* tube is P1 (4200 m): 3990.3 s transit × 1.25 = 4988 s.
	// P4 is longer but disabled.
	if b.RestartPurgeS != 4988 {
		t.Errorf("RestartPurgeS = %d, want 4988", b.RestartPurgeS)
	}

	// Default sequence is port order: P1, P2, P4 at ports 1, 2, 4.
	for num, seq := range map[int]int32{1: 1, 2: 2, 4: 3} {
		if got := p.Point[num-1].SeqOrder; got != seq {
			t.Errorf("point %d SeqOrder = %d, want %d", num, got, seq)
		}
	}
	if p.Point[2] != (contract.PointParams{}) {
		t.Errorf("unused port 3 should be zero, got %+v", p.Point[2])
	}
	if p.Point[0].Priority != 1 || p.Point[1].Priority != 3 {
		t.Errorf("priorities %d, %d; want 1 (default), 3", p.Point[0].Priority, p.Point[1].Priority)
	}
	if p4 := p.Point[3]; p4.Enabled || p4.PurgeVacMaxKPa != 90 || p4.PurgeVacMinKPa != 5 {
		t.Errorf("P4 = %+v; want disabled, vacuum 5..90 (override + bank default)", p4)
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct{ name, yaml, want string }{
		{"empty", "", "empty"},
		{"unknown field", strings.Replace(base, "manifold_ports: 4", "manifold_ports: 4\n      manifold_portz: 4", 1), "manifold_portz"},
		{"wrong type", strings.Replace(base, "flush_s: 60", "flush_s: sixty", 1), "sixty"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.yaml))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want mention of %q", err, tc.want)
			}
		})
	}
}

func TestValidation(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(c *Config)
		want   []string // expected issue paths, in order
	}{
		{"valid", func(*Config) {}, nil},
		{"version zero", func(c *Config) { c.Version = 0 }, []string{"version"}},
		{"no site name", func(c *Config) { c.Site.Name = " " }, []string{"site.name"}},
		{"no cabinets", func(c *Config) { c.Site.Cabinets = nil },
			[]string{"site.cabinets", "site.banks[0].cabinet"}},
		{"five banks", func(c *Config) {
			for _, id := range []string{"B", "C", "D", "E"} {
				b := c.Site.Banks[0]
				b.ID, b.ManifoldPorts, b.Analysers, b.RangeSwitch = id, 1,
					[]Analyser{{ID: id + "-1", Model: "S715", Range: RangeSingle, Gases: c.Site.Banks[0].Analysers[0].Gases}}, nil
				c.Site.Banks = append(c.Site.Banks, b)
			}
		}, []string{"site.banks"}},
		{"too many ports", func(c *Config) { c.Site.Banks[0].ManifoldPorts = 41 }, []string{"site.banks"}},
		{"duplicate analyser id", func(c *Config) { c.Site.Banks[0].Analysers[1].ID = "A-LO" },
			[]string{"site.banks[0].analysers[1].id"}},
		{"single analyser must be single", func(c *Config) {
			c.Site.Banks[0].Analysers = c.Site.Banks[0].Analysers[:1]
			c.Site.Banks[0].RangeSwitch = nil
		}, []string{"site.banks[0].analysers[0].range"}},
		{"range switch on single-analyser bank", func(c *Config) {
			c.Site.Banks[0].Analysers = c.Site.Banks[0].Analysers[:1]
			c.Site.Banks[0].Analysers[0].Range = RangeSingle
		}, []string{"site.banks[0].range_switch"}},
		{"wrong unit", func(c *Config) {
			g := c.Site.Banks[0].Analysers[0].Gases
			g[CO] = GasRange{0, 1000, Percent}
		}, []string{"site.banks[0].analysers[0].gases.CO.unit"}},
		{"unknown gas", func(c *Config) {
			c.Site.Banks[0].Analysers[0].Gases["H2S"] = GasRange{0, 100, PPM}
		}, []string{"site.banks[0].analysers[0].gases.H2S"}},
		{"inverted gas range", func(c *Config) {
			c.Site.Banks[0].Analysers[1].Gases[CH4] = GasRange{0, 0, Percent}
		}, []string{"site.banks[0].analysers[1].gases.CH4"}},
		{"missing range switch", func(c *Config) { delete(c.Site.Banks[0].RangeSwitch, CO) },
			[]string{"site.banks[0].range_switch"}},
		{"range switch inverted", func(c *Config) {
			c.Site.Banks[0].RangeSwitch[CO] = RangeSwitch{ToHigh: ptr(800.0), ToLow: ptr(900.0)}
		}, []string{"site.banks[0].range_switch.CO"}},
		{"range switch above low range", func(c *Config) {
			c.Site.Banks[0].RangeSwitch[CH4] = RangeSwitch{ToHigh: ptr(6.0), ToLow: ptr(4.0)}
		}, []string{"site.banks[0].range_switch.CH4.to_high"}},
		{"range switch half pair", func(c *Config) {
			c.Site.Banks[0].RangeSwitch[CO] = RangeSwitch{ToHigh: ptr(900.0)}
		}, []string{"site.banks[0].range_switch.CO"}},
		{"range switch use and pair", func(c *Config) {
			c.Site.Banks[0].RangeSwitch[O2] = RangeSwitch{Use: RangeLow, ToHigh: ptr(1.0), ToLow: ptr(0.5)}
		}, []string{"site.banks[0].range_switch.O2"}},
		{"range switch for gas on one analyser", func(c *Config) {
			delete(c.Site.Banks[0].Analysers[1].Gases, O2)
		}, []string{"site.banks[0].range_switch.O2"}},
		{"flush zero", func(c *Config) { c.Site.Banks[0].Timing.FlushS = 0 },
			[]string{"site.banks[0].timing.flush_s"}},
		{"tube flow band inverted", func(c *Config) { c.Site.Banks[0].Faults.Tube.PurgeFlowMinLpm = 6 },
			[]string{"site.banks[0].faults.tube"}},
		{"point unknown bank", func(c *Config) { c.Site.Points[0].Bank = "Z" },
			[]string{"site.points[0].bank"}},
		{"port out of range", func(c *Config) { c.Site.Points[0].ManifoldPort = 5 },
			[]string{"site.points[0].manifold_port"}},
		{"port reused", func(c *Config) { c.Site.Points[1].ManifoldPort = 1 },
			[]string{"site.points[1].manifold_port"}},
		{"duplicate point id", func(c *Config) { c.Site.Points[1].ID = "P1" },
			[]string{"site.points[1].id"}},
		{"no tube bore", func(c *Config) { c.Site.Points[0].Tube.BoreMM = 0 },
			[]string{"site.points[0].tube.bore_mm"}},
		{"priority too high", func(c *Config) { c.Site.Points[0].Priority = 41 },
			[]string{"site.points[0].priority"}},
		{"override breaks vacuum band", func(c *Config) {
			c.Site.Points[2].TubeFaults.PurgeVacuumMaxKPa = ptr(2.0)
		}, []string{"site.points[2].tube_faults"}},
		{"restart purge beyond limit", func(c *Config) { c.Site.Points[0].Tube.LengthM = 30000 },
			[]string{"site.banks[0]"}},
		{"sequence incomplete", func(c *Config) { c.Site.Banks[0].Sequence = []string{"P2", "P1"} },
			[]string{"site.banks[0].sequence"}},
		{"sequence unknown and duplicate", func(c *Config) {
			c.Site.Banks[0].Sequence = []string{"P2", "P1", "P4", "P1", "PX"}
		}, []string{"site.banks[0].sequence[3]", "site.banks[0].sequence[4]"}},
		{"consumer kind", func(c *Config) { c.Site.InterfaceConsumers[0].Kind = "modbus" },
			[]string{"site.interface_consumers[0].kind"}},
		{"gc pod unknown bank", func(c *Config) { c.Site.GCPod = &GCPod{Banks: []string{"Q"}} },
			[]string{"site.gc_pod.banks[0]"}},
		{"point off the map", func(c *Config) {
			c.Site.Map = &SiteMap{Width: 100, Height: 100}
			c.Site.Points[0].Map = &MapPos{X: 200, Y: 5}
		}, []string{"site.points[0].map"}},
		{"one-point route and roadway", func(c *Config) {
			c.Site.Map = &SiteMap{Width: 100, Height: 100, Roadways: []Roadway{{Name: "r", Line: []MapPos{{1, 1}}}}}
			c.Site.Points[1].Route = []MapPos{{1, 1}}
		}, []string{"site.map.roadways[0].line", "site.points[1].route"}},
		{"map without size", func(c *Config) { c.Site.Map = &SiteMap{} }, []string{"site.map"}},
		{"alarm profile problems", func(c *Config) {
			c.Site.AlarmProfiles = map[string]AlarmProfile{"default": {
				Levels: map[string]MetricLevels{
					"co_ppm":  {Warning: &Limit{Above: ptr(50.0)}, Alarm: &Limit{Above: ptr(30.0)}},
					"o2_pct":  {Warning: &Limit{Above: ptr(1.0), Below: ptr(2.0)}},
					"h2s_ppm": {Alarm: &Limit{Above: ptr(10.0)}},
				},
				Coward:     &CowardAlarms{Alarm: []string{"boom"}},
				Trajectory: &TrajectoryAlarm{},
			}}
			c.Site.Points[0].AlarmProfile = "seal"
		}, []string{"site.alarm_profiles.default.levels.co_ppm", "site.alarm_profiles.default.levels.h2s_ppm",
			"site.alarm_profiles.default.levels.o2_pct.warning", "site.alarm_profiles.default.coward",
			"site.alarm_profiles.default.trajectory.horizon_h", "site.points[0].alarm_profile"}},
	}
	// Last-resort limits (PLAN.md §19): classes, overrides, and outside the
	// normal alarm levels including their adjust range.
	lr := func(c *Config) {
		c.Site.AlarmProfiles = map[string]AlarmProfile{"default": {Levels: map[string]MetricLevels{
			"co_ppm": {Alarm: &Limit{Above: ptr(50.0)}, Adjust: &[2]float64{10, 100}},
			"o2_pct": {Alarm: &Limit{Below: ptr(19.0)}},
		}}}
		c.Site.LastResort = &LastResort{Hysteresis: LRHysteresis{20, 0.2, 0.5}, MinOnS: 300, Classes: map[string]LRLimits{
			"working": {COPpm: ptr(200.0), O2Pct: ptr(17.0)}, "seal_goaf": {COPpm: ptr(500.0)},
		}}
		for i := range c.Site.Points {
			c.Site.Points[i].Class = "working"
		}
	}
	tests = append(tests, []struct {
		name   string
		mutate func(*Config)
		want   []string
	}{
		{"last resort ok", lr, nil},
		{"last resort class missing or unknown", func(c *Config) {
			lr(c)
			c.Site.Points[0].Class = ""
			c.Site.Points[1].Class = "office"
		}, []string{"site.points[0].class", "site.points[1].class"}},
		{"last resort inside the normal levels", func(c *Config) {
			lr(c)
			c.Site.LastResort.Classes["working"] = LRLimits{COPpm: ptr(80.0), O2Pct: ptr(19.5)} // CO adjustable to 100; O2 alarm at 19
		}, []string{"site.points[0].last_resort", "site.points[0].last_resort", "site.points[1].last_resort",
			"site.points[1].last_resort", "site.points[2].last_resort", "site.points[2].last_resort"}},
		{"last resort override", func(c *Config) {
			lr(c)
			c.Site.Points[0].LastResort = &LROverride{CH4Pct: ptr(3.0)}    // class has no CH4 limit
			c.Site.Points[1].LastResort = &LROverride{COPpm: ptr(90000.0)} // beyond the write guard
			c.Site.Points[2].LastResort = &LROverride{Enabled: ptr(false), COPpm: ptr(20.0)}
		}, []string{"site.points[0].last_resort.ch4_pct", "site.points[1].last_resort.co_ppm"}},
		{"last resort settings", func(c *Config) {
			lr(c)
			c.Site.LastResort.Hysteresis.COPpm = -1
			c.Site.LastResort.MinOnS = 99999
			c.Site.LastResort.Classes["empty"] = LRLimits{O2Pct: ptr(25.0)}
		}, []string{"site.last_resort.hysteresis.co_ppm", "site.last_resort.min_on_s", "site.last_resort.classes.empty.o2_pct"}},
		{"point last resort without the section", func(c *Config) { c.Site.Points[0].LastResort = &LROverride{} },
			[]string{"site.points[0].last_resort"}},
	}...)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := parseBase(t)
			tc.mutate(c)
			err := c.prepare()
			if tc.want == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			var ve *ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("err = %v, want *ValidationError", err)
			}
			var got []string
			for _, is := range ve.Issues {
				got = append(got, is.Path)
			}
			if strings.Join(got, " | ") != strings.Join(tc.want, " | ") {
				t.Errorf("issues:\n%v\nwant paths %v", err, tc.want)
			}
		})
	}
}

func TestValidationErrorListsEverything(t *testing.T) {
	c := parseBase(t)
	c.Version = 0
	c.Site.Points[0].Bank = "Z"
	err := c.prepare()
	msg := err.Error()
	for _, s := range []string{"2 issue(s)", "version:", `site.points[0].bank: unknown bank "Z"`} {
		if !strings.Contains(msg, s) {
			t.Errorf("error %q missing %q", msg, s)
		}
	}
}

func TestRestartPurgeNoEnabledPoints(t *testing.T) {
	c := parseBase(t)
	for i := range c.Site.Points {
		c.Site.Points[i].Enabled = ptr(false)
	}
	d, which, err := c.RestartPurge(&c.Site.Banks[0])
	if err != nil || d != 0 || which != nil {
		t.Errorf("got %v, %v, %v; want 0, nil, nil", d, which, err)
	}
}

func TestPlantDevices(t *testing.T) {
	for _, tc := range []struct {
		name             string
		devices, analogs int
	}{
		// per bank: point valves + sample pump + purge pumps + 13 others (no GC/crossover);
		// analogs: per bank 2 + purge groups, plus 2 room temperatures.
		{"1x10", 10 + 1 + 1 + 11, 2 + 1 + 2}, // no pump-room air
		{"1x40", 40 + 1 + 4 + 12, 2 + 4 + 2},
		{"2x20", 2 * (20 + 1 + 2 + 12), 2*(2+2) + 2},
		{"4x10", 4*(10+1+1+12) + 1 + 1, 4*(2+1) + 2}, // bank A has the GC; the beacon
	} {
		cfg, err := Load(filepath.Join("..", "..", "configs", tc.name+".yaml"))
		if err != nil {
			t.Fatal(err)
		}
		ds, as := cfg.PlantDevices(), cfg.PlantInstruments()
		if len(ds) != tc.devices || len(as) != tc.analogs {
			t.Errorf("%s: %d devices, %d instruments; want %d, %d", tc.name, len(ds), len(as), tc.devices, tc.analogs)
		}
		seen := map[int]bool{}
		for _, d := range ds {
			if d.Number < 1 || d.Number > 128 || seen[d.Number] {
				t.Fatalf("%s: device %s numbered %d", tc.name, d.ID, d.Number)
			}
			seen[d.Number] = true
		}
	}
	cfg, _ := Load(filepath.Join("..", "..", "configs", "2x20.yaml"))
	g := cfg.PurgeGroups(cfg.Bank("A"))
	if len(g) != 2 || g[0][0] != "P01" || g[0][9] != "P10" || g[1][0] != "P11" {
		t.Errorf("default purge groups %v", g)
	}
	if d := cfg.Device("B-SPAN-CH4"); d == nil || d.Kind != DevCalSpan || d.Gas != CalSpanCH4 || !d.HasFb {
		t.Errorf("B-SPAN-CH4: %+v", d)
	}
	if d := cfg.Device("PV-P05"); d == nil || d.HasFb {
		t.Errorf("point valves have no feedback switches: %+v", d)
	}
	if cfg.Device("A-GC") != nil {
		t.Error("2x20 has no GC pod but a GC valve exists")
	}
	// The IO layout rule: numbers depend on point number and bank slot only.
	for id, n := range map[string]int{"PV-P05": 5, "PV-P21": 21, "A-SAMPLE-PUMP": 41, "A-PURGE-2": 43,
		"B-SAMPLE-PUMP": 61, "B-SPAN-CH4": 70, "B-COOLER": 79} {
		if d := cfg.Device(id); d == nil || d.Number != n {
			t.Errorf("%s: %+v, want number %d", id, d, n)
		}
	}
	in := cfg.PlantInstruments()
	if in[0].ID != "A-PT-SAMPLE" || in[0].Number != 1 || in[4].ID != "B-PT-SAMPLE" || in[4].Number != 7 ||
		in[len(in)-1].Number != 26 {
		t.Errorf("instrument numbering %+v", in)
	}
	if c, ok := cfg.CalGas(cfg.Bank("A"), CalSpanCH4); !ok || c[CH4] != 4.0 {
		t.Errorf("span CH4 default %v", c)
	}
}

func TestPlantValidation(t *testing.T) {
	c := parseBase(t)
	c.Site.Banks[0].Plant = &PlantSpec{Crossover: "A", PurgeGroups: [][]string{{"P1", "P2"}, {"P2", "PX"}}}
	c.Site.Banks[0].CalGases = map[string]map[Gas]float64{"span_h2": {CO: 1}, "span_co": {CO: -5}}
	err := c.prepare()
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("err %v", err)
	}
	for _, want := range []string{"crossover", "P2 in two groups", `"PX" is not in bank`, "P4 has no purge pump", "cal_gases.span_h2", "cal_gases.span_co"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in:\n%v", want, err)
		}
	}
	// Options leave equipment out; a cylinder for a missing inlet is an error.
	c = parseBase(t)
	c.Site.Banks[0].Options = &BankOptions{BagPort: ptr(false), Cal: []string{CalZero, CalSpanCH4, "span_h2", CalZero}}
	c.Site.Banks[0].CalGases = map[string]map[Gas]float64{CalSpanCO: {CO: 500}}
	err = c.prepare()
	for _, want := range []string{`options.cal[2]: unknown cal gas "span_h2"`, `options.cal[3]: "zero" listed twice`, "cal_gases.span_co: the bank has no span_co inlet"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in:\n%v", want, err)
		}
	}
	c = parseBase(t)
	c.Site.Banks[0].Options = &BankOptions{BagPort: ptr(false), Cal: []string{CalZero, CalSpanCH4}}
	if err := c.prepare(); err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, d := range c.PlantDevices() {
		if d.Kind != DevPointValve {
			kinds = append(kinds, d.Kind+":"+d.Gas)
		}
	}
	if got := strings.Join(kinds, " "); got != "sample_pump: purge_pump: sample_inlet: cal_zero:zero cal_span:span_ch4 analyser_bypass: condensate_pump: cooler:" {
		t.Errorf("reduced bank devices: %s", got)
	}
	prm, err := c.Params()
	if err != nil {
		t.Fatal(err)
	}
	if o := prm.Bank[0].Options; o != contract.OptionCalZero|contract.OptionSpanCH4 {
		t.Errorf("options bits %#x", o)
	}

	// A valid override changes the cylinder.
	c = parseBase(t)
	c.Site.Banks[0].CalGases = map[string]map[Gas]float64{CalSpanCO: {CO: 500}}
	if g, _ := c.CalGas(&c.Site.Banks[0], CalSpanCO); g[CO] != 500 {
		t.Errorf("override %v", g)
	}
}

func TestDiff(t *testing.T) {
	two, err := Load(filepath.Join("..", "..", "configs", "2x20.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if d := Diff(two, two); len(d) != 0 {
		t.Errorf("a config differs from itself: %+v", d)
	}
	four, _ := Load(filepath.Join("..", "..", "configs", "4x10.yaml"))
	d := Diff(two, four)
	find := func(item string) *Change {
		for i := range d {
			if d[i].Item == item {
				return &d[i]
			}
		}
		return nil
	}
	if c := find("Arrangement"); c == nil || c.From != "2×20" || c.To != "4×10" {
		t.Errorf("arrangement change %+v", c)
	}
	if c := find("Bank C"); c == nil || !strings.HasPrefix(c.To, "added: 10 points, C-1") {
		t.Errorf("bank C %+v", c)
	}
	if c := find("P15 bank and port"); c == nil || c.From != "bank A port 15 (point 15)" || c.To != "bank B port 5 (point 15)" {
		t.Errorf("P15 move %+v", c)
	}
	if c := find("Site ID"); c != nil {
		t.Errorf("same site, but %+v", c)
	}
	for _, c := range d {
		if c.Section == "" || c.Item == "" || c.From == c.To {
			t.Errorf("bad change %+v", c)
		}
	}
}

// A point's class limits, its overrides, and what reaches the PLC.
func TestLastResortParams(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "configs", "4x10.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := c.Params()
	if err != nil {
		t.Fatal(err)
	}
	if p.Site.Options != contract.SiteOptionLRBeacon || p.Site.LRMinOnS != 300 || p.Site.LRHystCOPpm != 20 {
		t.Errorf("site params %+v", p.Site)
	}
	for _, tc := range []struct {
		id    string
		apply int32
		co    float32
	}{
		{"P01", contract.AllLRGases, 200},            // Main Intake: working
		{"P02", contract.LRCO | contract.LRCH4, 200}, // Main Return
		{"P09", contract.LRCO, 500},                  // 102 Goaf Seal
	} {
		pt := c.Point(tc.id)
		pp := p.Point[pt.Number-1]
		if !pp.LREnabled || pp.LRApply != tc.apply || pp.LRCOHiHiPpm != tc.co {
			t.Errorf("%s: %+v", tc.id, pp)
		}
	}
	off := false
	c.Point("P01").LastResort = &LROverride{Enabled: &off}
	c.Point("P02").LastResort = &LROverride{COPpm: ptr(300.0)}
	p, _ = c.Params()
	if p.Point[0].LREnabled || p.Point[1].LRCOHiHiPpm != 300 || p.Point[1].LRCH4HiHiPct != 3 {
		t.Errorf("overrides: %+v / %+v", p.Point[0], p.Point[1])
	}
}
