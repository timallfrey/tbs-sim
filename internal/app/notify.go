package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/timallfrey/tbs-sim/internal/alarms"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/notify"
)

// Alarm notifications (PLAN.md §19, layer 2). The rosters are an
// operational setting (Site Admin), stored with the others; the engine
// runs on the app's clock, sending while an alarm stays loud.

const rostersKey = "notify/rosters"

func (s *Service) loadRosters(ctx context.Context) {
	if s.o.Notify == nil {
		return
	}
	ops, err := s.store.OpSettings(ctx)
	if err != nil {
		return
	}
	for _, op := range ops {
		if op.Key != rostersKey {
			continue
		}
		var rs []notify.Roster
		if err := json.Unmarshal(op.Value, &rs); err != nil || notify.Validate(rs) != nil {
			s.log.Warn("stored notification rosters are invalid; none in force", "err", err)
			return
		}
		s.o.Notify.SetRosters(rs)
	}
}

// Rosters returns the notification rosters in force.
func (s *Service) Rosters() []notify.Roster {
	if s.o.Notify == nil {
		return nil
	}
	return s.o.Notify.Rosters()
}

// SetRosters replaces the notification rosters (Site Admin; audited).
func (s *Service) SetRosters(ctx context.Context, user *historian.User, rs []notify.Roster, reason string) error {
	if s.o.Notify == nil {
		return fmt.Errorf("%w: notifications are off on this server", ErrBadSetting)
	}
	if strings.TrimSpace(reason) == "" {
		return fmt.Errorf("%w: a reason is required", ErrBadSetting)
	}
	if err := notify.Validate(rs); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSetting, err)
	}
	b, _ := json.Marshal(rs)
	old, _ := json.Marshal(s.o.Notify.Rosters())
	if err := s.store.SetOpSetting(ctx, historian.OpSetting{Key: rostersKey, Value: b, SetBy: user.Username, SetAt: s.o.Now().UTC(), Reason: reason}); err != nil {
		return err
	}
	s.o.Notify.SetRosters(rs)
	s.AuditAction(user, "notify-rosters", rostersKey, fmt.Sprintf("%d roster(s) → %d", countRosters(old), len(rs)), reason)
	s.appEvent(ctx, "settings", historian.SeverityInfo, fmt.Sprintf("notification rosters changed by %s: %s", user.Username, reason), nil)
	return nil
}

func countRosters(b []byte) int {
	var rs []notify.Roster
	json.Unmarshal(b, &rs)
	return len(rs)
}

// TestRoster sends a test message to every contact on a roster.
func (s *Service) TestRoster(user *historian.User, roster string) error {
	if s.o.Notify == nil {
		return fmt.Errorf("%w: notifications are off on this server", ErrBadSetting)
	}
	if err := s.o.Notify.Test(roster, s.o.Now().UTC()); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSetting, err)
	}
	s.AuditAction(user, "notify-test", roster, "sent", "")
	return nil
}

// evaluateNotify hands the loud alarms to the engine (every second).
func (s *Service) evaluateNotify() {
	if s.o.Notify == nil {
		return
	}
	s.mu.Lock()
	now := s.clock()
	var as []notify.Alarm
	for _, a := range s.alarms.List() {
		as = append(as, notify.Alarm{ID: a.ID, Severity: string(a.Severity), Message: a.Message, RaisedAt: a.RaisedAt,
			Quiet: !a.Active || a.Acked || a.Suppressed != "" || a.Shelved(now)})
	}
	s.mu.Unlock()
	s.o.Notify.Evaluate(now, as)
}

// Notified records a delivery outcome as an event; failures become alarms
// through conditions().
func (s *Service) Notified(r notify.Result) {
	m := r.Message
	what := fmt.Sprintf("%s to %s (%s %s), roster %s tier %d", map[bool]string{true: "test notification", false: "notification"}[m.Test],
		m.Contact.Name, m.Contact.Channel, m.Contact.Address, m.Roster, m.Tier)
	if r.Err != nil {
		s.appEvent(context.Background(), "notify", historian.SeverityWarning, fmt.Sprintf("%s failed after %d tries: %v", what, r.Tries, r.Err), map[string]any{"alarm": m.AlarmID})
	} else {
		s.appEvent(context.Background(), "notify", historian.SeverityInfo, what+" sent: "+m.Text, map[string]any{"alarm": m.AlarmID})
	}
	s.mu.Lock()
	s.changed()
	s.mu.Unlock()
}

// notifyConditions are the failed-delivery alarms (a failed notification is
// an alarm in its own right).
func (s *Service) notifyConditions() []alarms.Record {
	if s.o.Notify == nil {
		return nil
	}
	var out []alarms.Record
	for key, msg := range s.o.Notify.Failing() {
		out = append(out, alarms.Record{ID: "sys:notify:" + key, Kind: alarms.KindNotify, Severity: alarms.Alarm, Message: "Notification failed: " + msg})
	}
	return out
}

// RespondInfo says what a respond link is for (for its page).
func (s *Service) RespondInfo(tok string) (alarm string, contact string, ok bool) {
	if s.o.Notify == nil {
		return "", "", false
	}
	r, ok := s.o.Notify.Peek(tok, s.o.Now().UTC())
	if !ok {
		return "", "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	msg := r.AlarmID
	for _, a := range s.alarms.List() {
		if a.ID == r.AlarmID {
			msg = a.Message
		}
	}
	return msg, r.Contact.Name, true
}

// Respond is a remote "acknowledged, responding" from a notification link:
// it acknowledges the alarm, recorded against the contact. Clearing and
// shelving stay at the HMI (PLAN.md §19).
func (s *Service) Respond(tok string) error {
	if s.o.Notify == nil {
		return fmt.Errorf("%w: notifications are off", ErrBadSetting)
	}
	r, ok := s.o.Notify.Respond(tok, s.o.Now().UTC())
	if !ok {
		return fmt.Errorf("%w: this link has expired or was already used", ErrBadSetting)
	}
	who := "remote: " + r.Contact.Name
	err := s.AlarmAction(r.AlarmID, "ack", who, 0, "responding (via "+r.Contact.Channel+")")
	s.AuditAction(&historian.User{Username: who}, "alarm-respond", r.AlarmID, map[bool]string{true: "acknowledged, responding", false: "refused"}[err == nil], r.Contact.Channel)
	return err
}
