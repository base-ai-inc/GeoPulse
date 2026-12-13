package jobs

import (
	"context"
	"strings"
	"sync"
	"testing"

	"geopulse/internal/checks"
	"geopulse/internal/store"
)

// fakeRegional serves a fixed agent list and records the tasks it ran.
type fakeRegional struct {
	agents map[string][]store.Agent
	mu     sync.Mutex
	ran    []store.QueuedTask
}

func (f *fakeRegional) EnabledAgents(context.Context) (map[string][]store.Agent, error) {
	return f.agents, nil
}

func (f *fakeRegional) RunRegional(_ context.Context, t store.QueuedTask) checks.Outcome {
	f.mu.Lock()
	f.ran = append(f.ran, t)
	f.mu.Unlock()
	return checks.Outcome{TargetID: t.TargetID, Status: "ok", Summary: "fine from " + t.Region}
}

func (e *env) agent(t *testing.T, name, region string, render bool) store.Agent {
	t.Helper()
	id, err := e.st.CreateAgent(context.Background(), name, "https://"+name+".example.com", region, false)
	if err != nil {
		t.Fatal(err)
	}
	return store.Agent{ID: id, Name: name, Region: region, Status: store.AgentOnline, Enabled: true, Render: render}
}

func TestRegionalTasksGoToAgents(t *testing.T) {
	e := newEnv(t)
	vid := e.target(t, "youtube", "video", "AAAAAAAAAA1")
	lhr := e.agent(t, "lon", "lhr", true)
	iad := e.agent(t, "nova", "iad", false) // no render worker
	fr := &fakeRegional{agents: map[string][]store.Agent{"lhr": {lhr}, "iad": {iad}}}
	fc := &fakeChecker{}
	m, _ := e.manager(t, fc)
	m.SetRegional(fr)

	jobID, err := m.Submit(context.Background(), SubmitRequest{TargetIDs: []int64{vid}, CheckTypes: []string{"api", "reachability", "render"}, Headed: true})
	if err != nil {
		t.Fatal(err)
	}
	j := waitJob(t, e.st, jobID)
	tasks, _ := e.st.JobTasks(context.Background(), jobID)
	// api (central) + reachability×2 + render×2, render in iad skipped (no worker).
	if len(tasks) != 5 {
		t.Fatalf("tasks: %+v", tasks)
	}
	var skipped []string
	for _, tk := range tasks {
		if tk.Status == "skipped" {
			skipped = append(skipped, tk.Region+"/"+tk.CheckType+": "+tk.Summary)
		}
	}
	if len(skipped) != 1 || !strings.Contains(skipped[0], "iad/render") || !strings.Contains(skipped[0], "no render worker") {
		t.Errorf("skipped: %v", skipped)
	}
	if j.Counts.OK != 4 {
		t.Errorf("counts: %+v", j.Counts)
	}
	fr.mu.Lock()
	defer fr.mu.Unlock()
	if len(fr.ran) != 3 {
		t.Fatalf("regional runs: %+v", fr.ran)
	}
	for _, r := range fr.ran {
		want := lhr.ID
		if r.Region == "iad" {
			want = iad.ID
		}
		if r.AgentID != want {
			t.Errorf("%s/%s went to agent %d, want %d", r.Region, r.CheckType, r.AgentID, want)
		}
		if r.CheckType == "render" && !r.Headed {
			t.Error("headed flag lost")
		}
	}
}

func TestRegionalWithoutAgentsIsSkipped(t *testing.T) {
	e := newEnv(t)
	vid := e.target(t, "youtube", "video", "AAAAAAAAAA1")
	m, _ := e.manager(t, &fakeChecker{})
	m.SetRegional(&fakeRegional{agents: map[string][]store.Agent{}})
	jobID, err := m.Submit(context.Background(), SubmitRequest{TargetIDs: []int64{vid}, CheckTypes: []string{"reachability"}})
	if err != nil {
		t.Fatal(err)
	}
	waitJob(t, e.st, jobID)
	tasks, _ := e.st.JobTasks(context.Background(), jobID)
	if len(tasks) != 1 || tasks[0].Status != "skipped" || !strings.Contains(tasks[0].Summary, "no region agents yet") {
		t.Errorf("tasks: %+v", tasks)
	}

	// A named region with no agent is skipped with its own reason.
	m.SetRegional(&fakeRegional{agents: map[string][]store.Agent{"lhr": {e.agent(t, "lon", "lhr", true)}}})
	jobID, _ = m.Submit(context.Background(), SubmitRequest{TargetIDs: []int64{vid}, CheckTypes: []string{"reachability"}, Regions: []string{"syd"}})
	waitJob(t, e.st, jobID)
	tasks, _ = e.st.JobTasks(context.Background(), jobID)
	if len(tasks) != 1 || !strings.Contains(tasks[0].Summary, "no enabled agent in region syd") {
		t.Errorf("tasks: %+v", tasks)
	}
}

func TestPickAgentPrefersOnlineRenderCapable(t *testing.T) {
	list := []store.Agent{
		{ID: 1, Status: store.AgentDown, Render: true},
		{ID: 2, Status: store.AgentOnline, Render: false},
		{ID: 3, Status: store.AgentOnline, Render: true},
	}
	if a := pickAgent(list, CheckRender); a == nil || a.ID != 3 {
		t.Errorf("render pick: %+v", a)
	}
	if a := pickAgent(list, "reachability"); a == nil || a.ID != 2 {
		t.Errorf("reachability pick: %+v", a)
	}
	if a := pickAgent(list[:2], CheckRender); a == nil || a.ID != 1 {
		t.Errorf("fallback pick: %+v", a)
	}
}
