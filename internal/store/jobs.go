package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Job and task statuses.
const (
	JobQueued    = "queued"
	JobRunning   = "running"
	JobDone      = "done"
	JobCancelled = "cancelled"

	TaskQueued    = "queued"
	TaskRunning   = "running"
	TaskDone      = "done"
	TaskFailed    = "failed"
	TaskSkipped   = "skipped"
	TaskCancelled = "cancelled"
)

// MaxTaskAttempts caps "retry failed" so a broken target can't be hammered.
const MaxTaskAttempts = 5

type TaskCounts struct {
	Total     int `json:"total"`
	Queued    int `json:"queued"`
	Running   int `json:"running"`
	Done      int `json:"done"`
	Failed    int `json:"failed"`
	Skipped   int `json:"skipped"`
	Cancelled int `json:"cancelled"`
	OK        int `json:"ok"`   // done with result ok
	Warn      int `json:"warn"` // done with result warn
	Fail      int `json:"fail"` // done with result fail (the target has a problem)
}

// Finished is the number of tasks in a final state.
func (c TaskCounts) Finished() int { return c.Done + c.Failed + c.Skipped + c.Cancelled }

type Job struct {
	ID          int64      `json:"id"`
	Source      string     `json:"source"`
	Status      string     `json:"status"`
	CreatedBy   *int64     `json:"created_by,omitempty"`
	Concurrency int        `json:"concurrency"`
	CheckTypes  string     `json:"check_types"`
	Regions     string     `json:"regions"`
	Headed      bool       `json:"headed"`
	CreatedAt   int64      `json:"created_at"`
	StartedAt   *int64     `json:"started_at,omitempty"`
	FinishedAt  *int64     `json:"finished_at,omitempty"`
	Counts      TaskCounts `json:"counts"`
}

// NewTask is a task to create. Status is normally TaskQueued; tasks that can't
// run (too soon, unsupported) may be created already TaskSkipped with a Summary.
type NewTask struct {
	TargetID  int64
	CheckType string
	Region    string
	Status    string
	Summary   string
	AgentID   *int64
}

// CreateJob inserts a job and its tasks in one transaction.
func (s *Store) CreateJob(ctx context.Context, j Job, tasks []NewTask) (int64, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	t := now()
	res, err := tx.ExecContext(ctx, `INSERT INTO jobs(source, status, created_by, concurrency, check_types, regions, headed, created_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?)`, j.Source, JobQueued, j.CreatedBy, j.Concurrency, j.CheckTypes, j.Regions, j.Headed, t)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO tasks(job_id, target_id, agent_id, check_type, region, status, summary, created_at, finished_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	for _, nt := range tasks {
		st := nt.Status
		if st == "" {
			st = TaskQueued
		}
		var fin any
		if st != TaskQueued {
			fin = t
		}
		if _, err := stmt.ExecContext(ctx, id, nt.TargetID, nt.AgentID, nt.CheckType, nt.Region, st, nt.Summary, t, fin); err != nil {
			return 0, err
		}
	}
	if err := finalizeJob(ctx, tx, id); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// finalizeJob marks a job done (or finishes a cancelled one) once no task is
// queued or running.
func finalizeJob(ctx context.Context, db execer, jobID int64) error {
	_, err := db.ExecContext(ctx, `UPDATE jobs SET
			status = CASE WHEN status = 'cancelled' THEN 'cancelled' ELSE 'done' END,
			finished_at = ?
		WHERE id = ? AND finished_at IS NULL
		  AND NOT EXISTS (SELECT 1 FROM tasks WHERE job_id = ? AND status IN ('queued', 'running'))`,
		now(), jobID, jobID)
	return err
}

// FinalizeJob is finalizeJob for callers outside a transaction.
func (s *Store) FinalizeJob(ctx context.Context, jobID int64) error {
	return finalizeJob(ctx, s.DB, jobID)
}

// QueuedTask is a task waiting for a worker, with what the dispatcher needs.
type QueuedTask struct {
	ID             int64
	JobID          int64
	TargetID       int64
	CheckType      string
	Region         string
	Platform       string
	Kind           string
	JobConcurrency int
	AgentID        int64 // 0 for central tasks
	Headed         bool  // the job asked for a visible browser (render)
}

// QueuedTasks returns up to limit queued tasks, oldest job first.
func (s *Store) QueuedTasks(ctx context.Context, limit int) ([]QueuedTask, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT t.id, t.job_id, t.target_id, t.check_type, t.region, g.platform, g.kind, j.concurrency,
		COALESCE(t.agent_id, 0), j.headed
		FROM tasks t JOIN jobs j ON j.id = t.job_id JOIN targets g ON g.id = t.target_id
		WHERE t.status = 'queued' AND j.status IN ('queued', 'running')
		ORDER BY t.job_id, t.id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []QueuedTask
	for rows.Next() {
		var q QueuedTask
		if err := rows.Scan(&q.ID, &q.JobID, &q.TargetID, &q.CheckType, &q.Region, &q.Platform, &q.Kind, &q.JobConcurrency, &q.AgentID, &q.Headed); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// StartTasks moves queued tasks to running and counts an attempt. It returns
// the IDs actually claimed (a task cancelled meanwhile is left alone).
func (s *Store) StartTasks(ctx context.Context, ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	t := now()
	var claimed []int64
	jobs := map[int64]bool{}
	for _, id := range ids {
		var jobID int64
		err := tx.QueryRowContext(ctx, `UPDATE tasks SET status = 'running', attempts = attempts + 1, started_at = ?
			WHERE id = ? AND status = 'queued' RETURNING job_id`, t, id).Scan(&jobID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		claimed = append(claimed, id)
		jobs[jobID] = true
	}
	for id := range jobs {
		if _, err := tx.ExecContext(ctx, `UPDATE jobs SET status = 'running', started_at = COALESCE(started_at, ?)
			WHERE id = ? AND status = 'queued'`, t, id); err != nil {
			return nil, err
		}
	}
	return claimed, tx.Commit()
}

// FinishTask records a task's outcome and finalizes its job if it was the last.
func (s *Store) FinishTask(ctx context.Context, id int64, status, resultStatus, summary, errMsg string) (jobID int64, err error) {
	err = s.DB.QueryRowContext(ctx, `UPDATE tasks SET status = ?, result_status = ?, summary = ?, error = ?, finished_at = ?
		WHERE id = ? RETURNING job_id`, status, resultStatus, summary, errMsg, now(), id).Scan(&jobID)
	if err != nil {
		return 0, err
	}
	return jobID, finalizeJob(ctx, s.DB, jobID)
}

// RequeueRunning puts tasks left running by a crash or restart back in the
// queue. Returns how many.
func (s *Store) RequeueRunning(ctx context.Context) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE tasks SET status = 'queued', started_at = NULL WHERE status = 'running'`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CancelJob cancels queued tasks; running ones finish on their own.
func (s *Store) CancelJob(ctx context.Context, jobID int64) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE jobs SET status = 'cancelled' WHERE id = ? AND status IN ('queued', 'running')`, jobID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tasks SET status = 'cancelled', summary = 'cancelled', finished_at = ?
		WHERE job_id = ? AND status = 'queued'`, now(), jobID); err != nil {
		return err
	}
	if err := finalizeJob(ctx, tx, jobID); err != nil {
		return err
	}
	return tx.Commit()
}

// RetryFailed re-queues a finished job's failed tasks (up to MaxTaskAttempts
// attempts each). Returns how many were re-queued.
func (s *Store) RetryFailed(ctx context.Context, jobID int64) (int64, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE tasks SET status = 'queued', error = '', summary = '', result_status = '', finished_at = NULL, started_at = NULL
		WHERE job_id = ? AND status = 'failed' AND attempts < ?`, jobID, MaxTaskAttempts)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE jobs SET status = 'queued', finished_at = NULL WHERE id = ?`, jobID); err != nil {
			return 0, err
		}
	}
	return n, tx.Commit()
}

const jobCols = `id, source, status, created_by, concurrency, check_types, regions, headed, created_at, started_at, finished_at`

func scanJob(row scanner) (*Job, error) {
	var j Job
	var by, st, fin sql.NullInt64
	if err := row.Scan(&j.ID, &j.Source, &j.Status, &by, &j.Concurrency, &j.CheckTypes, &j.Regions, &j.Headed, &j.CreatedAt, &st, &fin); err != nil {
		return nil, err
	}
	if by.Valid {
		j.CreatedBy = &by.Int64
	}
	if st.Valid {
		j.StartedAt = &st.Int64
	}
	if fin.Valid {
		j.FinishedAt = &fin.Int64
	}
	return &j, nil
}

func (s *Store) JobByID(ctx context.Context, id int64) (*Job, error) {
	j, err := scanJob(s.DB.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if j.Counts, err = s.jobCounts(ctx, id); err != nil {
		return nil, err
	}
	return j, nil
}

// ListJobs returns the newest jobs with their counts.
func (s *Store) ListJobs(ctx context.Context, limit int) ([]Job, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+jobCols+` FROM jobs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	var out []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, *j)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Counts, err = s.jobCounts(ctx, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) jobCounts(ctx context.Context, jobID int64) (TaskCounts, error) {
	var c TaskCounts
	rows, err := s.DB.QueryContext(ctx, `SELECT status, result_status, COUNT(*) FROM tasks WHERE job_id = ? GROUP BY status, result_status`, jobID)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var st, rs string
		var n int
		if err := rows.Scan(&st, &rs, &n); err != nil {
			return c, err
		}
		c.Total += n
		switch st {
		case TaskQueued:
			c.Queued += n
		case TaskRunning:
			c.Running += n
		case TaskDone:
			c.Done += n
			switch rs {
			case "ok":
				c.OK += n
			case "warn":
				c.Warn += n
			case "fail":
				c.Fail += n
			}
		case TaskFailed:
			c.Failed += n
		case TaskSkipped:
			c.Skipped += n
		case TaskCancelled:
			c.Cancelled += n
		}
	}
	return c, rows.Err()
}

// TaskView is a task row for the /run grid.
type TaskView struct {
	ID           int64  `json:"id"`
	JobID        int64  `json:"job_id"`
	TargetID     int64  `json:"target_id"`
	Target       string `json:"target"`
	Platform     string `json:"platform"`
	Kind         string `json:"kind"`
	CheckType    string `json:"check_type"`
	Region       string `json:"region"`
	Status       string `json:"status"`
	ResultStatus string `json:"result_status"`
	Summary      string `json:"summary"`
	Error        string `json:"error"`
	Attempts     int    `json:"attempts"`
	FinishedAt   *int64 `json:"finished_at,omitempty"`
}

const taskViewSQL = `SELECT t.id, t.job_id, t.target_id, g.display_name, g.platform, g.kind, t.check_type, t.region,
	t.status, t.result_status, t.summary, t.error, t.attempts, t.finished_at
	FROM tasks t JOIN targets g ON g.id = t.target_id`

func scanTaskViews(rows *sql.Rows) ([]TaskView, error) {
	defer rows.Close()
	var out []TaskView
	for rows.Next() {
		var v TaskView
		var fin sql.NullInt64
		if err := rows.Scan(&v.ID, &v.JobID, &v.TargetID, &v.Target, &v.Platform, &v.Kind, &v.CheckType, &v.Region,
			&v.Status, &v.ResultStatus, &v.Summary, &v.Error, &v.Attempts, &fin); err != nil {
			return nil, err
		}
		if fin.Valid {
			v.FinishedAt = &fin.Int64
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// JobTasks lists every task of a job.
func (s *Store) JobTasks(ctx context.Context, jobID int64) ([]TaskView, error) {
	rows, err := s.DB.QueryContext(ctx, taskViewSQL+` WHERE t.job_id = ? ORDER BY t.id`, jobID)
	if err != nil {
		return nil, err
	}
	return scanTaskViews(rows)
}

// TasksByIDs returns the given tasks (for progress events).
func (s *Store) TasksByIDs(ctx context.Context, ids []int64) ([]TaskView, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	q, args := inClause(taskViewSQL+` WHERE t.id IN (%s) ORDER BY t.id`, ids)
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return scanTaskViews(rows)
}

// String is for logs.
func (j Job) String() string { return fmt.Sprintf("job %d (%s, %s)", j.ID, j.Source, j.Status) }
