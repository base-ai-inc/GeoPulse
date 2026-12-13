package store

import (
	"context"
	"database/sql"
	"errors"
)

type CheckResult struct {
	ID             int64  `json:"id"`
	TaskID         *int64 `json:"task_id,omitempty"`
	TargetID       int64  `json:"target_id"`
	AgentID        *int64 `json:"agent_id,omitempty"`
	Region         string `json:"region"`
	PublicIP       string `json:"public_ip"`
	CheckType      string `json:"check_type"`
	Status         string `json:"status"` // ok | warn | fail | error
	Summary        string `json:"summary"`
	HTTPCode       *int   `json:"http_code,omitempty"`
	LatencyMS      *int   `json:"latency_ms,omitempty"`
	DetailsJSON    string `json:"-"`
	ScreenshotPath string `json:"screenshot_path,omitempty"`
	CreatedAt      int64  `json:"created_at"`
}

func (s *Store) InsertResult(ctx context.Context, r CheckResult) (int64, error) {
	if r.Region == "" {
		r.Region = "central"
	}
	if r.DetailsJSON == "" {
		r.DetailsJSON = "{}"
	}
	if r.CreatedAt == 0 {
		r.CreatedAt = now()
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO check_results(task_id, target_id, agent_id, region, public_ip, check_type, status, summary,
		http_code, latency_ms, details_json, screenshot_path, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.TaskID, r.TargetID, r.AgentID, r.Region, r.PublicIP, r.CheckType, r.Status, r.Summary,
		r.HTTPCode, r.LatencyMS, r.DetailsJSON, r.ScreenshotPath, r.CreatedAt)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

const resultCols = `id, task_id, target_id, agent_id, region, public_ip, check_type, status, summary, http_code, latency_ms, details_json, screenshot_path, created_at`

func scanResult(row scanner) (*CheckResult, error) {
	var r CheckResult
	var task, agent sql.NullInt64
	var code, lat sql.NullInt64
	if err := row.Scan(&r.ID, &task, &r.TargetID, &agent, &r.Region, &r.PublicIP, &r.CheckType, &r.Status, &r.Summary,
		&code, &lat, &r.DetailsJSON, &r.ScreenshotPath, &r.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if task.Valid {
		r.TaskID = &task.Int64
	}
	if agent.Valid {
		r.AgentID = &agent.Int64
	}
	if code.Valid {
		v := int(code.Int64)
		r.HTTPCode = &v
	}
	if lat.Valid {
		v := int(lat.Int64)
		r.LatencyMS = &v
	}
	return &r, nil
}

func (s *Store) LatestResult(ctx context.Context, targetID int64, checkType string) (*CheckResult, error) {
	return scanResult(s.DB.QueryRowContext(ctx, `SELECT `+resultCols+` FROM check_results
		WHERE target_id = ? AND check_type = ? ORDER BY created_at DESC, id DESC LIMIT 1`, targetID, checkType))
}

func (s *Store) ResultsForTarget(ctx context.Context, targetID int64, limit int) ([]CheckResult, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+resultCols+` FROM check_results WHERE target_id = ?
		ORDER BY created_at DESC, id DESC LIMIT ?`, targetID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CheckResult
	for rows.Next() {
		r, err := scanResult(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// LastCheckAt is the newest result time for target+region+check type (0 if none).
// Used for the minimum re-check interval. Results with status "error" (the
// check itself failed, e.g. network or quota) don't count, so a failed check
// can be retried; real outcomes (ok/warn/fail) do.
func (s *Store) LastCheckAt(ctx context.Context, targetID int64, region, checkType string) (int64, error) {
	var t sql.NullInt64
	err := s.DB.QueryRowContext(ctx, `SELECT MAX(created_at) FROM check_results WHERE target_id = ? AND region = ? AND check_type = ? AND status <> 'error'`,
		targetID, region, checkType).Scan(&t)
	return t.Int64, err
}
