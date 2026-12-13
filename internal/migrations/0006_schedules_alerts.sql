-- Phase 8: schedules and alerts.
-- The phase 1 schedules table was never used; it is replaced by one whose
-- scope is a list of targets, a tag, or every enabled target.

DROP TABLE schedules;

CREATE TABLE schedules (
    id          INTEGER PRIMARY KEY,
    name        TEXT    NOT NULL,
    scope       TEXT    NOT NULL CHECK (scope IN ('targets', 'tag', 'all')),
    tag         TEXT    NOT NULL DEFAULT '',
    cron        TEXT    NOT NULL,
    check_types TEXT    NOT NULL DEFAULT 'api',
    regions     TEXT    NOT NULL DEFAULT '',
    concurrency INTEGER NOT NULL DEFAULT 4,
    enabled     INTEGER NOT NULL DEFAULT 1,
    next_run_at INTEGER,
    last_run_at INTEGER,
    last_job_id INTEGER REFERENCES jobs(id) ON DELETE SET NULL,
    last_note   TEXT    NOT NULL DEFAULT '',
    created_by  INTEGER REFERENCES users(id) ON DELETE SET NULL,
    created_at  INTEGER NOT NULL
);
CREATE INDEX idx_schedules_due ON schedules(enabled, next_run_at);

CREATE TABLE schedule_targets (
    schedule_id INTEGER NOT NULL REFERENCES schedules(id) ON DELETE CASCADE,
    target_id   INTEGER NOT NULL REFERENCES targets(id) ON DELETE CASCADE,
    PRIMARY KEY (schedule_id, target_id)
);

ALTER TABLE jobs ADD COLUMN schedule_id INTEGER REFERENCES schedules(id) ON DELETE SET NULL;

-- Alert conditions as last seen, so an alert is sent only when one starts
-- (and, optionally, when it clears). subject is "target:<id>" or "cred:<id>".
CREATE TABLE alert_state (
    rule       TEXT    NOT NULL,
    subject    TEXT    NOT NULL,
    active     INTEGER NOT NULL,
    detail     TEXT    NOT NULL DEFAULT '',
    changed_at INTEGER NOT NULL,
    PRIMARY KEY (rule, subject)
);

ALTER TABLE alerts ADD COLUMN status TEXT NOT NULL DEFAULT 'sent'; -- sent | failed
ALTER TABLE alerts ADD COLUMN error  TEXT NOT NULL DEFAULT '';
ALTER TABLE alerts ADD COLUMN kind   TEXT NOT NULL DEFAULT 'start'; -- start | clear | test
CREATE INDEX idx_alerts_time ON alerts(sent_at);
