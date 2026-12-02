-- Bag and GC samples and their lab / GC results (M6, PLAN.md §9).

CREATE TABLE samples (
    id            text        PRIMARY KEY,   -- e.g. BS-261202-003, on the label
    kind          text        NOT NULL,      -- bag, gc
    point_id      text        NOT NULL,
    bank_id       text        NOT NULL,
    state         text        NOT NULL,      -- routing, filled, analysing, resulted, cancelled
    requested_by  text        NOT NULL,
    requested_at  timestamptz NOT NULL,
    filled_by     text        NOT NULL DEFAULT '',
    filled_at     timestamptz,               -- PLC time: when the bag was filled / the GC drew it
    at_fill       jsonb,                     -- the point's reported values at fill (analyser provenance kept)
    note          text        NOT NULL DEFAULT '',
    cancel_reason text        NOT NULL DEFAULT ''
);
CREATE INDEX samples_point ON samples (point_id, requested_at DESC);

CREATE TABLE lab_results (
    id          bigserial   PRIMARY KEY,
    sample_id   text        NOT NULL REFERENCES samples (id),
    source      text        NOT NULL,        -- lab, gc_direct
    lab_id      text        NOT NULL DEFAULT '',
    analysed_at timestamptz NOT NULL,
    gases       jsonb       NOT NULL,        -- only what was reported: h2_pct, co_ppm, co2_pct, ch4_pct, o2_pct, n2_pct, c2h4_ppm, c2h6_ppm, ar_pct
    entered_by  text        NOT NULL,
    entered_at  timestamptz NOT NULL,
    import_file text        NOT NULL DEFAULT '',
    note        text        NOT NULL DEFAULT ''
);
CREATE INDEX lab_results_sample ON lab_results (sample_id);
