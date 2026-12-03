// Package historian stores readings, events, commands and tube samples:
// TimescaleDB in normal use, in memory for tests and DB-less bench runs.
//
// Data is never back-filled. A gap is recorded as an event, not filled in.
package historian

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/timallfrey/tbs-sim/internal/calc"
)

// Reading is one analyser's part of one completed read window.
type Reading struct {
	Time          time.Time `json:"time"`
	PointID       string    `json:"point_id"`
	PointNumber   int       `json:"point_number"`
	BankID        string    `json:"bank_id"`
	AnalyserID    string    `json:"analyser_id"`
	Slot          int       `json:"slot"`
	AnalyserOK    bool      `json:"analyser_ok"`
	Valid         bool      `json:"valid"`
	COPpm         *float32  `json:"co_ppm"`
	CO2Pct        *float32  `json:"co2_pct"`
	CH4Pct        *float32  `json:"ch4_pct"`
	O2Pct         *float32  `json:"o2_pct"`
	GasAgeS       *float32  `json:"gas_age_s"`
	ResultSeq     int32     `json:"result_seq"`
	ConfigVersion int32     `json:"config_version"`
}

// Event sources and severities.
const (
	SourcePLC = "plc" // derived from PLC tag changes; PLC clock
	SourceApp = "app" // raised by the app; app wall clock

	SeverityInfo    = "info"
	SeverityWarning = "warning"
)

// Event is something that happened.
type Event struct {
	Time     time.Time      `json:"time"`
	Source   string         `json:"source"`
	Kind     string         `json:"kind"`
	Severity string         `json:"severity"`
	BankID   string         `json:"bank_id,omitempty"`
	PointID  string         `json:"point_id,omitempty"`
	Message  string         `json:"message"`
	Data     map[string]any `json:"data,omitempty"`
}

// Command is one command sent through the handshake.
type Command struct {
	ID      int64      `json:"id"`
	SentAt  time.Time  `json:"sent_at"`
	Seq     int32      `json:"seq"`
	Code    string     `json:"code"`
	Bank    int32      `json:"bank,omitempty"`
	Point   int32      `json:"point,omitempty"`
	Device  int32      `json:"device,omitempty"`
	Arg     float32    `json:"arg,omitempty"`
	UserID  int32      `json:"user_id,omitempty"`
	Purpose string     `json:"purpose,omitempty"`
	Result  string     `json:"result,omitempty"`
	Reason  int32      `json:"reason,omitempty"`
	AckedAt *time.Time `json:"acked_at,omitempty"`
	Error   string     `json:"error,omitempty"`
}

// TubeSample is a tube's purge flow and vacuum at a moment.
type TubeSample struct {
	Time           time.Time `json:"time"`
	PointID        string    `json:"point_id"`
	PurgeFlowLpm   float32   `json:"purge_flow_lpm"`
	PurgeVacuumKPa float32   `json:"purge_vacuum_kpa"`
	TubeFault      bool      `json:"tube_fault"`
	TubeFaultCode  int16     `json:"tube_fault_code"`
	Selected       bool      `json:"selected"`
}

// Gas keys used in PointValue.Gases and the API.
const (
	GasCO  = "co_ppm"
	GasCO2 = "co2_pct"
	GasCH4 = "ch4_pct"
	GasO2  = "o2_pct"
)

// GasValue is one gas's reported value and where it came from.
type GasValue struct {
	Value          float32 `json:"value"`
	Analyser       string  `json:"analyser"`
	Source         string  `json:"source"` // low, high or single
	Degraded       bool    `json:"degraded,omitempty"`
	OverRange      bool    `json:"over_range,omitempty"` // clamped at range top: true value ≥ Value
	CrossCheckFail bool    `json:"cross_check_fail,omitempty"`
}

// PointValue is a point's reported values from one read window.
type PointValue struct {
	Time       time.Time                 `json:"time"`
	PointID    string                    `json:"point_id"`
	BankID     string                    `json:"bank_id"`
	Valid      bool                      `json:"valid"`
	Gases      map[string]GasValue       `json:"gases"` // missing key: no usable value
	CowardZone string                    `json:"coward_zone"`
	GasAgeS    *float32                  `json:"gas_age_s"`
	ResultSeq  int32                     `json:"result_seq"`
	Indicators map[string]calc.Indicator `json:"indicators,omitempty"` // fire indicators: graham, young, co_co2, o2_deficiency
}

// AlarmLogEntry is one alarm transition.
type AlarmLogEntry struct {
	Time       time.Time       `json:"time"`
	AlarmID    string          `json:"alarm_id"`
	Transition string          `json:"transition"`
	Kind       string          `json:"kind"`
	Severity   string          `json:"severity"`
	PointID    string          `json:"point_id,omitempty"`
	BankID     string          `json:"bank_id,omitempty"`
	Message    string          `json:"message"`
	User       string          `json:"user,omitempty"`
	Note       string          `json:"note,omitempty"`
	Record     json.RawMessage `json:"record"`
}

// AlarmLogQuery selects alarm transitions, newest first.
type AlarmLogQuery struct {
	AlarmID  string
	From, To time.Time
	Limit    int // default 200
}

// AppStatus is the app's liveness record.
type AppStatus struct {
	LastSeen       time.Time
	ShutdownReason string
	ShutdownAt     time.Time
}

// PointValueQuery selects point values, newest first. Zero fields don't filter.
type PointValueQuery struct {
	PointID  string
	From, To time.Time
	Limit    int // default 1000
}

// ReadingQuery selects readings, newest first. Zero fields don't filter.
type ReadingQuery struct {
	PointID  string
	From, To time.Time
	Limit    int // default 1000
}

// EventQuery selects events, newest first. Zero fields don't filter.
type EventQuery struct {
	Kind     string
	From, To time.Time
	Limit    int // default 200
}

// Store is a historian.
type Store interface {
	InsertReadings(ctx context.Context, rs []Reading) error
	InsertEvents(ctx context.Context, es []Event) error
	InsertCommand(ctx context.Context, c *Command) error // sets c.ID
	UpdateCommand(ctx context.Context, c *Command) error // result, ack, error
	InsertTubeSamples(ctx context.Context, ts []TubeSample) error
	InsertPointValues(ctx context.Context, vs []PointValue) error
	PointValues(ctx context.Context, q PointValueQuery) ([]PointValue, error)
	LatestPointValues(ctx context.Context) ([]PointValue, error) // newest per point
	Readings(ctx context.Context, q ReadingQuery) ([]Reading, error)
	Events(ctx context.Context, q EventQuery) ([]Event, error)

	InsertAlarmLog(ctx context.Context, es []AlarmLogEntry) error
	AlarmLog(ctx context.Context, q AlarmLogQuery) ([]AlarmLogEntry, error)
	SaveAlarm(ctx context.Context, id string, record json.RawMessage, at time.Time) error
	DeleteAlarm(ctx context.Context, id string) error
	LoadAlarms(ctx context.Context) ([]json.RawMessage, error)

	Users
	Packages
	Settings
	Samples

	// ClearHistory empties the history (bench only; see clear.go).
	ClearHistory(ctx context.Context) error

	TouchStatus(ctx context.Context, now time.Time) error
	SetShutdown(ctx context.Context, reason string, at time.Time) error // reason "" clears it
	LoadStatus(ctx context.Context) (AppStatus, error)
	Close()
}

func limit(n, def int) int {
	if n <= 0 {
		return def
	}
	return min(n, 10000)
}

func inRange(t, from, to time.Time) bool {
	return (from.IsZero() || !t.Before(from)) && (to.IsZero() || t.Before(to))
}

// Memory is an in-memory Store. It keeps the most recent maxRows of each kind.
type Memory struct {
	mu       sync.Mutex
	maxRows  int
	readings []Reading
	events   []Event
	commands []Command
	tubes    []TubeSample
	values   []PointValue
	alog     []AlarmLogEntry
	u        *memUsers
	current  map[string]json.RawMessage
	status   AppStatus
	pkgs     []ConfigPackage
	ops      []OpSetting
	reqs     []OpRequest
	samples  []Sample
	lab      []LabResult
}

// NewMemory returns an in-memory store.
func NewMemory() *Memory { return &Memory{maxRows: 200_000, current: map[string]json.RawMessage{}} }

func capped[T any](s []T, n int) []T {
	if len(s) > n {
		return append(s[:0:0], s[len(s)-n:]...)
	}
	return s
}

func (m *Memory) InsertReadings(_ context.Context, rs []Reading) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.readings = capped(append(m.readings, rs...), m.maxRows)
	return nil
}

func (m *Memory) InsertEvents(_ context.Context, es []Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = capped(append(m.events, es...), m.maxRows)
	return nil
}

func (m *Memory) InsertCommand(_ context.Context, c *Command) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.ID = int64(len(m.commands) + 1)
	m.commands = append(m.commands, *c)
	return nil
}

func (m *Memory) UpdateCommand(_ context.Context, c *Command) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.ID >= 1 && int(c.ID) <= len(m.commands) {
		m.commands[c.ID-1] = *c
	}
	return nil
}

// Commands returns every command recorded, oldest first.
func (m *Memory) Commands() []Command {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.commands)
}

func (m *Memory) InsertTubeSamples(_ context.Context, ts []TubeSample) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tubes = capped(append(m.tubes, ts...), m.maxRows)
	return nil
}

// TubeSamples returns every tube sample kept, oldest first.
func (m *Memory) TubeSamples() []TubeSample {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.tubes)
}

func (m *Memory) Readings(_ context.Context, q ReadingQuery) ([]Reading, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Reading
	n := limit(q.Limit, 1000)
	for i := len(m.readings) - 1; i >= 0 && len(out) < n; i-- {
		r := m.readings[i]
		if (q.PointID == "" || r.PointID == q.PointID) && inRange(r.Time, q.From, q.To) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *Memory) Events(_ context.Context, q EventQuery) ([]Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Event
	n := limit(q.Limit, 200)
	for i := len(m.events) - 1; i >= 0 && len(out) < n; i-- {
		e := m.events[i]
		if (q.Kind == "" || e.Kind == q.Kind) && inRange(e.Time, q.From, q.To) {
			out = append(out, e)
		}
	}
	return out, nil
}

func (m *Memory) InsertPointValues(_ context.Context, vs []PointValue) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.values = capped(append(m.values, vs...), m.maxRows)
	return nil
}

func (m *Memory) PointValues(_ context.Context, q PointValueQuery) ([]PointValue, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []PointValue
	n := limit(q.Limit, 1000)
	for i := len(m.values) - 1; i >= 0 && len(out) < n; i-- {
		v := m.values[i]
		if (q.PointID == "" || v.PointID == q.PointID) && inRange(v.Time, q.From, q.To) {
			out = append(out, v)
		}
	}
	return out, nil
}

func (m *Memory) LatestPointValues(_ context.Context) ([]PointValue, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	latest := map[string]PointValue{}
	for _, v := range m.values {
		if cur, ok := latest[v.PointID]; !ok || v.Time.After(cur.Time) {
			latest[v.PointID] = v
		}
	}
	out := make([]PointValue, 0, len(latest))
	for _, v := range latest {
		out = append(out, v)
	}
	return out, nil
}

func (m *Memory) InsertAlarmLog(_ context.Context, es []AlarmLogEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.alog = capped(append(m.alog, es...), m.maxRows)
	return nil
}

func (m *Memory) AlarmLog(_ context.Context, q AlarmLogQuery) ([]AlarmLogEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []AlarmLogEntry
	n := limit(q.Limit, 200)
	for i := len(m.alog) - 1; i >= 0 && len(out) < n; i-- {
		e := m.alog[i]
		if (q.AlarmID == "" || e.AlarmID == q.AlarmID) && inRange(e.Time, q.From, q.To) {
			out = append(out, e)
		}
	}
	return out, nil
}

func (m *Memory) SaveAlarm(_ context.Context, id string, rec json.RawMessage, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.current[id] = rec
	return nil
}

func (m *Memory) DeleteAlarm(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.current, id)
	return nil
}

func (m *Memory) LoadAlarms(context.Context) ([]json.RawMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []json.RawMessage
	for _, r := range m.current {
		out = append(out, r)
	}
	return out, nil
}

func (m *Memory) TouchStatus(_ context.Context, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.status.LastSeen = now
	return nil
}

func (m *Memory) SetShutdown(_ context.Context, reason string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.status.ShutdownReason, m.status.ShutdownAt = reason, at
	if reason == "" {
		m.status.ShutdownAt = time.Time{}
	}
	return nil
}

func (m *Memory) LoadStatus(context.Context) (AppStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status, nil
}

func (m *Memory) Close() {}
