package scheduler

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"geopulse/internal/jobs"
	"geopulse/internal/store"
)

func TestValidate(t *testing.T) {
	from := time.Date(2026, 12, 11, 10, 0, 0, 0, time.Local)
	ok := []string{"0 * * * *", "*/15 * * * *", "0 9 * * 1-5", "@daily", "@hourly", "30 8 1 * *"}
	for _, e := range ok {
		if err := Validate(e, 15, from); err != nil {
			t.Errorf("%q: %v", e, err)
		}
	}
	bad := map[string]string{
		"*/5 * * * *":  "at most every 15 minutes",
		"* * * * *":    "at most every 15 minutes",
		"0,10 * * * *": "at most every 15 minutes", // 10-minute gap once an hour
		"@every 1h":    "@every",
		"not cron":     "not a valid",
		"":             "enter a cron",
		"0 9 * *":      "not a valid",
		"0 0 30 2 *":   "never runs",
	}
	for e, want := range bad {
		err := Validate(e, 15, from)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want error containing %q", e, err, want)
		}
	}
	// The hard floor applies even if a lower minimum is passed.
	if err := Validate("*/3 * * * *", 1, from); err == nil {
		t.Error("*/3 should break the 5-minute floor")
	}
	if err := Validate("*/5 * * * *", 5, from); err != nil {
		t.Errorf("*/5 with a 5-minute minimum: %v", err)
	}
}

func TestNextRuns(t *testing.T) {
	from := time.Date(2026, 12, 11, 10, 30, 0, 0, time.Local)
	runs, err := NextRuns("0 9 * * *", from, 2)
	if err != nil || len(runs) != 2 {
		t.Fatal(runs, err)
	}
	if !runs[0].Equal(time.Date(2026, 12, 12, 9, 0, 0, 0, time.Local)) {
		t.Errorf("first run %v", runs[0])
	}
}

type fakeSubmitter struct {
	st   *store.Store
	reqs []jobs.SubmitRequest
}

func (f *fakeSubmitter) Submit(ctx context.Context, req jobs.SubmitRequest) (int64, error) {
	f.reqs = append(f.reqs, req)
	return f.st.CreateJob(ctx, store.Job{Source: req.Source, Concurrency: 4, CheckTypes: strings.Join(req.CheckTypes, ",")},
		[]store.NewTask{{TargetID: req.TargetIDs[0], CheckType: "api", Region: "central"}})
}

func TestTick(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	add := func(ext, tags string, enabled bool) int64 {
		id, _, err := st.UpsertTarget(ctx, store.Target{Platform: "youtube", Kind: "video", ExternalID: ext, Tags: tags, Enabled: enabled})
		if err != nil {
			t.Fatal(err)
		}
		if !enabled {
			_ = st.UpdateTarget(ctx, id, "", tags, false)
		}
		return id
	}
	a := add("AAAAAAAAAAA", "Music, promo", true)
	b := add("BBBBBBBBBBB", "music", true)
	add("CCCCCCCCCCC", "music", false)
	add("DDDDDDDDDDD", "other", true)

	now := time.Date(2026, 12, 11, 9, 0, 30, 0, time.Local)
	due := now.Add(-time.Minute).Unix()
	later := now.Add(72 * time.Hour).Unix()
	tagID, _ := st.SaveSchedule(ctx, store.Schedule{Name: "music", Scope: store.ScopeTag, Tag: "MUSIC", Cron: "0 9 * * *", CheckTypes: "api,render", Regions: "lhr", Concurrency: 2, Enabled: true, NextRunAt: &due})
	listID, _ := st.SaveSchedule(ctx, store.Schedule{Name: "list", Scope: store.ScopeTargets, TargetIDs: []int64{b}, Cron: "0 9 * * *", CheckTypes: "api", Concurrency: 4, Enabled: true, NextRunAt: &due})
	_, _ = st.SaveSchedule(ctx, store.Schedule{Name: "not yet", Scope: store.ScopeAll, Cron: "0 10 * * *", CheckTypes: "api", Concurrency: 4, Enabled: true, NextRunAt: &later})
	_, _ = st.SaveSchedule(ctx, store.Schedule{Name: "paused", Scope: store.ScopeAll, Cron: "0 9 * * *", CheckTypes: "api", Concurrency: 4, Enabled: false, NextRunAt: &due})

	sub := &fakeSubmitter{st: st}
	s := New(st, nil, sub, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.SetClock(func() time.Time { return now })
	if err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sub.reqs) != 2 {
		t.Fatalf("submitted %d jobs, want 2", len(sub.reqs))
	}
	r := sub.reqs[0]
	if r.Source != "schedule" || len(r.TargetIDs) != 2 || r.TargetIDs[0] != a || r.TargetIDs[1] != b ||
		strings.Join(r.CheckTypes, ",") != "api,render" || strings.Join(r.Regions, ",") != "lhr" || r.Concurrency != 2 {
		t.Errorf("tag schedule request %+v", r)
	}
	if got := sub.reqs[1].TargetIDs; len(got) != 1 || got[0] != b {
		t.Errorf("list schedule targets %v", got)
	}
	sc, _ := st.ScheduleByID(ctx, tagID)
	wantNext := time.Date(2026, 12, 12, 9, 0, 0, 0, time.Local).Unix()
	if sc.NextRunAt == nil || *sc.NextRunAt != wantNext || sc.LastJobID == nil || !strings.Contains(sc.LastNote, "2 targets") {
		t.Errorf("after fire: %+v", sc)
	}
	j, _ := st.JobByID(ctx, *sc.LastJobID)
	var linked *int64
	_ = st.DB.QueryRowContext(ctx, `SELECT schedule_id FROM jobs WHERE id = ?`, j.ID).Scan(&linked)
	if linked == nil || *linked != tagID {
		t.Error("job not linked to its schedule")
	}

	// Due again while its last run is still queued: skipped, timer moves on.
	now = now.Add(24 * time.Hour)
	if err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sub.reqs) != 2 {
		t.Fatalf("a schedule with a run still going fired again (%d jobs)", len(sub.reqs))
	}
	sc, _ = st.ScheduleByID(ctx, listID)
	if !strings.Contains(sc.LastNote, "still going") || *sc.NextRunAt <= now.Unix() {
		t.Errorf("skip note %q next %v", sc.LastNote, *sc.NextRunAt)
	}

	// Run now doesn't move the timer; with no enabled targets nothing starts.
	_ = st.UpdateTarget(ctx, b, "", "music", false)
	_, _ = st.DB.ExecContext(ctx, `UPDATE jobs SET status = 'done'`)
	before := *sc.NextRunAt
	jobID, note, err := s.RunNow(ctx, listID)
	if err != nil || jobID != nil || !strings.Contains(note, "no enabled targets") {
		t.Errorf("run now: %v %q %v", jobID, note, err)
	}
	sc, _ = st.ScheduleByID(ctx, listID)
	if *sc.NextRunAt != before {
		t.Error("run now changed the next run time")
	}
}
