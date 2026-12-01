-- Reported values per point (M3): one row per completed read window, after
-- range selection. The raw per-analyser values stay in readings.
CREATE TABLE point_values (
    time        timestamptz NOT NULL,  -- analysis time, PLC clock
    point_id    text        NOT NULL,
    bank_id     text        NOT NULL,
    valid       boolean     NOT NULL,
    co_ppm      real,                  -- NULL: no usable value
    co2_pct     real,
    ch4_pct     real,
    o2_pct      real,
    coward_zone text        NOT NULL,  -- calc.CowardZone; unknown if CH4/O2 missing or reading invalid
    gas_age_s   real,
    result_seq  integer     NOT NULL,
    detail      jsonb       NOT NULL   -- per gas: value, analyser, source, degraded, over_range, cross_check_fail
);
SELECT create_hypertable('point_values', 'time', chunk_time_interval => INTERVAL '7 days', if_not_exists => TRUE);
CREATE UNIQUE INDEX point_values_unique ON point_values (time, point_id);
CREATE INDEX point_values_point_time ON point_values (point_id, time DESC);
