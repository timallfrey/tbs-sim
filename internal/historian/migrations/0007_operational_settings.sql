-- Operational settings (M5.6, PLAN.md §15.1): changes operators make in the
-- HMI on top of the active config package (point enable/priority, alarm
-- levels within engineered limits), and the requests that need a second
-- person's approval.

CREATE TABLE op_settings (
    key     text        PRIMARY KEY,   -- e.g. point/P05/enabled, alarm/default/co_ppm/warning
    value   jsonb       NOT NULL,
    set_by  text        NOT NULL,
    set_at  timestamptz NOT NULL,
    reason  text        NOT NULL
);

CREATE TABLE op_requests (
    id           bigserial   PRIMARY KEY,
    key          text        NOT NULL,
    old_value    jsonb,
    new_value    jsonb       NOT NULL,
    reason       text        NOT NULL,
    requested_by text        NOT NULL,
    requested_at timestamptz NOT NULL,
    state        text        NOT NULL,  -- pending, applied, rejected, cancelled, expired
    decided_by   text        NOT NULL DEFAULT '',
    decided_at   timestamptz,
    note         text        NOT NULL DEFAULT ''
);
CREATE INDEX op_requests_time ON op_requests (requested_at DESC);
