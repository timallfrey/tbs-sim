package cfgpkg

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/pid"
)

// Contents generates a package's derived files from an engineering config:
// the config itself (exactly as given), the P&ID sheets and the PLC
// parameter block. extra adds files such as the spec, IO list and
// checklist. The manifest's site, version, program version and params
// checksum are filled in from the config.
func Contents(raw []byte, m Manifest, extra map[string][]byte) (Manifest, map[string][]byte, error) {
	cfg, err := config.Parse(raw)
	if err != nil {
		return m, nil, err
	}
	prm, err := cfg.Params()
	if err != nil {
		return m, nil, err
	}
	sheets, err := pid.Sheets(cfg)
	if err != nil {
		return m, nil, err
	}
	if errs := pid.Errors(pid.Check(cfg, sheets)); len(errs) > 0 {
		return m, nil, fmt.Errorf("P&ID check: %v", errs)
	}
	pidJSON, err := json.MarshalIndent(sheets, "", " ")
	if err != nil {
		return m, nil, err
	}
	prmJSON, err := json.MarshalIndent(prm, "", " ")
	if err != nil {
		return m, nil, err
	}
	files := map[string][]byte{ConfigFile: raw, PIDFile: pidJSON, ParamsFile: prmJSON}
	for k, v := range extra {
		files[k] = v
	}
	m.SiteID, m.SiteName, m.ConfigVersion = cfg.Site.ID, cfg.Site.Name, cfg.Version
	m.ProgramVersion = contract.ProgramVersion
	m.ParamsChecksum = ChecksumHex(prm.Checksum())
	return m, files, nil
}

// ChecksumHex formats a parameter block checksum as the HMI shows it.
func ChecksumHex(c int32) string { return fmt.Sprintf("%08x", uint32(c)) }

// Checked is a verified package's meaning, after Validate.
type Checked struct {
	Config   *config.Config
	Params   *contract.Params
	Sheets   []*pid.Sheet
	Warnings []string // e.g. P&ID overrides that no longer apply
}

// Validate checks a verified package's contents against each other and
// against this software (PLAN.md §15.2 step 3): the config loads; it builds
// the parameter block in params.json, with the checksum the manifest
// names; the P&IDs it generates are the ones in pid.json and pass the
// binding check; the manifest's site and versions match the config; and the
// package needs the standard program version this server drives.
// Call it only after Verify.
func Validate(p *Package) (*Checked, error) {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }
	m := &p.Manifest

	cfg, err := config.Parse(p.File(ConfigFile))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ConfigFile, err)
	}
	if m.SiteID != cfg.Site.ID {
		bad("manifest names site %q but the config is for %q", m.SiteID, cfg.Site.ID)
	}
	if m.ConfigVersion != cfg.Version {
		bad("manifest says config v%d but the config is v%d", m.ConfigVersion, cfg.Version)
	}
	if m.ProgramVersion != contract.ProgramVersion {
		bad("package is for PLC program v%d; this server drives program v%d", m.ProgramVersion, contract.ProgramVersion)
	}

	prm, err := cfg.Params()
	if err != nil {
		bad("%v", err)
	} else {
		var pkgPrm contract.Params
		dec := json.NewDecoder(bytes.NewReader(p.File(ParamsFile)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&pkgPrm); err != nil {
			bad("%s: %v", ParamsFile, err)
		} else if pkgPrm != *prm {
			bad("%s doesn't match the parameters the config builds", ParamsFile)
		}
		if got := ChecksumHex(prm.Checksum()); got != m.ParamsChecksum {
			bad("parameter checksum is %s; the manifest says %s", got, m.ParamsChecksum)
		}
	}

	c := &Checked{Config: cfg, Params: prm}
	sheets, err := pid.Sheets(cfg)
	if err != nil {
		bad("P&ID: %v", err)
	} else {
		c.Sheets = sheets
		gen, _ := json.MarshalIndent(sheets, "", " ")
		if !bytes.Equal(gen, p.File(PIDFile)) {
			// The tool that built it drew something this server wouldn't:
			// different generator versions. Refuse rather than show a P&ID
			// nobody reviewed.
			bad("%s differs from the P&ID this server generates from the config", PIDFile)
		}
		for _, pr := range pid.Check(cfg, sheets) {
			if pr.Warning {
				c.Warnings = append(c.Warnings, pr.String())
			} else {
				bad("P&ID check: %s", pr)
			}
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return c, nil
}
