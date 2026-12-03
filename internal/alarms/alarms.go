// Package alarms is the app's alarm engine (PLAN.md §9 "Alarms"):
// levels per gas and fire indicator, explosibility zone and trajectory
// alarms per point, and condition alarms for system, bank and tube states.
//
// Lifecycle (ISA-18.2 style): an alarm is raised active and unacknowledged.
// Acknowledging it, or it clearing, moves it on; once it is both cleared and
// acknowledged it returns to normal and is removed. Escalation to a higher
// severity needs a fresh acknowledgement. Operators may shelve an alarm for
// a limited time. The app suppresses knock-on alarms while a first-class
// state explains them (room trip, pump inhibit, restart, comms loss).
//
// The engine is deterministic: callers pass the time, and every change
// comes back as a Transition to record and publish.
package alarms

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/timallfrey/tbs-sim/internal/calc"
	"github.com/timallfrey/tbs-sim/internal/config"
)

// Severity of an alarm.
type Severity string

const (
	Warning Severity = "warning"
	Alarm   Severity = "alarm"
	// Critical is the PLC's last-resort limits (PLAN.md §19): the highest
	// priority, and never shelvable.
	Critical Severity = "critical"
)

// Rank orders severities: critical 3, alarm 2, warning 1.
func Rank(s Severity) int { return rank(s) }

func rank(s Severity) int {
	switch s {
	case Critical:
		return 3
	case Alarm:
		return 2
	case Warning:
		return 1
	}
	return 0
}

// Alarm kinds.
const (
	KindLevel       = "level"
	KindCoward      = "coward"
	KindTrajectory  = "trajectory"
	KindStale       = "stale"
	KindTube        = "tube"
	KindBankFault   = "bank-fault"
	KindComms       = "comms"
	KindRoomTrip    = "room-trip"
	KindPumpInhibit = "pump-inhibit"
	KindRoomAlarm   = "room-alarm"
	KindRoomFan     = "room-fan"
	KindUPS         = "ups"
	KindUPSBypass   = "ups-bypass"
	KindConfig      = "config"
	KindHeartbeat   = "app-heartbeat"
	KindHistorian   = "historian"
	KindDevice      = "device"
	KindInstrument  = "instrument"
	KindInhibit     = "inhibit"
	KindNotify      = "notify" // a notification couldn't be delivered
	KindLastResort  = "last-resort"
)

// MaxShelve is the longest an alarm may be shelved.
const MaxShelve = 12 * time.Hour

// Record is one alarm's current state.
type Record struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Severity  Severity `json:"severity"`
	Point     string   `json:"point,omitempty"`
	Bank      string   `json:"bank,omitempty"`
	Metric    string   `json:"metric,omitempty"`
	Message   string   `json:"message"`
	Value     *float64 `json:"value,omitempty"`
	Limit     *float64 `json:"limit,omitempty"`
	Condition bool     `json:"condition"` // set by SyncConditions rather than point evaluation
	// Note goes on the raise transition (e.g. "recorded from the PLC's
	// state after the server restarted").
	Note string `json:"note,omitempty"`

	Active       bool       `json:"active"`
	Acked        bool       `json:"acked"`
	Suppressed   string     `json:"suppressed,omitempty"` // why; "" = not suppressed
	ShelvedUntil *time.Time `json:"shelved_until,omitempty"`
	ShelvedBy    string     `json:"shelved_by,omitempty"`
	ShelveReason string     `json:"shelve_reason,omitempty"`

	RaisedAt  time.Time  `json:"raised_at"`
	ClearedAt *time.Time `json:"cleared_at,omitempty"`
	AckedAt   *time.Time `json:"acked_at,omitempty"`
	AckedBy   string     `json:"acked_by,omitempty"`
}

// Shelved reports whether the alarm is shelved at now.
func (r *Record) Shelved(now time.Time) bool {
	return r.ShelvedUntil != nil && now.Before(*r.ShelvedUntil)
}

// Transition kinds.
const (
	TRaise      = "raise"
	TEscalate   = "escalate"
	TDeescalate = "deescalate"
	TClear      = "clear"
	TAck        = "ack"
	TShelve     = "shelve"
	TUnshelve   = "unshelve"
	TSuppress   = "suppress"
	TUnsuppress = "unsuppress"
	TNormal     = "normal" // cleared and acknowledged: removed
	TUpdate     = "update" // message/value changed, state unchanged: republish, don't log
)

// Transition is one change to one alarm.
type Transition struct {
	Time  time.Time `json:"time"`
	Kind  string    `json:"transition"`
	User  string    `json:"user,omitempty"`
	Note  string    `json:"note,omitempty"`
	Alarm Record    `json:"alarm"` // state after the change
}

// Engine holds every alarm that isn't back to normal.
type Engine struct {
	mu     sync.Mutex
	alarms map[string]*Record
}

// New returns an empty engine.
func New() *Engine { return &Engine{alarms: map[string]*Record{}} }

// Clear forgets every alarm without transitions (bench: the history they
// belong to has been wiped).
func (e *Engine) Clear() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.alarms = map[string]*Record{}
}

// Restore loads persisted alarms (e.g. after a restart).
func (e *Engine) Restore(rs []Record) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range rs {
		r := r
		e.alarms[r.ID] = &r
	}
}

// List returns the alarms: unacknowledged first, then by severity, newest first.
func (e *Engine) List() []Record {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Record, 0, len(e.alarms))
	for _, a := range e.alarms {
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Acked != b.Acked {
			return !a.Acked
		}
		if rank(a.Severity) != rank(b.Severity) {
			return rank(a.Severity) > rank(b.Severity)
		}
		if !a.RaisedAt.Equal(b.RaisedAt) {
			return a.RaisedAt.After(b.RaisedAt)
		}
		return a.ID < b.ID
	})
	return out
}

// Get returns one alarm.
func (e *Engine) Get(id string) (Record, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	a, ok := e.alarms[id]
	if !ok {
		return Record{}, false
	}
	return *a, true
}

func (e *Engine) tr(now time.Time, kind string, a *Record, user, note string) Transition {
	return Transition{Time: now, Kind: kind, User: user, Note: note, Alarm: *a}
}

// removable: cleared and nothing left to do (acknowledged, or never
// annunciated because suppressed), and not holding a shelve.
func (e *Engine) maybeRemove(now time.Time, a *Record, out []Transition) []Transition {
	if !a.Active && (a.Acked || a.Suppressed != "") && !a.Shelved(now) {
		delete(e.alarms, a.ID)
		out = append(out, e.tr(now, TNormal, a, "", ""))
	}
	return out
}

// set raises/updates (active) or clears (inactive) the alarm spec.ID.
func (e *Engine) set(now time.Time, spec Record, active bool) []Transition {
	var out []Transition
	a := e.alarms[spec.ID]
	if !active {
		if a != nil && a.Active {
			a.Active = false
			t := now
			a.ClearedAt = &t
			out = append(out, e.tr(now, TClear, a, "", ""))
			out = e.maybeRemove(now, a, out)
		}
		return out
	}
	if a == nil || !a.Active {
		// A spec may carry when the condition really began (the PLC's own
		// trip time, seen only after the app reconnects): raise it then.
		at := now
		if !spec.RaisedAt.IsZero() && spec.RaisedAt.Before(now) {
			at = spec.RaisedAt
		}
		n := spec
		n.Active, n.Acked, n.RaisedAt, n.ClearedAt, n.AckedAt, n.AckedBy = true, false, at, nil, nil, ""
		if a != nil { // re-raised while still awaiting ack or shelved: keep the shelve
			n.ShelvedUntil, n.ShelvedBy, n.ShelveReason = a.ShelvedUntil, a.ShelvedBy, a.ShelveReason
		}
		e.alarms[spec.ID] = &n
		return append(out, e.tr(at, TRaise, &n, "", spec.Note))
	}
	prev := a.Severity
	changed := a.Message != spec.Message
	a.Message, a.Value, a.Limit, a.Severity = spec.Message, spec.Value, spec.Limit, spec.Severity
	switch {
	case rank(spec.Severity) == rank(prev) && changed:
		out = append(out, e.tr(now, TUpdate, a, "", ""))
	case rank(spec.Severity) > rank(prev):
		a.Acked, a.AckedAt, a.AckedBy = false, nil, ""
		out = append(out, e.tr(now, TEscalate, a, "", fmt.Sprintf("%s → %s", prev, spec.Severity)))
	case rank(spec.Severity) < rank(prev):
		out = append(out, e.tr(now, TDeescalate, a, "", fmt.Sprintf("%s → %s", prev, spec.Severity)))
	}
	return out
}

// Errors from operator actions.
var (
	ErrUnknown      = errors.New("no such alarm")
	ErrAlreadyAcked = errors.New("already acknowledged")
	ErrShelveTime   = fmt.Errorf("shelve time must be between 1 minute and %v", MaxShelve)
	ErrNotShelved   = errors.New("not shelved")
	ErrNoShelve     = errors.New("last-resort alarms can't be shelved")
)

// Ack acknowledges an alarm.
func (e *Engine) Ack(now time.Time, id, user string) ([]Transition, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	a, ok := e.alarms[id]
	if !ok {
		return nil, ErrUnknown
	}
	if a.Acked {
		return nil, ErrAlreadyAcked
	}
	t := now
	a.Acked, a.AckedAt, a.AckedBy = true, &t, user
	out := []Transition{e.tr(now, TAck, a, user, "")}
	return e.maybeRemove(now, a, out), nil
}

// Shelve hides an alarm from annunciation for d (it is still recorded).
func (e *Engine) Shelve(now time.Time, id, user string, d time.Duration, reason string) ([]Transition, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	a, ok := e.alarms[id]
	if !ok {
		return nil, ErrUnknown
	}
	if a.Severity == Critical {
		return nil, ErrNoShelve
	}
	if d < time.Minute || d > MaxShelve {
		return nil, ErrShelveTime
	}
	until := now.Add(d)
	a.ShelvedUntil, a.ShelvedBy, a.ShelveReason = &until, user, reason
	return []Transition{e.tr(now, TShelve, a, user, reason)}, nil
}

// Unshelve returns a shelved alarm to annunciation.
func (e *Engine) Unshelve(now time.Time, id, user string) ([]Transition, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	a, ok := e.alarms[id]
	if !ok {
		return nil, ErrUnknown
	}
	if !a.Shelved(now) {
		return nil, ErrNotShelved
	}
	return e.unshelve(now, a, user, ""), nil
}

func (e *Engine) unshelve(now time.Time, a *Record, user, note string) []Transition {
	a.ShelvedUntil, a.ShelvedBy, a.ShelveReason = nil, "", ""
	out := []Transition{e.tr(now, TUnshelve, a, user, note)}
	return e.maybeRemove(now, a, out)
}

// Tick expires shelves.
func (e *Engine) Tick(now time.Time) []Transition {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []Transition
	for _, a := range e.sorted() {
		if a.ShelvedUntil != nil && !now.Before(*a.ShelvedUntil) {
			out = append(out, e.unshelve(now, a, "", "shelve expired")...)
		}
	}
	return out
}

// sorted returns alarms in ID order, so transitions are deterministic.
func (e *Engine) sorted() []*Record {
	ids := make([]string, 0, len(e.alarms))
	for id := range e.alarms {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := make([]*Record, len(ids))
	for i, id := range ids {
		out[i] = e.alarms[id]
	}
	return out
}

// SyncConditions makes the condition alarms of the given kinds match conds:
// each listed condition is active, every other condition alarm of those
// kinds clears. Kinds not listed are left alone (e.g. frozen during comms
// loss). suppress, if set, decides suppression for newly raised alarms, so
// a knock-on alarm is never annunciated, even briefly.
func (e *Engine) SyncConditions(now time.Time, kinds []string, conds []Record, suppress func(Record) string) []Transition {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []Transition
	want := map[string]bool{}
	for _, c := range conds {
		c.Condition = true
		if a := e.alarms[c.ID]; a != nil && a.Active {
			c.Suppressed = a.Suppressed // Suppress handles changes to live alarms
		} else if suppress != nil {
			c.Suppressed = suppress(c)
		}
		want[c.ID] = true
		out = append(out, e.set(now, c, true)...)
	}
	for _, a := range e.sorted() {
		if a.Condition && a.Active && !want[a.ID] && slices.Contains(kinds, a.Kind) {
			out = append(out, e.set(now, *a, false)...)
		}
	}
	return out
}

// Backfill records an alarm that happened while nobody was watching (the
// app was down): raised at raisedAt and, if clearedAt is set, cleared then.
// A cleared one stays until acknowledged, so it is seen. Nothing happens if
// the alarm is already raised.
func (e *Engine) Backfill(spec Record, raisedAt time.Time, clearedAt *time.Time) []Transition {
	e.mu.Lock()
	defer e.mu.Unlock()
	if a := e.alarms[spec.ID]; a != nil && a.Active {
		return nil
	}
	spec.RaisedAt = raisedAt
	out := e.set(raisedAt.Add(time.Nanosecond), spec, true)
	if clearedAt != nil {
		out = append(out, e.set(*clearedAt, spec, false)...)
	}
	return out
}

// Suppress applies a suppression policy: reason returns why an alarm is
// suppressed now, or "".
func (e *Engine) Suppress(now time.Time, reason func(Record) string) []Transition {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []Transition
	for _, a := range e.sorted() {
		r := reason(*a)
		switch {
		case r == a.Suppressed:
		case r == "":
			a.Suppressed = ""
			out = append(out, e.tr(now, TUnsuppress, a, "", ""))
		default:
			note := r
			a.Suppressed = r
			out = append(out, e.tr(now, TSuppress, a, "", note))
			out = e.maybeRemove(now, a, out)
		}
	}
	return out
}

// PointInput is one reading's worth of values for a point.
type PointInput struct {
	Point, Bank string
	Valid       bool
	Values      map[string]float64 // alarm metric → value; absent = no value
	OverRange   map[string]bool    // value is a lower bound (analyser at range top)
	Zone        calc.CowardZone
	Trajectory  *calc.TrajectoryResult // nil = not evaluated
}

// MetricLabel and MetricUnit describe alarm metrics for messages.
var (
	MetricLabel = map[string]string{"co_ppm": "CO", "co2_pct": "CO2", "ch4_pct": "CH4", "o2_pct": "O2",
		"graham": "Graham's ratio", "young": "Young's ratio", "co_co2": "CO/CO2 ratio"}
	MetricUnit = map[string]string{"co_ppm": " ppm", "co2_pct": " %", "ch4_pct": " %", "o2_pct": " %"}
)

// PointID returns the alarm ID for a point and alarm name.
func PointID(point, name string) string { return "point:" + point + ":" + name }

func tripped(l *config.Limit, v float64, sticky bool) bool {
	switch {
	case l == nil:
		return false
	case l.Above != nil:
		return v >= *l.Above || sticky && v > *l.Above-l.Deadband
	default:
		return v <= *l.Below || sticky && v < *l.Below+l.Deadband
	}
}

// EvaluatePoint updates a point's gas, ratio, zone and trajectory alarms
// from one reading. An invalid reading, or a missing value, leaves the
// corresponding alarms as they were.
func (e *Engine) EvaluatePoint(now time.Time, in PointInput, prof *config.AlarmProfile) []Transition {
	e.mu.Lock()
	defer e.mu.Unlock()
	if prof == nil || !in.Valid {
		return nil
	}
	var out []Transition
	cur := func(id string) Severity {
		if a := e.alarms[id]; a != nil && a.Active {
			return a.Severity
		}
		return ""
	}

	for _, m := range config.AlarmMetrics {
		lv, ok := prof.Levels[m]
		v, has := in.Values[m]
		if !ok || !has {
			continue
		}
		id := PointID(in.Point, m)
		c := cur(id)
		var sev Severity
		var lim *config.Limit
		switch {
		case tripped(lv.Alarm, v, c == Alarm):
			sev, lim = Alarm, lv.Alarm
		case tripped(lv.Warning, v, c != ""):
			sev, lim = Warning, lv.Warning
		}
		if sev == "" {
			out = append(out, e.set(now, Record{ID: id}, false)...)
			continue
		}
		limit, op := 0.0, "≤"
		if lim.Above != nil {
			limit, op = *lim.Above, "≥"
		} else {
			limit = *lim.Below
		}
		val := v
		ge := ""
		if in.OverRange[m] {
			ge = "≥"
		}
		msg := fmt.Sprintf("%s %s %s%s%s %s %s%s", in.Point, MetricLabel[m], ge, fmtV(v), MetricUnit[m], op, fmtV(limit), MetricUnit[m])
		out = append(out, e.set(now, Record{
			ID: id, Kind: KindLevel, Severity: sev, Point: in.Point, Bank: in.Bank, Metric: m,
			Message: msg, Value: &val, Limit: &limit,
		}, true)...)
	}

	if prof.Coward != nil && in.Zone != calc.ZoneUnknown && in.Zone != "" {
		id := PointID(in.Point, "coward")
		var sev Severity
		switch {
		case slices.Contains(prof.Coward.Alarm, string(in.Zone)):
			sev = Alarm
		case slices.Contains(prof.Coward.Warning, string(in.Zone)):
			sev = Warning
		}
		out = append(out, e.set(now, Record{
			ID: id, Kind: KindCoward, Severity: sev, Point: in.Point, Bank: in.Bank,
			Message: fmt.Sprintf("%s explosibility: %s", in.Point, in.Zone),
		}, sev != "")...)
	}

	if prof.Trajectory != nil && in.Trajectory != nil && in.Trajectory.Valid {
		id := PointID(in.Point, "trajectory")
		t := in.Trajectory
		out = append(out, e.set(now, Record{
			ID: id, Kind: KindTrajectory, Severity: Warning, Point: in.Point, Bank: in.Bank,
			Message: fmt.Sprintf("%s trending toward explosive: projected to enter in about %s (CH4 %+.2f %%/h, O2 %+.2f %%/h)",
				in.Point, fmtDur(t.ETA), t.CH4PerHour, t.O2PerHour),
		}, t.EntersExplosive)...)
	}
	return out
}

func fmtV(v float64) string {
	switch {
	case v >= 100 || v <= -100:
		return fmt.Sprintf("%.0f", v)
	case v >= 10 || v <= -10:
		return fmt.Sprintf("%.1f", v)
	}
	return fmt.Sprintf("%.2f", v)
}

func fmtDur(d time.Duration) string {
	if d < time.Hour {
		return fmt.Sprintf("%d min", int(d.Minutes()+0.5))
	}
	return fmt.Sprintf("%.1f h", d.Hours())
}
