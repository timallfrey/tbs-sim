// Package eng is the Engineering Tool's engine (PLAN.md §16): a spec (a
// standard design revision, the options and counts, and the site details)
// generates the engineering config, and from that the P&ID, the IO list,
// the PLC parameter defaults and the commissioning checklist. Nothing here
// talks to a site; the output is a signed config package.
package eng

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"

	"gopkg.in/yaml.v3"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/design"
)

// Spec is one system as an engineer specifies it. Banks are counts and
// options; site details are keyed by point number, so they stay put when
// the bank arrangement changes (2×20 → 4×10 keeps every point's name, tube
// and map position).
type Spec struct {
	Design  design.Ref `yaml:"design" json:"design"`
	Version int        `yaml:"version" json:"version"` // the config version to generate; bump for every package
	Site    SpecSite   `yaml:"site" json:"site"`
	Banks   []SpecBank `yaml:"banks" json:"banks"`
	// Points are the site details per point number (1..total). Numbering is
	// consecutive through the banks in order (the IO layout rule).
	Points        []SpecPoint                    `yaml:"points" json:"points"`
	AlarmProfiles map[string]config.AlarmProfile `yaml:"alarm_profiles,omitempty" json:"alarm_profiles,omitempty"`
	// LastResort replaces the design's last-resort hysteresis, minimum
	// on-time and classes (omit to use them). LRBeacon fits the beacon/siren.
	LastResort *config.LastResort   `yaml:"last_resort,omitempty" json:"last_resort,omitempty"`
	LRBeacon   bool                 `yaml:"lr_beacon,omitempty" json:"lr_beacon,omitempty"`
	Map        *config.SiteMap      `yaml:"map,omitempty" json:"map,omitempty"`
	PID        *config.PIDOverrides `yaml:"pid,omitempty" json:"pid,omitempty"`
}

// SpecSite is the installation.
type SpecSite struct {
	ID                 string                     `yaml:"id" json:"id"`
	Name               string                     `yaml:"name" json:"name"`
	Cabinets           []config.Cabinet           `yaml:"cabinets" json:"cabinets"`
	InterfaceConsumers []config.InterfaceConsumer `yaml:"interface_consumers,omitempty" json:"interface_consumers,omitempty"`
}

// SpecBank is one bank module: counts and options from the design, plus
// optional overrides of the design's defaults.
type SpecBank struct {
	ID        string `yaml:"id" json:"id"`
	Name      string `yaml:"name,omitempty" json:"name,omitempty"`
	Cabinet   string `yaml:"cabinet" json:"cabinet"`
	Points    int    `yaml:"points" json:"points"`
	Analysers int    `yaml:"analysers" json:"analysers"` // 1 or 2

	BagPort   *bool    `yaml:"bag_port,omitempty" json:"bag_port,omitempty"` // default true
	GCTap     bool     `yaml:"gc_tap,omitempty" json:"gc_tap,omitempty"`
	Crossover string   `yaml:"crossover,omitempty" json:"crossover,omitempty"`
	Cal       []string `yaml:"cal,omitempty" json:"cal,omitempty"` // default every cal gas inlet

	PurgePumps int      `yaml:"purge_pumps,omitempty" json:"purge_pumps,omitempty"` // default: one per design points_per_purge_pump
	Sequence   []string `yaml:"sequence,omitempty" json:"sequence,omitempty"`       // sampling order by point ID; default point order

	// Overrides of the design's defaults; omit to use them.
	AnalyserRanges []map[config.Gas]config.GasRange  `yaml:"analyser_ranges,omitempty" json:"analyser_ranges,omitempty"` // per analyser slot
	RangeSwitch    map[config.Gas]config.RangeSwitch `yaml:"range_switch,omitempty" json:"range_switch,omitempty"`
	Timing         *config.Timing                    `yaml:"timing,omitempty" json:"timing,omitempty"`
	Faults         *config.BankFaults                `yaml:"faults,omitempty" json:"faults,omitempty"`
	CalGases       map[string]map[config.Gas]float64 `yaml:"cal_gases,omitempty" json:"cal_gases,omitempty"`
}

// SpecPoint is a sample point's site details.
type SpecPoint struct {
	Number       int                        `yaml:"n" json:"n"`
	ID           string                     `yaml:"id,omitempty" json:"id,omitempty"` // default P01, P02, …
	Name         string                     `yaml:"name" json:"name"`
	Description  string                     `yaml:"description,omitempty" json:"description,omitempty"`
	Tube         config.Tube                `yaml:"tube" json:"tube"`
	TubeFaults   *config.TubeFaultsOverride `yaml:"tube_faults,omitempty" json:"tube_faults,omitempty"`
	Map          *config.MapPos             `yaml:"map,omitempty" json:"map,omitempty"`
	Route        []config.MapPos            `yaml:"route,omitempty" json:"route,omitempty"`
	Enabled      *bool                      `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Priority     int                        `yaml:"priority,omitempty" json:"priority,omitempty"`
	AlarmProfile string                     `yaml:"alarm_profile,omitempty" json:"alarm_profile,omitempty"`
	Class        string                     `yaml:"class,omitempty" json:"class,omitempty"` // last-resort point class
	LastResort   *config.LROverride         `yaml:"last_resort,omitempty" json:"last_resort,omitempty"`
}

// ParseSpec decodes a spec strictly.
func ParseSpec(b []byte) (*Spec, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var s Spec
	if err := dec.Decode(&s); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("spec is empty")
		}
		return nil, fmt.Errorf("spec: %w", err)
	}
	return &s, nil
}

// Marshal encodes a spec as YAML.
func (s *Spec) Marshal() ([]byte, error) { return marshalClean(s) }

// Problem is one thing wrong with a spec, located by path.
type Problem struct {
	Path string `json:"path"`
	Msg  string `json:"msg"`
}

func (p Problem) String() string { return p.Path + ": " + p.Msg }

var bankID = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,3}$`)

// Validate checks a spec against its design revision (PLAN.md §16.1):
// counts within the design, every point described, consecutive numbering,
// required fields, and values within the design envelope. The generated
// config is then checked by the config's own validation and the P&ID check.
func (s *Spec) Validate(d *design.Design) []Problem {
	var out []Problem
	bad := func(path, f string, a ...any) { out = append(out, Problem{path, fmt.Sprintf(f, a...)}) }
	if s.Version < 1 {
		bad("version", "must be at least 1")
	}
	if d.ProgramVersion != contract.ProgramVersion {
		bad("design", "%s is for PLC program v%d; this tool builds packages for program v%d: move the spec to the latest revision", d.Ref(), d.ProgramVersion, contract.ProgramVersion)
	}
	lr := s.lastResort(d)
	if lr == nil && (s.LRBeacon || slices.ContainsFunc(s.Points, func(p SpecPoint) bool { return p.Class != "" })) {
		bad("last_resort", "%s has no last-resort limits", d.Ref())
	}
	if s.Site.Name == "" {
		bad("site.name", "is required")
	}
	if len(s.Site.Cabinets) == 0 {
		bad("site.cabinets", "at least one cabinet")
	}
	if n := len(s.Banks); n < 1 || n > d.MaxBanks {
		bad("banks", "%d banks; %s allows 1 to %d", n, d.Ref(), d.MaxBanks)
	}
	total := 0
	ids := map[string]bool{}
	for i, b := range s.Banks {
		p := fmt.Sprintf("banks[%d]", i)
		if !bankID.MatchString(b.ID) || ids[b.ID] {
			bad(p+".id", "%q: a unique upper-case ID (A, B, …)", b.ID)
		}
		ids[b.ID] = true
		if b.Points < 1 {
			bad(p+".points", "at least 1")
		}
		total += max(b.Points, 0)
		if b.Analysers != 1 && b.Analysers != 2 {
			bad(p+".analysers", "%d; a bank has 1 or 2", b.Analysers)
		}
		if b.AnalyserRanges != nil && len(b.AnalyserRanges) != b.Analysers {
			bad(p+".analyser_ranges", "one per analyser")
		}
		for _, g := range b.Cal {
			if !slices.Contains(config.CalGasNames, g) {
				bad(p+".cal", "unknown cal gas %q", g)
			}
		}
		if b.PurgePumps < 0 || b.PurgePumps > config.MaxPurgeGroups || b.PurgePumps > b.Points {
			bad(p+".purge_pumps", "%d; 0 (default) to %d, and no more than the points", b.PurgePumps, config.MaxPurgeGroups)
		}
		t := d.Timing
		if b.Timing != nil {
			t = *b.Timing
		}
		env := d.Envelope
		if !design.Within(float64(t.FlushS), env.FlushS) {
			bad(p+".timing.flush_s", "%d s outside the design envelope %v", t.FlushS, env.FlushS)
		}
		if !design.Within(float64(t.StabiliseS), env.StabiliseS) {
			bad(p+".timing.stabilise_s", "%d s outside the design envelope %v", t.StabiliseS, env.StabiliseS)
		}
		if !design.Within(float64(t.ReadWindowS), env.ReadWindowS) {
			bad(p+".timing.read_window_s", "%d s outside the design envelope %v", t.ReadWindowS, env.ReadWindowS)
		}
	}
	if total > d.MaxPoints {
		bad("banks", "%d points in all; %s allows %d", total, d.Ref(), d.MaxPoints)
	}
	seen := map[int]bool{}
	pids := map[string]bool{}
	for i, pt := range s.Points {
		p := fmt.Sprintf("points[%d]", i)
		switch {
		case pt.Number < 1 || pt.Number > total:
			bad(p+".n", "point %d: the banks have points 1 to %d", pt.Number, total)
		case seen[pt.Number]:
			bad(p+".n", "point %d described twice", pt.Number)
		}
		seen[pt.Number] = true
		id := pointID(pt)
		if pids[id] {
			bad(p+".id", "%q used twice", id)
		}
		pids[id] = true
		if pt.Name == "" {
			bad(p+".name", "point %d needs a name", pt.Number)
		}
		if lr != nil {
			if _, ok := lr.Classes[pt.Class]; !ok {
				bad(p+".class", "point %d needs a class (one of %v)", pt.Number, slices.Sorted(maps.Keys(lr.Classes)))
			}
		}
		env := d.Envelope
		if !design.Within(pt.Tube.LengthM, env.TubeLengthM) {
			bad(p+".tube.length_m", "%g m outside the design envelope %v", pt.Tube.LengthM, env.TubeLengthM)
		}
		if !design.Within(pt.Tube.BoreMM, env.TubeBoreMM) {
			bad(p+".tube.bore_mm", "%g mm outside the design envelope %v", pt.Tube.BoreMM, env.TubeBoreMM)
		}
		if !design.Within(pt.Tube.PurgeFlowLpm, env.PurgeFlowLpm) {
			bad(p+".tube.purge_flow_lpm", "%g L/min outside the design envelope %v", pt.Tube.PurgeFlowLpm, env.PurgeFlowLpm)
		}
	}
	for n := 1; n <= total && total <= d.MaxPoints; n++ {
		if !seen[n] {
			bad("points", "point %d has no site details (name, tube)", n)
		}
	}
	return out
}

// lastResort is the spec's last-resort section: its own, or the design's.
// nil when neither has one.
func (s *Spec) lastResort(d *design.Design) *config.LastResort {
	var lr config.LastResort
	switch {
	case s.LastResort != nil:
		lr = *s.LastResort
	case d.LastResort != nil:
		lr = *d.LastResort
		lr.Classes = maps.Clone(d.LastResort.Classes)
	default:
		return nil
	}
	lr.Beacon = s.LRBeacon
	return &lr
}

func pointID(p SpecPoint) string {
	if p.ID != "" {
		return p.ID
	}
	return fmt.Sprintf("P%02d", p.Number)
}

// TotalPoints is the number of points the banks have.
func (s *Spec) TotalPoints() int {
	n := 0
	for _, b := range s.Banks {
		n += b.Points
	}
	return n
}

// Arrangement is e.g. "2×20" or "10 + 12".
func (s *Spec) Arrangement() string {
	if len(s.Banks) == 0 {
		return "no banks"
	}
	same := true
	for _, b := range s.Banks {
		same = same && b.Points == s.Banks[0].Points
	}
	if same {
		return fmt.Sprintf("%d×%d", len(s.Banks), s.Banks[0].Points)
	}
	out := ""
	for i, b := range s.Banks {
		if i > 0 {
			out += " + "
		}
		out += fmt.Sprint(b.Points)
	}
	return out
}
