CREATE TABLE users (
    id              INTEGER PRIMARY KEY,
    username        TEXT    NOT NULL UNIQUE,
    email           TEXT    NOT NULL DEFAULT '',
    password_hash   BLOB,            -- bcrypt; NULL for OIDC-only users
    cli_secret_hash BLOB,            -- sha256 of the docker-login secret for OIDC users
    oidc_subject    TEXT    UNIQUE,  -- issuer + "|" + sub
    is_admin        INTEGER NOT NULL DEFAULT 0,
    disabled        INTEGER NOT NULL DEFAULT 0,
    created_at      INTEGER NOT NULL,
    last_login_at   INTEGER
);

CREATE TABLE sessions (
    id_hash    BLOB    PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    csrf       TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL
);

CREATE TABLE projects (
    id                INTEGER PRIMARY KEY,
    name              TEXT    NOT NULL UNIQUE,
    kind              TEXT    NOT NULL DEFAULT 'local', -- local | proxy
    proxy_cache       TEXT    NOT NULL DEFAULT '',      -- configured cache name for proxy projects
    quota_bytes       INTEGER NOT NULL DEFAULT 0,       -- 0 = unlimited
    block_severity    TEXT    NOT NULL DEFAULT '',      -- '' (off), LOW, MEDIUM, HIGH, CRITICAL
    block_unscanned   INTEGER NOT NULL DEFAULT 0,
    require_signature INTEGER NOT NULL DEFAULT 0,
    cosign_public_key TEXT    NOT NULL DEFAULT '',
    created_at        INTEGER NOT NULL
);

CREATE TABLE project_members (
    project_id INTEGER NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role       TEXT    NOT NULL, -- admin | maintainer | developer | guest
    PRIMARY KEY (project_id, user_id)
);

CREATE TABLE retention_policies (
    id             INTEGER PRIMARY KEY,
    name           TEXT    NOT NULL UNIQUE,
    repo_pattern   TEXT    NOT NULL,
    enabled        INTEGER NOT NULL DEFAULT 1,
    rules          TEXT    NOT NULL, -- JSON array of keep rules
    untagged_grace INTEGER NOT NULL DEFAULT 0, -- seconds; 0 = leave pre-existing untagged manifests alone
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL
);

CREATE TABLE immutable_rules (
    id           INTEGER PRIMARY KEY,
    repo_pattern TEXT    NOT NULL,
    tag_regex    TEXT    NOT NULL,
    created_at   INTEGER NOT NULL
);

CREATE TABLE webhooks (
    id         INTEGER PRIMARY KEY,
    name       TEXT    NOT NULL,
    project_id INTEGER REFERENCES projects (id) ON DELETE CASCADE, -- NULL = all projects
    url        TEXT    NOT NULL,
    secret     TEXT    NOT NULL DEFAULT '',
    events     TEXT    NOT NULL, -- comma list
    enabled    INTEGER NOT NULL DEFAULT 1,
    created_at INTEGER NOT NULL
);

CREATE TABLE webhook_deliveries (
    id              INTEGER PRIMARY KEY,
    webhook_id      INTEGER NOT NULL REFERENCES webhooks (id) ON DELETE CASCADE,
    event           TEXT    NOT NULL,
    payload         TEXT    NOT NULL,
    status          TEXT    NOT NULL DEFAULT 'pending', -- pending | delivered | failed
    attempts        INTEGER NOT NULL DEFAULT 0,
    response_code   INTEGER NOT NULL DEFAULT 0,
    error           TEXT    NOT NULL DEFAULT '',
    next_attempt_at INTEGER NOT NULL,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);
CREATE INDEX webhook_deliveries_due ON webhook_deliveries (status, next_attempt_at);

CREATE TABLE audit_log (
    id       INTEGER PRIMARY KEY,
    at       INTEGER NOT NULL,
    actor    TEXT    NOT NULL,
    action   TEXT    NOT NULL,
    resource TEXT    NOT NULL,
    detail   TEXT    NOT NULL DEFAULT '',
    addr     TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX audit_log_by_at ON audit_log (at);

CREATE TABLE scans (
    digest       TEXT    PRIMARY KEY,
    repository   TEXT    NOT NULL, -- where the scanner fetches it from
    status       TEXT    NOT NULL, -- pending | running | done | failed
    critical     INTEGER NOT NULL DEFAULT 0,
    high         INTEGER NOT NULL DEFAULT 0,
    medium       INTEGER NOT NULL DEFAULT 0,
    low          INTEGER NOT NULL DEFAULT 0,
    unknown      INTEGER NOT NULL DEFAULT 0,
    report       TEXT    NOT NULL DEFAULT '[]',
    error        TEXT    NOT NULL DEFAULT '',
    attempts     INTEGER NOT NULL DEFAULT 0,
    requested_at INTEGER NOT NULL,
    started_at   INTEGER,
    finished_at  INTEGER
);
CREATE INDEX scans_queue ON scans (status, requested_at);

-- Blobs chosen by a GC run. While a row exists the gateway hides the blob from clients
-- so they upload it again instead of relying on it.
CREATE TABLE gc_candidates (
    digest    TEXT    PRIMARY KEY,
    size      INTEGER NOT NULL,
    status    TEXT    NOT NULL, -- deleting | sweeping
    run_id    INTEGER NOT NULL,
    marked_at INTEGER NOT NULL
);

CREATE TABLE jobs (
    id          INTEGER PRIMARY KEY,
    kind        TEXT    NOT NULL, -- gc | retention
    dry_run     INTEGER NOT NULL,
    status      TEXT    NOT NULL, -- running | done | failed
    started_at  INTEGER NOT NULL,
    finished_at INTEGER,
    summary     TEXT    NOT NULL DEFAULT '{}', -- JSON counters
    report      TEXT    NOT NULL DEFAULT '[]', -- JSON items (retention plan)
    error       TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX jobs_by_kind ON jobs (kind, started_at);

CREATE TABLE locks (
    name       TEXT    PRIMARY KEY,
    holder     TEXT    NOT NULL,
    expires_at INTEGER NOT NULL
);
