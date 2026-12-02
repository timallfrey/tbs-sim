package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/timallfrey/tbs-sim/internal/cfgpkg"
	"github.com/timallfrey/tbs-sim/internal/historian"
)

var (
	tech = &historian.User{ID: 3, Username: "tech", Roles: []string{"technician"}}
	sa   = &historian.User{ID: 4, Username: "sa", Roles: []string{"site_admin"}}
)

// Operational settings (PLAN.md §15.1): immediate changes reach the PLC;
// disabling a point and safety-gas levels wait for a second person; levels
// move only within the engineered range; everything carries over a package
// activation where it still fits.
func TestOperationalSettings(t *testing.T) {
	if testing.Short() {
		t.Skip("end to end")
	}
	b := newBench(t, false, true)
	ctx := context.Background()
	b.waitFor("in sync", 5*time.Second, func() bool { st := b.app.State(); return st.Config.InSync && st.PLC.AppHeartbeatOK })
	plcPoint := func(n int) (bool, int32) {
		p := b.sim.PLC().Snapshot().ParamActive.Point[n-1]
		return p.Enabled, p.Priority
	}

	// Priority: at once, pushed to the PLC.
	if _, err := b.app.RequestSetting(ctx, tech, SettingChange{Kind: SetPointPriority, Target: "P07", Value: 3, Reason: "watch the return"}); err != nil {
		t.Fatal(err)
	}
	b.waitFor("P07 priority in the PLC", 5*time.Second, func() bool { _, pr := plcPoint(7); return pr == 3 })
	b.waitFor("back in sync", 5*time.Second, func() bool { return b.app.State().Config.InSync })

	// Disabling a point needs a second person.
	r, err := b.app.RequestSetting(ctx, tech, SettingChange{Kind: SetPointEnabled, Target: "P05", Value: 0, Reason: "tube damaged"})
	if err != nil || r.State != historian.ReqPending {
		t.Fatalf("disable: %v %+v", err, r)
	}
	if on, _ := plcPoint(5); !on || b.app.State().Config.PendingSettings != 1 {
		t.Fatal("disabled before approval, or not counted as pending")
	}
	if err := b.app.DecideSetting(ctx, tech, r.ID, true, ""); !errors.Is(err, ErrSecondPerson) {
		t.Errorf("self-approval: %v", err)
	}
	if err := b.app.DecideSetting(ctx, sa, r.ID, true, "checked with the shift boss"); err != nil {
		t.Fatal(err)
	}
	b.waitFor("P05 disabled in the PLC", 5*time.Second, func() bool { on, _ := plcPoint(5); return !on })

	// Alarm levels: within the engineered range only; safety gases wait.
	if _, err := b.app.RequestSetting(ctx, sa, SettingChange{Kind: SetAlarmLevel, Target: "default/co_ppm/warning", Value: 5, Reason: "x"}); !errors.Is(err, ErrBadSetting) || !strings.Contains(err.Error(), "[10, 100]") {
		t.Errorf("outside the range: %v", err)
	}
	if _, err := b.app.RequestSetting(ctx, sa, SettingChange{Kind: SetAlarmLevel, Target: "seal/graham/warning", Value: 0.7, Reason: "x"}); !errors.Is(err, ErrBadSetting) || !strings.Contains(err.Error(), "fixed") {
		t.Errorf("fixed level: %v", err)
	}
	if _, err := b.app.RequestSetting(ctx, sa, SettingChange{Kind: SetAlarmLevel, Target: "default/co_ppm/warning", Value: 60, Reason: "x"}); !errors.Is(err, ErrBadSetting) {
		t.Errorf("warning above the alarm level: %v", err)
	}
	if r, err := b.app.RequestSetting(ctx, sa, SettingChange{Kind: SetAlarmLevel, Target: "default/graham/warning", Value: 0.7, Reason: "fewer nuisance warnings"}); err != nil || r.State != historian.ReqApplied {
		t.Fatalf("graham: %v %+v", err, r)
	}
	r, err = b.app.RequestSetting(ctx, sa, SettingChange{Kind: SetAlarmLevel, Target: "default/co_ppm/warning", Value: 25, Reason: "heating watch"})
	if err != nil || r.State != historian.ReqPending {
		t.Fatalf("co: %v %+v", err, r)
	}
	other := &historian.User{ID: 9, Username: "sa2", Roles: []string{"site_admin"}}
	if err := b.app.DecideSetting(ctx, other, r.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	prof := b.app.Config().Site.AlarmProfiles["default"]
	if *prof.Levels["co_ppm"].Warning.Above != 25 || *prof.Levels["graham"].Warning.Above != 0.7 {
		t.Errorf("effective levels %v %v", *prof.Levels["co_ppm"].Warning.Above, *prof.Levels["graham"].Warning.Above)
	}
	if *b.app.BaseConfig().Site.AlarmProfiles["default"].Levels["co_ppm"].Warning.Above != 30 {
		t.Error("the package's own config changed")
	}

	// Back to the package's value removes the override.
	b.app.RequestSetting(ctx, tech, SettingChange{Kind: SetPointPriority, Target: "P07", Value: 4, Reason: "back"})
	ops, _ := b.store.OpSettings(ctx)
	keys := map[string]string{}
	for _, o := range ops {
		keys[o.Key] = string(o.Value)
	}
	if _, ok := keys["point/P07/priority"]; ok && b.cfg.Point("P07").Priority == 4 {
		t.Errorf("override kept at the package's value: %v", keys)
	}

	// A package activation keeps what fits and resets the rest.
	b.store.SetOpSetting(ctx, historian.OpSetting{Key: "alarm/gone/co_ppm/warning", Value: json.RawMessage("20"), SetBy: "x", SetAt: time.Now(), Reason: "x"})
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	b.app.o.Trust = cfgpkg.Trust{cfgpkg.KeyID(pub): pub}
	rec, err := b.app.ImportPackage(ctx, engineer, pkgFrom(t, "4x10", 2, priv, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(b.app.ApprovePackage(ctx, engineer, rec.ID), b.app.ActivatePackage(ctx, engineer, rec.ID)); err != nil {
		t.Fatal(err)
	}
	if on, _ := plcPoint(5); on {
		t.Error("P05's disable was lost by the activation")
	}
	if *b.app.Config().Site.AlarmProfiles["default"].Levels["co_ppm"].Warning.Above != 25 {
		t.Error("CO warning override lost")
	}
	ops, _ = b.store.OpSettings(ctx)
	for _, o := range ops {
		if strings.HasPrefix(o.Key, "alarm/gone/") {
			t.Error("override for a missing profile survived")
		}
	}
	if !b.app.State().Config.InSync {
		t.Error("not in sync after activation with settings")
	}
	audit, _ := b.store.Audit(ctx, 100)
	var acts []string
	for _, a := range audit {
		acts = append(acts, a.Action)
	}
	for _, want := range []string{"setting-request", "setting-approve", "setting-change", "setting-reset"} {
		if !strings.Contains(strings.Join(acts, " "), want) {
			t.Errorf("audit lacks %s", want)
		}
	}
}
