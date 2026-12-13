package jobs

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"geopulse/internal/checks"
	"geopulse/internal/crypto"
	"geopulse/internal/store"
)

func TestBucket(t *testing.T) {
	clock := time.Unix(1_000_000, 0)
	b := NewBucket(60, 3) // 1 token/s, burst 3
	b.now = func() time.Time { return clock }
	b.last = clock
	for i := 0; i < 3; i++ {
		if d := b.Reserve(1); d != 0 {
			t.Fatalf("burst token %d: wait %v", i, d)
		}
	}
	if d := b.Reserve(1); d != time.Second {
		t.Fatalf("4th token: want 1s wait, got %v", d)
	}
	clock = clock.Add(10 * time.Second) // refills, capped at burst
	if d := b.Reserve(3); d != 0 {
		t.Fatalf("after refill: wait %v", d)
	}
	if d := b.Reserve(2); d != 2*time.Second {
		t.Fatalf("over budget: want 2s, got %v", d)
	}
	b.SetRate(120, 3) // 2 tokens/s
	if d := b.Reserve(2); d != 2*time.Second {
		t.Fatalf("after SetRate: want 2s, got %v", d)
	}
}

func TestBucketWaitCancel(t *testing.T) {
	b := NewBucket(1, 1)
	b.Reserve(1)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := b.Wait(ctx, 1); err == nil {
		t.Fatal("expected context error")
	}
}

// fakeChecker returns "ok" for every target and records the calls.
type fakeChecker struct {
	mu       sync.Mutex
	calls    [][]int64
	block    chan struct{} // if set, each call waits on it
	active   atomic.Int32
	maxSeen  atomic.Int32
	statuses map[int64]string
}

func (f *fakeChecker) CheckTargets(ctx context.Context, ids []int64) ([]checks.Outcome, error) {
	n := f.active.Add(1)
	defer f.active.Add(-1)
	for {
		m := f.maxSeen.Load()
		if n <= m || f.maxSeen.CompareAndSwap(m, n) {
			break
		}
	}
	f.mu.Lock()
	f.calls = append(f.calls, append([]int64(nil), ids...))
	f.mu.Unlock()
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	var out []checks.Outcome
	for _, id := range ids {
		st := "ok"
		if s, ok := f.statuses[id]; ok {
			st = s
		}
		out = append(out, checks.Outcome{TargetID: id, Status: st, Summary: st + " summary"})
	}
	return out, nil
}

type env struct {
	st  *store.Store
	box *crypto.Box
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "j.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	k, _ := crypto.GenerateKey()
	key, _ := crypto.ParseKey(k)
	box, _ := crypto.NewBox(key)
	if err := st.VerifyMasterKey(context.Background(), box); err != nil {
		t.Fatal(err)
	}
	return &env{st: st, box: box}
}

func (e *env) target(t *testing.T, platform, kind, ext string) int64 {
	t.Helper()
	id, _, err := e.st.UpsertTarget(context.Background(), store.Target{Platform: platform, Kind: kind, ExternalID: ext, DisplayName: ext})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *env) manager(t *testing.T, chk Checker) (*Manager, context.CancelFunc) {
	t.Helper()
	m := NewManager(e.st, e.box, chk, slog.New(slog.NewTextHandler(io.Discard, nil)))
	m.idle = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); m.Wait() })
	return m, cancel
}

func waitJob(t *testing.T, st *store.Store, id int64) *store.Job {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		j, err := st.JobByID(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if j.FinishedAt != nil {
			return j
		}
		time.Sleep(10 * time.Millisecond)
	}
	j, _ := st.JobByID(context.Background(), id)
	tk, _ := st.JobTasks(context.Background(), id)
	t.Fatalf("job %d did not finish: %+v %+v", id, j, tk)
	return nil
}

func TestJobBatchesVideosAndFinishes(t *testing.T) {
	e := newEnv(t)
	var ids []int64
	for _, v := range []string{"AAAAAAAAAA1", "AAAAAAAAAA2", "AAAAAAAAAA3"} {
		ids = append(ids, e.target(t, "youtube", "video", v))
	}
	ch := e.target(t, "youtube", "channel", "UCaaaaaaaaaaaaaaaaaaaaaa")
	fb := e.target(t, "facebook", "page", "123")
	fc := &fakeChecker{statuses: map[int64]string{ids[1]: "warn", ids[2]: "skipped", ch: "error"}}
	m, _ := e.manager(t, fc)

	ev, unsub := m.Subscribe(0)
	defer unsub()
	jobID, err := m.Submit(context.Background(), SubmitRequest{
		TargetIDs:  append(append([]int64{}, ids...), ch, fb, ids[0]), // duplicate is ignored
		CheckTypes: []string{CheckAPI, CheckRender}, Regions: []string{"iad", "lhr"}, Concurrency: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	j := waitJob(t, e.st, jobID)
	c := j.Counts
	// 5 targets × api + 5 targets × render × 2 regions.
	if c.Total != 15 || c.OK != 2 || c.Warn != 1 || c.Failed != 1 || c.Skipped != 11 || j.Status != store.JobDone {
		t.Fatalf("counts %+v status %s", c, j.Status)
	}
	fc.mu.Lock()
	calls := len(fc.calls)
	fc.mu.Unlock()
	if calls != 3 {
		t.Fatalf("want 3 checker calls (1 video batch + 1 channel + 1 Facebook Page), got %d", calls)
	}
	tasks, _ := e.st.JobTasks(context.Background(), jobID)
	for _, tk := range tasks {
		if tk.TargetID == ch && tk.CheckType == CheckAPI && (tk.Status != store.TaskFailed || tk.Error != "error summary") {
			t.Errorf("channel task: %+v", tk)
		}
		if tk.TargetID == fb && tk.Summary == "" {
			t.Errorf("facebook task has no reason: %+v", tk)
		}
	}
	select {
	case got := <-ev:
		if got.Job.ID != jobID {
			t.Errorf("event for job %d", got.Job.ID)
		}
	default:
		t.Error("no progress event published")
	}

	// Retry re-runs only the failed task.
	n, err := m.Retry(context.Background(), jobID)
	if err != nil || n != 1 {
		t.Fatalf("retry: %d %v", n, err)
	}
	waitJob(t, e.st, jobID)
}

func TestPerJobConcurrencyAndCancel(t *testing.T) {
	e := newEnv(t)
	var ids []int64
	for _, ext := range []string{"UCaaaaaaaaaaaaaaaaaaaaa1", "UCaaaaaaaaaaaaaaaaaaaaa2", "UCaaaaaaaaaaaaaaaaaaaaa3", "UCaaaaaaaaaaaaaaaaaaaaa4", "UCaaaaaaaaaaaaaaaaaaaaa5"} {
		ids = append(ids, e.target(t, "youtube", "channel", ext))
	}
	fc := &fakeChecker{block: make(chan struct{})}
	m, _ := e.manager(t, fc)
	jobID, err := m.Submit(context.Background(), SubmitRequest{TargetIDs: ids, Concurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for fc.active.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(60 * time.Millisecond) // give the dispatcher a chance to over-schedule
	if got := fc.maxSeen.Load(); got != 2 {
		t.Fatalf("per-job concurrency 2, saw %d in parallel", got)
	}
	if err := m.Cancel(context.Background(), jobID); err != nil {
		t.Fatal(err)
	}
	close(fc.block)
	j := waitJob(t, e.st, jobID)
	if j.Status != store.JobCancelled || j.Counts.Cancelled != 3 || j.Counts.OK != 2 {
		t.Fatalf("after cancel: %s %+v", j.Status, j.Counts)
	}
}

func TestRestartRequeuesRunningTasks(t *testing.T) {
	e := newEnv(t)
	id := e.target(t, "youtube", "channel", "UCaaaaaaaaaaaaaaaaaaaaaa")
	ctx := context.Background()
	jobID, err := e.st.CreateJob(ctx, store.Job{Source: "manual", Concurrency: 4, CheckTypes: "api"},
		[]store.NewTask{{TargetID: id, CheckType: CheckAPI, Region: "central"}})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a crash mid-task.
	tasks, _ := e.st.JobTasks(ctx, jobID)
	if _, err := e.st.StartTasks(ctx, []int64{tasks[0].ID}); err != nil {
		t.Fatal(err)
	}
	e.manager(t, &fakeChecker{})
	j := waitJob(t, e.st, jobID)
	if j.Counts.OK != 1 {
		t.Fatalf("%+v", j.Counts)
	}
	tasks, _ = e.st.JobTasks(ctx, jobID)
	if tasks[0].Attempts != 2 {
		t.Errorf("attempts = %d, want 2", tasks[0].Attempts)
	}
}

func TestSubmitValidation(t *testing.T) {
	e := newEnv(t)
	m := NewManager(e.st, e.box, &fakeChecker{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, err := m.Submit(context.Background(), SubmitRequest{}); err != ErrNothingToRun {
		t.Errorf("empty: %v", err)
	}
	id := e.target(t, "youtube", "video", "AAAAAAAAAA1")
	if _, err := m.Submit(context.Background(), SubmitRequest{TargetIDs: []int64{id}, CheckTypes: []string{"play"}}); err == nil {
		t.Error("unknown check type accepted")
	}
}
