package server

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"geopulse/internal/store"
)

func TestDataTab(t *testing.T) {
	e := newTestEnv(t)
	c := e.client(t)
	login(t, e, c, "admin")
	csrf := sessionCSRF(t, e, c)
	ctx := context.Background()

	tid, _, _ := e.st.UpsertTarget(ctx, store.Target{Platform: "youtube", Kind: "video", ExternalID: "AAAAAAAAAA1",
		URL: "https://youtu.be/AAAAAAAAAA1", DisplayName: "=HYPERLINK(\"http://evil\")"})
	now := time.Now().Unix()
	_, _ = e.st.InsertResult(ctx, store.CheckResult{TargetID: tid, Region: "central", CheckType: "api", Status: "ok",
		Summary: "+1 OK", DetailsJSON: `{"issues":[]}`, CreatedAt: now})
	_, _ = e.st.InsertResult(ctx, store.CheckResult{TargetID: tid, Region: "central", CheckType: "api", Status: "fail",
		Summary: "old", DetailsJSON: `{}`, CreatedAt: now - 40*86400})

	res, _ := c.Get(e.srv.URL + "/admin")
	page := body(t, res)
	for _, want := range []string{"What's stored", "Keep results (days)", "Download backup", "Results CSV", "How to restore a backup"} {
		if !strings.Contains(page, want) {
			t.Errorf("data tab lacks %q", want)
		}
	}

	// Retention: invalid values are refused, valid ones saved.
	res = postForm(t, c, e.srv.URL+"/admin/data/retention", csrf, url.Values{"results_days": {"30"}, "screenshots_days": {"60"}})
	if b := body(t, res); res.StatusCode != http.StatusBadRequest || !strings.Contains(b, "Keep screenshots between") {
		t.Errorf("invalid retention: %d", res.StatusCode)
	}
	res = postForm(t, c, e.srv.URL+"/admin/data/retention", csrf, url.Values{"results_days": {"30"}, "screenshots_days": {"7"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("save retention: %d", res.StatusCode)
	}
	if r, _ := e.st.GetRetention(ctx, e.box); r.ResultsDays != 30 || r.ScreenshotsDays != 7 {
		t.Fatalf("retention: %+v", r)
	}

	// CSV export: formulas neutralised, the 40-day-old row outside 30 days.
	res, _ = c.Get(e.srv.URL + "/admin/export/results.csv?days=30")
	if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Disposition"), "geoview-results-30d-") {
		t.Fatalf("csv: %d %s", res.StatusCode, res.Header.Get("Content-Disposition"))
	}
	rows, err := csv.NewReader(strings.NewReader(body(t, res))).ReadAll()
	if err != nil || len(rows) != 2 {
		t.Fatalf("csv rows: %v %d", err, len(rows))
	}
	if rows[1][3] != `'=HYPERLINK("http://evil")` || rows[1][11] != "'+1 OK" {
		t.Errorf("formula cells not escaped: %q %q", rows[1][3], rows[1][11])
	}
	res, _ = c.Get(e.srv.URL + "/admin/export/results.json?days=all")
	var out []map[string]any
	if err := json.Unmarshal([]byte(body(t, res)), &out); err != nil || len(out) != 2 {
		t.Fatalf("json: %v %d", err, len(out))
	}
	if _, ok := out[0]["details"].(map[string]any); !ok {
		t.Errorf("details should be embedded JSON: %v", out[0]["details"])
	}
	if code := status(t, c, e.srv.URL+"/admin/export/results.csv?days=0"); code != http.StatusBadRequest {
		t.Errorf("days=0: %d", code)
	}
	if code := status(t, c, e.srv.URL+"/admin/export/users.csv"); code != http.StatusNotFound {
		t.Errorf("unknown export: %d", code)
	}
	res, _ = c.Get(e.srv.URL + "/admin/export/targets.json")
	if b := body(t, res); !strings.Contains(b, "AAAAAAAAAA1") {
		t.Error("targets export")
	}

	// Backup: a real SQLite file that opens and holds the data.
	res, _ = c.Get(e.srv.URL + "/admin/backup")
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !bytes.HasPrefix(raw, []byte("SQLite format 3\x00")) {
		t.Fatalf("backup: %d %d bytes", res.StatusCode, len(raw))
	}
	path := filepath.Join(t.TempDir(), "restore.db")
	_ = os.WriteFile(path, raw, 0o600)
	bst, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer bst.Close()
	var n int
	bst.DB.QueryRow(`SELECT COUNT(*) FROM check_results`).Scan(&n)
	if n != 2 {
		t.Errorf("backup holds %d results", n)
	}
	leftovers, _ := filepath.Glob(filepath.Join(e.dataDir, "backup-*"))
	if len(leftovers) != 0 {
		t.Errorf("backup temp files left: %v", leftovers)
	}

	// Clean up now removes the 40-day-old result (retention is 30 days).
	res = postForm(t, c, e.srv.URL+"/admin/data/cleanup", csrf, nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("cleanup: %d", res.StatusCode)
	}
	e.st.DB.QueryRow(`SELECT COUNT(*) FROM check_results`).Scan(&n)
	if n != 1 {
		t.Errorf("after cleanup %d results, want 1", n)
	}
	res, _ = c.Get(e.srv.URL + "/admin?ok=cleanup_done")
	if b := body(t, res); !strings.Contains(b, "removed 1 results") {
		t.Error("last cleanup summary missing")
	}

	// The viewer can't export or back up.
	v := e.client(t)
	login(t, e, v, "viewer")
	for _, u := range []string{"/admin/backup", "/admin/export/results.csv", "/admin/export/targets.json"} {
		if code := status(t, v, e.srv.URL+u); code != http.StatusForbidden && code != http.StatusSeeOther && code != http.StatusNotFound {
			t.Errorf("viewer %s: %d", u, code)
		}
	}
}
