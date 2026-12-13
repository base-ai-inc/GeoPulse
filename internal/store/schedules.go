package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
)

// Schedule scopes.
const (
	ScopeTargets = "targets" // the targets listed in schedule_targets
	ScopeTag     = "tag"     // every enabled target carrying Tag when it fires
	ScopeAll     = "all"     // every enabled target when it fires
)

type Schedule struct {
	ID          int64   `json:"id"`
	Name        string  `json:"name"`
	Scope       string  `json:"scope"`
	Tag         string  `json:"tag"`
	Cron        string  `json:"cron"`
	CheckTypes  string  `json:"check_types"`
	Regions     string  `json:"regions"`
	Concurrency int     `json:"concurrency"`
	Enabled     bool    `json:"enabled"`
	NextRunAt   *int64  `json:"next_run_at,omitempty"`
	LastRunAt   *int64  `json:"last_run_at,omitempty"`
	LastJobID   *int64  `json:"last_job_id,omitempty"`
	LastNote    string  `json:"last_note"`
	CreatedBy   *int64  `json:"created_by,omitempty"`
	CreatedAt   int64   `json:"created_at"`
	TargetIDs   []int64 `json:"target_ids,omitempty"` // ScopeTargets only
	LastJob     *Job    `json:"last_job,omitempty"`   // filled by ListSchedules
}

const scheduleCols = `id, name, scope, tag, cron, check_types, regions, concurrency, enabled, next_run_at, last_run_at, last_job_id, last_note, created_by, created_at`

func scanSchedule(row scanner) (*Schedule, error) {
	var s Schedule
	var next, last, job, by sql.NullInt64
	if err := row.Scan(&s.ID, &s.Name, &s.Scope, &s.Tag, &s.Cron, &s.CheckTypes, &s.Regions, &s.Concurrency, &s.Enabled,
		&next, &last, &job, &s.LastNote, &by, &s.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	s.NextRunAt, s.LastRunAt, s.LastJobID, s.CreatedBy = nullInt(next), nullInt(last), nullInt(job), nullInt(by)
	return &s, nil
}

func nullInt(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

// SaveSchedule inserts (ID 0) or updates a schedule and, for ScopeTargets,
// replaces its target list.
func (s *Store) SaveSchedule(ctx context.Context, sc Schedule) (int64, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	id := sc.ID
	if id == 0 {
		res, err := tx.ExecContext(ctx, `INSERT INTO schedules(name, scope, tag, cron, check_types, regions, concurrency, enabled, next_run_at, created_by, created_at)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sc.Name, sc.Scope, sc.Tag, sc.Cron, sc.CheckTypes, sc.Regions, sc.Concurrency, sc.Enabled, sc.NextRunAt, sc.CreatedBy, now())
		if err != nil {
			return 0, err
		}
		if id, err = res.LastInsertId(); err != nil {
			return 0, err
		}
	} else {
		res, err := tx.ExecContext(ctx, `UPDATE schedules SET name = ?, scope = ?, tag = ?, cron = ?, check_types = ?, regions = ?,
			concurrency = ?, enabled = ?, next_run_at = ? WHERE id = ?`,
			sc.Name, sc.Scope, sc.Tag, sc.Cron, sc.CheckTypes, sc.Regions, sc.Concurrency, sc.Enabled, sc.NextRunAt, id)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return 0, ErrNotFound
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM schedule_targets WHERE schedule_id = ?`, id); err != nil {
			return 0, err
		}
	}
	if sc.Scope == ScopeTargets {
		for _, t := range sc.TargetIDs {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO schedule_targets(schedule_id, target_id)
				SELECT ?, id FROM targets WHERE id = ?`, id, t); err != nil {
				return 0, err
			}
		}
	}
	return id, tx.Commit()
}

func (s *Store) ScheduleByID(ctx context.Context, id int64) (*Schedule, error) {
	sc, err := scanSchedule(s.DB.QueryRowContext(ctx, `SELECT `+scheduleCols+` FROM schedules WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	if sc.TargetIDs, err = s.scheduleTargets(ctx, id); err != nil {
		return nil, err
	}
	return sc, nil
}

func (s *Store) scheduleTargets(ctx context.Context, id int64) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT target_id FROM schedule_targets WHERE schedule_id = ? ORDER BY target_id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var t int64
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ListSchedules returns every schedule with its target list and last job.
func (s *Store) ListSchedules(ctx context.Context) ([]Schedule, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+scheduleCols+` FROM schedules ORDER BY name COLLATE NOCASE, id`)
	if err != nil {
		return nil, err
	}
	var out []Schedule
	for rows.Next() {
		sc, err := scanSchedule(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, *sc)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].TargetIDs, err = s.scheduleTargets(ctx, out[i].ID); err != nil {
			return nil, err
		}
		if out[i].LastJobID != nil {
			if j, err := s.JobByID(ctx, *out[i].LastJobID); err == nil {
				out[i].LastJob = j
			}
		}
	}
	return out, nil
}

// DueSchedules lists enabled schedules whose next run is at or before nowUnix.
func (s *Store) DueSchedules(ctx context.Context, nowUnix int64) ([]Schedule, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+scheduleCols+` FROM schedules
		WHERE enabled = 1 AND next_run_at IS NOT NULL AND next_run_at <= ? ORDER BY next_run_at, id`, nowUnix)
	if err != nil {
		return nil, err
	}
	var out []Schedule
	for rows.Next() {
		sc, err := scanSchedule(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, *sc)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].TargetIDs, err = s.scheduleTargets(ctx, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// MarkScheduleRun records a fire: when it ran, its job (nil when nothing was
// started), a note, and the next run time.
func (s *Store) MarkScheduleRun(ctx context.Context, id int64, ranAt int64, jobID *int64, note string, next *int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE schedules SET last_run_at = ?, last_job_id = COALESCE(?, last_job_id), last_note = ?, next_run_at = ? WHERE id = ?`,
		ranAt, jobID, note, next, id)
	return err
}

func (s *Store) SetScheduleEnabled(ctx context.Context, id int64, enabled bool, next *int64) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE schedules SET enabled = ?, next_run_at = ? WHERE id = ?`, enabled, next, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteSchedule(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM schedules WHERE id = ?`, id)
	return err
}

// SetJobSchedule links a job to the schedule that started it.
func (s *Store) SetJobSchedule(ctx context.Context, jobID, scheduleID int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE jobs SET schedule_id = ? WHERE id = ?`, scheduleID, jobID)
	return err
}

// EnabledTargetIDsAll lists every enabled target, any platform.
func (s *Store) EnabledTargetIDsAll(ctx context.Context) ([]int64, error) {
	return s.ids(ctx, `SELECT id FROM targets WHERE enabled = 1 ORDER BY id`)
}

// EnabledTargetIDsWithTag lists enabled targets carrying tag (case-insensitive).
func (s *Store) EnabledTargetIDsWithTag(ctx context.Context, tag string) ([]int64, error) {
	tag = strings.ToLower(strings.TrimSpace(tag))
	if tag == "" {
		return nil, nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, tags FROM targets WHERE enabled = 1 AND tags <> '' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		var tags string
		if err := rows.Scan(&id, &tags); err != nil {
			return nil, err
		}
		for _, t := range strings.Split(tags, ",") {
			if strings.ToLower(strings.TrimSpace(t)) == tag {
				out = append(out, id)
				break
			}
		}
	}
	return out, rows.Err()
}

// EnabledOnly keeps the IDs of targets that exist and are enabled.
func (s *Store) EnabledOnly(ctx context.Context, ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	q, args := inClause(`SELECT id FROM targets WHERE enabled = 1 AND id IN (%s) ORDER BY id`, ids)
	return s.ids(ctx, q, args...)
}

// AllTags lists every tag in use, sorted case-insensitively.
func (s *Store) AllTags(ctx context.Context) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT tags FROM targets WHERE tags <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]string{}
	for rows.Next() {
		var tags string
		if err := rows.Scan(&tags); err != nil {
			return nil, err
		}
		for _, t := range strings.Split(tags, ",") {
			if t = strings.TrimSpace(t); t != "" {
				if _, ok := seen[strings.ToLower(t)]; !ok {
					seen[strings.ToLower(t)] = t
				}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for _, t := range seen {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i]) < strings.ToLower(out[j]) })
	return out, rows.Err()
}

func (s *Store) ids(ctx context.Context, q string, args ...any) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
