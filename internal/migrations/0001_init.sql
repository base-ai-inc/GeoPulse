-- GeoPulse initial schema. All timestamps are unix seconds (UTC).

CREATE TABLE users (
    id            INTEGER PRIMARY KEY,
    username      TEXT    NOT NULL UNIQUE COLLATE NOCASE,
    password_hash TEXT    NOT NULL,
    role          TEXT    NOT NULL CHECK (role IN ('admin', 'viewer')),
    created_at    INTEGER NOT NULL
);

-- Server-side sessions; only a SHA-256 of the cookie token is stored.
CREATE TABLE sessions (
    id_hash      TEXT    PRIMARY KEY,
    user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    csrf_token   TEXT    NOT NULL,
    ip           TEXT    NOT NULL DEFAULT '',
    user_agent   TEXT    NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL
);
CREATE INDEX idx_sessions_user ON sessions(user_id);
CREATE INDEX idx_sessions_expires ON sessions(expires_at);

CREATE TABLE settings (
    key             TEXT PRIMARY KEY,
    value_encrypted TEXT    NOT NULL,
    updated_at      INTEGER NOT NULL
);

CREATE TABLE credentials (
    id               INTEGER PRIMARY KEY,
    platform         TEXT    NOT NULL,
    label            TEXT    NOT NULL DEFAULT '',
    secret_encrypted TEXT    NOT NULL,
    meta_json        TEXT    NOT NULL DEFAULT '{}',
    expires_at       INTEGER,
    created_at       INTEGER NOT NULL
);
CREATE INDEX idx_credentials_platform ON credentials(platform);

CREATE TABLE targets (
    id           INTEGER PRIMARY KEY,
    platform     TEXT    NOT NULL,
    kind         TEXT    NOT NULL,
    external_id  TEXT    NOT NULL,
    url          TEXT    NOT NULL DEFAULT '',
    display_name TEXT    NOT NULL DEFAULT '',
    tags         TEXT    NOT NULL DEFAULT '',
    enabled      INTEGER NOT NULL DEFAULT 1,
    created_at   INTEGER NOT NULL,
    UNIQUE (platform, kind, external_id)
);

CREATE TABLE target_groups (
    id   INTEGER PRIMARY KEY,
    name TEXT NOT NULL UNIQUE
);

CREATE TABLE target_group_members (
    group_id  INTEGER NOT NULL REFERENCES target_groups(id) ON DELETE CASCADE,
    target_id INTEGER NOT NULL REFERENCES targets(id) ON DELETE CASCADE,
    PRIMARY KEY (group_id, target_id)
);

CREATE TABLE agents (
    id           INTEGER PRIMARY KEY,
    name         TEXT    NOT NULL,
    base_url     TEXT    NOT NULL UNIQUE,
    region       TEXT    NOT NULL DEFAULT '',
    public_ip    TEXT    NOT NULL DEFAULT '',
    country      TEXT    NOT NULL DEFAULT '',
    city         TEXT    NOT NULL DEFAULT '',
    version      TEXT    NOT NULL DEFAULT '',
    status       TEXT    NOT NULL DEFAULT 'unknown', -- unknown | online | sleeping | down
    enabled      INTEGER NOT NULL DEFAULT 1,
    last_seen_at INTEGER
);

CREATE TABLE schedules (
    id          INTEGER PRIMARY KEY,
    target_id   INTEGER REFERENCES targets(id) ON DELETE CASCADE,
    group_id    INTEGER REFERENCES target_groups(id) ON DELETE CASCADE,
    cron        TEXT    NOT NULL,
    check_types TEXT    NOT NULL DEFAULT '',
    regions     TEXT    NOT NULL DEFAULT '',
    enabled     INTEGER NOT NULL DEFAULT 1,
    CHECK (target_id IS NOT NULL OR group_id IS NOT NULL)
);

CREATE TABLE jobs (
    id          INTEGER PRIMARY KEY,
    source      TEXT    NOT NULL, -- manual | schedule | retry
    status      TEXT    NOT NULL DEFAULT 'queued',
    created_at  INTEGER NOT NULL,
    finished_at INTEGER
);

CREATE TABLE tasks (
    id          INTEGER PRIMARY KEY,
    job_id      INTEGER NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
    target_id   INTEGER NOT NULL REFERENCES targets(id) ON DELETE CASCADE,
    agent_id    INTEGER REFERENCES agents(id) ON DELETE SET NULL,
    check_type  TEXT    NOT NULL,
    status      TEXT    NOT NULL DEFAULT 'queued', -- queued | running | done | failed | skipped
    attempts    INTEGER NOT NULL DEFAULT 0,
    error       TEXT    NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    finished_at INTEGER
);
CREATE INDEX idx_tasks_job ON tasks(job_id);
CREATE INDEX idx_tasks_status ON tasks(status);

CREATE TABLE check_results (
    id              INTEGER PRIMARY KEY,
    task_id         INTEGER REFERENCES tasks(id) ON DELETE SET NULL,
    target_id       INTEGER NOT NULL REFERENCES targets(id) ON DELETE CASCADE,
    agent_id        INTEGER REFERENCES agents(id) ON DELETE SET NULL,
    region          TEXT    NOT NULL DEFAULT 'central',
    public_ip       TEXT    NOT NULL DEFAULT '',
    check_type      TEXT    NOT NULL,
    status          TEXT    NOT NULL, -- ok | warn | fail | error
    http_code       INTEGER,
    latency_ms      INTEGER,
    details_json    TEXT    NOT NULL DEFAULT '{}',
    screenshot_path TEXT    NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL
);
CREATE INDEX idx_results_target_time ON check_results(target_id, created_at);
CREATE INDEX idx_results_time ON check_results(created_at);
CREATE INDEX idx_results_floor ON check_results(target_id, region, check_type, created_at);

CREATE TABLE alerts (
    id           INTEGER PRIMARY KEY,
    rule         TEXT    NOT NULL,
    target_id    INTEGER REFERENCES targets(id) ON DELETE SET NULL,
    payload_json TEXT    NOT NULL DEFAULT '{}',
    sent_at      INTEGER NOT NULL,
    channel      TEXT    NOT NULL
);

CREATE TABLE audit_log (
    id           INTEGER PRIMARY KEY,
    user_id      INTEGER REFERENCES users(id) ON DELETE SET NULL,
    action       TEXT    NOT NULL,
    details_json TEXT    NOT NULL DEFAULT '{}',
    created_at   INTEGER NOT NULL
);
CREATE INDEX idx_audit_time ON audit_log(created_at);
