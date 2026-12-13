package store

import (
	"context"
	"database/sql"
)

// ExportResult is one check result joined with its target, for export.
type ExportResult struct {
	ID          int64
	CreatedAt   int64
	TargetID    int64
	TargetName  string
	Platform    string
	Kind        string
	URL         string
	Region      string
	PublicIP    string
	CheckType   string
	Status      string
	Summary     string
	HTTPCode    *int64
	LatencyMS   *int64
	DetailsJSON string
}

// EachResultSince calls fn for every result created at or after since,
// oldest first, without loading them all into memory.
func (s *Store) EachResultSince(ctx context.Context, since int64, fn func(ExportResult) error) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT r.id, r.created_at, r.target_id, t.display_name, t.platform, t.kind, t.url,
		r.region, COALESCE(r.public_ip, ''), r.check_type, r.status, COALESCE(r.summary, ''), r.http_code, r.latency_ms, r.details_json
		FROM check_results r JOIN targets t ON t.id = r.target_id
		WHERE r.created_at >= ? ORDER BY r.id`, since)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var e ExportResult
		var code, lat sql.NullInt64
		if err := rows.Scan(&e.ID, &e.CreatedAt, &e.TargetID, &e.TargetName, &e.Platform, &e.Kind, &e.URL,
			&e.Region, &e.PublicIP, &e.CheckType, &e.Status, &e.Summary, &code, &lat, &e.DetailsJSON); err != nil {
			return err
		}
		if code.Valid {
			e.HTTPCode = &code.Int64
		}
		if lat.Valid {
			e.LatencyMS = &lat.Int64
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return rows.Err()
}
