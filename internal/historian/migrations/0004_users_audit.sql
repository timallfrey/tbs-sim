-- Users, sessions, audit and calibration records (M5).

CREATE TABLE users (
    id            serial      PRIMARY KEY,
    username      text        NOT NULL UNIQUE,
    display_name  text        NOT NULL,
    password_hash text        NOT NULL,     -- bcrypt
    roles         text[]      NOT NULL DEFAULT '{}',  -- view, operate, configure, admin
    disabled      boolean     NOT NULL DEFAULT false,
    created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sessions (
    token_hash text        PRIMARY KEY,    -- sha256 of the cookie token; the token itself is never stored
    user_id    integer     NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);

-- Every operator request to the PLC and every configuration action.
CREATE TABLE audit_log (
    id         bigserial   PRIMARY KEY,
    time       timestamptz NOT NULL,
    user_id    integer,
    username   text        NOT NULL,
    action     text        NOT NULL,   -- e.g. SetDevice, SetMode, config-push
    target     text,                   -- device / bank / point / analyser ID
    from_state text,                   -- the target's reported state before
    to_state   text,                   -- what was requested
    result     text        NOT NULL,   -- accepted / refused: reason / timed out / error
    reason     text,                   -- the operator's stated reason, if any
    detail     jsonb
);
CREATE INDEX audit_log_time ON audit_log (time DESC);

-- Manual calibration checks: what the analysers read on a cal gas.
CREATE TABLE calibrations (
    id        bigserial   PRIMARY KEY,
    time      timestamptz NOT NULL,
    bank_id   text        NOT NULL,
    gas       text        NOT NULL,   -- zero, span_co, span_co2, span_ch4, air_analyser_room, air_pump_room
    expected  jsonb       NOT NULL,   -- cylinder composition
    measured  jsonb       NOT NULL,   -- per analyser: gas → value
    result    text        NOT NULL,   -- accepted, aborted
    user_name text        NOT NULL,
    note      text
);
CREATE INDEX calibrations_time ON calibrations (time DESC);
