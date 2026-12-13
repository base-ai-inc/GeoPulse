package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRunFromLinesWithProgressStream(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "admin")
	csrf := sessionCSRF(t, e, c)

	payload := `{"lines":"https://youtu.be/AAAAAAAAAA1\nhttps://www.facebook.com/SomePage\nnot a link at all ###","check_types":["api","render"],"regions":["iad","lhr"],"concurrency":2}`
	res := postJSON(t, c, e.srv.URL+"/api/jobs", csrf, payload)
	var out struct {
		JobID int64 `json:"job_id"`
		Notes []struct{ Input, Message string }
		Error string
	}
	json.Unmarshal([]byte(body(t, res)), &out)
	if res.StatusCode != http.StatusOK || out.JobID == 0 {
		t.Fatalf("run: %d %+v", res.StatusCode, out)
	}

	// The SSE stream starts with a snapshot of the job.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, e.srv.URL+"/api/jobs/"+strconv.FormatInt(out.JobID, 10)+"/events", nil)
	sres, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if ct := sres.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	sc := bufio.NewScanner(sres.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	var event string
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "event: ") {
			event = strings.TrimPrefix(line, "event: ")
		}
		if strings.HasPrefix(line, "data: ") {
			if event != "snapshot" || !strings.Contains(line, `"tasks"`) {
				t.Fatalf("first event %q: %s", event, line)
			}
			break
		}
	}
	sres.Body.Close()

	snap := waitJob(t, c, e.srv.URL, out.JobID)
	// Video + Facebook page: 2 api tasks + 2 targets × render × 2 regions.
	// The Facebook API check fails: no Meta app is configured in this test.
	cn := snap.Job.Counts
	if cn.Total != 6 || cn.Warn != 1 || cn.Failed != 1 || cn.Skipped != 4 || snap.Job.Status != "done" {
		t.Fatalf("counts %+v status %s", cn, snap.Job.Status)
	}

	// Jobs list shows it; retry re-runs only the failed task; cancel of a finished job is refused.
	res, _ = c.Get(e.srv.URL + "/api/jobs")
	if !strings.Contains(body(t, res), `"id":`+strconv.FormatInt(out.JobID, 10)) {
		t.Error("job missing from list")
	}
	res = postJSON(t, c, e.srv.URL+"/api/jobs/"+strconv.FormatInt(out.JobID, 10)+"/retry", csrf, `{}`)
	if b := body(t, res); !strings.Contains(b, `"retried":1`) {
		t.Errorf("retry: %s", b)
	}
	waitJob(t, c, e.srv.URL, out.JobID)
	res = postJSON(t, c, e.srv.URL+"/api/jobs/"+strconv.FormatInt(out.JobID, 10)+"/cancel", csrf, `{}`)
	res.Body.Close()
	if res.StatusCode != http.StatusConflict {
		t.Errorf("cancel finished job: %d", res.StatusCode)
	}
}

func TestRunRejectsNothingAndViewer(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "admin")
	csrf := sessionCSRF(t, e, c)
	res := postJSON(t, c, e.srv.URL+"/api/jobs", csrf, `{"lines":"","target_ids":[]}`)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("empty run: %d", res.StatusCode)
	}

	v := e.client(t)
	login(t, e, v, "viewer")
	vcsrf := sessionCSRF(t, e, v)
	res = postJSON(t, v, e.srv.URL+"/api/jobs", vcsrf, `{"all":true}`)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("viewer run: %d", res.StatusCode)
	}
	if got := status(t, v, e.srv.URL+"/run"); got != http.StatusOK {
		t.Errorf("viewer /run: %d", got)
	}
}
