package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"geopulse/internal/store"
)

func postJSONReq(t *testing.T, c *http.Client, u, csrf string, v any) *http.Response {
	t.Helper()
	b, _ := json.Marshal(v)
	req, _ := http.NewRequest(http.MethodPost, u, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestSchedulesAdmin(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	tid, _, err := e.st.UpsertTarget(ctx, store.Target{Platform: "youtube", Kind: "video", ExternalID: "AAAAAAAAAA1", Tags: "music", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	c := e.client(t)
	login(t, e, c, "admin")
	csrf := sessionCSRF(t, e, c)

	// Too often for the 15-minute re-check limit.
	res := postForm(t, c, e.srv.URL+"/admin/schedules", csrf, url.Values{"name": {"Fast"}, "scope": {"tag"}, "tag": {"music"},
		"cron_preset": {"custom"}, "cron": {"*/5 * * * *"}, "check_types": {"api"}, "enabled": {"on"}})
	if b := body(t, res); res.StatusCode != http.StatusBadRequest || !strings.Contains(b, "at most every 15 minutes") {
		t.Fatalf("fast schedule: %d", res.StatusCode)
	}

	res = postForm(t, c, e.srv.URL+"/admin/schedules", csrf, url.Values{"name": {"Music daily"}, "scope": {"tag"}, "tag": {"music"},
		"cron_preset": {"0 9 * * *"}, "check_types": {"api", "render"}, "regions": {"lhr"}, "concurrency": {"3"}, "enabled": {"on"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d %s", res.StatusCode, body(t, res))
	}
	res.Body.Close()
	list, _ := e.st.ListSchedules(ctx)
	if len(list) != 1 || list[0].Cron != "0 9 * * *" || list[0].CheckTypes != "api,render" || list[0].Regions != "lhr" ||
		list[0].Concurrency != 3 || !list[0].Enabled || list[0].NextRunAt == nil {
		t.Fatalf("saved %+v", list)
	}

	res, _ = c.Get(e.srv.URL + "/admin")
	page := body(t, res)
	for _, want := range []string{"Music daily", "Every day at 09:00", "targets tagged “music”", "Alert channels", "New schedule"} {
		if !strings.Contains(page, want) {
			t.Errorf("admin page lacks %q", want)
		}
	}

	// Preview.
	var pv struct {
		OK    bool     `json:"ok"`
		Next  []string `json:"next"`
		Error string   `json:"error"`
	}
	getJSONBody(t, c, e.srv.URL+"/api/schedules/preview?cron="+url.QueryEscape("0 */6 * * *"), &pv)
	if !pv.OK || len(pv.Next) != 3 {
		t.Errorf("preview %+v", pv)
	}
	getJSONBody(t, c, e.srv.URL+"/api/schedules/preview?cron="+url.QueryEscape("* * * * *"), &pv)
	if pv.OK || !strings.Contains(pv.Error, "15 minutes") {
		t.Errorf("preview of every minute %+v", pv)
	}

	// Pause, then run now (starts a job and redirects to it), then delete.
	id := list[0].ID
	path := e.srv.URL + "/admin/schedules/" + itoa(id)
	res = postForm(t, c, path+"/toggle", csrf, url.Values{})
	res.Body.Close()
	sc, _ := e.st.ScheduleByID(ctx, id)
	if sc.Enabled || sc.NextRunAt != nil {
		t.Errorf("after pause %+v", sc)
	}
	res = postForm(t, c, path+"/run", csrf, url.Values{})
	res.Body.Close()
	if loc := res.Header.Get("Location"); !strings.HasPrefix(loc, "/run?job=") {
		t.Errorf("run now went to %q (%d)", loc, res.StatusCode)
	}
	res = postForm(t, c, path+"/delete", csrf, url.Values{})
	res.Body.Close()
	if list, _ := e.st.ListSchedules(ctx); len(list) != 0 {
		t.Error("not deleted")
	}

	// Save as schedule from the Run page with existing targets.
	res = postJSONReq(t, c, e.srv.URL+"/api/schedules", csrf, map[string]any{"name": "Picked", "cron": "0 * * * *", "target_ids": []int64{tid},
		"check_types": []string{"api"}})
	if b := body(t, res); res.StatusCode != http.StatusOK || !strings.Contains(b, "schedule_id") {
		t.Fatalf("save from run: %d %s", res.StatusCode, b)
	}
	list, _ = e.st.ListSchedules(ctx)
	if len(list) != 1 || list[0].Scope != store.ScopeTargets || len(list[0].TargetIDs) != 1 || list[0].TargetIDs[0] != tid {
		t.Fatalf("run schedule %+v", list)
	}
	res = postJSONReq(t, c, e.srv.URL+"/api/schedules", csrf, map[string]any{"name": "", "cron": "0 * * * *", "all": true})
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("nameless schedule: %d", res.StatusCode)
	}
	res.Body.Close()

	// Viewers can't manage schedules.
	v := e.client(t)
	login(t, e, v, "viewer")
	vcsrf := sessionCSRF(t, e, v)
	res = postJSONReq(t, v, e.srv.URL+"/api/schedules", vcsrf, map[string]any{"name": "x", "cron": "0 * * * *", "all": true})
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("viewer saved a schedule: %d", res.StatusCode)
	}
	res.Body.Close()
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestAlertsAdmin(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "admin")
	csrf := sessionCSRF(t, e, c)
	const hook = "https://discord.com/api/webhooks/123/SECRETTOKENabcd"

	res := postForm(t, c, e.srv.URL+"/admin/alerts", csrf, url.Values{"discord_url": {"https://example.com/hook"}})
	if b := body(t, res); res.StatusCode != http.StatusBadRequest || !strings.Contains(b, "discord.com/api/webhooks") {
		t.Fatalf("bad webhook: %d", res.StatusCode)
	}
	res = postForm(t, c, e.srv.URL+"/admin/alerts", csrf, url.Values{
		"smtp_host": {"smtp.gmail.com"}, "smtp_port": {"587"}, "smtp_user": {"me@example.com"}, "smtp_password": {"abcd efgh ijkl mnop"},
		"smtp_from": {"me@example.com"}, "smtp_to": {"me@example.com"}, "discord_url": {hook}, "base_url": {"http://localhost:8080/"},
		"private": {"on"}, "render_failed": {"on"}, "render_regions": {"3"}, "send_clears": {"on"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d %s", res.StatusCode, body(t, res))
	}
	res.Body.Close()
	res, _ = c.Get(e.srv.URL + "/admin")
	page := body(t, res)
	if strings.Contains(page, "SECRETTOKEN") || strings.Contains(page, "abcdefghijklmnop") || strings.Contains(page, "abcd efgh") {
		t.Fatal("a saved secret was shown on the admin page")
	}
	for _, want := range []string{"set up (••••abcd)", "Test email", "Test Discord", `value="smtp.gmail.com"`} {
		if !strings.Contains(page, want) {
			t.Errorf("admin page lacks %q", want)
		}
	}
	// Blank secret fields keep what's saved; unticked rules switch off.
	res = postForm(t, c, e.srv.URL+"/admin/alerts", csrf, url.Values{
		"smtp_host": {"smtp.gmail.com"}, "smtp_port": {"465"}, "smtp_user": {"me@example.com"},
		"smtp_from": {"me@example.com"}, "smtp_to": {"me@example.com"}, "render_regions": {"2"}})
	res.Body.Close()
	res, _ = c.Get(e.srv.URL + "/admin")
	page = body(t, res)
	if !strings.Contains(page, "saved (leave blank to keep)") || !strings.Contains(page, "set up (••••abcd)") {
		t.Error("secrets lost when saving with blank fields")
	}
	res = postForm(t, c, e.srv.URL+"/admin/alerts", csrf, url.Values{"discord_clear": {"on"}, "render_regions": {"2"},
		"smtp_host": {"smtp.gmail.com"}, "smtp_port": {"465"}, "smtp_from": {"me@example.com"}, "smtp_to": {"me@example.com"}})
	res.Body.Close()
	res, _ = c.Get(e.srv.URL + "/admin")
	if strings.Contains(body(t, res), "Test Discord") {
		t.Error("Discord not removed")
	}
}
