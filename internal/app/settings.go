package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/historian"
)

// Operational settings (PLAN.md §15.1): what operators change in the HMI on
// top of the active config package. Each is an override, stored by key:
//
//	point/<ID>/enabled                bool     (Technician; disabling needs a second person)
//	point/<ID>/priority               int ≥ 1  (Technician)
//	alarm/<profile>/<metric>/<level>  number   (Site Admin; within the level's engineered adjust
//	                                            range; safety gases need a second person)
//
// The effective config is the package's with the overrides applied. Device
// mapping and everything else engineering stays out of reach.

// Setting kinds.
const (
	SetPointEnabled  = "point_enabled"
	SetPointPriority = "point_priority"
	SetAlarmLevel    = "alarm_level"
)

// SafetyGases are the metrics whose alarm levels need two people to change.
// VERIFY: which metrics count (PLAN.md §12).
var SafetyGases = []string{"co_ppm", "co2_pct", "ch4_pct", "o2_pct"}

// RequestExpiry is how long a request waits for its second person.
// VERIFY (PLAN.md §12).
const RequestExpiry = 24 * time.Hour

// Errors for the API.
var (
	ErrBadSetting   = errors.New("setting refused")
	ErrSecondPerson = errors.New("a second person must approve this")
)

// SettingRole is the role a kind of setting needs (auth role names).
func SettingRole(kind string) string {
	if kind == SetAlarmLevel {
		return "site_admin"
	}
	return "technician"
}

// SettingChange is a requested change.
type SettingChange struct {
	Kind   string  `json:"kind"`
	Target string  `json:"target"` // point ID, or profile/metric/level
	Value  float64 `json:"value"`  // enabled: 1 or 0; priority; level
	Reason string  `json:"reason"`
}

func (c SettingChange) key() (string, error) {
	switch c.Kind {
	case SetPointEnabled:
		return "point/" + c.Target + "/enabled", nil
	case SetPointPriority:
		return "point/" + c.Target + "/priority", nil
	case SetAlarmLevel:
		return "alarm/" + c.Target, nil
	}
	return "", fmt.Errorf("%w: unknown kind %q", ErrBadSetting, c.Kind)
}

func (c SettingChange) value() json.RawMessage {
	switch c.Kind {
	case SetPointEnabled:
		return json.RawMessage(fmt.Sprint(c.Value != 0))
	case SetPointPriority:
		return json.RawMessage(fmt.Sprint(int(c.Value)))
	}
	b, _ := json.Marshal(c.Value)
	return b
}

// needsSecond: disabling a point, or a safety gas's alarm level.
func needsSecond(key string, v json.RawMessage) bool {
	parts := strings.Split(key, "/")
	switch {
	case parts[0] == "point" && parts[2] == "enabled":
		return string(v) == "false"
	case parts[0] == "alarm" && len(parts) == 4:
		return slices.Contains(SafetyGases, parts[2])
	}
	return false
}

// applyOne applies an override to a config (a clone), checking it against
// the engineered limits. It returns the value it replaced.
func applyOne(c *config.Config, key string, v json.RawMessage) (json.RawMessage, error) {
	parts := strings.Split(key, "/")
	bad := func(f string, a ...any) (json.RawMessage, error) {
		return nil, fmt.Errorf("%w: %s", ErrBadSetting, fmt.Sprintf(f, a...))
	}
	switch {
	case len(parts) == 3 && parts[0] == "point":
		p := c.Point(parts[1])
		if p == nil {
			return bad("no point %s", parts[1])
		}
		switch parts[2] {
		case "enabled":
			var on bool
			if json.Unmarshal(v, &on) != nil {
				return bad("enabled is true or false")
			}
			old := json.RawMessage(fmt.Sprint(p.IsEnabled()))
			p.Enabled = &on
			return old, nil
		case "priority":
			var n int
			if json.Unmarshal(v, &n) != nil || !contract.LimitPriority.Contains(float64(n)) {
				return bad("priority is a whole number from 1 (normal) to %g", contract.LimitPriority.Max)
			}
			old := json.RawMessage(fmt.Sprint(p.Priority))
			p.Priority = n
			return old, nil
		}
	case len(parts) == 4 && parts[0] == "alarm":
		prof, ok := c.Site.AlarmProfiles[parts[1]]
		if !ok {
			return bad("no alarm profile %s", parts[1])
		}
		lv, ok := prof.Levels[parts[2]]
		if !ok {
			return bad("profile %s has no %s levels", parts[1], parts[2])
		}
		var l *config.Limit
		switch parts[3] {
		case "warning":
			l = lv.Warning
		case "alarm":
			l = lv.Alarm
		}
		if l == nil || l.Threshold() == nil {
			return bad("profile %s has no %s %s level", parts[1], parts[2], parts[3])
		}
		if lv.Adjust == nil {
			return bad("%s levels in profile %s are fixed by the config package (no engineered adjust range)", parts[2], parts[1])
		}
		var x float64
		if json.Unmarshal(v, &x) != nil || x < lv.Adjust[0] || x > lv.Adjust[1] {
			return bad("%s %s level must be within the engineered range [%g, %g]", parts[2], parts[3], lv.Adjust[0], lv.Adjust[1])
		}
		old, _ := json.Marshal(*l.Threshold())
		nl := *l
		if nl.Above != nil {
			nl.Above = &x
		} else {
			nl.Below = &x
		}
		if parts[3] == "warning" {
			lv.Warning = &nl
		} else {
			lv.Alarm = &nl
		}
		prof.Levels[parts[2]] = lv
		c.Site.AlarmProfiles[parts[1]] = prof
		return old, nil
	}
	return bad("unknown setting %q", key)
}

// effective layers the overrides over a package config. Overrides that no
// longer apply (a point that's gone, a range that changed) are returned as
// dropped, with the reason, and left out.
func effective(base *config.Config, ops []historian.OpSetting) (*config.Config, *contract.Params, []string, error) {
	c, err := base.Clone()
	if err != nil {
		return nil, nil, nil, err
	}
	var dropped []string
	for _, op := range ops {
		if strings.HasPrefix(op.Key, "notify/") {
			continue // notification rosters: not part of the config
		}
		if _, err := applyOne(c, op.Key, op.Value); err != nil {
			dropped = append(dropped, fmt.Sprintf("%s = %s: %v", op.Key, op.Value, errors.Unwrap(err)))
		}
	}
	if err := c.Check(); err != nil {
		return nil, nil, nil, err
	}
	prm, err := c.Params()
	if err != nil {
		return nil, nil, nil, err
	}
	return c, prm, dropped, nil
}

// loadSettings applies the stored operational settings at start.
func (s *Service) loadSettings(ctx context.Context) error {
	ops, err := s.store.OpSettings(ctx)
	if err != nil {
		return err
	}
	c, prm, dropped, err := effective(s.base, ops)
	if err != nil {
		return fmt.Errorf("operational settings: %w", err)
	}
	for _, d := range dropped {
		s.log.Warn("operational setting no longer applies; ignored", "setting", d)
	}
	s.cfg.Store(c)
	s.params.Store(prm)
	return nil
}

// RequestSetting changes an operational setting: at once, or as a request
// awaiting a second person (disabling a point, safety gas alarm levels).
// The caller has checked the user's role (SettingRole).
func (s *Service) RequestSetting(ctx context.Context, user *historian.User, ch SettingChange) (*historian.OpRequest, error) {
	key, err := ch.key()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(ch.Reason) == "" {
		return nil, fmt.Errorf("%w: a reason is required", ErrBadSetting)
	}
	v := ch.value()
	s.mu.Lock()
	cur := s.conf()
	s.mu.Unlock()
	probe, err := cur.Clone()
	if err != nil {
		return nil, err
	}
	old, err := applyOne(probe, key, v)
	if err != nil {
		return nil, err
	}
	if string(old) == string(v) {
		return nil, fmt.Errorf("%w: %s is already %s", ErrBadSetting, key, v)
	}
	if err := probe.Check(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSetting, err)
	}
	now := s.o.Now().UTC()
	r := &historian.OpRequest{Key: key, Old: old, New: v, Reason: strings.TrimSpace(ch.Reason), RequestedBy: user.Username, RequestedAt: now, State: historian.ReqPending}
	if needsSecond(key, v) {
		if err := s.store.AddOpRequest(ctx, r); err != nil {
			return nil, err
		}
		s.AuditAction(user, "setting-request", key, fmt.Sprintf("awaiting a second person: %s → %s", old, v), r.Reason)
		s.appEvent(ctx, "settings", historian.SeverityInfo, fmt.Sprintf("%s asks to change %s from %s to %s (needs a second person): %s", user.Username, key, old, v, r.Reason), nil)
		s.countPending(ctx)
		return r, nil
	}
	r.State, r.DecidedAt = historian.ReqApplied, &now
	if err := s.store.AddOpRequest(ctx, r); err != nil {
		return nil, err
	}
	if err := s.applySetting(ctx, user, r, ""); err != nil {
		return nil, err
	}
	return r, nil
}

// applySetting stores an approved change, rebuilds the effective config,
// and pushes the PLC parameters if they changed.
func (s *Service) applySetting(ctx context.Context, by *historian.User, r *historian.OpRequest, approver string) error {
	base := s.baseConfig()
	var err error
	if probe, cerr := base.Clone(); cerr == nil {
		if bv, aerr := applyOne(probe, r.Key, r.New); aerr == nil && string(bv) == string(r.New) {
			err = s.store.DeleteOpSetting(ctx, r.Key) // back to the package's value: no override needed
		} else {
			err = s.store.SetOpSetting(ctx, historian.OpSetting{Key: r.Key, Value: r.New, SetBy: r.RequestedBy, SetAt: s.o.Now().UTC(), Reason: r.Reason})
		}
	}
	if err != nil {
		return err
	}
	ops, err := s.store.OpSettings(ctx)
	if err != nil {
		return err
	}
	c, prm, _, err := effective(base, ops)
	if err != nil {
		return err
	}
	s.mu.Lock()
	pushNeeded := prm.Checksum() != s.prm().Checksum()
	s.cfg.Store(c)
	s.params.Store(prm)
	s.revisit = revisitEstimates(c, prm)
	s.cfgState.AppChecksum = checksumHex(prm.Checksum())
	s.changed()
	push := pushNeeded && !s.pushing && !s.activating
	if push {
		s.pushing = true
	} else if pushNeeded && s.pushing {
		s.repush = true
	}
	s.mu.Unlock()
	who := r.RequestedBy
	if approver != "" {
		who += ", approved by " + approver
	}
	s.AuditAction(by, "setting-change", r.Key, fmt.Sprintf("%s → %s", r.Old, r.New), r.Reason)
	s.appEvent(ctx, "settings", historian.SeverityInfo, fmt.Sprintf("%s changed from %s to %s (%s): %s", r.Key, r.Old, r.New, who, r.Reason), nil)
	if push {
		go s.push(context.WithoutCancel(ctx), "operational setting "+r.Key)
	}
	return nil
}

func (s *Service) baseConfig() *config.Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.base
}

// DecideSetting approves or rejects a pending request. Approval needs a
// different person (the caller checked their role); the requester may
// withdraw their own request.
func (s *Service) DecideSetting(ctx context.Context, user *historian.User, id int64, approve bool, note string) error {
	r, err := s.store.OpRequest(ctx, id)
	if err != nil {
		return err
	}
	if r.State != historian.ReqPending {
		return fmt.Errorf("%w: request #%d is %s", ErrBadSetting, id, r.State)
	}
	now := s.o.Now().UTC()
	if now.Sub(r.RequestedAt) > RequestExpiry {
		s.store.DecideOpRequest(ctx, id, historian.ReqExpired, "", now, "not decided within "+RequestExpiry.String())
		return fmt.Errorf("%w: request #%d expired", ErrBadSetting, id)
	}
	switch {
	case !approve && user.Username == r.RequestedBy:
		s.store.DecideOpRequest(ctx, id, historian.ReqCancelled, user.Username, now, note)
		s.AuditAction(user, "setting-cancel", r.Key, "withdrawn", note)
		s.countPending(ctx)
		return nil
	case !approve:
		s.store.DecideOpRequest(ctx, id, historian.ReqRejected, user.Username, now, note)
		s.AuditAction(user, "setting-reject", r.Key, fmt.Sprintf("rejected %s → %s (asked by %s)", r.Old, r.New, r.RequestedBy), note)
		s.countPending(ctx)
		return nil
	case user.Username == r.RequestedBy:
		return fmt.Errorf("%w: you asked for it; someone else must approve", ErrSecondPerson)
	}
	// Re-check against the config now in force: it may have changed.
	cur, err := s.conf().Clone()
	if err != nil {
		return err
	}
	if _, err := applyOne(cur, r.Key, r.New); err != nil {
		return err
	}
	if err := cur.Check(); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSetting, err)
	}
	if err := s.store.DecideOpRequest(ctx, id, historian.ReqApplied, user.Username, now, note); err != nil {
		return err
	}
	s.AuditAction(user, "setting-approve", r.Key, fmt.Sprintf("approved %s → %s (asked by %s)", r.Old, r.New, r.RequestedBy), note)
	defer s.countPending(ctx)
	return s.applySetting(ctx, user, r, user.Username)
}

// SettingsView is the HMI's settings page.
type SettingsView struct {
	Points   []PointSetting        `json:"points"`
	Alarms   []AlarmSetting        `json:"alarms"`
	Requests []historian.OpRequest `json:"requests"`
}

// PointSetting is one point's operational settings, against the package.
type PointSetting struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Bank         string `json:"bank"`
	Enabled      bool   `json:"enabled"`
	Priority     int    `json:"priority"`
	BaseEnabled  bool   `json:"base_enabled"`
	BasePriority int    `json:"base_priority"`
}

// AlarmSetting is one adjustable or fixed alarm level.
type AlarmSetting struct {
	Profile   string      `json:"profile"`
	Metric    string      `json:"metric"`
	Level     string      `json:"level"` // warning, alarm
	Direction string      `json:"direction"`
	Value     float64     `json:"value"`
	Base      float64     `json:"base"`
	Adjust    *[2]float64 `json:"adjust,omitempty"` // nil: fixed by the package
	Safety    bool        `json:"safety"`           // changes need a second person
}

// Settings returns the operational settings against the package's values,
// and recent requests (pending ones past their time are marked expired).
func (s *Service) Settings(ctx context.Context) (*SettingsView, error) {
	s.mu.Lock()
	cur, base := s.conf(), s.base
	s.mu.Unlock()
	v := &SettingsView{Points: []PointSetting{}, Alarms: []AlarmSetting{}}
	for _, p := range cur.Site.Points {
		bp := base.Point(p.ID)
		v.Points = append(v.Points, PointSetting{ID: p.ID, Name: p.Name, Bank: p.Bank, Enabled: p.IsEnabled(), Priority: p.Priority,
			BaseEnabled: bp.IsEnabled(), BasePriority: bp.Priority})
	}
	for _, name := range slices.Sorted(mapKeys(cur.Site.AlarmProfiles)) {
		prof := cur.Site.AlarmProfiles[name]
		for _, m := range config.AlarmMetrics {
			lv, ok := prof.Levels[m]
			if !ok {
				continue
			}
			blv := base.Site.AlarmProfiles[name].Levels[m]
			for _, l := range []struct {
				name     string
				cur, bas *config.Limit
			}{{"warning", lv.Warning, blv.Warning}, {"alarm", lv.Alarm, blv.Alarm}} {
				if l.cur.Threshold() == nil {
					continue
				}
				dir := "above"
				if l.cur.Below != nil {
					dir = "below"
				}
				v.Alarms = append(v.Alarms, AlarmSetting{Profile: name, Metric: m, Level: l.name, Direction: dir,
					Value: *l.cur.Threshold(), Base: *l.bas.Threshold(), Adjust: lv.Adjust, Safety: slices.Contains(SafetyGases, m)})
			}
		}
	}
	reqs, err := s.store.OpRequests(ctx, 100)
	if err != nil {
		return nil, err
	}
	now := s.o.Now().UTC()
	for i := range reqs {
		if reqs[i].State == historian.ReqPending && now.Sub(reqs[i].RequestedAt) > RequestExpiry {
			s.store.DecideOpRequest(ctx, reqs[i].ID, historian.ReqExpired, "", now, "not decided within "+RequestExpiry.String())
			reqs[i].State = historian.ReqExpired
		}
	}
	v.Requests = reqs
	if v.Requests == nil {
		v.Requests = []historian.OpRequest{}
	}
	return v, nil
}

func mapKeys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// countPending refreshes the number of requests awaiting a second person,
// shown in the live state so an approver notices.
func (s *Service) countPending(ctx context.Context) {
	reqs, err := s.store.OpRequests(ctx, 200)
	if err != nil {
		return
	}
	n := 0
	now := s.o.Now().UTC()
	for _, r := range reqs {
		if r.State == historian.ReqPending && now.Sub(r.RequestedAt) <= RequestExpiry {
			n++
		}
	}
	s.mu.Lock()
	s.pendingSettings = n
	s.cfgState.PendingSettings = n
	s.changed()
	s.mu.Unlock()
}
