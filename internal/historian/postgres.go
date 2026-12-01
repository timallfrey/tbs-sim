package historian

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Postgres is a TimescaleDB Store.
type Postgres struct {
	pool *pgxpool.Pool
}

// OpenPostgres connects, applies pending migrations and returns the store.
// searchPath, if set, overrides the schema search path (tests use a
// throwaway schema).
func OpenPostgres(ctx context.Context, dsn, searchPath string) (*Postgres, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("historian: parse DSN: %w", err)
	}
	if searchPath != "" {
		cfg.ConnConfig.RuntimeParams["search_path"] = searchPath
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("historian: connect: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("historian: connect: %w", err)
	}
	if err := Migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return &Postgres{pool: pool}, nil
}

func (p *Postgres) Close() { p.pool.Close() }

var migrationName = regexp.MustCompile(`^(\d{4})_.*\.sql$`)

// migrationLock is the advisory lock key held while migrating.
const migrationLock = 0x7b5_0001

// Migrate applies every embedded migration not yet applied, in order, each
// as one atomic multi-statement script, under an advisory lock.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", migrationLock); err != nil {
		return fmt.Errorf("migrate: lock: %w", err)
	}
	defer conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", migrationLock)

	var hasTS bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'timescaledb')").Scan(&hasTS); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	if !hasTS {
		if _, err := conn.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS timescaledb"); err != nil {
			return fmt.Errorf("migrate: timescaledb extension missing and could not be created (run scripts/db-setup.sh): %w", err)
		}
	}

	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    integer PRIMARY KEY,
		filename   text NOT NULL,
		applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	applied := map[int]bool{}
	rows, err := conn.Query(ctx, "SELECT version FROM schema_migrations")
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			return err
		}
		applied[v] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}

	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	slices.Sort(names)
	for _, path := range names {
		file := path[len("migrations/"):]
		m := migrationName.FindStringSubmatch(file)
		if m == nil {
			return fmt.Errorf("migrate: bad migration file name %q", file)
		}
		v, _ := strconv.Atoi(m[1])
		if applied[v] {
			continue
		}
		body, err := migrations.ReadFile(path)
		if err != nil {
			return err
		}
		// A multi-statement simple query runs as one implicit transaction,
		// so a failing migration leaves nothing behind.
		script := string(body) + fmt.Sprintf("\nINSERT INTO schema_migrations (version, filename) VALUES (%d, '%s');", v, file)
		if _, err := conn.Conn().PgConn().Exec(ctx, script).ReadAll(); err != nil {
			return fmt.Errorf("migrate %s: %w", file, err)
		}
	}
	return nil
}

func (p *Postgres) sendBatch(ctx context.Context, b *pgx.Batch) error {
	if b.Len() == 0 {
		return nil
	}
	return p.pool.SendBatch(ctx, b).Close()
}

func (p *Postgres) InsertReadings(ctx context.Context, rs []Reading) error {
	b := &pgx.Batch{}
	for _, r := range rs {
		b.Queue(`INSERT INTO readings (time, point_id, point_number, bank_id, analyser_id, analyser_slot,
			analyser_ok, valid, co_ppm, co2_pct, ch4_pct, o2_pct, gas_age_s, result_seq, config_version)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
			ON CONFLICT DO NOTHING`,
			r.Time, r.PointID, r.PointNumber, r.BankID, r.AnalyserID, r.Slot,
			r.AnalyserOK, r.Valid, r.COPpm, r.CO2Pct, r.CH4Pct, r.O2Pct, r.GasAgeS, r.ResultSeq, r.ConfigVersion)
	}
	if err := p.sendBatch(ctx, b); err != nil {
		return fmt.Errorf("insert readings: %w", err)
	}
	return nil
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (p *Postgres) InsertEvents(ctx context.Context, es []Event) error {
	b := &pgx.Batch{}
	for _, e := range es {
		b.Queue(`INSERT INTO events (time, source, kind, severity, bank_id, point_id, message, data)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
			e.Time, e.Source, e.Kind, e.Severity, nullable(e.BankID), nullable(e.PointID), e.Message, e.Data)
	}
	if err := p.sendBatch(ctx, b); err != nil {
		return fmt.Errorf("insert events: %w", err)
	}
	return nil
}

func (p *Postgres) InsertCommand(ctx context.Context, c *Command) error {
	err := p.pool.QueryRow(ctx, `INSERT INTO commands (sent_at, seq, code, bank, point, device, arg, user_id, purpose)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`,
		c.SentAt, c.Seq, c.Code, c.Bank, c.Point, c.Device, c.Arg, c.UserID, nullable(c.Purpose)).Scan(&c.ID)
	if err != nil {
		return fmt.Errorf("insert command: %w", err)
	}
	return nil
}

func (p *Postgres) UpdateCommand(ctx context.Context, c *Command) error {
	_, err := p.pool.Exec(ctx, `UPDATE commands SET result = $2, reason = $3, acked_at = $4, error = $5 WHERE id = $1`,
		c.ID, nullable(c.Result), c.Reason, c.AckedAt, nullable(c.Error))
	if err != nil {
		return fmt.Errorf("update command: %w", err)
	}
	return nil
}

func (p *Postgres) InsertTubeSamples(ctx context.Context, ts []TubeSample) error {
	if len(ts) == 0 {
		return nil
	}
	_, err := p.pool.CopyFrom(ctx, pgx.Identifier{"tube_samples"},
		[]string{"time", "point_id", "purge_flow_lpm", "purge_vacuum_kpa", "tube_fault", "tube_fault_code", "selected"},
		pgx.CopyFromSlice(len(ts), func(i int) ([]any, error) {
			t := ts[i]
			return []any{t.Time, t.PointID, t.PurgeFlowLpm, t.PurgeVacuumKPa, t.TubeFault, t.TubeFaultCode, t.Selected}, nil
		}))
	if err != nil {
		return fmt.Errorf("insert tube samples: %w", err)
	}
	return nil
}

func gasCol(vs map[string]GasValue, key string) *float32 {
	if g, ok := vs[key]; ok {
		return &g.Value
	}
	return nil
}

func (p *Postgres) InsertPointValues(ctx context.Context, vs []PointValue) error {
	b := &pgx.Batch{}
	for _, v := range vs {
		gases := v.Gases
		if gases == nil {
			gases = map[string]GasValue{}
		}
		b.Queue(`INSERT INTO point_values (time, point_id, bank_id, valid, co_ppm, co2_pct, ch4_pct, o2_pct,
			coward_zone, gas_age_s, result_seq, detail, indicators) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
			ON CONFLICT DO NOTHING`,
			v.Time, v.PointID, v.BankID, v.Valid, gasCol(gases, GasCO), gasCol(gases, GasCO2), gasCol(gases, GasCH4),
			gasCol(gases, GasO2), v.CowardZone, v.GasAgeS, v.ResultSeq, gases, v.Indicators)
	}
	if err := p.sendBatch(ctx, b); err != nil {
		return fmt.Errorf("insert point values: %w", err)
	}
	return nil
}

const pointValueCols = `time, point_id, bank_id, valid, coward_zone, gas_age_s, result_seq, detail, indicators`

func scanPointValue(row pgx.CollectableRow) (PointValue, error) {
	var v PointValue
	err := row.Scan(&v.Time, &v.PointID, &v.BankID, &v.Valid, &v.CowardZone, &v.GasAgeS, &v.ResultSeq, &v.Gases, &v.Indicators)
	v.Time = v.Time.UTC()
	return v, err
}

func (p *Postgres) PointValues(ctx context.Context, q PointValueQuery) ([]PointValue, error) {
	where, args := "TRUE", []any{}
	if q.PointID != "" {
		args = append(args, q.PointID)
		where += fmt.Sprintf(" AND point_id = $%d", len(args))
	}
	where, args = timeFilter(where, args, q.From, q.To)
	args = append(args, limit(q.Limit, 1000))
	rows, err := p.pool.Query(ctx, "SELECT "+pointValueCols+" FROM point_values WHERE "+where+
		fmt.Sprintf(" ORDER BY time DESC LIMIT $%d", len(args)), args...)
	if err != nil {
		return nil, fmt.Errorf("query point values: %w", err)
	}
	return pgx.CollectRows(rows, scanPointValue)
}

func (p *Postgres) LatestPointValues(ctx context.Context) ([]PointValue, error) {
	rows, err := p.pool.Query(ctx, "SELECT DISTINCT ON (point_id) "+pointValueCols+
		" FROM point_values ORDER BY point_id, time DESC")
	if err != nil {
		return nil, fmt.Errorf("query latest point values: %w", err)
	}
	return pgx.CollectRows(rows, scanPointValue)
}

func (p *Postgres) InsertAlarmLog(ctx context.Context, es []AlarmLogEntry) error {
	b := &pgx.Batch{}
	for _, e := range es {
		b.Queue(`INSERT INTO alarm_log (time, alarm_id, transition, kind, severity, point_id, bank_id, message, user_name, note, record)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
			e.Time, e.AlarmID, e.Transition, e.Kind, e.Severity, nullable(e.PointID), nullable(e.BankID), e.Message,
			nullable(e.User), nullable(e.Note), e.Record)
	}
	if err := p.sendBatch(ctx, b); err != nil {
		return fmt.Errorf("insert alarm log: %w", err)
	}
	return nil
}

func (p *Postgres) AlarmLog(ctx context.Context, q AlarmLogQuery) ([]AlarmLogEntry, error) {
	where, args := "TRUE", []any{}
	if q.AlarmID != "" {
		args = append(args, q.AlarmID)
		where += fmt.Sprintf(" AND alarm_id = $%d", len(args))
	}
	where, args = timeFilter(where, args, q.From, q.To)
	args = append(args, limit(q.Limit, 200))
	rows, err := p.pool.Query(ctx, `SELECT time, alarm_id, transition, kind, severity, COALESCE(point_id, ''), COALESCE(bank_id, ''),
		message, COALESCE(user_name, ''), COALESCE(note, ''), record FROM alarm_log WHERE `+where+
		fmt.Sprintf(" ORDER BY time DESC LIMIT $%d", len(args)), args...)
	if err != nil {
		return nil, fmt.Errorf("query alarm log: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (AlarmLogEntry, error) {
		var e AlarmLogEntry
		err := row.Scan(&e.Time, &e.AlarmID, &e.Transition, &e.Kind, &e.Severity, &e.PointID, &e.BankID, &e.Message, &e.User, &e.Note, &e.Record)
		e.Time = e.Time.UTC()
		return e, err
	})
}

func (p *Postgres) SaveAlarm(ctx context.Context, id string, rec json.RawMessage, at time.Time) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO alarms_current (alarm_id, record, updated_at) VALUES ($1, $2, $3)
		ON CONFLICT (alarm_id) DO UPDATE SET record = EXCLUDED.record, updated_at = EXCLUDED.updated_at`, id, rec, at)
	if err != nil {
		return fmt.Errorf("save alarm: %w", err)
	}
	return nil
}

func (p *Postgres) DeleteAlarm(ctx context.Context, id string) error {
	if _, err := p.pool.Exec(ctx, `DELETE FROM alarms_current WHERE alarm_id = $1`, id); err != nil {
		return fmt.Errorf("delete alarm: %w", err)
	}
	return nil
}

func (p *Postgres) LoadAlarms(ctx context.Context) ([]json.RawMessage, error) {
	rows, err := p.pool.Query(ctx, `SELECT record FROM alarms_current ORDER BY alarm_id`)
	if err != nil {
		return nil, fmt.Errorf("load alarms: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
}

func (p *Postgres) TouchStatus(ctx context.Context, now time.Time) error {
	if _, err := p.pool.Exec(ctx, `UPDATE app_status SET last_seen = $1 WHERE id = 1`, now); err != nil {
		return fmt.Errorf("touch status: %w", err)
	}
	return nil
}

func (p *Postgres) SetShutdown(ctx context.Context, reason string, at time.Time) error {
	var atArg any = at
	if reason == "" {
		atArg = nil
	}
	if _, err := p.pool.Exec(ctx, `UPDATE app_status SET shutdown_reason = $1, shutdown_at = $2 WHERE id = 1`, nullable(reason), atArg); err != nil {
		return fmt.Errorf("set shutdown: %w", err)
	}
	return nil
}

func (p *Postgres) LoadStatus(ctx context.Context) (AppStatus, error) {
	var st AppStatus
	var last, at *time.Time
	var reason *string
	err := p.pool.QueryRow(ctx, `SELECT last_seen, shutdown_reason, shutdown_at FROM app_status WHERE id = 1`).Scan(&last, &reason, &at)
	if err != nil {
		return st, fmt.Errorf("load status: %w", err)
	}
	if last != nil {
		st.LastSeen = last.UTC()
	}
	if reason != nil {
		st.ShutdownReason = *reason
	}
	if at != nil {
		st.ShutdownAt = at.UTC()
	}
	return st, nil
}

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

func isUnique(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

// timeFilter adds optional time bounds to a WHERE clause.
func timeFilter(where string, args []any, from, to time.Time) (string, []any) {
	if !from.IsZero() {
		args = append(args, from)
		where += fmt.Sprintf(" AND time >= $%d", len(args))
	}
	if !to.IsZero() {
		args = append(args, to)
		where += fmt.Sprintf(" AND time < $%d", len(args))
	}
	return where, args
}

func (p *Postgres) Readings(ctx context.Context, q ReadingQuery) ([]Reading, error) {
	where, args := "TRUE", []any{}
	if q.PointID != "" {
		args = append(args, q.PointID)
		where += fmt.Sprintf(" AND point_id = $%d", len(args))
	}
	where, args = timeFilter(where, args, q.From, q.To)
	args = append(args, limit(q.Limit, 1000))
	rows, err := p.pool.Query(ctx, `SELECT time, point_id, point_number, bank_id, analyser_id, analyser_slot,
		analyser_ok, valid, co_ppm, co2_pct, ch4_pct, o2_pct, gas_age_s, result_seq, config_version
		FROM readings WHERE `+where+fmt.Sprintf(" ORDER BY time DESC, analyser_slot LIMIT $%d", len(args)), args...)
	if err != nil {
		return nil, fmt.Errorf("query readings: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Reading, error) {
		var r Reading
		var num, slot int16
		err := row.Scan(&r.Time, &r.PointID, &num, &r.BankID, &r.AnalyserID, &slot,
			&r.AnalyserOK, &r.Valid, &r.COPpm, &r.CO2Pct, &r.CH4Pct, &r.O2Pct, &r.GasAgeS, &r.ResultSeq, &r.ConfigVersion)
		r.PointNumber, r.Slot = int(num), int(slot)
		r.Time = r.Time.UTC()
		return r, err
	})
}

func (p *Postgres) Events(ctx context.Context, q EventQuery) ([]Event, error) {
	where, args := "TRUE", []any{}
	if q.Kind != "" {
		args = append(args, q.Kind)
		where += fmt.Sprintf(" AND kind = $%d", len(args))
	}
	where, args = timeFilter(where, args, q.From, q.To)
	args = append(args, limit(q.Limit, 200))
	rows, err := p.pool.Query(ctx, `SELECT time, source, kind, severity, COALESCE(bank_id, ''), COALESCE(point_id, ''), message, data
		FROM events WHERE `+where+fmt.Sprintf(" ORDER BY time DESC LIMIT $%d", len(args)), args...)
	if err != nil {
		return nil, fmt.Errorf("query events: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Event, error) {
		var e Event
		err := row.Scan(&e.Time, &e.Source, &e.Kind, &e.Severity, &e.BankID, &e.PointID, &e.Message, &e.Data)
		e.Time = e.Time.UTC()
		return e, err
	})
}
