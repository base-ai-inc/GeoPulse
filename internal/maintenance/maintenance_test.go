package maintenance

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"geopulse/internal/crypto"
	"geopulse/internal/store"
)

func setup(t *testing.T) (*Service, *store.Store, *crypto.Box, string) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	k, _ := crypto.GenerateKey()
	key, _ := crypto.ParseKey(k)
	box, _ := crypto.NewBox(key)
	return New(st, box, dir, slog.New(slog.NewTextHandler(io.Discard, nil))), st, box, dir
}

func writeShot(t *testing.T, dir, rel string, mod time.Time) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte{0xFF, 0xD8, 0xFF}, 0o640); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(full, mod, mod)
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func TestRetentionPass(t *testing.T) {
	ctx := context.Background()
	svc, st, box, dir := setup(t)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	svc.SetClock(func() time.Time { return now })
	day := 24 * time.Hour
	if err := st.SaveRetention(ctx, box, store.Retention{ResultsDays: 60, ScreenshotsDays: 10}); err != nil {
		t.Fatal(err)
	}
	tid, _, err := st.UpsertTarget(ctx, store.Target{Platform: "youtube", Kind: "video", ExternalID: "AAAAAAAAAA1", URL: "https://youtu.be/AAAAAAAAAA1", DisplayName: "v"})
	if err != nil {
		t.Fatal(err)
	}
	add := func(age time.Duration, shot string) int64 {
		id, err := st.InsertResult(ctx, store.CheckResult{TargetID: tid, Region: "iad", CheckType: "render", Status: "ok",
			DetailsJSON: "{}", ScreenshotPath: shot, CreatedAt: now.Add(-age).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		if shot != "" {
			writeShot(t, dir, shot, now.Add(-age))
		}
		return id
	}
	oldGone := add(90*day, "screenshots/2026-09/1.jpg")               // result and file both go
	oldShot := add(20*day, "screenshots/2026-11/2.jpg")               // file goes, result stays
	fresh := add(2*day, "screenshots/2026-12/3.jpg")                  // all stays
	writeShot(t, dir, "screenshots/2026-10/99.jpg", now.Add(-30*day)) // orphan
	writeShot(t, dir, "screenshots/2026-12/98.jpg", now.Add(-1*day))  // recent orphan: kept

	// Runs: an old finished one goes; an old one still running stays.
	oldJob, _ := st.CreateJob(ctx, store.Job{Source: "manual"}, []store.NewTask{{TargetID: tid, CheckType: "api", Region: "central", Status: store.TaskDone}})
	busyJob, _ := st.CreateJob(ctx, store.Job{Source: "manual"}, []store.NewTask{{TargetID: tid, CheckType: "api", Region: "central"}})
	newJob, _ := st.CreateJob(ctx, store.Job{Source: "manual"}, []store.NewTask{{TargetID: tid, CheckType: "api", Region: "central", Status: store.TaskDone}})
	old := now.Add(-90 * day).Unix()
	st.DB.Exec(`UPDATE jobs SET created_at = ?, status = 'done' WHERE id = ?`, old, oldJob)
	st.DB.Exec(`UPDATE jobs SET created_at = ?, status = 'running' WHERE id = ?`, old, busyJob)
	st.DB.Exec(`UPDATE jobs SET created_at = ?, status = 'done' WHERE id = ?`, now.Unix(), newJob)

	_ = st.InsertAlert(ctx, store.Alert{Rule: "unavailable", PayloadJSON: "{}", SentAt: old, Channel: "email", Status: "sent", Kind: "start"})
	_ = st.InsertAlert(ctx, store.Alert{Rule: "unavailable", PayloadJSON: "{}", SentAt: now.Unix(), Channel: "email", Status: "sent", Kind: "start"})
	_ = st.Audit(ctx, 0, "old", nil)
	_ = st.Audit(ctx, 0, "new", nil)
	st.DB.Exec(`UPDATE audit_log SET created_at = ? WHERE action = 'old'`, now.Add(-400*day).Unix())
	st.DB.Exec(`UPDATE audit_log SET created_at = ? WHERE action = 'new'`, now.Add(-300*day).Unix())

	lr, err := svc.Run(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	c := lr.Counts
	if c.Results != 1 || c.Screenshots != 3 || c.Jobs != 1 || c.Alerts != 1 || c.Audit != 1 {
		t.Fatalf("counts: %+v (want 1 result, 3 screenshots incl. 1 orphan, 1 job, 1 alert, 1 audit)", c)
	}
	for _, gone := range []string{"screenshots/2026-09/1.jpg", "screenshots/2026-11/2.jpg", "screenshots/2026-10/99.jpg"} {
		if exists(filepath.Join(dir, filepath.FromSlash(gone))) {
			t.Errorf("%s should be deleted", gone)
		}
	}
	for _, kept := range []string{"screenshots/2026-12/3.jpg", "screenshots/2026-12/98.jpg"} {
		if !exists(filepath.Join(dir, filepath.FromSlash(kept))) {
			t.Errorf("%s should be kept", kept)
		}
	}
	if exists(filepath.Join(dir, "screenshots", "2026-09")) || exists(filepath.Join(dir, "screenshots", "2026-10")) {
		t.Error("empty month folders should be removed")
	}
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM check_results WHERE id = ?`, oldGone).Scan(&n)
	if n != 0 {
		t.Error("90-day-old result should be deleted")
	}
	var path string
	st.DB.QueryRow(`SELECT screenshot_path FROM check_results WHERE id = ?`, oldShot).Scan(&path)
	if path != "" {
		t.Error("20-day-old result should lose its screenshot path")
	}
	st.DB.QueryRow(`SELECT screenshot_path FROM check_results WHERE id = ?`, fresh).Scan(&path)
	if path == "" {
		t.Error("fresh result should keep its screenshot")
	}
	if j, _ := st.JobByID(ctx, busyJob); j == nil {
		t.Error("a run that is still going must never be deleted")
	}
	if j, _ := st.JobByID(ctx, newJob); j == nil {
		t.Error("recent run deleted")
	}

	last, err := svc.Last(ctx)
	if err != nil || last == nil || !last.Manual || last.Counts.Results != 1 {
		t.Fatalf("last run: %+v %v", last, err)
	}
	// A second pass finds nothing more.
	lr, _ = svc.Run(ctx, false)
	if lr.Counts.Total() != 0 {
		t.Fatalf("second pass removed %+v", lr.Counts)
	}
}

func TestRetentionValidate(t *testing.T) {
	bad := []store.Retention{{ResultsDays: 6, ScreenshotsDays: 1}, {ResultsDays: 30, ScreenshotsDays: 31},
		{ResultsDays: 30, ScreenshotsDays: 0}, {ResultsDays: 4000, ScreenshotsDays: 30}}
	for _, r := range bad {
		if r.Validate() == nil {
			t.Errorf("%+v accepted", r)
		}
	}
	if err := (store.Retention{ResultsDays: 7, ScreenshotsDays: 7}).Validate(); err != nil {
		t.Error(err)
	}
}
