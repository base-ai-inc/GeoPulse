-- Phase 3: job queue details.

ALTER TABLE jobs ADD COLUMN created_by  INTEGER REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE jobs ADD COLUMN concurrency INTEGER NOT NULL DEFAULT 4;
ALTER TABLE jobs ADD COLUMN check_types TEXT    NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN regions     TEXT    NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN started_at  INTEGER;

ALTER TABLE tasks ADD COLUMN region        TEXT NOT NULL DEFAULT 'central';
ALTER TABLE tasks ADD COLUMN result_status TEXT NOT NULL DEFAULT ''; -- ok | warn | fail | error once done
ALTER TABLE tasks ADD COLUMN summary       TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN started_at    INTEGER;

CREATE INDEX idx_tasks_queue ON tasks(status, id);
CREATE INDEX idx_jobs_time ON jobs(created_at);
