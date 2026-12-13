-- geopulse:foreign-keys-off
-- Phase 5: one Fly.io app serves every region from the same https://<app>.fly.dev
-- address, so an agent is now (base_url, route_region). route_region is sent as
-- the Fly-Prefer-Region header; it is empty for agents with their own address.

CREATE TABLE agents_new (
    id           INTEGER PRIMARY KEY,
    name         TEXT    NOT NULL,
    base_url     TEXT    NOT NULL,
    route_region TEXT    NOT NULL DEFAULT '',
    region       TEXT    NOT NULL DEFAULT '',
    public_ip    TEXT    NOT NULL DEFAULT '',
    country      TEXT    NOT NULL DEFAULT '',
    city         TEXT    NOT NULL DEFAULT '',
    version      TEXT    NOT NULL DEFAULT '',
    status       TEXT    NOT NULL DEFAULT 'unknown', -- unknown | online | sleeping | down
    enabled      INTEGER NOT NULL DEFAULT 1,
    last_seen_at INTEGER,
    auto_sleep   INTEGER NOT NULL DEFAULT 0,
    render       INTEGER NOT NULL DEFAULT 0,
    allow_headed INTEGER NOT NULL DEFAULT 0,
    last_error   TEXT    NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL DEFAULT 0,
    UNIQUE (base_url, route_region)
);

INSERT INTO agents_new (id, name, base_url, route_region, region, public_ip, country, city, version, status, enabled,
                        last_seen_at, auto_sleep, render, allow_headed, last_error, created_at)
SELECT id, name, base_url, '', region, public_ip, country, city, version, status, enabled,
       last_seen_at, auto_sleep, render, allow_headed, last_error, created_at
FROM agents;

DROP TABLE agents;
ALTER TABLE agents_new RENAME TO agents;
