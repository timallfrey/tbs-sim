// Command tbs-eng is the Norditech Engineering Tool (PLAN.md §16): an
// internal app, never shipped to sites. It specs a system, generates its
// engineering config and P&ID, and exports a signed config package.
//
//	tbs-eng serve                            the Engineering Tool UI on http://127.0.0.1:8092
//	tbs-eng keygen [-out-pub keys/]          make the dev signing key (once per machine)
//	tbs-eng export -spec FILE -out PKG       generate everything from a spec and sign the package
//	tbs-eng simtest -spec FILE [-scenario]   run the candidate config on the bench sim
//	tbs-eng spec-from-config -config FILE    describe an existing config as a spec
//	tbs-eng pack -config FILE -out PKG       sign a package straight from a config (bench)
//	tbs-eng verify -trust DIR PKG            check a package as a site server would
package main

import (
	"flag"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"time"

	"github.com/timallfrey/tbs-sim/internal/cfgpkg"
	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/design"
	"github.com/timallfrey/tbs-sim/internal/eng"
	"github.com/timallfrey/tbs-sim/internal/sim/scenario"
)

const tool = "tbs-eng (PoC)"

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "keygen":
		err = keygen(os.Args[2:])
	case "pack":
		err = pack(os.Args[2:])
	case "verify":
		err = verify(os.Args[2:])
	case "export":
		err = export(os.Args[2:])
	case "simtest":
		err = simtest(os.Args[2:])
	case "spec-from-config":
		err = specFromConfig(os.Args[2:])
	case "serve":
		err = serve(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "tbs-eng:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: tbs-eng serve | keygen | export | simtest | spec-from-config | pack | verify  (-h on each for flags)")
	os.Exit(2)
}

func keygen(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ExitOnError)
	key := fs.String("key", cfgpkg.DevKeyPath(), "private key to create (never commit it)")
	pubDir := fs.String("out-pub", "keys", "directory to put the public key in (a site trust directory)")
	fs.Parse(args)
	host, _ := os.Hostname()
	pubPath := filepath.Join(*pubDir, "pending.pub")
	pub, err := cfgpkg.GenerateKey(*key, pubPath)
	if err != nil {
		return err
	}
	final := filepath.Join(*pubDir, cfgpkg.PubName(pub, "dev-"+host))
	if err := os.Rename(pubPath, final); err != nil {
		return err
	}
	fmt.Printf("signing key %s (key id %s)\npublic key  %s: a server trusts packages signed by it when this file is in its -trust directory\n", *key, cfgpkg.KeyID(pub), final)
	return nil
}

func pack(args []string) error {
	fs := flag.NewFlagSet("pack", flag.ExitOnError)
	cfgPath := fs.String("config", "", "engineering config (YAML)")
	out := fs.String("out", "", "package to write (.tbspkg)")
	key := fs.String("key", cfgpkg.DevKeyPath(), "signing key")
	note := fs.String("note", "", "note recorded in the manifest")
	fs.Parse(args)
	if *cfgPath == "" || *out == "" {
		return fmt.Errorf("pack needs -config and -out")
	}
	raw, err := os.ReadFile(*cfgPath)
	if err != nil {
		return err
	}
	priv, err := cfgpkg.LoadPrivateKey(*key)
	if err != nil {
		return fmt.Errorf("%w (make one with: tbs-eng keygen, or make dev-key)", err)
	}
	who := "unknown"
	if u, err := user.Current(); err == nil {
		who = u.Username
	}
	m, files, err := cfgpkg.Contents(raw, cfgpkg.Manifest{Tool: tool, CreatedBy: who, CreatedAt: time.Now().UTC().Truncate(time.Second), Note: *note}, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", *cfgPath, err)
	}
	b, err := cfgpkg.Build(m, files, priv)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, b, 0o644); err != nil {
		return err
	}
	fmt.Printf("%s: site %s config v%d, program v%d, params %s, design %s\n", *out, m.SiteID, m.ConfigVersion, m.ProgramVersion, m.ParamsChecksum, m.Design)
	return nil
}

func verify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	trustDir := fs.String("trust", "keys", "directory of trusted public keys")
	fs.Parse(args)
	if fs.NArg() != 1 {
		return fmt.Errorf("verify needs one package")
	}
	b, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	trust, err := cfgpkg.LoadTrust(*trustDir)
	if err != nil {
		return err
	}
	p, err := cfgpkg.Read(b)
	if err == nil {
		err = p.Verify(trust)
	}
	if err != nil {
		return err
	}
	c, err := cfgpkg.Validate(p)
	if err != nil {
		return err
	}
	m := p.Manifest
	fmt.Printf("OK: site %s (%s) config v%d, program v%d, params %s, %d P&ID sheets, signed by key %s\n",
		m.SiteID, m.SiteName, m.ConfigVersion, m.ProgramVersion, m.ParamsChecksum, len(c.Sheets), p.Signature.KeyID)
	for _, w := range c.Warnings {
		fmt.Println("warning:", w)
	}
	return nil
}

func loadSpec(path string) (*eng.Spec, *design.Design, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	s, err := eng.ParseSpec(b)
	if err != nil {
		return nil, nil, err
	}
	d, err := design.Get(s.Design)
	return s, d, err
}

func whoAmI() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return "unknown"
}

func export(args []string) error {
	fs := flag.NewFlagSet("export", flag.ExitOnError)
	specPath := fs.String("spec", "", "spec (YAML)")
	out := fs.String("out", "", "package to write (.tbspkg)")
	key := fs.String("key", cfgpkg.DevKeyPath(), "signing key")
	note := fs.String("note", "", "note recorded in the manifest")
	fs.Parse(args)
	if *specPath == "" || *out == "" {
		return fmt.Errorf("export needs -spec and -out")
	}
	s, d, err := loadSpec(*specPath)
	if err != nil {
		return err
	}
	priv, err := cfgpkg.LoadPrivateKey(*key)
	if err != nil {
		return fmt.Errorf("%w (make one with: tbs-eng keygen, or make dev-key)", err)
	}
	o, err := eng.Build(s, d, tool, whoAmI(), *note, time.Now())
	if err != nil {
		return err
	}
	b, err := o.Export(priv)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, b, 0o644); err != nil {
		return err
	}
	m := o.Manifest
	fmt.Printf("%s: site %s config v%d (%s), design %s, program v%d, params %s\n", *out, m.SiteID, m.ConfigVersion, s.Arrangement(), m.Design, m.ProgramVersion, m.ParamsChecksum)
	return nil
}

func simtest(args []string) error {
	fs := flag.NewFlagSet("simtest", flag.ExitOnError)
	specPath := fs.String("spec", "", "spec (YAML)")
	scen := fs.String("scenario", "", "scenario file (default: fresh air)")
	dur := fs.Duration("duration", 0, "plant time to run (default: the scenario's length, or 3h)")
	fs.Parse(args)
	s, d, err := loadSpec(*specPath)
	if err != nil {
		return err
	}
	c, _, err := eng.Generate(s, d)
	if err != nil {
		return err
	}
	var sc *scenario.Scenario
	if *scen != "" {
		if sc, err = scenario.Load(*scen); err != nil {
			return err
		}
	}
	r, err := eng.SimTest(c, sc, *dur)
	if err != nil {
		return err
	}
	fmt.Printf("%s on %s, %s of plant time: %s\n", r.Scenario, s.Arrangement(), r.SimTime, r.Verdict)
	for _, b := range r.Banks {
		fmt.Printf("  bank %s: %s, %d/%d points sampled, %d valid readings\n", b.ID, b.State, b.PointsSampled, b.Points, b.ValidReadings)
	}
	for _, f := range r.Faults {
		fmt.Println("  fault:", f)
	}
	if !r.Pass {
		return fmt.Errorf("sim test failed")
	}
	return nil
}

func specFromConfig(args []string) error {
	fs := flag.NewFlagSet("spec-from-config", flag.ExitOnError)
	cfgPath := fs.String("config", "", "engineering config (YAML)")
	rev := fs.Int("design", 0, "TBS-STD design revision (default: the latest)")
	fs.Parse(args)
	c, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	d, err := design.Latest("TBS-STD")
	if *rev > 0 {
		d, err = design.Get(design.Ref{Name: "TBS-STD", Revision: *rev})
	}
	if err != nil {
		return err
	}
	s, err := eng.SpecFromConfig(c, d)
	if err != nil {
		return err
	}
	b, err := s.Marshal()
	if err != nil {
		return err
	}
	fmt.Printf("# Engineering Tool spec for %s (%s), from %s.\n", c.Site.Name, s.Arrangement(), *cfgPath)
	os.Stdout.Write(b)
	return nil
}
