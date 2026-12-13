-- Phase 4: region agents.

ALTER TABLE agents ADD COLUMN auto_sleep   INTEGER NOT NULL DEFAULT 0; -- e.g. Fly Machines: never woken by health pings
ALTER TABLE agents ADD COLUMN render       INTEGER NOT NULL DEFAULT 0; -- has a render worker
ALTER TABLE agents ADD COLUMN allow_headed INTEGER NOT NULL DEFAULT 0; -- may open a visible browser window
ALTER TABLE agents ADD COLUMN last_error   TEXT    NOT NULL DEFAULT '';
ALTER TABLE agents ADD COLUMN created_at   INTEGER NOT NULL DEFAULT 0;

ALTER TABLE jobs ADD COLUMN headed INTEGER NOT NULL DEFAULT 0;

CREATE INDEX idx_tasks_agent ON tasks(agent_id, status);
