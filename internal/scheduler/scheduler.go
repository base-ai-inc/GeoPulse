// Package scheduler starts check jobs from cron schedules. It only submits
// jobs to the queue, so every scheduled check still goes through the rate
// limits and the per-target re-check floor.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"geopulse/internal/crypto"
	"geopulse/internal/jobs"
	"geopulse/internal/store"
)

// Submitter creates jobs (jobs.Manager in production).
type Submitter interface {
	Submit(ctx context.Context, req jobs.SubmitRequest) (int64, error)
}

type Scheduler struct {
	st   *store.Store
	box  *crypto.Box
	sub  Submitter
	log  *slog.Logger
	now  func() time.Time
	tick time.Duration
}

func New(st *store.Store, box *crypto.Box, sub Submitter, log *slog.Logger) *Scheduler {
	return &Scheduler{st: st, box: box, sub: sub, log: log, now: time.Now, tick: 30 * time.Second}
}

// SetClock replaces the clock (tests).
func (s *Scheduler) SetClock(now func() time.Time) { s.now = now }

var parser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// Parse reads a standard 5-field cron expression ("0 9 * * 1-5") or a
// descriptor such as @hourly, @daily or @weekly. Times are the server's
// local time unless the expression starts with CRON_TZ=Area/City.
func Parse(expr string) (cron.Schedule, error) {
	expr = strings.Join(strings.Fields(expr), " ")
	if expr == "" {
		return nil, errors.New("enter a cron expression")
	}
	if strings.HasPrefix(expr, "@every") {
		return nil, errors.New("@every isn't supported; use a cron expression such as */30 * * * *")
	}
	sc, err := parser.Parse(expr)
	if err != nil {
		return nil, fmt.Errorf("not a valid cron expression: %v", err)
	}
	return sc, nil
}

// Validate checks the expression and that it never fires more often than
// minMinutes (the re-check interval), so a schedule can't be used to check
// targets more often than the limits allow. It looks at the next 500 runs.
func Validate(expr string, minMinutes int, from time.Time) error {
	sc, err := Parse(expr)
	if err != nil {
		return err
	}
	if minMinutes < store.RecheckFloorMinutes {
		minMinutes = store.RecheckFloorMinutes
	}
	min := time.Duration(minMinutes) * time.Minute
	t := sc.Next(from)
	if t.IsZero() {
		return errors.New("that expression never runs")
	}
	for i := 0; i < 500; i++ {
		n := sc.Next(t)
		if n.IsZero() {
			break
		}
		if gap := n.Sub(t); gap < min {
			return fmt.Errorf("that runs every %s at times (e.g. %s and %s); schedules may run at most every %d minutes, the minimum re-check interval in Admin → Limits",
				shortDur(gap), t.Format("15:04"), n.Format("15:04"), minMinutes)
		}
		t = n
	}
	return nil
}

// NextRuns lists the next n run times after from.
func NextRuns(expr string, from time.Time, n int) ([]time.Time, error) {
	sc, err := Parse(expr)
	if err != nil {
		return nil, err
	}
	var out []time.Time
	t := from
	for i := 0; i < n; i++ {
		t = sc.Next(t)
		if t.IsZero() {
			break
		}
		out = append(out, t)
	}
	return out, nil
}

// NextRun is the unix time of the first run after from, or nil.
func NextRun(expr string, from time.Time) *int64 {
	sc, err := Parse(expr)
	if err != nil {
		return nil
	}
	t := sc.Next(from)
	if t.IsZero() {
		return nil
	}
	u := t.Unix()
	return &u
}

func shortDur(d time.Duration) string {
	if d < time.Hour {
		return fmt.Sprintf("%d min", int(d.Minutes()))
	}
	return d.Round(time.Minute).String()
}

// Loop fires due schedules every 30 seconds until ctx ends.
func (s *Scheduler) Loop(ctx context.Context) {
	t := time.NewTicker(s.tick)
	defer t.Stop()
	for {
		if err := s.Tick(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("scheduler", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick fires every schedule that is due. A schedule that was due several
// times while the server was off runs once, not once per missed time.
func (s *Scheduler) Tick(ctx context.Context) error {
	now := s.now()
	due, err := s.st.DueSchedules(ctx, now.Unix())
	if err != nil {
		return err
	}
	for _, sc := range due {
		if ctx.Err() != nil {
			return nil
		}
		next := NextRun(sc.Cron, now)
		jobID, note := s.fire(ctx, sc)
		if next == nil {
			note += " This schedule has no further run times."
		}
		if err := s.st.MarkScheduleRun(ctx, sc.ID, now.Unix(), jobID, note, next); err != nil {
			return err
		}
		s.log.Info("schedule fired", "schedule", sc.ID, "name", sc.Name, "job", jobID, "note", note)
	}
	return nil
}

// RunNow fires a schedule at once without changing its next run time.
func (s *Scheduler) RunNow(ctx context.Context, id int64) (*int64, string, error) {
	sc, err := s.st.ScheduleByID(ctx, id)
	if err != nil {
		return nil, "", err
	}
	jobID, note := s.fire(ctx, *sc)
	if err := s.st.MarkScheduleRun(ctx, sc.ID, s.now().Unix(), jobID, note, sc.NextRunAt); err != nil {
		return nil, "", err
	}
	return jobID, note, nil
}

// fire starts one run of a schedule. It returns the job (nil when nothing
// started) and a note for the schedule list.
func (s *Scheduler) fire(ctx context.Context, sc store.Schedule) (*int64, string) {
	if sc.LastJobID != nil {
		if j, err := s.st.JobByID(ctx, *sc.LastJobID); err == nil && (j.Status == store.JobQueued || j.Status == store.JobRunning) {
			return nil, fmt.Sprintf("Skipped: the previous run #%d is still going.", j.ID)
		}
	}
	ids, err := s.targets(ctx, sc)
	if err != nil {
		return nil, "Couldn't list targets: " + err.Error()
	}
	if len(ids) == 0 {
		return nil, "Nothing to check: no enabled targets in this schedule."
	}
	req := jobs.SubmitRequest{
		Source: "schedule", TargetIDs: ids, CheckTypes: split(sc.CheckTypes), Regions: split(sc.Regions),
		Concurrency: sc.Concurrency,
	}
	if sc.CreatedBy != nil {
		req.CreatedBy = *sc.CreatedBy
	}
	id, err := s.sub.Submit(ctx, req)
	if err != nil {
		return nil, "Not started: " + err.Error()
	}
	if err := s.st.SetJobSchedule(ctx, id, sc.ID); err != nil {
		s.log.Error("link job to schedule", "job", id, "err", err)
	}
	return &id, fmt.Sprintf("Started run #%d for %d %s.", id, len(ids), plural(len(ids), "target", "targets"))
}

func (s *Scheduler) targets(ctx context.Context, sc store.Schedule) ([]int64, error) {
	switch sc.Scope {
	case store.ScopeAll:
		return s.st.EnabledTargetIDsAll(ctx)
	case store.ScopeTag:
		return s.st.EnabledTargetIDsWithTag(ctx, sc.Tag)
	default:
		return s.st.EnabledOnly(ctx, sc.TargetIDs)
	}
}

func split(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
