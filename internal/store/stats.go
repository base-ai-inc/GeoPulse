package store

import (
	"context"
	"database/sql"
)

type DashboardStats struct {
	Targets      int
	Checks24h    int
	Healthy24h   int
	Agents       int
	AgentsOnline int
}

// HealthyPct returns the share of ok results in the last 24h, or -1 if there are none.
func (d DashboardStats) HealthyPct() int {
	if d.Checks24h == 0 {
		return -1
	}
	return d.Healthy24h * 100 / d.Checks24h
}

func (s *Store) DashboardStats(ctx context.Context) (DashboardStats, error) {
	var d DashboardStats
	since := now() - 24*3600
	err := s.DB.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM targets WHERE enabled = 1),
		(SELECT COUNT(*) FROM check_results WHERE created_at >= ?),
		(SELECT COUNT(*) FROM check_results WHERE created_at >= ? AND status = 'ok'),
		(SELECT COUNT(*) FROM agents WHERE enabled = 1),
		(SELECT COUNT(*) FROM agents WHERE enabled = 1 AND status = 'online')`, since, since).
		Scan(&d.Targets, &d.Checks24h, &d.Healthy24h, &d.Agents, &d.AgentsOnline)
	return d, err
}

type TargetRow struct {
	ID          int64  `json:"id"`
	Platform    string `json:"platform"`
	Kind        string `json:"kind"`
	ExternalID  string `json:"external_id"`
	URL         string `json:"url"`
	DisplayName string `json:"display_name"`
	Tags        string `json:"tags"`
	Enabled     bool   `json:"enabled"`
	CreatedAt   int64  `json:"created_at"`
	LastChecked *int64 `json:"last_checked"`
	Status      string `json:"status"`  // latest result: ok | warn | fail | error | "" (never checked)
	Summary     string `json:"summary"` // latest result's issue summary
}

func (s *Store) ListTargets(ctx context.Context, onlyEnabled bool) ([]TargetRow, error) {
	q := `SELECT t.id, t.platform, t.kind, t.external_id, t.url, t.display_name, t.tags, t.enabled, t.created_at,
		r.created_at, COALESCE(r.status, ''), COALESCE(r.summary, '')
		FROM targets t
		LEFT JOIN check_results r ON r.id = (SELECT c.id FROM check_results c WHERE c.target_id = t.id ORDER BY c.created_at DESC, c.id DESC LIMIT 1)`
	if onlyEnabled {
		q += ` WHERE t.enabled = 1`
	}
	q += ` ORDER BY t.display_name COLLATE NOCASE, t.id`
	rows, err := s.DB.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TargetRow{}
	for rows.Next() {
		var t TargetRow
		var last sql.NullInt64
		if err := rows.Scan(&t.ID, &t.Platform, &t.Kind, &t.ExternalID, &t.URL, &t.DisplayName, &t.Tags, &t.Enabled, &t.CreatedAt, &last, &t.Status, &t.Summary); err != nil {
			return nil, err
		}
		if last.Valid {
			v := last.Int64
			t.LastChecked = &v
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

type RegionCount struct {
	Region   string `json:"region"`
	PublicIP string `json:"public_ip"`
	Checks   int    `json:"checks"`
	LastAt   int64  `json:"last_at"`
}

func (s *Store) ChecksByRegion(ctx context.Context, sinceUnix int64) ([]RegionCount, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT region, public_ip, COUNT(*), MAX(created_at)
		FROM check_results WHERE created_at >= ? GROUP BY region, public_ip ORDER BY region, public_ip`, sinceUnix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RegionCount{}
	for rows.Next() {
		var r RegionCount
		if err := rows.Scan(&r.Region, &r.PublicIP, &r.Checks, &r.LastAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
