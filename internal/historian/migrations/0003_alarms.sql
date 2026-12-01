-- Alarms and outage tracking (M4).

-- Every alarm transition: raise, escalate, clear, ack, shelve, suppress, ...
CREATE TABLE alarm_log (
    time        timestamptz NOT NULL,
    alarm_id    text        NOT NULL,
    transition  text        NOT NULL,
    kind        text        NOT NULL,
    severity    text        NOT NULL,
    point_id    text,
    bank_id     text,
    message     text        NOT NULL,
    user_name   text,
    note        text,
    record      jsonb       NOT NULL   -- the alarm's state after the transition
);
SELECT create_hypertable('alarm_log', 'time', chunk_time_interval => INTERVAL '30 days', if_not_exists => TRUE);
CREATE INDEX alarm_log_alarm_time ON alarm_log (alarm_id, time DESC);

-- Alarms not yet back to normal, so acks and shelves survive a restart.
CREATE TABLE alarms_current (
    alarm_id   text PRIMARY KEY,
    record     jsonb       NOT NULL,
    updated_at timestamptz NOT NULL
);

-- One row: when the app was last alive, and why it last shut down. Used to
-- record outages as gaps on the next start.
CREATE TABLE app_status (
    id              integer PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    last_seen       timestamptz,
    shutdown_reason text,
    shutdown_at     timestamptz
);
INSERT INTO app_status (id) VALUES (1);

-- Fire indicators alongside the reported values.
ALTER TABLE point_values ADD COLUMN indicators jsonb;
