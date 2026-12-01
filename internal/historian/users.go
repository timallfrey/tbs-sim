package historian

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"
)

// User is an app user. Roles: view, operate, configure, admin.
type User struct {
	ID           int32    `json:"id"`
	Username     string   `json:"username"`
	DisplayName  string   `json:"display_name"`
	PasswordHash string   `json:"-"`
	Roles        []string `json:"roles"`
	Disabled     bool     `json:"disabled"`
}

// AuditEntry is one audited action.
type AuditEntry struct {
	ID        int64          `json:"id"`
	Time      time.Time      `json:"time"`
	UserID    int32          `json:"user_id,omitempty"`
	Username  string         `json:"username"`
	Action    string         `json:"action"`
	Target    string         `json:"target,omitempty"`
	FromState string         `json:"from_state,omitempty"`
	ToState   string         `json:"to_state,omitempty"`
	Result    string         `json:"result"`
	Reason    string         `json:"reason,omitempty"`
	Detail    map[string]any `json:"detail,omitempty"`
}

// Calibration is one manual calibration check.
type Calibration struct {
	ID       int64                         `json:"id"`
	Time     time.Time                     `json:"time"`
	BankID   string                        `json:"bank_id"`
	Gas      string                        `json:"gas"`
	Expected map[string]float64            `json:"expected"`
	Measured map[string]map[string]float64 `json:"measured"` // analyser ID → gas key → value
	Result   string                        `json:"result"`
	UserName string                        `json:"user_name"`
	Note     string                        `json:"note,omitempty"`
}

// ErrNotFound is returned for a missing user or session.
var ErrNotFound = errors.New("not found")

// Users stores users, sessions, audit and calibration records.
type Users interface {
	CreateUser(ctx context.Context, u *User) error // sets u.ID
	UserByName(ctx context.Context, username string) (*User, error)
	UserByID(ctx context.Context, id int32) (*User, error)
	CountUsers(ctx context.Context) (int, error)
	// SetPassword replaces a user's password hash and ends their sessions.
	SetPassword(ctx context.Context, userID int32, hash string) error
	CreateSession(ctx context.Context, tokenHash string, userID int32, expires time.Time) error
	SessionUser(ctx context.Context, tokenHash string, now time.Time) (*User, error)
	DeleteSession(ctx context.Context, tokenHash string) error
	InsertAudit(ctx context.Context, e *AuditEntry) error
	Audit(ctx context.Context, limit int) ([]AuditEntry, error)
	InsertCalibration(ctx context.Context, c *Calibration) error
	Calibrations(ctx context.Context, bankID string, limit int) ([]Calibration, error)
}

// ErrUserExists is returned when creating a duplicate username.
var ErrUserExists = errors.New("username already exists")

// memUsers is the in-memory Users.
type memUsers struct {
	mu       sync.Mutex
	users    []User
	sessions map[string]struct {
		user    int32
		expires time.Time
	}
	audit []AuditEntry
	cals  []Calibration
}

func (m *Memory) usersInit() {
	if m.u == nil {
		m.u = &memUsers{sessions: map[string]struct {
			user    int32
			expires time.Time
		}{}}
	}
}

func (m *Memory) CreateUser(_ context.Context, u *User) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usersInit()
	for _, x := range m.u.users {
		if x.Username == u.Username {
			return ErrUserExists
		}
	}
	u.ID = int32(len(m.u.users) + 1)
	m.u.users = append(m.u.users, *u)
	return nil
}

func (m *Memory) findUser(f func(User) bool) (*User, error) {
	m.usersInit()
	for _, x := range m.u.users {
		if f(x) {
			x.Roles = slices.Clone(x.Roles)
			return &x, nil
		}
	}
	return nil, ErrNotFound
}

func (m *Memory) UserByName(_ context.Context, name string) (*User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.findUser(func(u User) bool { return u.Username == name })
}

func (m *Memory) UserByID(_ context.Context, id int32) (*User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.findUser(func(u User) bool { return u.ID == id })
}

func (m *Memory) CountUsers(context.Context) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usersInit()
	return len(m.u.users), nil
}

func (m *Memory) SetPassword(_ context.Context, id int32, hash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usersInit()
	i := slices.IndexFunc(m.u.users, func(u User) bool { return u.ID == id })
	if i < 0 {
		return ErrNotFound
	}
	m.u.users[i].PasswordHash = hash
	for h, s := range m.u.sessions {
		if s.user == id {
			delete(m.u.sessions, h)
		}
	}
	return nil
}

func (m *Memory) CreateSession(_ context.Context, h string, user int32, exp time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usersInit()
	m.u.sessions[h] = struct {
		user    int32
		expires time.Time
	}{user, exp}
	return nil
}

func (m *Memory) SessionUser(_ context.Context, h string, now time.Time) (*User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usersInit()
	s, ok := m.u.sessions[h]
	if !ok || !now.Before(s.expires) {
		return nil, ErrNotFound
	}
	return m.findUser(func(u User) bool { return u.ID == s.user && !u.Disabled })
}

func (m *Memory) DeleteSession(_ context.Context, h string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usersInit()
	delete(m.u.sessions, h)
	return nil
}

func (m *Memory) InsertAudit(_ context.Context, e *AuditEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usersInit()
	e.ID = int64(len(m.u.audit) + 1)
	m.u.audit = append(m.u.audit, *e)
	return nil
}

func (m *Memory) Audit(_ context.Context, n int) ([]AuditEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usersInit()
	n = limit(n, 200)
	var out []AuditEntry
	for i := len(m.u.audit) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, m.u.audit[i])
	}
	return out, nil
}

func (m *Memory) InsertCalibration(_ context.Context, c *Calibration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usersInit()
	c.ID = int64(len(m.u.cals) + 1)
	m.u.cals = append(m.u.cals, *c)
	return nil
}

func (m *Memory) Calibrations(_ context.Context, bank string, n int) ([]Calibration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usersInit()
	n = limit(n, 200)
	var out []Calibration
	for i := len(m.u.cals) - 1; i >= 0 && len(out) < n; i-- {
		if bank == "" || m.u.cals[i].BankID == bank {
			out = append(out, m.u.cals[i])
		}
	}
	return out, nil
}

// --- Postgres ---

func (p *Postgres) CreateUser(ctx context.Context, u *User) error {
	roles := u.Roles
	if roles == nil {
		roles = []string{} // NOT NULL: no roles is an empty array
	}
	err := p.pool.QueryRow(ctx, `INSERT INTO users (username, display_name, password_hash, roles, disabled)
		VALUES ($1, $2, $3, $4, $5) RETURNING id`, u.Username, u.DisplayName, u.PasswordHash, roles, u.Disabled).Scan(&u.ID)
	if err != nil && isUnique(err) {
		return ErrUserExists
	}
	return err
}

const userCols = `id, username, display_name, password_hash, roles, disabled`

func (p *Postgres) oneUser(ctx context.Context, where string, arg any) (*User, error) {
	var u User
	err := p.pool.QueryRow(ctx, "SELECT "+userCols+" FROM users WHERE "+where, arg).
		Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Roles, &u.Disabled)
	if isNoRows(err) {
		return nil, ErrNotFound
	}
	return &u, err
}

func (p *Postgres) UserByName(ctx context.Context, name string) (*User, error) {
	return p.oneUser(ctx, "username = $1", name)
}

func (p *Postgres) UserByID(ctx context.Context, id int32) (*User, error) {
	return p.oneUser(ctx, "id = $1", id)
}

func (p *Postgres) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := p.pool.QueryRow(ctx, "SELECT count(*) FROM users").Scan(&n)
	return n, err
}

func (p *Postgres) SetPassword(ctx context.Context, id int32, hash string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, id, hash)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) CreateSession(ctx context.Context, h string, user int32, exp time.Time) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, $3)`, h, user, exp)
	return err
}

func (p *Postgres) SessionUser(ctx context.Context, h string, now time.Time) (*User, error) {
	var u User
	err := p.pool.QueryRow(ctx, `SELECT u.id, u.username, u.display_name, u.password_hash, u.roles, u.disabled
		FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.token_hash = $1 AND s.expires_at > $2 AND NOT u.disabled`, h, now).
		Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Roles, &u.Disabled)
	if isNoRows(err) {
		return nil, ErrNotFound
	}
	return &u, err
}

func (p *Postgres) DeleteSession(ctx context.Context, h string) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, h)
	return err
}

func (p *Postgres) InsertAudit(ctx context.Context, e *AuditEntry) error {
	var uid any
	if e.UserID != 0 {
		uid = e.UserID
	}
	return p.pool.QueryRow(ctx, `INSERT INTO audit_log (time, user_id, username, action, target, from_state, to_state, result, reason, detail)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id`,
		e.Time, uid, e.Username, e.Action, nullable(e.Target), nullable(e.FromState), nullable(e.ToState), e.Result, nullable(e.Reason), e.Detail).Scan(&e.ID)
}

func (p *Postgres) Audit(ctx context.Context, n int) ([]AuditEntry, error) {
	rows, err := p.pool.Query(ctx, `SELECT id, time, COALESCE(user_id, 0), username, action, COALESCE(target, ''), COALESCE(from_state, ''),
		COALESCE(to_state, ''), result, COALESCE(reason, ''), detail FROM audit_log ORDER BY time DESC, id DESC LIMIT $1`, limit(n, 200))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.ID, &e.Time, &e.UserID, &e.Username, &e.Action, &e.Target, &e.FromState, &e.ToState, &e.Result, &e.Reason, &e.Detail); err != nil {
			return nil, err
		}
		e.Time = e.Time.UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

func (p *Postgres) InsertCalibration(ctx context.Context, c *Calibration) error {
	exp, _ := json.Marshal(c.Expected)
	meas, _ := json.Marshal(c.Measured)
	return p.pool.QueryRow(ctx, `INSERT INTO calibrations (time, bank_id, gas, expected, measured, result, user_name, note)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id`, c.Time, c.BankID, c.Gas, exp, meas, c.Result, c.UserName, nullable(c.Note)).Scan(&c.ID)
}

func (p *Postgres) Calibrations(ctx context.Context, bank string, n int) ([]Calibration, error) {
	rows, err := p.pool.Query(ctx, `SELECT id, time, bank_id, gas, expected, measured, result, user_name, COALESCE(note, '')
		FROM calibrations WHERE ($1 = '' OR bank_id = $1) ORDER BY time DESC LIMIT $2`, bank, limit(n, 200))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Calibration
	for rows.Next() {
		var c Calibration
		if err := rows.Scan(&c.ID, &c.Time, &c.BankID, &c.Gas, &c.Expected, &c.Measured, &c.Result, &c.UserName, &c.Note); err != nil {
			return nil, err
		}
		c.Time = c.Time.UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}
