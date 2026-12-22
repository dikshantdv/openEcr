-- Settings changed from the web UI. One JSON document per section; a missing row means
-- the section still uses the values from environment variables.
CREATE TABLE settings (
    section    TEXT    PRIMARY KEY,
    value      TEXT    NOT NULL,
    updated_at INTEGER NOT NULL,
    updated_by TEXT    NOT NULL DEFAULT ''
);
