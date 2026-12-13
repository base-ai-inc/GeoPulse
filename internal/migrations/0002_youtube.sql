-- Phase 2: quota tracking, target metadata, result summaries.

CREATE TABLE quota_usage (
    day      TEXT    NOT NULL, -- YYYY-MM-DD in the platform's quota day (YouTube: America/Los_Angeles)
    platform TEXT    NOT NULL,
    units    INTEGER NOT NULL DEFAULT 0,
    calls    INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (day, platform)
);

ALTER TABLE targets ADD COLUMN meta_json TEXT NOT NULL DEFAULT '{}';
ALTER TABLE check_results ADD COLUMN summary TEXT NOT NULL DEFAULT '';
