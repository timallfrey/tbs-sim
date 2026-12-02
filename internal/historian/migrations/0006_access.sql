-- Site access (M5.6, PLAN.md §18): the role hierarchy, PIN resets and
-- approved stations.

-- M5 roles onto the new ones: operate → technician, configure → site_admin,
-- admin → engineer; view is now nobody (viewing needs no login).
UPDATE users SET roles = COALESCE((
    SELECT array_agg(DISTINCT CASE r WHEN 'operate' THEN 'technician' WHEN 'configure' THEN 'site_admin' WHEN 'admin' THEN 'engineer' ELSE r END)
    FROM unnest(roles) AS r WHERE r <> 'view'), '{}');

-- Set after a reset: the user must choose their own PIN before doing anything.
ALTER TABLE users ADD COLUMN must_change_pin boolean NOT NULL DEFAULT false;

-- Stations approved for control actions (PLAN.md §18). The browser holds a
-- random token in a cookie; only its hash is stored.
CREATE TABLE stations (
    id          serial      PRIMARY KEY,
    name        text        NOT NULL,
    token_hash  text        NOT NULL UNIQUE,
    approved_by text        NOT NULL,
    approved_at timestamptz NOT NULL,
    revoked_at  timestamptz
);
