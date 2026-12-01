-- Historian schema v1 (M2).
-- Times are UTC. Reading times are analysis times from the PLC clock.

-- One row per analyser per completed read window. Raw values only; range
-- selection (the reported value) is computed by the app (calc) and stored
-- separately when it lands (M3).
CREATE TABLE readings (
    time           timestamptz NOT NULL,  -- end of read window, PLC clock
    point_id       text        NOT NULL,
    point_number   smallint    NOT NULL,  -- tag contract number, for tracing
    bank_id        text        NOT NULL,
    analyser_id    text        NOT NULL,
    analyser_slot  smallint    NOT NULL,
    analyser_ok    boolean     NOT NULL,  -- analyser usable for the whole window
    valid          boolean     NOT NULL,  -- the reading as a whole (flow OK, ≥1 analyser usable)
    co_ppm         real,                  -- NULL: not measured by this analyser, or not usable
    co2_pct        real,
    ch4_pct        real,
    o2_pct         real,
    gas_age_s      real,                  -- tube transit at read time; NULL if unknown
    result_seq     integer     NOT NULL,  -- PLC Reading.Seq
    config_version integer     NOT NULL   -- active PLC config version
);
SELECT create_hypertable('readings', 'time', chunk_time_interval => INTERVAL '7 days', if_not_exists => TRUE);
CREATE UNIQUE INDEX readings_unique ON readings (time, point_id, analyser_slot);
CREATE INDEX readings_point_time ON readings (point_id, time DESC);

-- Everything that happened: PLC state changes, faults, comms, config pushes, gaps.
CREATE TABLE events (
    time      timestamptz NOT NULL,
    source    text        NOT NULL,  -- plc (from tag changes, PLC clock) | app (app wall clock)
    kind      text        NOT NULL,
    severity  text        NOT NULL,  -- info | warning
    bank_id   text,
    point_id  text,
    message   text        NOT NULL,
    data      jsonb
);
SELECT create_hypertable('events', 'time', chunk_time_interval => INTERVAL '30 days', if_not_exists => TRUE);
CREATE INDEX events_kind_time ON events (kind, time DESC);

-- Every command the app sent through the handshake.
CREATE TABLE commands (
    id        bigserial PRIMARY KEY,
    sent_at   timestamptz NOT NULL,
    seq       integer     NOT NULL,
    code      text        NOT NULL,
    bank      smallint,
    point     smallint,
    device    smallint,
    arg       real,
    user_id   integer,
    purpose   text,                   -- e.g. config-push
    result    text,                   -- CmdResult name; NULL until acked
    reason    integer,
    acked_at  timestamptz,
    error     text                    -- e.g. no ack
);
CREATE INDEX commands_sent_at ON commands (sent_at DESC);

-- Periodic purge flow/vacuum per tube, for tube health trends.
CREATE TABLE tube_samples (
    time             timestamptz NOT NULL,  -- PLC clock
    point_id         text        NOT NULL,
    purge_flow_lpm   real,
    purge_vacuum_kpa real,
    tube_fault       boolean     NOT NULL,
    tube_fault_code  smallint    NOT NULL,
    selected         boolean     NOT NULL
);
SELECT create_hypertable('tube_samples', 'time', chunk_time_interval => INTERVAL '7 days', if_not_exists => TRUE);
CREATE INDEX tube_samples_point_time ON tube_samples (point_id, time DESC);
