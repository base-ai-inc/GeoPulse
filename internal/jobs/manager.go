// Package jobs runs check jobs: a persistent queue of tasks (target × region ×
// check type) worked by a pool of goroutines, with per-platform rate limits.
// Tasks live in SQLite, so a restart picks up where it left off.
package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"geopulse/internal/checks"
	"geopulse/internal/crypto"
	"geopulse/internal/parse"
	"geopulse/internal/store"
)

// Check types.
const (
	CheckAPI          = "api"
	CheckReachability = "reachability"
	CheckRender       = "render"
)

// MaxTasksPerJob keeps one paste from flooding the queue.
const MaxTasksPerJob = 5000

// videoBatch is how many YouTube videos share one videos.list call.
const videoBatch = 50

// Checker runs central API checks (checks.Service in production).
type Checker interface {
	CheckTargets(ctx context.Context, ids []int64) ([]checks.Outcome, error)
}

// Regional runs reachability and render tasks on region agents
// (agents.Service in production).
type Regional interface {
	// EnabledAgents lists enabled agents by region.
	EnabledAgents(ctx context.Context) (map[string][]store.Agent, error)
	// RunRegional runs one task on its agent and saves the result.
	RunRegional(ctx context.Context, t store.QueuedTask) checks.Outcome
}

// maxPerAgent caps tasks in flight on one agent (renders need ~300 MB each).
const maxPerAgent = 2

type Manager struct {
	reg    Regional
	st     *store.Store
	box    *crypto.Box
	chk    Checker
	log    *slog.Logger
	broker *broker
	wake   chan struct{}

	mu       sync.Mutex
	running  int            // units in flight
	perJob   map[int64]int  // units in flight per job
	inflight map[int64]bool // task IDs in flight
	perAgent map[int64]int  // regional tasks in flight per agent
	buckets  map[string]*Bucket
	wg       sync.WaitGroup
	idle     time.Duration // dispatcher poll interval
}

func NewManager(st *store.Store, box *crypto.Box, chk Checker, log *slog.Logger) *Manager {
	return &Manager{
		st: st, box: box, chk: chk, log: log,
		broker:   newBroker(),
		wake:     make(chan struct{}, 1),
		perJob:   map[int64]int{},
		inflight: map[int64]bool{},
		perAgent: map[int64]int{},
		buckets:  map[string]*Bucket{},
		idle:     2 * time.Second,
	}
}

// SetRegional connects the region-agent runner. Without it, regional
// tasks are created as skipped.
func (m *Manager) SetRegional(r Regional) { m.reg = r }

// Start re-queues tasks a previous run left running and starts the
// dispatcher. It returns at once; the dispatcher stops when ctx ends.
func (m *Manager) Start(ctx context.Context) error {
	n, err := m.st.RequeueRunning(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		m.log.Info("re-queued interrupted tasks", "count", n)
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.loop(ctx)
	}()
	return nil
}

// Wait blocks until the dispatcher and all workers have stopped.
func (m *Manager) Wait() { m.wg.Wait() }

func (m *Manager) kick() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Manager) loop(ctx context.Context) {
	t := time.NewTicker(m.idle)
	defer t.Stop()
	for {
		if err := m.dispatch(ctx); err != nil && ctx.Err() == nil {
			m.log.Error("dispatch", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-m.wake:
		case <-t.C:
		}
	}
}

// SubmitRequest describes a batch run.
type SubmitRequest struct {
	Source      string // manual | schedule | retry
	CreatedBy   int64
	TargetIDs   []int64
	CheckTypes  []string
	Regions     []string // agent regions for reachability/render (empty = every region with an agent); the API check always runs centrally
	Concurrency int      // per-job cap, 1–16
	Headed      bool     // render in a visible browser window where the agent allows it
}

var ErrNothingToRun = errors.New("no targets to check")

// Submit creates a job. Tasks that can't run are created already skipped with
// the reason, so the run shows every requested combination.
func (m *Manager) Submit(ctx context.Context, req SubmitRequest) (int64, error) {
	ids := dedupe(req.TargetIDs)
	if len(ids) == 0 {
		return 0, ErrNothingToRun
	}
	types := dedupeStrings(req.CheckTypes)
	if len(types) == 0 {
		types = []string{CheckAPI}
	}
	for _, t := range types {
		if t != CheckAPI && t != CheckReachability && t != CheckRender {
			return 0, fmt.Errorf("unknown check type %q", t)
		}
	}
	regions := dedupeStrings(req.Regions)
	conc := req.Concurrency
	if conc < 1 || conc > store.MaxConcurrency {
		conc = 4
	}
	targets, err := m.st.TargetsByIDs(ctx, ids)
	if err != nil {
		return 0, err
	}
	if len(targets) == 0 {
		return 0, ErrNothingToRun
	}
	var agentsBy map[string][]store.Agent
	needAgents := false
	for _, ct := range types {
		needAgents = needAgents || ct != CheckAPI
	}
	if needAgents && m.reg != nil {
		if agentsBy, err = m.reg.EnabledAgents(ctx); err != nil {
			return 0, err
		}
	}
	regionList := regions
	if len(regionList) == 0 {
		for r := range agentsBy {
			regionList = append(regionList, r)
		}
		sort.Strings(regionList)
	}
	var tasks []store.NewTask
	for _, t := range targets {
		for _, ct := range types {
			if ct == CheckAPI {
				nt := store.NewTask{TargetID: t.ID, CheckType: ct, Region: checks.RegionCentral}
				if ok, why := checks.APICheckable(t.Platform, t.Kind); !ok {
					nt.Status, nt.Summary = store.TaskSkipped, why
				}
				tasks = append(tasks, nt)
				continue
			}
			if len(regionList) == 0 {
				tasks = append(tasks, store.NewTask{TargetID: t.ID, CheckType: ct, Region: "none",
					Status: store.TaskSkipped, Summary: "no region agents yet — add one in Admin → Region agents"})
				continue
			}
			for _, r := range regionList {
				nt := store.NewTask{TargetID: t.ID, CheckType: ct, Region: r}
				if a := pickAgent(agentsBy[r], ct); a != nil {
					nt.AgentID = &a.ID
				} else if len(agentsBy[r]) > 0 {
					nt.Status, nt.Summary = store.TaskSkipped, "the agents in "+r+" have no render worker"
				} else {
					nt.Status, nt.Summary = store.TaskSkipped, "no enabled agent in region "+r
				}
				tasks = append(tasks, nt)
			}
		}
	}
	if len(tasks) > MaxTasksPerJob {
		return 0, fmt.Errorf("that would create %d tasks; the limit is %d per run", len(tasks), MaxTasksPerJob)
	}
	source := req.Source
	if source == "" {
		source = "manual"
	}
	j := store.Job{Source: source, Concurrency: conc, CheckTypes: strings.Join(types, ","), Regions: strings.Join(regions, ","), Headed: req.Headed}
	if req.CreatedBy > 0 {
		j.CreatedBy = &req.CreatedBy
	}
	id, err := m.st.CreateJob(ctx, j, tasks)
	if err != nil {
		return 0, err
	}
	m.publish(ctx, id, nil)
	m.kick()
	return id, nil
}

// pickAgent prefers an online agent able to run the check type.
func pickAgent(list []store.Agent, checkType string) *store.Agent {
	var fallback *store.Agent
	for i := range list {
		a := &list[i]
		if checkType == CheckRender && !a.Render && a.Status != store.AgentUnknown {
			continue
		}
		if a.Status == store.AgentOnline {
			return a
		}
		if fallback == nil {
			fallback = a
		}
	}
	return fallback
}

func (m *Manager) Cancel(ctx context.Context, jobID int64) error {
	if err := m.st.CancelJob(ctx, jobID); err != nil {
		return err
	}
	tasks, err := m.st.JobTasks(ctx, jobID)
	if err == nil {
		m.publishTasks(ctx, jobID, tasks)
	}
	return nil
}

func (m *Manager) Retry(ctx context.Context, jobID int64) (int64, error) {
	n, err := m.st.RetryFailed(ctx, jobID)
	if err != nil || n == 0 {
		return n, err
	}
	if tasks, err := m.st.JobTasks(ctx, jobID); err == nil {
		m.publishTasks(ctx, jobID, tasks)
	}
	m.kick()
	return n, nil
}

// Subscribe streams progress for one job (0 = job-level updates for all jobs).
func (m *Manager) Subscribe(jobID int64) (<-chan Event, func()) { return m.broker.subscribe(jobID) }

func (m *Manager) publish(ctx context.Context, jobID int64, taskIDs []int64) {
	if !m.broker.has(jobID) {
		return
	}
	var tasks []store.TaskView
	if len(taskIDs) > 0 {
		var err error
		if tasks, err = m.st.TasksByIDs(ctx, taskIDs); err != nil {
			m.log.Error("load tasks for event", "err", err)
		}
	}
	m.publishTasks(ctx, jobID, tasks)
}

func (m *Manager) publishTasks(ctx context.Context, jobID int64, tasks []store.TaskView) {
	if !m.broker.has(jobID) {
		return
	}
	j, err := m.st.JobByID(ctx, jobID)
	if err != nil {
		m.log.Error("load job for event", "job", jobID, "err", err)
		return
	}
	m.broker.publish(Event{Job: j, Tasks: tasks})
}

// unit is work for one goroutine: one task, or up to 50 YouTube video API
// tasks of the same job that share a single videos.list call.
type unit struct {
	jobID    int64
	agentID  int64 // regional task
	platform string
	tokens   int
	tasks    []store.QueuedTask
}

func (m *Manager) bucket(platform string, l store.Limits) *Bucket {
	rate := l.RateOther
	switch platform {
	case parse.YouTube:
		rate = l.RateYouTube
	case parse.Facebook:
		rate = l.RateFacebook
	default:
		platform = "other"
	}
	b, ok := m.buckets[platform]
	if !ok {
		b = NewBucket(rate, burstFor(rate))
		m.buckets[platform] = b
	} else {
		b.SetRate(rate, burstFor(rate))
	}
	return b
}

func (m *Manager) dispatch(ctx context.Context) error {
	lim, err := m.st.GetLimits(ctx, m.box)
	if err != nil {
		return err
	}
	m.mu.Lock()
	free := lim.Concurrency - m.running
	m.mu.Unlock()
	if free <= 0 {
		return nil
	}
	queued, err := m.st.QueuedTasks(ctx, 1000)
	if err != nil || len(queued) == 0 {
		return err
	}

	m.mu.Lock()
	var units []*unit
	openBatch := map[int64]*unit{}
	planned := map[int64]int{}
	plannedAgent := map[int64]int{}
	for _, q := range queued {
		if m.inflight[q.ID] {
			continue
		}
		if q.CheckType == CheckAPI && q.Platform == parse.YouTube && q.Kind == "video" && q.AgentID == 0 {
			if u := openBatch[q.JobID]; u != nil && len(u.tasks) < videoBatch {
				u.tasks = append(u.tasks, q)
				continue
			}
		}
		if len(units) >= free || m.perJob[q.JobID]+planned[q.JobID] >= q.JobConcurrency {
			continue
		}
		if q.AgentID > 0 {
			if m.reg == nil || m.perAgent[q.AgentID]+plannedAgent[q.AgentID] >= maxPerAgent {
				continue
			}
			plannedAgent[q.AgentID]++
		}
		u := &unit{jobID: q.JobID, agentID: q.AgentID, platform: q.Platform, tokens: 1, tasks: []store.QueuedTask{q}}
		if q.CheckType == CheckAPI && q.Platform == parse.YouTube && q.AgentID == 0 {
			if q.Kind == "video" {
				openBatch[q.JobID] = u
			} else {
				u.tokens = 3 // channel sweep: channels + playlistItems + videos
			}
		}
		units = append(units, u)
		planned[q.JobID]++
	}
	m.mu.Unlock()

	for _, u := range units {
		ids := make([]int64, len(u.tasks))
		for i, t := range u.tasks {
			ids[i] = t.ID
		}
		claimed, err := m.st.StartTasks(ctx, ids)
		if err != nil {
			return err
		}
		if len(claimed) == 0 {
			continue
		}
		keep := map[int64]bool{}
		for _, id := range claimed {
			keep[id] = true
		}
		var ts []store.QueuedTask
		for _, t := range u.tasks {
			if keep[t.ID] {
				ts = append(ts, t)
			}
		}
		u.tasks = ts
		b := m.bucket(u.platform, lim)
		m.mu.Lock()
		m.running++
		m.perJob[u.jobID]++
		if u.agentID > 0 {
			m.perAgent[u.agentID]++
		}
		for _, id := range claimed {
			m.inflight[id] = true
		}
		m.mu.Unlock()
		m.publish(ctx, u.jobID, claimed)
		m.wg.Add(1)
		go func(u *unit) {
			defer m.wg.Done()
			m.run(ctx, u, b)
		}(u)
	}
	return nil
}

func (m *Manager) run(ctx context.Context, u *unit, b *Bucket) {
	ids := make([]int64, len(u.tasks))
	for i, t := range u.tasks {
		ids[i] = t.ID
	}
	defer func() {
		m.mu.Lock()
		m.running--
		if m.perJob[u.jobID]--; m.perJob[u.jobID] <= 0 {
			delete(m.perJob, u.jobID)
		}
		if u.agentID > 0 {
			if m.perAgent[u.agentID]--; m.perAgent[u.agentID] <= 0 {
				delete(m.perAgent, u.agentID)
			}
		}
		for _, id := range ids {
			delete(m.inflight, id)
		}
		m.mu.Unlock()
		m.kick()
	}()

	if err := b.Wait(ctx, u.tokens); err != nil {
		return // shutting down: the tasks stay "running" and are re-queued at the next start
	}

	var outcomes []checks.Outcome
	var err error
	if u.agentID > 0 {
		outcomes = []checks.Outcome{m.reg.RunRegional(ctx, u.tasks[0])}
	} else {
		targetIDs := make([]int64, len(u.tasks))
		for i, t := range u.tasks {
			targetIDs[i] = t.TargetID
		}
		outcomes, err = m.chk.CheckTargets(ctx, targetIDs)
	}
	if ctx.Err() != nil {
		return // interrupted mid-check: re-queued at the next start
	}
	byTarget := map[int64]checks.Outcome{}
	for _, o := range outcomes {
		byTarget[o.TargetID] = o
	}
	// Use a fresh context so results are saved even if shutdown starts now.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	for _, t := range u.tasks {
		status, result, summary, errMsg := store.TaskFailed, "", "", ""
		o, ok := byTarget[t.TargetID]
		switch {
		case err != nil:
			errMsg = err.Error()
		case !ok:
			errMsg = "no result returned for this target"
		case o.Status == checks.StatusSkipped:
			status, summary = store.TaskSkipped, o.Summary
		case o.Status == checks.StatusError:
			errMsg = o.Summary
		default:
			status, result, summary = store.TaskDone, o.Status, o.Summary
		}
		if _, ferr := m.st.FinishTask(sctx, t.ID, status, result, summary, errMsg); ferr != nil {
			m.log.Error("finish task", "task", t.ID, "err", ferr)
		}
	}
	m.publish(sctx, u.jobID, ids)
}

func dedupe(ids []int64) []int64 {
	seen := map[int64]bool{}
	var out []int64
	for _, id := range ids {
		if id > 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func dedupeStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
