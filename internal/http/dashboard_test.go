package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"geopulse/internal/store"
)

func TestWorseAndSortRegions(t *testing.T) {
	cases := [][3]string{{"ok", "fail", "fail"}, {"warn", "error", "error"}, {"fail", "error", "fail"}, {"ok", "skipped", "ok"}, {"ok", "warn", "warn"}}
	for _, c := range cases {
		if got := worse(c[0], c[1]); got != c[2] {
			t.Errorf("worse(%s, %s) = %s, want %s", c[0], c[1], got, c[2])
		}
	}
	got := sortRegions(map[string]bool{"lhr": true, "central": true, "iad": true, "local-us": true})
	if strings.Join(got, ",") != "central,iad,lhr,local-us" {
		t.Errorf("sortRegions = %v", got)
	}
}

func TestPercentile(t *testing.T) {
	v := []int{10, 20, 30, 40, 50, 60, 70, 80, 90, 100}
	if p := percentile(v, 0.5); p != 50 {
		t.Errorf("p50 = %d", p)
	}
	if p := percentile(v, 0.95); p != 100 {
		t.Errorf("p95 = %d", p)
	}
	if p := percentile([]int{7}, 0.95); p != 7 {
		t.Errorf("single p95 = %d", p)
	}
}

func TestChartBuckets(t *testing.T) {
	now := time.Date(2026, 12, 11, 15, 40, 0, 0, time.Local)
	for _, c := range []struct {
		hours int
		n     int
		last  time.Time
	}{
		{24, 24, time.Date(2026, 12, 11, 15, 0, 0, 0, time.Local)},
		{168, 28, time.Date(2026, 12, 11, 12, 0, 0, 0, time.Local)},
		{720, 30, time.Date(2026, 12, 11, 0, 0, 0, 0, time.Local)},
	} {
		b := chartBuckets(now, c.hours)
		if len(b) != c.n || !b[len(b)-1].Equal(c.last) {
			t.Errorf("%dh: %d buckets ending %v, want %d ending %v", c.hours, len(b), b[len(b)-1], c.n, c.last)
		}
		for i := 1; i < len(b); i++ {
			if !b[i].After(b[i-1]) {
				t.Fatalf("%dh: buckets not increasing at %d", c.hours, i)
			}
		}
	}
	// Day buckets stay on local midnight across the March DST change.
	b := chartBuckets(time.Date(2026, 3, 20, 9, 0, 0, 0, time.Local), 720)
	for _, d := range b {
		if d.Hour() != 0 || d.Minute() != 0 {
			t.Fatalf("day bucket %v is not midnight", d)
		}
	}
}

func TestBuildCharts(t *testing.T) {
	now := time.Date(2026, 12, 11, 15, 40, 0, 0, time.Local)
	ms := func(v int) *int { return &v }
	at := func(h int) int64 { return time.Date(2026, 12, 11, h, 10, 0, 0, time.Local).Unix() }
	points := []store.ResultPoint{
		{Region: "lhr", Status: "ok", LatencyMS: ms(100), CreatedAt: at(14)},
		{Region: "lhr", Status: "fail", LatencyMS: ms(300), CreatedAt: at(14)},
		{Region: "central", Status: "ok", CreatedAt: at(15)},
		{Region: "lhr", Status: "error", CreatedAt: at(15)},
		{Region: "lhr", Status: "ok", CreatedAt: now.Add(-48 * time.Hour).Unix()}, // outside the range
	}
	d := buildCharts(points, 24, now)
	if strings.Join(d.Regions, ",") != "central,lhr" {
		t.Fatalf("regions = %v", d.Regions)
	}
	last := len(d.Buckets) - 1
	if d.Checks["lhr"][last-1] != 2 || d.Checks["lhr"][last] != 1 || d.Checks["central"][last] != 1 {
		t.Errorf("checks = %v / %v", d.Checks["lhr"], d.Checks["central"])
	}
	if d.Failures["lhr"][last-1] != 1 || d.Failures["lhr"][last] != 1 {
		t.Errorf("failures = %v", d.Failures["lhr"])
	}
	if p := d.P50["lhr"][last-1]; p == nil || *p != 100 {
		t.Errorf("p50 = %v", p)
	}
	if p := d.P95["lhr"][last-1]; p == nil || *p != 300 {
		t.Errorf("p95 = %v", p)
	}
	if d.P50["lhr"][last] != nil || d.P50["central"][last] != nil {
		t.Error("buckets without latency should be null")
	}
}

// seedDashboard adds a YouTube video with an API result that blocks DE and
// regional results from two regions.
func seedDashboard(t *testing.T, e *testEnv) int64 {
	t.Helper()
	ctx := context.Background()
	id, _, err := e.st.UpsertTarget(ctx, store.Target{Platform: "youtube", Kind: "video", ExternalID: "dQw4w9WgXcQ",
		URL: "https://www.youtube.com/watch?v=dQw4w9WgXcQ", DisplayName: "Launch trailer", Tags: "launch, promo", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	lat := 120
	for _, r := range []store.CheckResult{
		{TargetID: id, Region: "central", CheckType: "api", Status: "warn", Summary: "Blocked in DE",
			DetailsJSON: `{"video":{"id":"dQw4w9WgXcQ","found":true,"title":"Launch trailer","region_restriction":{"blocked":["DE"]}}}`, CreatedAt: now - 60},
		{TargetID: id, Region: "local-us", CheckType: "reachability", Status: "ok", LatencyMS: &lat,
			DetailsJSON: `{"agent_country":"US","agent_city":"Kansas City"}`, CreatedAt: now - 50},
		{TargetID: id, Region: "local-de", CheckType: "reachability", Status: "ok", CreatedAt: now - 40,
			DetailsJSON: `{"agent_country":"DE","agent_city":"Frankfurt"}`},
		{TargetID: id, Region: "local-de", CheckType: "render", Status: "fail", Summary: "Not available in your country", CreatedAt: now - 30,
			DetailsJSON: `{"agent_country":"DE","agent_city":"Frankfurt"}`},
	} {
		if _, err := e.st.InsertResult(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func getJSONBody(t *testing.T, c *http.Client, u string, out any) {
	t.Helper()
	res, err := c.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d", u, res.StatusCode)
	}
	if err := json.NewDecoder(res.Body).Decode(out); err != nil {
		t.Fatal(err)
	}
}

func TestDashboardAPIs(t *testing.T) {
	e := newTestEnv(t)
	id := seedDashboard(t, e)
	c := e.client(t)
	login(t, e, c, "viewer") // read-only users see the dashboard too

	var st struct {
		Rows []struct {
			ID      int64             `json:"id"`
			Status  string            `json:"status"`
			Regions map[string]string `json:"regions"`
		} `json:"rows"`
		Regions []string `json:"regions"`
	}
	getJSONBody(t, c, e.srv.URL+"/api/status", &st)
	if strings.Join(st.Regions, ",") != "central,local-de,local-us" {
		t.Errorf("status regions = %v", st.Regions)
	}
	if len(st.Rows) != 1 || st.Rows[0].Regions["local-de"] != "fail" || st.Rows[0].Regions["local-us"] != "ok" || st.Rows[0].Regions["central"] != "warn" {
		t.Errorf("status cells = %+v", st.Rows)
	}
	if len(st.Rows) == 1 && st.Rows[0].Status != "fail" {
		t.Errorf("row status = %q, want the worst region cell (fail)", st.Rows[0].Status)
	}

	var ch chartData
	getJSONBody(t, c, e.srv.URL+"/api/charts?hours=24", &ch)
	if ch.Total != 4 || len(ch.Buckets) != 24 || ch.Step != "hour" {
		t.Errorf("charts: total %d, %d buckets, step %s", ch.Total, len(ch.Buckets), ch.Step)
	}
	getJSONBody(t, c, e.srv.URL+"/api/charts?hours=9999", &ch)
	if ch.Hours != 24 {
		t.Errorf("bad range not clamped: %d", ch.Hours)
	}

	var geo struct {
		HasGeo    bool         `json:"has_geo"`
		Blocked   int          `json:"blocked"`
		Available int          `json:"available"`
		Checked   []geoChecked `json:"checked"`
	}
	getJSONBody(t, c, e.srv.URL+"/api/geo/"+strconv.FormatInt(id, 10), &geo)
	if !geo.HasGeo || geo.Blocked != 1 || geo.Available < 200 {
		t.Errorf("geo = %+v", geo)
	}
	if len(geo.Checked) != 3 {
		t.Errorf("checked from = %+v", geo.Checked)
	}
	if got := status(t, c, e.srv.URL+"/api/geo/99999"); got != http.StatusNotFound {
		t.Errorf("missing target geo: %d", got)
	}

	res, err := c.Get(e.srv.URL + "/targets/" + strconv.FormatInt(id, 10) + "/drawer")
	if err != nil {
		t.Fatal(err)
	}
	html := body(t, res)
	for _, want := range []string{"Launch trailer", "local-de", "Not available in your country", "Raw JSON", "Frankfurt", "blocked in DE"} {
		if !strings.Contains(html, want) {
			t.Errorf("drawer lacks %q", want)
		}
	}
	if strings.Contains(html, "<html") {
		t.Error("drawer should be a fragment, not a full page")
	}

	res, err = c.Get(e.srv.URL + "/dashboard")
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, res)
	for _, want := range []string{`id="chart-checks"`, `data-map`, `id="drawer"`, "/static/js/dashboard.js"} {
		if !strings.Contains(page, want) {
			t.Errorf("dashboard lacks %s", want)
		}
	}
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "connect-src 'self' https://cdn.jsdelivr.net") {
		t.Errorf("CSP: %s", csp)
	}
}

func TestDashboardAPIsNeedLogin(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	for _, p := range []string{"/api/charts", "/api/geo/1", "/targets/1/drawer"} {
		if got := status(t, c, e.srv.URL+p); got != http.StatusUnauthorized && got != http.StatusSeeOther {
			t.Errorf("%s anonymous: %d", p, got)
		}
	}
}
