package eng

import (
	"crypto/ed25519"
	"time"

	"github.com/timallfrey/tbs-sim/internal/cfgpkg"
	"github.com/timallfrey/tbs-sim/internal/design"
)

// Outputs is everything generated from one spec (PLAN.md §16.1).
type Outputs struct {
	ConfigYAML []byte            `json:"-"`
	Manifest   cfgpkg.Manifest   `json:"manifest"`
	Files      map[string][]byte `json:"-"`
	IOList     []IORow           `json:"io_list"`
	Checklist  string            `json:"checklist"`
	ParamsJSON string            `json:"params"`
	PIDJSON    string            `json:"-"`
}

// Build generates every output from a spec: the engineering config, the
// P&ID, the PLC parameter defaults, the IO list and the commissioning
// checklist, and the package manifest (unsigned).
func Build(s *Spec, d *design.Design, tool, who, note string, now time.Time) (*Outputs, error) {
	cfg, raw, err := Generate(s, d)
	if err != nil {
		return nil, err
	}
	specYAML, err := s.Marshal()
	if err != nil {
		return nil, err
	}
	m := cfgpkg.Manifest{Design: cfgpkg.Design{Name: d.Name, Revision: d.Revision}, Tool: tool, CreatedBy: who, CreatedAt: now.UTC().Truncate(time.Second), Note: note}
	rows := IOList(cfg, d)
	m, files, err := cfgpkg.Contents(raw, m, map[string][]byte{cfgpkg.SpecFile: specYAML, cfgpkg.IOListFile: IOListCSV(rows)})
	if err != nil {
		return nil, err
	}
	check := Checklist(s, cfg, d, m.ParamsChecksum)
	files[cfgpkg.ChecklistFile] = check
	return &Outputs{ConfigYAML: raw, Manifest: m, Files: files, IOList: rows, Checklist: string(check),
		ParamsJSON: string(files[cfgpkg.ParamsFile]), PIDJSON: string(files[cfgpkg.PIDFile])}, nil
}

// Export signs the outputs as a config package.
func (o *Outputs) Export(key ed25519.PrivateKey) ([]byte, error) {
	return cfgpkg.Build(o.Manifest, o.Files, key)
}
