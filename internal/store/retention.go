package store

import (
	"context"
	"fmt"
	"strconv"

	"geopulse/internal/crypto"
)

// Retention says how long history is kept. The audit log is kept for
// AuditDays regardless (it records admin changes, so it isn't user-tunable
// below that).
type Retention struct {
	ResultsDays     int // check results, finished runs and sent alerts
	ScreenshotsDays int // screenshot files (the result rows stay)
}

const (
	AuditDays          = 365
	MinResultsDays     = 7
	MaxResultsDays     = 3650
	DefaultResultsDays = 90
	DefaultShotsDays   = 30
)

func DefaultRetention() Retention {
	return Retention{ResultsDays: DefaultResultsDays, ScreenshotsDays: DefaultShotsDays}
}

func (r Retention) Validate() error {
	switch {
	case r.ResultsDays < MinResultsDays || r.ResultsDays > MaxResultsDays:
		return fmt.Errorf("keep results between %d and %d days", MinResultsDays, MaxResultsDays)
	case r.ScreenshotsDays < 1 || r.ScreenshotsDays > r.ResultsDays:
		return fmt.Errorf("keep screenshots between 1 day and as long as results (%d days)", r.ResultsDays)
	}
	return nil
}

var retentionKeys = []struct {
	key string
	get func(*Retention) *int
}{
	{"retention.results_days", func(r *Retention) *int { return &r.ResultsDays }},
	{"retention.screenshots_days", func(r *Retention) *int { return &r.ScreenshotsDays }},
}

// GetRetention reads the settings; anything invalid falls back to defaults.
func (s *Store) GetRetention(ctx context.Context, box *crypto.Box) (Retention, error) {
	r := DefaultRetention()
	for _, k := range retentionKeys {
		v, ok, err := s.GetSetting(ctx, box, k.key)
		if err != nil {
			return r, err
		}
		if ok {
			if n, err := strconv.Atoi(v); err == nil {
				*k.get(&r) = n
			}
		}
	}
	if r.Validate() != nil {
		return DefaultRetention(), nil
	}
	return r, nil
}

func (s *Store) SaveRetention(ctx context.Context, box *crypto.Box, r Retention) error {
	if err := r.Validate(); err != nil {
		return err
	}
	for _, k := range retentionKeys {
		if err := s.SetSetting(ctx, box, k.key, strconv.Itoa(*k.get(&r))); err != nil {
			return err
		}
	}
	return nil
}

// Screenshot is a stored screenshot file of a result.
type Screenshot struct {
	ResultID int64
	Path     string
}

// ScreenshotsBefore lists screenshot files of results older than cutoff.
func (s *Store) ScreenshotsBefore(ctx context.Context, cutoff int64, limit int) ([]Screenshot, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, screenshot_path FROM check_results
		WHERE created_at < ? AND screenshot_path <> '' ORDER BY id LIMIT ?`, cutoff, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Screenshot
	for rows.Next() {
		var sc Screenshot
		if err := rows.Scan(&sc.ResultID, &sc.Path); err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

// ClearScreenshots forgets the screenshot paths of these results.
func (s *Store) ClearScreenshots(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	q, args := inClause(`UPDATE check_results SET screenshot_path = '' WHERE id IN (%s)`, ids)
	_, err := s.DB.ExecContext(ctx, q, args...)
	return err
}

// ScreenshotReferenced reports whether a result still points at rel.
func (s *Store) ScreenshotReferenced(ctx context.Context, rel string) (bool, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM check_results WHERE screenshot_path = ?`, rel).Scan(&n)
	return n > 0, err
}

// PruneCounts is what one retention pass removed.
type PruneCounts struct {
	Results     int64 `json:"results"`
	Screenshots int64 `json:"screenshots"`
	Jobs        int64 `json:"jobs"`
	Alerts      int64 `json:"alerts"`
	Audit       int64 `json:"audit"`
	Sessions    int64 `json:"sessions"`
}

func (c PruneCounts) Total() int64 {
	return c.Results + c.Screenshots + c.Jobs + c.Alerts + c.Audit + c.Sessions
}

func (s *Store) exec(ctx context.Context, q string, args ...any) (int64, error) {
	res, err := s.DB.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// DeleteResultsBefore removes check results older than cutoff. Callers delete
// their screenshot files first.
func (s *Store) DeleteResultsBefore(ctx context.Context, cutoff int64) (int64, error) {
	return s.exec(ctx, `DELETE FROM check_results WHERE created_at < ?`, cutoff)
}

// DeleteJobsBefore removes finished runs (and their tasks) older than cutoff.
// A run with any queued or running task is never removed.
func (s *Store) DeleteJobsBefore(ctx context.Context, cutoff int64) (int64, error) {
	return s.exec(ctx, `DELETE FROM jobs WHERE created_at < ? AND status NOT IN ('queued', 'running')
		AND NOT EXISTS (SELECT 1 FROM tasks t WHERE t.job_id = jobs.id AND t.status IN ('queued', 'running'))`, cutoff)
}

func (s *Store) DeleteAlertsBefore(ctx context.Context, cutoff int64) (int64, error) {
	return s.exec(ctx, `DELETE FROM alerts WHERE sent_at < ?`, cutoff)
}

func (s *Store) DeleteAuditBefore(ctx context.Context, cutoff int64) (int64, error) {
	return s.exec(ctx, `DELETE FROM audit_log WHERE created_at < ?`, cutoff)
}

// DataStats is the size of the history, for Admin → Data.
type DataStats struct {
	Results     int64
	Screenshots int64
	Jobs        int64
	Alerts      int64
	Audit       int64
	Oldest      *int64 // oldest result
	DBBytes     int64
}

func (s *Store) DataStats(ctx context.Context) (DataStats, error) {
	var d DataStats
	for _, q := range []struct {
		sql string
		dst *int64
	}{
		{`SELECT COUNT(*) FROM check_results`, &d.Results},
		{`SELECT COUNT(*) FROM check_results WHERE screenshot_path <> ''`, &d.Screenshots},
		{`SELECT COUNT(*) FROM jobs`, &d.Jobs},
		{`SELECT COUNT(*) FROM alerts`, &d.Alerts},
		{`SELECT COUNT(*) FROM audit_log`, &d.Audit},
		{`SELECT page_count * page_size FROM pragma_page_count(), pragma_page_size()`, &d.DBBytes},
	} {
		if err := s.DB.QueryRowContext(ctx, q.sql).Scan(q.dst); err != nil {
			return d, err
		}
	}
	var oldest *int64
	if err := s.DB.QueryRowContext(ctx, `SELECT MIN(created_at) FROM check_results`).Scan(&oldest); err != nil {
		return d, err
	}
	d.Oldest = oldest
	return d, nil
}

// BackupTo writes a consistent copy of the whole database to path (which
// must not exist) with VACUUM INTO, safe while the server is running.
func (s *Store) BackupTo(ctx context.Context, path string) error {
	_, err := s.DB.ExecContext(ctx, `VACUUM INTO ?`, path)
	return err
}
