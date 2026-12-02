-- Signed config packages (M5.5, PLAN.md §15): every imported package, its
-- review state, and which one is active. The package bytes are kept so the
-- server can re-verify the active one at every start and roll back to any.

CREATE TABLE config_packages (
    id              bigserial   PRIMARY KEY,
    hash            text        NOT NULL UNIQUE,  -- sha256 of the package bytes
    site_id         text        NOT NULL,
    config_version  integer     NOT NULL,
    design          text        NOT NULL,
    program_version integer     NOT NULL,
    params_checksum text        NOT NULL,
    key_id          text        NOT NULL,
    note            text        NOT NULL DEFAULT '',
    state           text        NOT NULL,         -- imported, approved, active, superseded
    imported_by     text        NOT NULL,
    imported_at     timestamptz NOT NULL,
    approved_by     text        NOT NULL DEFAULT '',
    approved_at     timestamptz,
    activated_by    text        NOT NULL DEFAULT '',
    activated_at    timestamptz,
    manifest        jsonb       NOT NULL,
    data            bytea       NOT NULL
);

-- At most one active package.
CREATE UNIQUE INDEX config_packages_one_active ON config_packages (state) WHERE state = 'active';
