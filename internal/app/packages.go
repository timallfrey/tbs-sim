package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/timallfrey/tbs-sim/internal/cfgpkg"
	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/pid"
	"github.com/timallfrey/tbs-sim/internal/watch"
)

// The config package lifecycle (PLAN.md §15.2): import → verify signature →
// validate → diff → approve → activate at a safe point → push → verify.
// Engineering config reaches the app only this way.

// Errors the lifecycle returns; the API maps them to HTTP statuses.
var (
	ErrPackageRefused = errors.New("package refused")
	ErrPackageState   = errors.New("package is not in the right state for that")
	ErrNotSafe        = errors.New("not at a safe point to activate")
	ErrActivating     = errors.New("an activation or parameter push is already in progress; try again in a moment")
)

// ActivationVerifyTimeout is how long activation waits for the PLC to
// report the new config version and checksum.
const ActivationVerifyTimeout = 20 * time.Second

// PackageInfo is the active package, for the HMI.
type PackageInfo struct {
	ID          int64     `json:"id"`
	Version     int       `json:"version"`
	Design      string    `json:"design"`
	KeyID       string    `json:"key_id"`
	ActivatedBy string    `json:"activated_by"`
	ActivatedAt time.Time `json:"activated_at,omitzero"`
}

func packageInfo(p *historian.ConfigPackage) *PackageInfo {
	if p == nil {
		return nil
	}
	pi := &PackageInfo{ID: p.ID, Version: p.ConfigVersion, Design: p.Design, KeyID: p.KeyID, ActivatedBy: p.ActivatedBy}
	if p.ActivatedAt != nil {
		pi.ActivatedAt = *p.ActivatedAt
	}
	return pi
}

// open reads, verifies and validates package bytes against trust.
func open(data []byte, trust cfgpkg.Trust) (*cfgpkg.Package, *cfgpkg.Checked, error) {
	p, err := cfgpkg.Read(data)
	if err != nil {
		return nil, nil, err
	}
	if err := p.Verify(trust); err != nil {
		return p, nil, err
	}
	c, err := cfgpkg.Validate(p)
	if err != nil {
		return p, nil, fmt.Errorf("package is signed but not valid: %w", err)
	}
	return p, c, nil
}

func record(p *cfgpkg.Package, data []byte, state, by string, at time.Time) *historian.ConfigPackage {
	m := p.Manifest
	return &historian.ConfigPackage{
		Hash: cfgpkg.Hash(data), SiteID: m.SiteID, ConfigVersion: m.ConfigVersion, Design: m.Design.String(),
		ProgramVersion: m.ProgramVersion, ParamsChecksum: m.ParamsChecksum, KeyID: p.Signature.KeyID, Note: m.Note,
		State: state, ImportedBy: by, ImportedAt: at, Manifest: p.ManifestRaw, Data: data,
	}
}

// LoadActive returns the active package's config, re-verified against the
// trust list and re-validated against this software, as at every start.
// With no active package and bootstrap bytes given, it installs the
// bootstrap package as the first config (first start of a site or bench):
// imported, approved and activated by "bootstrap", all recorded. An active
// package that no longer verifies or validates stops the server.
func LoadActive(ctx context.Context, store historian.Store, trust cfgpkg.Trust, bootstrap []byte, log *slog.Logger, now time.Time) (*config.Config, *historian.ConfigPackage, error) {
	act, err := store.ActivePackage(ctx)
	switch {
	case err == nil:
		_, c, err := open(act.Data, trust)
		if err != nil {
			return nil, nil, fmt.Errorf("active config package #%d (v%d) no longer passes: %w", act.ID, act.ConfigVersion, err)
		}
		if bootstrap != nil && cfgpkg.Hash(bootstrap) != act.Hash {
			log.Info("a config package is already active; the bootstrap package is ignored (install new packages from the HMI)", "active", act.ID, "version", act.ConfigVersion)
		}
		act.Data = nil
		return c.Config, act, nil
	case !errors.Is(err, historian.ErrNotFound):
		return nil, nil, err
	case bootstrap == nil:
		return nil, nil, errors.New("no active config package: start with -bootstrap PACKAGE (make one with tbs-eng pack)")
	}
	p, c, err := open(bootstrap, trust)
	if err != nil {
		return nil, nil, fmt.Errorf("bootstrap package: %w", err)
	}
	rec := record(p, bootstrap, historian.PkgImported, "bootstrap", now)
	if err := store.AddPackage(ctx, rec); err != nil && !errors.Is(err, historian.ErrDuplicatePackage) {
		return nil, nil, err
	} else if errors.Is(err, historian.ErrDuplicatePackage) {
		for _, q := range must(store.ListPackages(ctx)) {
			if q.Hash == rec.Hash {
				rec.ID = q.ID
			}
		}
	}
	if err := errors.Join(store.ApprovePackage(ctx, rec.ID, "bootstrap", now), store.ActivatePackage(ctx, rec.ID, "bootstrap", now)); err != nil {
		return nil, nil, err
	}
	log.Info("installed the bootstrap config package", "id", rec.ID, "site", rec.SiteID, "version", rec.ConfigVersion)
	rec.State, rec.ApprovedBy, rec.ActivatedBy, rec.ActivatedAt, rec.Data = historian.PkgActive, "bootstrap", "bootstrap", &now, nil
	return c.Config, rec, nil
}

func must[T any](v T, _ error) T { return v }

// ImportPackage verifies, validates and stores a package for review. A
// package that fails is refused, and the refusal is audited.
func (s *Service) ImportPackage(ctx context.Context, user *historian.User, data []byte) (*historian.ConfigPackage, error) {
	refuse := func(err error) (*historian.ConfigPackage, error) {
		s.AuditAction(user, "config-import", "package", "refused: "+err.Error(), "")
		s.appEvent(ctx, "config", historian.SeverityWarning, "config package refused: "+err.Error(), nil)
		return nil, fmt.Errorf("%w: %w", ErrPackageRefused, err)
	}
	p, c, err := open(data, s.o.Trust)
	if err != nil {
		return refuse(err)
	}
	if site := s.conf().Site.ID; c.Config.Site.ID != site {
		return refuse(fmt.Errorf("package is for site %q; this is site %q", c.Config.Site.ID, site))
	}
	rec := record(p, data, historian.PkgImported, user.Username, s.o.Now().UTC())
	if err := s.store.AddPackage(ctx, rec); err != nil {
		if errors.Is(err, historian.ErrDuplicatePackage) {
			return nil, fmt.Errorf("%w: %w", ErrPackageRefused, err)
		}
		return nil, err
	}
	target := fmt.Sprintf("package #%d v%d", rec.ID, rec.ConfigVersion)
	s.AuditAction(user, "config-import", target, "imported", fmt.Sprintf("design %s, key %s", rec.Design, rec.KeyID))
	s.appEvent(ctx, "config", historian.SeverityInfo, fmt.Sprintf("config %s imported by %s for review", target, user.Username), nil)
	rec.Data = nil
	return rec, nil
}

// PackageDetail is a package and what activating it would change.
type PackageDetail struct {
	Package  historian.ConfigPackage `json:"package"`
	Manifest cfgpkg.Manifest         `json:"manifest"`
	Changes  []config.Change         `json:"changes"`
	Warnings []string                `json:"warnings"`
	Problem  string                  `json:"problem,omitempty"` // why it can't be used now (e.g. trust removed)
	Blocked  string                  `json:"blocked,omitempty"` // why it can't be activated right now
}

// PackageDetail returns a package with its diff against the running config.
func (s *Service) PackageDetail(ctx context.Context, id int64) (*PackageDetail, error) {
	rec, err := s.store.Package(ctx, id)
	if err != nil {
		return nil, err
	}
	d := &PackageDetail{Package: *rec, Changes: []config.Change{}, Warnings: []string{}}
	d.Package.Data = nil
	p, c, err := open(rec.Data, s.o.Trust)
	if p != nil {
		d.Manifest = p.Manifest
	}
	if err != nil {
		d.Problem = err.Error()
		return d, nil
	}
	cur := s.baseConfig()
	d.Changes = config.Diff(cur, c.Config)
	d.Changes = append(d.Changes, pidChanges(cur, c.Sheets)...)
	d.Warnings = append(d.Warnings, c.Warnings...)
	if rec.State == historian.PkgApproved {
		s.mu.Lock()
		if err := s.safePointLocked(c.Params); err != nil {
			d.Blocked = err.Error()
		}
		s.mu.Unlock()
	}
	return d, nil
}

// pidChanges summarises how the generated P&ID sheets change.
func pidChanges(cur *config.Config, next []*pid.Sheet) []config.Change {
	old, err := pid.Sheets(cur)
	if err != nil {
		return nil
	}
	count := func(sh []*pid.Sheet) map[string]int {
		m := map[string]int{}
		for _, s := range sh {
			m[s.ID] = len(s.Nodes)
		}
		return m
	}
	a, b := count(old), count(next)
	var out []config.Change
	var ids []string
	for id := range a {
		ids = append(ids, id)
	}
	for id := range b {
		if _, ok := a[id]; !ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		x, okx := a[id]
		y, oky := b[id]
		switch {
		case !okx:
			out = append(out, config.Change{Section: "P&ID", Item: "Sheet " + id, To: fmt.Sprintf("added (%d symbols)", y)})
		case !oky:
			out = append(out, config.Change{Section: "P&ID", Item: "Sheet " + id, From: fmt.Sprintf("removed (%d symbols)", x)})
		case x != y:
			out = append(out, config.Change{Section: "P&ID", Item: "Sheet " + id + " symbols", From: fmt.Sprint(x), To: fmt.Sprint(y)})
		}
	}
	return out
}

// ApprovePackage records an Engineer's approval of an imported (or
// superseded, for a rollback) package. It is re-verified first.
func (s *Service) ApprovePackage(ctx context.Context, user *historian.User, id int64) error {
	rec, err := s.store.Package(ctx, id)
	if err != nil {
		return err
	}
	if rec.State != historian.PkgImported && rec.State != historian.PkgSuperseded {
		return fmt.Errorf("%w: package #%d is %s", ErrPackageState, id, rec.State)
	}
	if _, _, err := open(rec.Data, s.o.Trust); err != nil {
		return fmt.Errorf("%w: %w", ErrPackageRefused, err)
	}
	if err := s.store.ApprovePackage(ctx, id, user.Username, s.o.Now().UTC()); err != nil {
		return err
	}
	target := fmt.Sprintf("package #%d v%d", id, rec.ConfigVersion)
	s.AuditAction(user, "config-approve", target, "approved", "")
	s.appEvent(ctx, "config", historian.SeverityInfo, fmt.Sprintf("config %s approved by %s", target, user.Username), nil)
	return nil
}

// safePointLocked says whether a block may be activated now: the PLC is
// heard, runs the right program, and, if the topology changes, every bank
// is in Auto with no route (the PLC enforces the same, PLAN.md §12).
func (s *Service) safePointLocked(next *contract.Params) error {
	if !s.connected || s.stale {
		return fmt.Errorf("%w: PLC comms are down", ErrNotSafe)
	}
	if !programOK(&s.tags.System) {
		return fmt.Errorf("%w: PLC runs program v%d, packages here are for v%d", ErrNotSafe, s.tags.System.ProgramVersion, contract.ProgramVersion)
	}
	if next.SameTopology(&s.tags.ParamActive) && !s.tags.System.Unconfigured {
		return nil // takes effect at each bank's next point change
	}
	w := s.watch
	for i, b := range s.tags.Bank {
		if !b.Enabled {
			continue
		}
		if m := contract.BankMode(b.Mode); m != contract.ModeAuto {
			return fmt.Errorf("%w: the bank arrangement changes, and bank %s is in %v; return every bank to Auto first", ErrNotSafe, bankName(w, i), m)
		}
		if b.Route != 0 {
			return fmt.Errorf("%w: the bank arrangement changes, and bank %s has a %v route running; end it first", ErrNotSafe, bankName(w, i), contract.RouteKind(b.Route))
		}
	}
	return nil
}

func bankName(w *watch.Watcher, i int) string {
	if id := w.BankID(int32(i + 1)); id != "" {
		return id
	}
	return fmt.Sprint(i + 1)
}

// ActivatePackage makes an approved package the running config: at a safe
// point, it pushes the package's parameters through the one command path,
// waits for the PLC to report the new version and checksum, and only then
// switches the app over (HMI, alarms, recording). If the push or the check
// fails, the previous config stays active, an alarm is raised, and the
// PLC is brought back to it.
func (s *Service) ActivatePackage(ctx context.Context, user *historian.User, id int64) error {
	rec, err := s.store.Package(ctx, id)
	if err != nil {
		return err
	}
	if rec.State != historian.PkgApproved {
		return fmt.Errorf("%w: package #%d is %s; only an approved package can be activated", ErrPackageState, id, rec.State)
	}
	_, c, err := open(rec.Data, s.o.Trust)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrPackageRefused, err)
	}
	if c.Config.Site.ID != s.conf().Site.ID {
		return fmt.Errorf("%w: package is for site %q", ErrPackageRefused, c.Config.Site.ID)
	}
	target := fmt.Sprintf("package #%d v%d", id, rec.ConfigVersion)

	// The operational settings carry over where they still fit the new
	// package; the rest are reset (PLAN.md §15.1).
	ops, err := s.store.OpSettings(ctx)
	if err != nil {
		return err
	}
	eff, effPrm, dropped, err := effective(c.Config, ops)
	if err != nil {
		return fmt.Errorf("%w: operational settings don't fit the package: %v", ErrPackageRefused, err)
	}

	// A parameter push (e.g. from an operational setting) finishes first.
	s.mu.Lock()
	for wait := time.Now().Add(10 * time.Second); s.pushing && !s.activating && time.Now().Before(wait); {
		s.mu.Unlock()
		time.Sleep(50 * time.Millisecond)
		s.mu.Lock()
	}
	if s.activating || s.pushing {
		s.mu.Unlock()
		return ErrActivating
	}
	if err := s.safePointLocked(effPrm); err != nil {
		s.mu.Unlock()
		s.AuditAction(user, "config-activate", target, "refused: "+err.Error(), "")
		return err
	}
	s.activating = true
	s.cfgState.Activating = fmt.Sprintf("activating v%d: pushing parameters", rec.ConfigVersion)
	s.changed()
	s.mu.Unlock()

	fail := func(err error) error {
		s.mu.Lock()
		s.activating = false
		s.cfgState.Activating = ""
		s.activationFailed = fmt.Sprintf("activation of config %s failed: %v", target, err)
		s.pushedKey = "" // let auto-push bring the PLC back to the active config
		s.changed()
		s.mu.Unlock()
		s.AuditAction(user, "config-activate", target, "failed: "+err.Error(), "")
		s.appEvent(ctx, "config", historian.SeverityWarning, s.activationFailed+"; the previous config stays active", nil)
		return err
	}

	s.log.Info("activating config package", "id", id, "version", rec.ConfigVersion, "user", user.Username)
	if err := s.plc.WriteParamStage(ctx, *effPrm); err != nil {
		return fail(err)
	}
	ack, err := s.cmd.send(ctx, contract.Cmd{Code: int32(contract.CmdWriteParams), User: int32(user.ID)}, "config-activate")
	if err != nil {
		return fail(err)
	}
	if r := contract.CmdResult(ack.Result); r != contract.ResultOK {
		return fail(fmt.Errorf("PLC refused the parameters: %v (reason %d)", r, ack.Reason))
	}

	// Verify: the PLC must report exactly this version and checksum.
	s.mu.Lock()
	s.cfgState.Activating = fmt.Sprintf("activating v%d: waiting for the PLC to confirm", rec.ConfigVersion)
	s.changed()
	s.mu.Unlock()
	want := effPrm.Checksum()
	deadline := time.Now().Add(ActivationVerifyTimeout)
	for {
		s.mu.Lock()
		sys := s.tags.System
		s.mu.Unlock()
		if sys.ConfigVersion == effPrm.ConfigVersion && sys.ConfigChecksum == want && !sys.Unconfigured {
			break
		}
		if time.Now().After(deadline) {
			return fail(fmt.Errorf("the PLC didn't report v%d checksum %s within %v (it reports v%d checksum %s)",
				effPrm.ConfigVersion, checksumHex(want), ActivationVerifyTimeout, sys.ConfigVersion, checksumHex(sys.ConfigChecksum)))
		}
		select {
		case <-ctx.Done():
			return fail(ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}

	at := s.o.Now().UTC()
	if err := s.store.ActivatePackage(ctx, id, user.Username, at); err != nil {
		return fail(fmt.Errorf("recording the activation: %w", err))
	}
	rec.State, rec.ActivatedBy, rec.ActivatedAt, rec.Data = historian.PkgActive, user.Username, &at, nil
	prev := s.conf().Version
	for _, op := range ops {
		for _, d := range dropped {
			if strings.HasPrefix(d, op.Key+" = ") {
				s.store.DeleteOpSetting(ctx, op.Key)
				s.AuditAction(user, "setting-reset", op.Key, "reset by the new config package", d)
			}
		}
	}
	s.mu.Lock()
	s.base = c.Config
	s.applyConfigLocked(eff, effPrm, rec)
	s.activating = false
	s.activationFailed = ""
	s.cfgState.Activating = ""
	s.checkConfig(ctx)
	s.mu.Unlock()
	s.AuditAction(user, "config-activate", target, "activated", fmt.Sprintf("was v%d", prev))
	s.appEvent(ctx, "config", historian.SeverityInfo, fmt.Sprintf("config %s activated by %s (was v%d); PLC confirmed checksum %s",
		target, user.Username, prev, checksumHex(want)), nil)
	return nil
}

// applyConfigLocked switches the app to a new active config and rebuilds
// everything derived from it. Per-point state is kept for points that
// still exist; range hysteresis restarts.
func (s *Service) applyConfigLocked(cfg *config.Config, prm *contract.Params, rec *historian.ConfigPackage) {
	s.cfg.Store(cfg)
	s.params.Store(prm)
	s.watch = watch.New(cfg)
	s.revisit = revisitEstimates(cfg, prm)
	s.ranges = rangeState{}
	keep := func(id string) bool { return cfg.Point(id) != nil }
	for id := range s.latest {
		if !keep(id) {
			delete(s.latest, id)
		}
	}
	for id := range s.trend {
		if !keep(id) {
			delete(s.trend, id)
		}
	}
	for id := range s.traj {
		if !keep(id) {
			delete(s.traj, id)
		}
	}
	s.samplingSince, s.bankSampling = map[string]time.Time{}, map[string]bool{}
	s.cfgState.AppVersion, s.cfgState.AppChecksum = prm.ConfigVersion, checksumHex(prm.Checksum())
	s.cfgState.Package = packageInfo(rec)
	s.pushedKey = ""
	s.changed()
}
