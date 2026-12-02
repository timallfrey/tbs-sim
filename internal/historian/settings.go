package historian

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// OpSetting is one operational setting in force (PLAN.md §15.1).
type OpSetting struct {
	Key    string          `json:"key"`
	Value  json.RawMessage `json:"value"`
	SetBy  string          `json:"set_by"`
	SetAt  time.Time       `json:"set_at"`
	Reason string          `json:"reason"`
}

// Operational setting request states.
const (
	ReqPending   = "pending"   // waiting for a second person
	ReqApplied   = "applied"   // in force
	ReqRejected  = "rejected"  // the approver said no
	ReqCancelled = "cancelled" // the requester withdrew it
	ReqExpired   = "expired"   // nobody decided in time
)

// OpRequest is a change to an operational setting and what became of it.
type OpRequest struct {
	ID          int64           `json:"id"`
	Key         string          `json:"key"`
	Old         json.RawMessage `json:"old"`
	New         json.RawMessage `json:"new"`
	Reason      string          `json:"reason"`
	RequestedBy string          `json:"requested_by"`
	RequestedAt time.Time       `json:"requested_at"`
	State       string          `json:"state"`
	DecidedBy   string          `json:"decided_by,omitempty"`
	DecidedAt   *time.Time      `json:"decided_at,omitempty"`
	Note        string          `json:"note,omitempty"`
}

// Settings stores operational settings and their requests.
type Settings interface {
	OpSettings(ctx context.Context) ([]OpSetting, error)
	SetOpSetting(ctx context.Context, s OpSetting) error // insert or replace
	DeleteOpSetting(ctx context.Context, key string) error
	AddOpRequest(ctx context.Context, r *OpRequest) error           // sets r.ID
	OpRequests(ctx context.Context, limit int) ([]OpRequest, error) // newest first
	OpRequest(ctx context.Context, id int64) (*OpRequest, error)
	DecideOpRequest(ctx context.Context, id int64, state, by string, at time.Time, note string) error
}

// Memory implementation.

func (m *Memory) OpSettings(context.Context) ([]OpSetting, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.ops), nil
}

func (m *Memory) SetOpSetting(_ context.Context, s OpSetting) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ops = slices.DeleteFunc(m.ops, func(x OpSetting) bool { return x.Key == s.Key })
	m.ops = append(m.ops, s)
	return nil
}

func (m *Memory) DeleteOpSetting(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ops = slices.DeleteFunc(m.ops, func(x OpSetting) bool { return x.Key == key })
	return nil
}

func (m *Memory) AddOpRequest(_ context.Context, r *OpRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r.ID = int64(len(m.reqs) + 1)
	m.reqs = append(m.reqs, *r)
	return nil
}

func (m *Memory) OpRequests(_ context.Context, n int) ([]OpRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []OpRequest
	for i := len(m.reqs) - 1; i >= 0 && len(out) < limit(n, 200); i-- {
		out = append(out, m.reqs[i])
	}
	return out, nil
}

func (m *Memory) OpRequest(_ context.Context, id int64) (*OpRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.reqs, func(r OpRequest) bool { return r.ID == id })
	if i < 0 {
		return nil, ErrNotFound
	}
	r := m.reqs[i]
	return &r, nil
}

func (m *Memory) DecideOpRequest(_ context.Context, id int64, state, by string, at time.Time, note string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.reqs, func(r OpRequest) bool { return r.ID == id })
	if i < 0 {
		return ErrNotFound
	}
	r := &m.reqs[i]
	r.State, r.DecidedBy, r.DecidedAt, r.Note = state, by, &at, note
	return nil
}

// Postgres implementation.

func (p *Postgres) OpSettings(ctx context.Context) ([]OpSetting, error) {
	rows, err := p.pool.Query(ctx, `SELECT key, value, set_by, set_at, reason FROM op_settings ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OpSetting
	for rows.Next() {
		var s OpSetting
		if err := rows.Scan(&s.Key, &s.Value, &s.SetBy, &s.SetAt, &s.Reason); err != nil {
			return nil, err
		}
		s.SetAt = s.SetAt.UTC()
		out = append(out, s)
	}
	return out, rows.Err()
}

func (p *Postgres) SetOpSetting(ctx context.Context, s OpSetting) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO op_settings (key, value, set_by, set_at, reason) VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (key) DO UPDATE SET value = $2, set_by = $3, set_at = $4, reason = $5`, s.Key, s.Value, s.SetBy, s.SetAt, s.Reason)
	return err
}

func (p *Postgres) DeleteOpSetting(ctx context.Context, key string) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM op_settings WHERE key = $1`, key)
	return err
}

func (p *Postgres) AddOpRequest(ctx context.Context, r *OpRequest) error {
	return p.pool.QueryRow(ctx, `INSERT INTO op_requests (key, old_value, new_value, reason, requested_by, requested_at, state)
		VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`, r.Key, r.Old, r.New, r.Reason, r.RequestedBy, r.RequestedAt, r.State).Scan(&r.ID)
}

const reqCols = `id, key, old_value, new_value, reason, requested_by, requested_at, state, decided_by, decided_at, note`

func scanReq(row pgx.Row) (*OpRequest, error) {
	var r OpRequest
	if err := row.Scan(&r.ID, &r.Key, &r.Old, &r.New, &r.Reason, &r.RequestedBy, &r.RequestedAt, &r.State, &r.DecidedBy, &r.DecidedAt, &r.Note); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	r.RequestedAt = r.RequestedAt.UTC()
	if r.DecidedAt != nil {
		*r.DecidedAt = r.DecidedAt.UTC()
	}
	return &r, nil
}

func (p *Postgres) OpRequests(ctx context.Context, n int) ([]OpRequest, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+reqCols+` FROM op_requests ORDER BY requested_at DESC, id DESC LIMIT $1`, limit(n, 200))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OpRequest
	for rows.Next() {
		r, err := scanReq(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

func (p *Postgres) OpRequest(ctx context.Context, id int64) (*OpRequest, error) {
	return scanReq(p.pool.QueryRow(ctx, `SELECT `+reqCols+` FROM op_requests WHERE id = $1`, id))
}

func (p *Postgres) DecideOpRequest(ctx context.Context, id int64, state, by string, at time.Time, note string) error {
	tag, err := p.pool.Exec(ctx, `UPDATE op_requests SET state = $2, decided_by = $3, decided_at = $4, note = $5 WHERE id = $1`, id, state, by, at, note)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
