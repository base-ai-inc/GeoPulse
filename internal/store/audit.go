package store

import (
	"context"
	"database/sql"
	"encoding/json"
)

type AuditEntry struct {
	ID        int64
	Username  string
	Action    string
	Details   string
	CreatedAt int64
}

// Audit records an admin-relevant event. userID 0 means "no user" (e.g. failed login).
func (s *Store) Audit(ctx context.Context, userID int64, action string, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	b, err := json.Marshal(details)
	if err != nil {
		return err
	}
	var uid sql.NullInt64
	if userID > 0 {
		uid = sql.NullInt64{Int64: userID, Valid: true}
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO audit_log(user_id, action, details_json, created_at) VALUES(?, ?, ?, ?)`,
		uid, action, string(b), now())
	return err
}

// ListAudit returns the newest entries, only those with the given action
// unless action is "".
func (s *Store) ListAudit(ctx context.Context, limit int, action string) ([]AuditEntry, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT a.id, COALESCE(u.username, ''), a.action, a.details_json, a.created_at
		FROM audit_log a LEFT JOIN users u ON u.id = a.user_id
		WHERE ? = '' OR a.action = ? ORDER BY a.id DESC LIMIT ?`, action, action, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.ID, &e.Username, &e.Action, &e.Details, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// AuditActionCount is how many entries an action has.
type AuditActionCount struct {
	Action string
	Count  int64
}

// AuditActions lists the actions in the log with their counts, by name.
func (s *Store) AuditActions(ctx context.Context) ([]AuditActionCount, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT action, COUNT(*) FROM audit_log GROUP BY action ORDER BY action`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditActionCount
	for rows.Next() {
		var a AuditActionCount
		if err := rows.Scan(&a.Action, &a.Count); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
