package historian

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// Config package states (PLAN.md §15.2).
const (
	PkgImported   = "imported"   // verified and valid, awaiting approval
	PkgApproved   = "approved"   // an Engineer approved it; may be activated
	PkgActive     = "active"     // the running engineering config
	PkgSuperseded = "superseded" // was active; re-approve to roll back to it
)

// ConfigPackage is a stored config package and its review history.
type ConfigPackage struct {
	ID             int64           `json:"id"`
	Hash           string          `json:"hash"`
	SiteID         string          `json:"site_id"`
	ConfigVersion  int             `json:"config_version"`
	Design         string          `json:"design"`
	ProgramVersion int             `json:"program_version"`
	ParamsChecksum string          `json:"params_checksum"`
	KeyID          string          `json:"key_id"`
	Note           string          `json:"note,omitempty"`
	State          string          `json:"state"`
	ImportedBy     string          `json:"imported_by"`
	ImportedAt     time.Time       `json:"imported_at"`
	ApprovedBy     string          `json:"approved_by,omitempty"`
	ApprovedAt     *time.Time      `json:"approved_at,omitempty"`
	ActivatedBy    string          `json:"activated_by,omitempty"`
	ActivatedAt    *time.Time      `json:"activated_at,omitempty"`
	Manifest       json.RawMessage `json:"manifest"`
	Data           []byte          `json:"-"` // the package bytes; only from Package
}

// ErrDuplicatePackage is returned when the same package bytes are imported twice.
var ErrDuplicatePackage = errors.New("this package has already been imported")

// Packages stores config packages.
type Packages interface {
	AddPackage(ctx context.Context, p *ConfigPackage) error    // sets p.ID
	ListPackages(ctx context.Context) ([]ConfigPackage, error) // newest first, without Data
	Package(ctx context.Context, id int64) (*ConfigPackage, error)
	ActivePackage(ctx context.Context) (*ConfigPackage, error) // ErrNotFound if none
	// ApprovePackage records an approval.
	ApprovePackage(ctx context.Context, id int64, by string, at time.Time) error
	// ActivatePackage makes id active and the previous active one superseded
	// (its approval cleared), atomically.
	ActivatePackage(ctx context.Context, id int64, by string, at time.Time) error
}

// Memory implementation.

func (m *Memory) AddPackage(_ context.Context, p *ConfigPackage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, q := range m.pkgs {
		if q.Hash == p.Hash {
			return ErrDuplicatePackage
		}
	}
	p.ID = int64(len(m.pkgs) + 1)
	m.pkgs = append(m.pkgs, *p)
	return nil
}

func (m *Memory) ListPackages(context.Context) ([]ConfigPackage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ConfigPackage, 0, len(m.pkgs))
	for i := len(m.pkgs) - 1; i >= 0; i-- {
		p := m.pkgs[i]
		p.Data = nil
		out = append(out, p)
	}
	return out, nil
}

func (m *Memory) Package(_ context.Context, id int64) (*ConfigPackage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.pkgs, func(p ConfigPackage) bool { return p.ID == id })
	if i < 0 {
		return nil, ErrNotFound
	}
	p := m.pkgs[i]
	return &p, nil
}

func (m *Memory) ActivePackage(_ context.Context) (*ConfigPackage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.pkgs, func(p ConfigPackage) bool { return p.State == PkgActive })
	if i < 0 {
		return nil, ErrNotFound
	}
	p := m.pkgs[i]
	return &p, nil
}

func (m *Memory) ApprovePackage(_ context.Context, id int64, by string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.pkgs, func(p ConfigPackage) bool { return p.ID == id })
	if i < 0 {
		return ErrNotFound
	}
	p := &m.pkgs[i]
	p.State, p.ApprovedBy, p.ApprovedAt = PkgApproved, by, &at
	return nil
}

func (m *Memory) ActivatePackage(_ context.Context, id int64, by string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.pkgs, func(p ConfigPackage) bool { return p.ID == id })
	if i < 0 {
		return ErrNotFound
	}
	for j := range m.pkgs {
		if q := &m.pkgs[j]; q.State == PkgActive {
			q.State, q.ApprovedBy, q.ApprovedAt = PkgSuperseded, "", nil
		}
	}
	p := &m.pkgs[i]
	p.State, p.ActivatedBy, p.ActivatedAt = PkgActive, by, &at
	return nil
}

// Postgres implementation.

const pkgCols = `id, hash, site_id, config_version, design, program_version, params_checksum, key_id, note, state,
	imported_by, imported_at, approved_by, approved_at, activated_by, activated_at, manifest`

func scanPkg(row pgx.Row, data bool) (*ConfigPackage, error) {
	var p ConfigPackage
	dest := []any{&p.ID, &p.Hash, &p.SiteID, &p.ConfigVersion, &p.Design, &p.ProgramVersion, &p.ParamsChecksum, &p.KeyID, &p.Note, &p.State,
		&p.ImportedBy, &p.ImportedAt, &p.ApprovedBy, &p.ApprovedAt, &p.ActivatedBy, &p.ActivatedAt, &p.Manifest}
	if data {
		dest = append(dest, &p.Data)
	}
	if err := row.Scan(dest...); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	p.ImportedAt = p.ImportedAt.UTC()
	for _, t := range []*time.Time{p.ApprovedAt, p.ActivatedAt} {
		if t != nil {
			*t = t.UTC()
		}
	}
	return &p, nil
}

func (p *Postgres) AddPackage(ctx context.Context, c *ConfigPackage) error {
	err := p.pool.QueryRow(ctx, `INSERT INTO config_packages (hash, site_id, config_version, design, program_version, params_checksum,
		key_id, note, state, imported_by, imported_at, manifest, data) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING id`,
		c.Hash, c.SiteID, c.ConfigVersion, c.Design, c.ProgramVersion, c.ParamsChecksum, c.KeyID, c.Note, c.State,
		c.ImportedBy, c.ImportedAt, c.Manifest, c.Data).Scan(&c.ID)
	if isUnique(err) {
		return ErrDuplicatePackage
	}
	return err
}

func (p *Postgres) ListPackages(ctx context.Context) ([]ConfigPackage, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+pkgCols+` FROM config_packages ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ConfigPackage
	for rows.Next() {
		c, err := scanPkg(rows, false)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

func (p *Postgres) Package(ctx context.Context, id int64) (*ConfigPackage, error) {
	return scanPkg(p.pool.QueryRow(ctx, `SELECT `+pkgCols+`, data FROM config_packages WHERE id = $1`, id), true)
}

func (p *Postgres) ActivePackage(ctx context.Context) (*ConfigPackage, error) {
	return scanPkg(p.pool.QueryRow(ctx, `SELECT `+pkgCols+`, data FROM config_packages WHERE state = 'active'`), true)
}

func (p *Postgres) ApprovePackage(ctx context.Context, id int64, by string, at time.Time) error {
	tag, err := p.pool.Exec(ctx, `UPDATE config_packages SET state = 'approved', approved_by = $2, approved_at = $3 WHERE id = $1`, id, by, at)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func (p *Postgres) ActivatePackage(ctx context.Context, id int64, by string, at time.Time) error {
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE config_packages SET state = 'superseded', approved_by = '', approved_at = NULL WHERE state = 'active'`); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE config_packages SET state = 'active', activated_by = $2, activated_at = $3 WHERE id = $1`, id, by, at)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return err
	})
}
