package historian

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Sample kinds and states (PLAN.md §9).
const (
	SampleBag = "bag"
	SampleGC  = "gc"

	SampleRouting   = "routing"   // the PLC is routing the tube to the bag port / GC
	SampleFilled    = "filled"    // the bag is filled, awaiting the lab
	SampleAnalysing = "analysing" // the GC is analysing
	SampleResulted  = "resulted"  // at least one result recorded
	SampleCancelled = "cancelled"
)

// Sample is a bag or GC sample with its chain-of-custody details.
type Sample struct {
	ID           string          `json:"id"`
	Kind         string          `json:"kind"`
	PointID      string          `json:"point_id"`
	BankID       string          `json:"bank_id"`
	State        string          `json:"state"`
	RequestedBy  string          `json:"requested_by"`
	RequestedAt  time.Time       `json:"requested_at"`
	FilledBy     string          `json:"filled_by,omitempty"`
	FilledAt     *time.Time      `json:"filled_at,omitempty"`
	AtFill       json.RawMessage `json:"at_fill,omitempty"`
	Note         string          `json:"note,omitempty"`
	CancelReason string          `json:"cancel_reason,omitempty"`
}

// Lab result sources.
const (
	SourceLab = "lab"
	SourceGC  = "gc_direct"
)

// LabResult is one analysis of a sample. Gases holds only what was
// reported, by key with its unit (h2_pct, co_ppm, …).
type LabResult struct {
	ID         int64              `json:"id"`
	SampleID   string             `json:"sample_id"`
	Source     string             `json:"source"`
	LabID      string             `json:"lab_id,omitempty"`
	AnalysedAt time.Time          `json:"analysed_at"`
	Gases      map[string]float64 `json:"gases"`
	EnteredBy  string             `json:"entered_by"`
	EnteredAt  time.Time          `json:"entered_at"`
	ImportFile string             `json:"import_file,omitempty"`
	Note       string             `json:"note,omitempty"`
}

// ErrSampleExists is returned for a duplicate sample ID.
var ErrSampleExists = errors.New("sample ID already used")

// Samples stores samples and lab results.
type Samples interface {
	AddSample(ctx context.Context, s *Sample) error
	UpdateSample(ctx context.Context, s *Sample) error // state, fill, note, cancel
	Sample(ctx context.Context, id string) (*Sample, error)
	// SamplesList: newest first; point "" = all; idPrefix filters IDs (for numbering).
	SamplesList(ctx context.Context, point, idPrefix string, limit int) ([]Sample, error)
	AddLabResult(ctx context.Context, r *LabResult) error // sets r.ID
	LabResults(ctx context.Context, sampleID string) ([]LabResult, error)
	// PointLabResults are a point's results with their samples, newest analysis first.
	PointLabResults(ctx context.Context, point string, limit int) ([]LabResult, error)
}

// Memory implementation.

func (m *Memory) AddSample(_ context.Context, s *Sample) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if slices.ContainsFunc(m.samples, func(x Sample) bool { return x.ID == s.ID }) {
		return ErrSampleExists
	}
	m.samples = append(m.samples, *s)
	return nil
}

func (m *Memory) UpdateSample(_ context.Context, s *Sample) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.samples, func(x Sample) bool { return x.ID == s.ID })
	if i < 0 {
		return ErrNotFound
	}
	m.samples[i] = *s
	return nil
}

func (m *Memory) Sample(_ context.Context, id string) (*Sample, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.samples, func(x Sample) bool { return x.ID == id })
	if i < 0 {
		return nil, ErrNotFound
	}
	s := m.samples[i]
	return &s, nil
}

func (m *Memory) SamplesList(_ context.Context, point, prefix string, n int) ([]Sample, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Sample
	for i := len(m.samples) - 1; i >= 0 && len(out) < limit(n, 200); i-- {
		s := m.samples[i]
		if (point == "" || s.PointID == point) && strings.HasPrefix(s.ID, prefix) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (m *Memory) AddLabResult(_ context.Context, r *LabResult) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !slices.ContainsFunc(m.samples, func(x Sample) bool { return x.ID == r.SampleID }) {
		return ErrNotFound
	}
	r.ID = int64(len(m.lab) + 1)
	m.lab = append(m.lab, *r)
	return nil
}

func (m *Memory) LabResults(_ context.Context, sample string) ([]LabResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []LabResult
	for _, r := range m.lab {
		if r.SampleID == sample {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *Memory) PointLabResults(_ context.Context, point string, n int) ([]LabResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := map[string]bool{}
	for _, s := range m.samples {
		if s.PointID == point {
			ids[s.ID] = true
		}
	}
	var out []LabResult
	for _, r := range m.lab {
		if ids[r.SampleID] {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b LabResult) int { return b.AnalysedAt.Compare(a.AnalysedAt) })
	if len(out) > limit(n, 200) {
		out = out[:limit(n, 200)]
	}
	return out, nil
}

// Postgres implementation.

const sampleCols = `id, kind, point_id, bank_id, state, requested_by, requested_at, filled_by, filled_at, at_fill, note, cancel_reason`

func scanSample(row pgx.Row) (*Sample, error) {
	var s Sample
	if err := row.Scan(&s.ID, &s.Kind, &s.PointID, &s.BankID, &s.State, &s.RequestedBy, &s.RequestedAt, &s.FilledBy, &s.FilledAt, &s.AtFill, &s.Note, &s.CancelReason); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	s.RequestedAt = s.RequestedAt.UTC()
	if s.FilledAt != nil {
		*s.FilledAt = s.FilledAt.UTC()
	}
	return &s, nil
}

func (p *Postgres) AddSample(ctx context.Context, s *Sample) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO samples (`+sampleCols+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		s.ID, s.Kind, s.PointID, s.BankID, s.State, s.RequestedBy, s.RequestedAt, s.FilledBy, s.FilledAt, nullJSON(s.AtFill), s.Note, s.CancelReason)
	if isUnique(err) {
		return ErrSampleExists
	}
	return err
}

func nullJSON(b json.RawMessage) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

func (p *Postgres) UpdateSample(ctx context.Context, s *Sample) error {
	tag, err := p.pool.Exec(ctx, `UPDATE samples SET state = $2, filled_by = $3, filled_at = $4, at_fill = $5, note = $6, cancel_reason = $7 WHERE id = $1`,
		s.ID, s.State, s.FilledBy, s.FilledAt, nullJSON(s.AtFill), s.Note, s.CancelReason)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func (p *Postgres) Sample(ctx context.Context, id string) (*Sample, error) {
	return scanSample(p.pool.QueryRow(ctx, `SELECT `+sampleCols+` FROM samples WHERE id = $1`, id))
}

func (p *Postgres) SamplesList(ctx context.Context, point, prefix string, n int) ([]Sample, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+sampleCols+` FROM samples WHERE ($1 = '' OR point_id = $1) AND id LIKE $2
		ORDER BY requested_at DESC, id DESC LIMIT $3`, point, prefix+"%", limit(n, 200))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Sample
	for rows.Next() {
		s, err := scanSample(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *s)
	}
	return out, rows.Err()
}

func (p *Postgres) AddLabResult(ctx context.Context, r *LabResult) error {
	err := p.pool.QueryRow(ctx, `INSERT INTO lab_results (sample_id, source, lab_id, analysed_at, gases, entered_by, entered_at, import_file, note)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`, r.SampleID, r.Source, r.LabID, r.AnalysedAt, r.Gases, r.EnteredBy, r.EnteredAt, r.ImportFile, r.Note).Scan(&r.ID)
	var fk interface{ SQLState() string }
	if errors.As(err, &fk) && fk.SQLState() == "23503" {
		return ErrNotFound
	}
	return err
}

const labCols = `r.id, r.sample_id, r.source, r.lab_id, r.analysed_at, r.gases, r.entered_by, r.entered_at, r.import_file, r.note`

func scanLab(rows pgx.Rows) ([]LabResult, error) {
	defer rows.Close()
	var out []LabResult
	for rows.Next() {
		var r LabResult
		if err := rows.Scan(&r.ID, &r.SampleID, &r.Source, &r.LabID, &r.AnalysedAt, &r.Gases, &r.EnteredBy, &r.EnteredAt, &r.ImportFile, &r.Note); err != nil {
			return nil, err
		}
		r.AnalysedAt, r.EnteredAt = r.AnalysedAt.UTC(), r.EnteredAt.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *Postgres) LabResults(ctx context.Context, sample string) ([]LabResult, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+labCols+` FROM lab_results r WHERE r.sample_id = $1 ORDER BY r.id`, sample)
	if err != nil {
		return nil, err
	}
	return scanLab(rows)
}

func (p *Postgres) PointLabResults(ctx context.Context, point string, n int) ([]LabResult, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+labCols+` FROM lab_results r JOIN samples s ON s.id = r.sample_id
		WHERE s.point_id = $1 ORDER BY r.analysed_at DESC LIMIT $2`, point, limit(n, 200))
	if err != nil {
		return nil, err
	}
	return scanLab(rows)
}
