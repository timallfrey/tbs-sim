package historian

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// HistoryTables are what ClearHistory empties: the record of what the plant
// did (readings, values, events, alarms, commands, calibrations, samples).
// Users, sessions, stations, config packages, operational settings and the
// audit log are kept. Bench use only (PLAN.md §20): a real site never
// deletes its history.
var HistoryTables = []string{
	"readings", "point_values", "tube_samples", "events", "alarm_log", "alarms_current",
	"commands", "calibrations", "lab_results", "samples",
}

// ClearHistory empties the history tables (bench: before a new sim run).
func (p *Postgres) ClearHistory(ctx context.Context) error {
	if _, err := p.pool.Exec(ctx, "TRUNCATE "+strings.Join(HistoryTables, ", ")); err != nil {
		return fmt.Errorf("clear history: %w", err)
	}
	return nil
}

// ClearHistory empties the in-memory history.
func (m *Memory) ClearHistory(_ context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.readings, m.events, m.commands, m.tubes, m.values, m.alog = nil, nil, nil, nil, nil, nil
	m.current = map[string]json.RawMessage{}
	m.samples, m.lab = nil, nil
	m.usersInit()
	m.u.cals = nil
	return nil
}
