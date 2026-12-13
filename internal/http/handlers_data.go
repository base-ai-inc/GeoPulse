package server

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"geopulse/internal/auth"
	"geopulse/internal/maintenance"
	"geopulse/internal/store"
)

// dataView is Admin → Data.
type dataView struct {
	Retention   store.Retention
	Stats       store.DataStats
	Last        *maintenance.LastRun
	AuditDays   int
	MinResults  int
	MaxResults  int
	ExportDays  []int
	DefaultDays int
}

func (s *Server) dataView(r *http.Request) (dataView, error) {
	v := dataView{AuditDays: store.AuditDays, MinResults: store.MinResultsDays, MaxResults: store.MaxResultsDays,
		ExportDays: []int{1, 7, 30, 90, 365}, DefaultDays: 30}
	var err error
	if v.Retention, err = s.st.GetRetention(r.Context(), s.box); err != nil {
		return v, err
	}
	if v.Stats, err = s.st.DataStats(r.Context()); err != nil {
		return v, err
	}
	v.Last, err = s.maint.Last(r.Context())
	return v, err
}

func (s *Server) adminSaveRetention(w http.ResponseWriter, r *http.Request) {
	res, _ := strconv.Atoi(strings.TrimSpace(r.PostFormValue("results_days")))
	shots, _ := strconv.Atoi(strings.TrimSpace(r.PostFormValue("screenshots_days")))
	ret := store.Retention{ResultsDays: res, ScreenshotsDays: shots}
	if err := s.st.SaveRetention(r.Context(), s.box, ret); err != nil {
		s.renderAdmin(w, r, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "retention_saved",
		map[string]any{"results_days": res, "screenshots_days": shots})
	http.Redirect(w, r, "/admin?ok=retention_saved#data", http.StatusSeeOther)
}

func (s *Server) adminRunCleanup(w http.ResponseWriter, r *http.Request) {
	lr, err := s.maint.Run(r.Context(), true)
	if err != nil {
		s.renderAdmin(w, r, http.StatusInternalServerError, "Cleanup stopped: "+err.Error())
		return
	}
	_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "cleanup_run", map[string]any{"counts": lr.Counts})
	http.Redirect(w, r, "/admin?ok=cleanup_done#data", http.StatusSeeOther)
}

// adminBackup streams a consistent copy of the database (VACUUM INTO). Only
// one backup runs at a time.
func (s *Server) adminBackup(w http.ResponseWriter, r *http.Request) {
	if !s.backupMu.TryLock() {
		http.Error(w, "a backup is already being made; try again in a moment", http.StatusTooManyRequests)
		return
	}
	defer s.backupMu.Unlock()
	dir, err := os.MkdirTemp(s.cfg.DataDir, "backup-")
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "geopulse.db")
	if err := s.st.BackupTo(r.Context(), path); err != nil {
		s.serverError(w, r, fmt.Errorf("backup: %w", err))
		return
	}
	f, err := os.Open(path)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	defer f.Close()
	info, _ := f.Stat()
	_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "backup_downloaded", map[string]any{"bytes": info.Size()})
	name := "geoview-backup-" + time.Now().Format("2006-01-02-1504") + ".db"
	h := w.Header()
	h.Set("Content-Type", "application/vnd.sqlite3")
	h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	h.Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	h.Set("Cache-Control", "no-store")
	_, _ = io.Copy(w, f)
}

// csvSafe stops spreadsheet apps treating a cell as a formula.
func csvSafe(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

func optInt(p *int64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatInt(*p, 10)
}

// exportSince reads ?days= (1–3650, default 30; "all" for everything).
func exportSince(r *http.Request) (int64, string, bool) {
	q := r.URL.Query().Get("days")
	switch q {
	case "":
		q = "30"
	case "all":
		return 0, "all", true
	}
	n, err := strconv.Atoi(q)
	if err != nil || n < 1 || n > store.MaxResultsDays {
		return 0, "", false
	}
	return time.Now().Add(-time.Duration(n) * 24 * time.Hour).Unix(), q + "d", true
}

func (s *Server) adminExport(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	what, format, _ := strings.Cut(name, ".")
	if (what != "results" && what != "targets") || (format != "csv" && format != "json") {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	if format == "csv" {
		h.Set("Content-Type", "text/csv; charset=utf-8")
	} else {
		h.Set("Content-Type", "application/json")
	}
	stamp := time.Now().Format("2006-01-02")
	bw := bufio.NewWriterSize(w, 64<<10)
	defer bw.Flush()

	if what == "targets" {
		ts, err := s.st.ListTargets(r.Context(), false)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		h.Set("Content-Disposition", `attachment; filename="geoview-targets-`+stamp+`.`+format+`"`)
		if format == "json" {
			_ = json.NewEncoder(bw).Encode(ts)
		} else {
			cw := csv.NewWriter(bw)
			_ = cw.Write([]string{"id", "platform", "kind", "external_id", "url", "name", "tags", "enabled", "created_at"})
			for _, t := range ts {
				_ = cw.Write([]string{strconv.FormatInt(t.ID, 10), t.Platform, t.Kind, csvSafe(t.ExternalID), csvSafe(t.URL),
					csvSafe(t.DisplayName), csvSafe(t.Tags), strconv.FormatBool(t.Enabled), time.Unix(t.CreatedAt, 0).UTC().Format(time.RFC3339)})
			}
			cw.Flush()
		}
		_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "export", map[string]any{"what": what, "format": format})
		return
	}

	since, label, ok := exportSince(r)
	if !ok {
		http.Error(w, "days must be 1–3650 or all", http.StatusBadRequest)
		return
	}
	h.Set("Content-Disposition", `attachment; filename="geoview-results-`+label+`-`+stamp+`.`+format+`"`)
	n := 0
	var err error
	if format == "json" {
		type row struct {
			ID        int64           `json:"id"`
			CreatedAt string          `json:"created_at"`
			TargetID  int64           `json:"target_id"`
			Target    string          `json:"target"`
			Platform  string          `json:"platform"`
			Kind      string          `json:"kind"`
			URL       string          `json:"url"`
			Region    string          `json:"region"`
			PublicIP  string          `json:"public_ip,omitempty"`
			CheckType string          `json:"check_type"`
			Status    string          `json:"status"`
			Summary   string          `json:"summary"`
			HTTPCode  *int64          `json:"http_code,omitempty"`
			LatencyMS *int64          `json:"latency_ms,omitempty"`
			Details   json.RawMessage `json:"details,omitempty"`
		}
		_, _ = bw.WriteString("[")
		enc := json.NewEncoder(bw)
		err = s.st.EachResultSince(r.Context(), since, func(e store.ExportResult) error {
			if n > 0 {
				_, _ = bw.WriteString(",")
			}
			n++
			var det json.RawMessage
			if json.Valid([]byte(e.DetailsJSON)) {
				det = json.RawMessage(e.DetailsJSON)
			}
			return enc.Encode(row{e.ID, time.Unix(e.CreatedAt, 0).UTC().Format(time.RFC3339), e.TargetID, e.TargetName, e.Platform, e.Kind,
				e.URL, e.Region, e.PublicIP, e.CheckType, e.Status, e.Summary, e.HTTPCode, e.LatencyMS, det})
		})
		_, _ = bw.WriteString("]\n")
	} else {
		cw := csv.NewWriter(bw)
		_ = cw.Write([]string{"id", "created_at", "target_id", "target", "platform", "kind", "url", "region", "public_ip",
			"check_type", "status", "summary", "http_code", "latency_ms"})
		err = s.st.EachResultSince(r.Context(), since, func(e store.ExportResult) error {
			n++
			return cw.Write([]string{strconv.FormatInt(e.ID, 10), time.Unix(e.CreatedAt, 0).UTC().Format(time.RFC3339),
				strconv.FormatInt(e.TargetID, 10), csvSafe(e.TargetName), e.Platform, e.Kind, csvSafe(e.URL), csvSafe(e.Region),
				e.PublicIP, e.CheckType, e.Status, csvSafe(e.Summary), optInt(e.HTTPCode), optInt(e.LatencyMS)})
		})
		cw.Flush()
	}
	if err != nil {
		// Headers are gone; the truncated file is the signal, and the log has why.
		s.log.Error("export results", "err", err)
		return
	}
	_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "export",
		map[string]any{"what": what, "format": format, "days": label, "rows": n})
}
