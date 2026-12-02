package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/timallfrey/tbs-sim/internal/cfgpkg"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/historian"
)

var engineer = &historian.User{ID: 7, Username: "eng", Roles: []string{"engineer"}}

// pkgFrom signs example config name at a given config version.
func pkgFrom(t *testing.T, name string, version int, priv ed25519.PrivateKey, edit func([]byte) []byte) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "configs", name+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.Replace(raw, []byte("\nversion: 1\n"), []byte("\nversion: "+itoa(version)+"\n"), 1)
	if edit != nil {
		raw = edit(raw)
	}
	m, files, err := cfgpkg.Contents(raw, cfgpkg.Manifest{Tool: "test", CreatedBy: "eng", CreatedAt: time.Now().UTC()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := cfgpkg.Build(m, files, priv)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func itoa(n int) string { return strconv.Itoa(n) }

// The demo's server half (PLAN.md §16.3): a running 2×20 site imports a
// signed 4×10 package, shows the diff, refuses to activate it unapproved or
// with a bank in maintenance, then activates it: the PLC takes the new
// topology and the app follows. Rolling back is re-approving and
// re-activating the superseded package.
func TestPackageLifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("end to end")
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	b := newBench(t, false, true)
	b.app.o.Trust = cfgpkg.Trust{cfgpkg.KeyID(pub): pub}
	ctx := context.Background()
	b.waitFor("in sync, app heartbeat seen", 5*time.Second, func() bool {
		st := b.app.State()
		return st.Config.InSync && st.PLC.AppHeartbeatOK
	})

	// Refused at import: untrusted key, another site, tampered.
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := b.app.ImportPackage(ctx, engineer, pkgFrom(t, "4x10", 2, other, nil)); !errors.Is(err, ErrPackageRefused) || !errors.Is(err, cfgpkg.ErrUntrustedKey) {
		t.Errorf("untrusted: %v", err)
	}
	elsewhere := pkgFrom(t, "4x10", 2, priv, func(r []byte) []byte { return bytes.Replace(r, []byte("id: bench-mine"), []byte("id: other-mine"), 1) })
	if _, err := b.app.ImportPackage(ctx, engineer, elsewhere); err == nil || !strings.Contains(err.Error(), `site "other-mine"`) {
		t.Errorf("other site: %v", err)
	}

	four := pkgFrom(t, "4x10", 2, priv, nil)
	rec, err := b.app.ImportPackage(ctx, engineer, four)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.app.ImportPackage(ctx, engineer, four); !errors.Is(err, historian.ErrDuplicatePackage) {
		t.Errorf("duplicate import: %v", err)
	}
	d, err := b.app.PackageDetail(ctx, rec.ID)
	if err != nil || d.Problem != "" {
		t.Fatalf("detail %v %+v", err, d)
	}
	var arr bool
	for _, c := range d.Changes {
		arr = arr || c.Item == "Arrangement" && c.From == "2×20" && c.To == "4×10"
	}
	if !arr {
		t.Errorf("diff lacks the arrangement change: %+v", d.Changes)
	}
	if err := b.app.ActivatePackage(ctx, engineer, rec.ID); !errors.Is(err, ErrPackageState) {
		t.Errorf("activate unapproved: %v", err)
	}
	if err := b.app.ApprovePackage(ctx, engineer, rec.ID); err != nil {
		t.Fatal(err)
	}

	// Not at a safe point: bank A in maintenance.
	if _, err := b.app.Operate(ctx, engineer, OperatorCommand{Code: "SetMode", Bank: "A", Mode: "maintenance", Reason: "test"}); err != nil {
		t.Fatal(err)
	}
	b.waitFor("bank A in maintenance", 5*time.Second, func() bool { return b.app.State().Banks[0].Mode == "Maintenance" })
	if err := b.app.ActivatePackage(ctx, engineer, rec.ID); !errors.Is(err, ErrNotSafe) || !strings.Contains(err.Error(), "bank A is in Maintenance") {
		t.Errorf("activate with bank A in maintenance: %v", err)
	}
	if _, err := b.app.Operate(ctx, engineer, OperatorCommand{Code: "SetMode", Bank: "A", Mode: "auto"}); err != nil {
		t.Fatal(err)
	}
	b.waitFor("bank A in auto", 5*time.Second, func() bool { return b.app.State().Banks[0].Mode == "Auto" })

	if err := b.app.ActivatePackage(ctx, engineer, rec.ID); err != nil {
		t.Fatal(err)
	}
	st := b.app.State()
	if len(st.Banks) != 4 || st.Config.Package == nil || st.Config.Package.Version != 2 || !st.Config.InSync || st.Config.AppVersion != 2 {
		t.Fatalf("after activation: %d banks, config %+v", len(st.Banks), st.Config)
	}
	tg := b.sim.PLC().Snapshot()
	if !tg.Bank[3].Enabled || tg.Point[14].Bank != 2 || tg.System.ConfigVersion != 2 {
		t.Errorf("PLC after activation: bank 4 %v, P15 bank %d, v%d", tg.Bank[3].Enabled, tg.Point[14].Bank, tg.System.ConfigVersion)
	}
	b.waitFor("bank D state from the PLC", 5*time.Second, func() bool {
		s := b.app.State()
		return len(s.Banks) == 4 && s.Banks[3].State == "RestartPurge" || s.Banks[3].State == "RestartStabilise" || s.Banks[3].State == "Sampling"
	})
	if act, _ := b.store.ActivePackage(ctx); act == nil || act.ID != rec.ID || act.ActivatedBy != "eng" {
		t.Errorf("store active %+v", act)
	}
	if !b.hasEvent("config", "activated by eng") {
		t.Error("no activation event")
	}

	// Install the 2×20 back as v3, then roll back to the superseded v2.
	two, err := b.app.ImportPackage(ctx, engineer, pkgFrom(t, "2x20", 3, priv, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(b.app.ApprovePackage(ctx, engineer, two.ID), b.app.ActivatePackage(ctx, engineer, two.ID)); err != nil {
		t.Fatal(err)
	}
	if n := len(b.app.State().Banks); n != 2 {
		t.Fatalf("after 2×20: %d banks", n)
	}
	sup, _ := b.store.Package(ctx, rec.ID)
	if sup.State != historian.PkgSuperseded {
		t.Fatalf("v2 is %s", sup.State)
	}
	if err := b.app.ActivatePackage(ctx, engineer, rec.ID); !errors.Is(err, ErrPackageState) {
		t.Errorf("superseded must be re-approved: %v", err)
	}
	if err := errors.Join(b.app.ApprovePackage(ctx, engineer, rec.ID), b.app.ActivatePackage(ctx, engineer, rec.ID)); err != nil {
		t.Fatal(err)
	}
	if st := b.app.State(); len(st.Banks) != 4 || st.Config.AppVersion != 2 {
		t.Errorf("after rollback: %d banks v%d", len(st.Banks), st.Config.AppVersion)
	}
	audit, _ := b.store.Audit(ctx, 100)
	var acts []string
	for _, a := range audit {
		if strings.HasPrefix(a.Action, "config-") {
			acts = append(acts, a.Action+":"+strings.SplitN(a.Result, ":", 2)[0])
		}
	}
	for _, want := range []string{"config-import:refused", "config-import:imported", "config-approve:approved", "config-activate:refused", "config-activate:activated"} {
		if !strings.Contains(strings.Join(acts, " "), want) {
			t.Errorf("audit lacks %s: %v", want, acts)
		}
	}
	_ = contract.ProgramVersion
}

// First start: no active package, so the bootstrap package is installed
// (imported, approved, activated by "bootstrap"); the next start re-verifies
// the active one and ignores the bootstrap; a start whose trust list no
// longer holds the key refuses to run.
func TestLoadActive(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	trust := cfgpkg.Trust{cfgpkg.KeyID(pub): pub}
	store := historian.NewMemory()
	ctx, now := context.Background(), time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	if _, _, err := LoadActive(ctx, store, trust, nil, quiet, now); err == nil || !strings.Contains(err.Error(), "-bootstrap") {
		t.Errorf("no package, no bootstrap: %v", err)
	}
	boot := pkgFrom(t, "2x20", 1, priv, nil)
	cfg, act, err := LoadActive(ctx, store, trust, boot, quiet, now)
	if err != nil || cfg.Site.ID != "bench-mine" || act.State != historian.PkgActive || act.ActivatedBy != "bootstrap" {
		t.Fatalf("bootstrap: %v %+v", err, act)
	}
	cfg, act2, err := LoadActive(ctx, store, trust, pkgFrom(t, "4x10", 2, priv, nil), quiet, now)
	if err != nil || act2.ID != act.ID || len(cfg.Site.Banks) != 2 {
		t.Errorf("second start should keep the active 2×20: %v %+v", err, act2)
	}
	if _, _, err := LoadActive(ctx, store, cfgpkg.Trust{}, nil, quiet, now); err == nil || !strings.Contains(err.Error(), "no longer passes") {
		t.Errorf("trust removed: %v", err)
	}
}
