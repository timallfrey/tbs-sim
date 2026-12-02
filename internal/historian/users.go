package historian

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"
)

// User is a named HMI account (PLAN.md §18). Roles: operator, technician,
// site_admin, engineer (each includes the ones below). PasswordHash holds
// the bcrypt hash of the user's PIN.
type User struct {
	ID            int32    `json:"id"`
	Username      string   `json:"username"`
	DisplayName   string   `json:"display_name"`
	PasswordHash  string   `json:"-"`
	Roles         []string `json:"roles"`
	Disabled      bool     `json:"disabled"`
	MustChangePIN bool     `json:"must_change_pin,omitempty"` // after a reset: choose a PIN before anything else
}

// Station is a browser approved for control actions.
type Station struct {
	ID         int32      `json:"id"`
	Name       string     `json:"name"`
	TokenHash  string     `json:"-"`
	ApprovedBy string     `json:"approved_by"`
	ApprovedAt time.Time  `json:"approved_at"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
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
	ListUsers(ctx context.Context) ([]User, error)
	// UpdateUser changes a user's display name, roles and disabled flag;
	// disabling ends their sessions.
	UpdateUser(ctx context.Context, u *User) error
	// SetPIN replaces a user's PIN hash, sets must-change, and ends their sessions.
	SetPIN(ctx context.Context, userID int32, hash string, mustChange bool) error
	// ExtendSession moves a session's expiry (inactivity timeout).
	ExtendSession(ctx context.Context, tokenHash string, expires time.Time) error
	CreateStation(ctx context.Context, st *Station) error // sets st.ID
	StationByToken(ctx context.Context, tokenHash string) (*Station, error)
	ListStations(ctx context.Context) ([]Station, error)
	RevokeStation(ctx context.Context, id int32, at time.Time) error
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
	audit    []AuditEntry
	cals     []Calibration
	stations []Station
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

func (m *Memory) SetPIN(_ context.Context, id int32, hash string, mustChange bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usersInit()
	i := slices.IndexFunc(m.u.users, func(u User) bool { return u.ID == id })
	if i < 0 {
		return ErrNotFound
	}
	m.u.users[i].PasswordHash, m.u.users[i].MustChangePIN = hash, mustChange
	m.endSessions(id)
	return nil
}

func (m *Memory) endSessions(id int32) {
	for h, s := range m.u.sessions {
		if s.user == id {
			delete(m.u.sessions, h)
		}
	}
}

func (m *Memory) ListUsers(context.Context) ([]User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usersInit()
	out := slices.Clone(m.u.users)
	for i := range out {
		out[i].Roles = slices.Clone(out[i].Roles)
	}
	return out, nil
}

func (m *Memory) UpdateUser(_ context.Context, u *User) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usersInit()
	i := slices.IndexFunc(m.u.users, func(x User) bool { return x.ID == u.ID })
	if i < 0 {
		return ErrNotFound
	}
	x := &m.u.users[i]
	x.DisplayName, x.Roles, x.Disabled = u.DisplayName, slices.Clone(u.Roles), u.Disabled
	if u.Disabled {
		m.endSessions(u.ID)
	}
	return nil
}

func (m *Memory) ExtendSession(_ context.Context, h string, exp time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usersInit()
	if s, ok := m.u.sessions[h]; ok {
		s.expires = exp
		m.u.sessions[h] = s
	}
	return nil
}

func (m *Memory) CreateStation(_ context.Context, st *Station) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usersInit()
	st.ID = int32(len(m.u.stations) + 1)
	m.u.stations = append(m.u.stations, *st)
	return nil
}

func (m *Memory) StationByToken(_ context.Context, h string) (*Station, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usersInit()
	for _, st := range m.u.stations {
		if st.TokenHash == h && st.RevokedAt == nil {
			return &st, nil
		}
	}
	return nil, ErrNotFound
}

func (m *Memory) ListStations(context.Context) ([]Station, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usersInit()
	return slices.Clone(m.u.stations), nil
}

func (m *Memory) RevokeStation(_ context.Context, id int32, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usersInit()
	i := slices.IndexFunc(m.u.stations, func(s Station) bool { return s.ID == id })
	if i < 0 {
		return ErrNotFound
	}
	m.u.stations[i].RevokedAt = &at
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
	err := p.pool.QueryRow(ctx, `INSERT INTO users (username, display_name, password_hash, roles, disabled, must_change_pin)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`, u.Username, u.DisplayName, u.PasswordHash, roles, u.Disabled, u.MustChangePIN).Scan(&u.ID)
	if err != nil && isUnique(err) {
		return ErrUserExists
	}
	return err
}

const userCols = `id, username, display_name, password_hash, roles, disabled, must_change_pin`

func (p *Postgres) oneUser(ctx context.Context, where string, arg any) (*User, error) {
	var u User
	err := p.pool.QueryRow(ctx, "SELECT "+userCols+" FROM users WHERE "+where, arg).
		Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Roles, &u.Disabled, &u.MustChangePIN)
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

func (p *Postgres) SetPIN(ctx context.Context, id int32, hash string, mustChange bool) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2, must_change_pin = $3 WHERE id = $1`, id, hash, mustChange)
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
	err := p.pool.QueryRow(ctx, `SELECT u.id, u.username, u.display_name, u.password_hash, u.roles, u.disabled, u.must_change_pin
		FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.token_hash = $1 AND s.expires_at > $2 AND NOT u.disabled`, h, now).
		Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Roles, &u.Disabled, &u.MustChangePIN)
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

func (p *Postgres) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := p.pool.Query(ctx, "SELECT "+userCols+" FROM users ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Roles, &u.Disabled, &u.MustChangePIN); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (p *Postgres) UpdateUser(ctx context.Context, u *User) error {
	roles := u.Roles
	if roles == nil {
		roles = []string{}
	}
	tag, err := p.pool.Exec(ctx, `UPDATE users SET display_name = $2, roles = $3, disabled = $4 WHERE id = $1`, u.ID, u.DisplayName, roles, u.Disabled)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if u.Disabled {
		_, err = p.pool.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, u.ID)
	}
	return err
}

func (p *Postgres) ExtendSession(ctx context.Context, h string, exp time.Time) error {
	_, err := p.pool.Exec(ctx, `UPDATE sessions SET expires_at = $2 WHERE token_hash = $1`, h, exp)
	return err
}

func (p *Postgres) CreateStation(ctx context.Context, st *Station) error {
	return p.pool.QueryRow(ctx, `INSERT INTO stations (name, token_hash, approved_by, approved_at) VALUES ($1,$2,$3,$4) RETURNING id`,
		st.Name, st.TokenHash, st.ApprovedBy, st.ApprovedAt).Scan(&st.ID)
}

const stationCols = `id, name, token_hash, approved_by, approved_at, revoked_at`

func (p *Postgres) StationByToken(ctx context.Context, h string) (*Station, error) {
	var st Station
	err := p.pool.QueryRow(ctx, "SELECT "+stationCols+" FROM stations WHERE token_hash = $1 AND revoked_at IS NULL", h).
		Scan(&st.ID, &st.Name, &st.TokenHash, &st.ApprovedBy, &st.ApprovedAt, &st.RevokedAt)
	if isNoRows(err) {
		return nil, ErrNotFound
	}
	st.ApprovedAt = st.ApprovedAt.UTC()
	return &st, err
}

func (p *Postgres) ListStations(ctx context.Context) ([]Station, error) {
	rows, err := p.pool.Query(ctx, "SELECT "+stationCols+" FROM stations ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Station
	for rows.Next() {
		var st Station
		if err := rows.Scan(&st.ID, &st.Name, &st.TokenHash, &st.ApprovedBy, &st.ApprovedAt, &st.RevokedAt); err != nil {
			return nil, err
		}
		st.ApprovedAt = st.ApprovedAt.UTC()
		out = append(out, st)
	}
	return out, rows.Err()
}

func (p *Postgres) RevokeStation(ctx context.Context, id int32, at time.Time) error {
	tag, err := p.pool.Exec(ctx, `UPDATE stations SET revoked_at = $2 WHERE id = $1 AND revoked_at IS NULL`, id, at)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
