-- Your own note on a VPN connection (a location-change entry in the audit
-- log), e.g. the VPN app's server name "Proton US-MI#7". Kept apart from the
-- audit log, which is never edited; removed with its entry.
CREATE TABLE location_notes (
    audit_id   INTEGER PRIMARY KEY REFERENCES audit_log(id) ON DELETE CASCADE,
    note       TEXT    NOT NULL,
    updated_at INTEGER NOT NULL
);
