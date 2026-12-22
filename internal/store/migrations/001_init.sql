CREATE TABLE robots (
    id           INTEGER PRIMARY KEY,
    name         TEXT    NOT NULL UNIQUE,
    description  TEXT    NOT NULL DEFAULT '',
    secret_hash  BLOB    NOT NULL,
    disabled     INTEGER NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL,
    last_used_at INTEGER
);

CREATE TABLE robot_permissions (
    robot_id     INTEGER NOT NULL REFERENCES robots (id) ON DELETE CASCADE,
    repo_pattern TEXT    NOT NULL,
    actions      TEXT    NOT NULL, -- comma list of pull,push,delete
    PRIMARY KEY (robot_id, repo_pattern)
);

-- Distribution notifications we have processed, deduplicated by event id.
CREATE TABLE events (
    id         TEXT    PRIMARY KEY,
    at         INTEGER NOT NULL,
    action     TEXT    NOT NULL,
    repository TEXT    NOT NULL,
    digest     TEXT    NOT NULL DEFAULT '',
    media_type TEXT    NOT NULL DEFAULT '',
    tag        TEXT    NOT NULL DEFAULT '',
    size       INTEGER NOT NULL DEFAULT 0,
    addr       TEXT    NOT NULL DEFAULT '',
    user_agent TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX events_by_repo ON events (repository, at);

CREATE TABLE manifests (
    repository     TEXT    NOT NULL,
    digest         TEXT    NOT NULL,
    media_type     TEXT    NOT NULL,
    size           INTEGER NOT NULL,
    -- 0 when the manifest could not be parsed: GC must treat its blobs as unknown and keep them.
    refs_parsed    INTEGER NOT NULL DEFAULT 1,
    pushed_at      INTEGER NOT NULL,
    last_pulled_at INTEGER,
    PRIMARY KEY (repository, digest)
);

CREATE TABLE tags (
    repository     TEXT    NOT NULL,
    tag            TEXT    NOT NULL,
    digest         TEXT    NOT NULL,
    pushed_at      INTEGER NOT NULL,
    last_pulled_at INTEGER,
    PRIMARY KEY (repository, tag)
);
CREATE INDEX tags_by_digest ON tags (repository, digest);

-- What each manifest points at: config, layer, child manifest (indexes) or subject (referrers).
CREATE TABLE manifest_refs (
    repository      TEXT    NOT NULL,
    manifest_digest TEXT    NOT NULL,
    ref_digest      TEXT    NOT NULL,
    ref_kind        TEXT    NOT NULL,
    media_type      TEXT    NOT NULL DEFAULT '',
    size            INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (repository, manifest_digest, ref_digest)
);
CREATE INDEX manifest_refs_by_ref ON manifest_refs (ref_digest);

-- Every config/layer blob we know about. status is used by GC (live, deleting).
CREATE TABLE blobs (
    digest        TEXT    PRIMARY KEY,
    size          INTEGER NOT NULL,
    status        TEXT    NOT NULL DEFAULT 'live',
    first_seen_at INTEGER NOT NULL
);
