// Package design holds the Norditech standard design revisions the
// Engineering Tool specs systems from (PLAN.md §16). A revision fixes the
// standard hardware's limits and options, the defaults a new bank starts
// with, and the envelope site values must fall in. Revisions are embedded
// and never edited once published.
package design

import (
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"slices"

	"gopkg.in/yaml.v3"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
)

//go:embed designs/*.yaml
var files embed.FS

// Design is one standard design revision.
type Design struct {
	Name               string                                          `yaml:"name" json:"name"`
	Revision           int                                             `yaml:"revision" json:"revision"`
	Description        string                                          `yaml:"description" json:"description"`
	ProgramVersion     int                                             `yaml:"program_version" json:"program_version"`
	MaxBanks           int                                             `yaml:"max_banks" json:"max_banks"`
	MaxPoints          int                                             `yaml:"max_points" json:"max_points"`
	PointsPerIOModule  int                                             `yaml:"points_per_io_module" json:"points_per_io_module"`
	PointsPerPurgePump int                                             `yaml:"points_per_purge_pump" json:"points_per_purge_pump"`
	AnalyserModel      string                                          `yaml:"analyser_model" json:"analyser_model"`
	Analysers          map[config.Range]map[config.Gas]config.GasRange `yaml:"analysers" json:"analysers"`
	RangeSwitch        map[config.Gas]config.RangeSwitch               `yaml:"range_switch" json:"range_switch"`
	Timing             config.Timing                                   `yaml:"timing" json:"timing"`
	Faults             config.BankFaults                               `yaml:"faults" json:"faults"`
	Envelope           Envelope                                        `yaml:"envelope" json:"envelope"`
	// LastResort is the starting last-resort limits by point class (from
	// revision 2; nil before).
	LastResort *config.LastResort `yaml:"last_resort" json:"last_resort,omitempty"`
}

// Envelope bounds site values ([min, max], inclusive).
type Envelope struct {
	TubeLengthM  [2]float64 `yaml:"tube_length_m" json:"tube_length_m"`
	TubeBoreMM   [2]float64 `yaml:"tube_bore_mm" json:"tube_bore_mm"`
	PurgeFlowLpm [2]float64 `yaml:"purge_flow_lpm" json:"purge_flow_lpm"`
	FlushS       [2]float64 `yaml:"flush_s" json:"flush_s"`
	StabiliseS   [2]float64 `yaml:"stabilise_s" json:"stabilise_s"`
	ReadWindowS  [2]float64 `yaml:"read_window_s" json:"read_window_s"`
}

// Ref names a design revision.
type Ref struct {
	Name     string `yaml:"name" json:"name"`
	Revision int    `yaml:"revision" json:"revision"`
}

func (r Ref) String() string { return fmt.Sprintf("%s rev %d", r.Name, r.Revision) }

// Ref returns the design's reference.
func (d *Design) Ref() Ref { return Ref{d.Name, d.Revision} }

// All returns every embedded design revision, by name then revision.
func All() ([]*Design, error) {
	paths, err := fs.Glob(files, "designs/*.yaml")
	if err != nil {
		return nil, err
	}
	var out []*Design
	for _, p := range paths {
		b, _ := files.ReadFile(p)
		d, err := parse(b)
		if err != nil {
			return nil, fmt.Errorf("design %s: %w", p, err)
		}
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b *Design) int {
		if a.Name != b.Name {
			return compare(a.Name, b.Name)
		}
		return a.Revision - b.Revision
	})
	return out, nil
}

func compare(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// Latest returns the newest revision of a design.
func Latest(name string) (*Design, error) {
	all, err := All()
	if err != nil {
		return nil, err
	}
	var d *Design
	for _, x := range all {
		if x.Name == name {
			d = x
		}
	}
	if d == nil {
		return nil, fmt.Errorf("no design %s", name)
	}
	return d, nil
}

// Get returns a design revision.
func Get(r Ref) (*Design, error) {
	all, err := All()
	if err != nil {
		return nil, err
	}
	for _, d := range all {
		if d.Ref() == r {
			return d, nil
		}
	}
	return nil, fmt.Errorf("no design %s", r)
}

func parse(b []byte) (*Design, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var d Design
	if err := dec.Decode(&d); err != nil {
		return nil, err
	}
	switch {
	case d.Name == "" || d.Revision < 1:
		return nil, fmt.Errorf("needs a name and revision")
	case d.MaxBanks < 1 || d.MaxBanks > contract.MaxBanks || d.MaxPoints < 1 || d.MaxPoints > contract.MaxPoints:
		return nil, fmt.Errorf("limits beyond the tag contract")
	case d.PointsPerIOModule < 1 || d.PointsPerPurgePump < 1:
		return nil, fmt.Errorf("points per IO module and per purge pump must be positive")
	}
	for _, r := range []config.Range{config.RangeLow, config.RangeHigh, config.RangeSingle} {
		if len(d.Analysers[r]) == 0 {
			return nil, fmt.Errorf("no %s analyser ranges", r)
		}
	}
	return &d, nil
}

// Within reports whether v is inside an envelope bound.
func Within(v float64, b [2]float64) bool { return v >= b[0] && v <= b[1] }
