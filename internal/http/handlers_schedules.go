package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"geopulse/internal/auth"
	"geopulse/internal/jobs"
	"geopulse/internal/scheduler"
	"geopulse/internal/store"
)

// cronPresets are offered on the schedule forms; "custom" shows a text box.
var cronPresets = []struct{ Cron, Label string }{
	{"0 * * * *", "Every hour"},
	{"0 */6 * * *", "Every 6 hours"},
	{"0 */12 * * *", "Every 12 hours (00:00 and 12:00)"},
	{"0 9 * * *", "Every day at 09:00"},
	{"0 9 * * 1-5", "Weekdays at 09:00"},
	{"0 9 * * 1", "Mondays at 09:00"},
}

var reRegion = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// scheduleInput is a schedule as typed in a form or sent from the Run page.
type scheduleInput struct {
	ID          int64
	Name        string
	Scope       string
	Tag         string
	Cron        string
	CheckTypes  []string
	Regions     []string
	Concurrency int
	Enabled     bool
	TargetIDs   []int64
}

// buildSchedule validates input and returns the schedule to save.
func (s *Server) buildSchedule(r *http.Request, in scheduleInput) (store.Schedule, error) {
	sc := store.Schedule{ID: in.ID, Name: strings.TrimSpace(in.Name), Scope: in.Scope, Cron: strings.Join(strings.Fields(in.Cron), " "),
		Concurrency: in.Concurrency, Enabled: in.Enabled}
	if sc.Name == "" || len(sc.Name) > 80 {
		return sc, errors.New("give the schedule a name (up to 80 characters)")
	}
	switch sc.Scope {
	case store.ScopeAll:
	case store.ScopeTag:
		sc.Tag = strings.TrimSpace(in.Tag)
		if sc.Tag == "" || len(sc.Tag) > 60 || strings.Contains(sc.Tag, ",") {
			return sc, errors.New("pick the tag whose targets this schedule checks")
		}
	case store.ScopeTargets:
		if len(in.TargetIDs) == 0 {
			return sc, errors.New("this schedule has no targets")
		}
		if len(in.TargetIDs) > jobs.MaxTasksPerJob {
			return sc, errors.New("too many targets for one schedule")
		}
		sc.TargetIDs = in.TargetIDs
	default:
		return sc, errors.New("choose what the schedule checks")
	}
	lim, err := s.st.GetLimits(r.Context(), s.box)
	if err != nil {
		return sc, err
	}
	if err := scheduler.Validate(sc.Cron, lim.MinRecheckMinutes, time.Now()); err != nil {
		return sc, err
	}
	var types []string
	for _, t := range in.CheckTypes {
		if t != jobs.CheckAPI && t != jobs.CheckReachability && t != jobs.CheckRender {
			return sc, fmt.Errorf("unknown check type %q", t)
		}
		if !containsStr(types, t) {
			types = append(types, t)
		}
	}
	if len(types) == 0 {
		return sc, errors.New("tick at least one check type")
	}
	sc.CheckTypes = strings.Join(types, ",")
	var regions []string
	for _, rg := range in.Regions {
		rg = strings.TrimSpace(rg)
		if !reRegion.MatchString(rg) {
			return sc, fmt.Errorf("invalid region %q", rg)
		}
		if !containsStr(regions, rg) {
			regions = append(regions, rg)
		}
	}
	sc.Regions = strings.Join(regions, ",")
	if sc.Concurrency < 1 || sc.Concurrency > store.MaxConcurrency {
		sc.Concurrency = 4
	}
	if sc.Enabled {
		sc.NextRunAt = scheduler.NextRun(sc.Cron, time.Now())
	}
	return sc, nil
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func scheduleIDParam(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	return id, err == nil && id > 0
}

// formCron reads the preset select, or the custom box when "custom" is picked.
func formCron(r *http.Request) string {
	if c := r.PostFormValue("cron_preset"); c != "" && c != "custom" {
		return c
	}
	return r.PostFormValue("cron")
}

// adminSaveSchedule creates or edits a schedule from the Admin form.
func (s *Server) adminSaveSchedule(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	in := scheduleInput{
		Name: r.PostFormValue("name"), Scope: r.PostFormValue("scope"), Tag: r.PostFormValue("tag"),
		Cron: formCron(r), CheckTypes: r.PostForm["check_types"], Regions: r.PostForm["regions"],
		Enabled: r.PostFormValue("enabled") != "",
	}
	in.Concurrency, _ = strconv.Atoi(r.PostFormValue("concurrency"))
	in.ID, _ = strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	if in.ID > 0 {
		old, err := s.st.ScheduleByID(r.Context(), in.ID)
		if errors.Is(err, store.ErrNotFound) {
			s.renderAdmin(w, r, http.StatusNotFound, "That schedule no longer exists.")
			return
		}
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		in.TargetIDs = old.TargetIDs // the target list is set from the Run page
		if in.Scope == "" {
			in.Scope = old.Scope
		}
	}
	sc, err := s.buildSchedule(r, in)
	if err != nil {
		s.renderAdmin(w, r, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	sess := auth.FromContext(r.Context())
	if sc.ID == 0 {
		sc.CreatedBy = &sess.UserID
	}
	id, err := s.st.SaveSchedule(r.Context(), sc)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	_ = s.st.Audit(r.Context(), sess.UserID, "schedule_saved", map[string]any{"schedule": id, "name": sc.Name, "cron": sc.Cron, "scope": sc.Scope})
	http.Redirect(w, r, "/admin?ok=schedule_saved#schedules", http.StatusSeeOther)
}

func (s *Server) adminToggleSchedule(w http.ResponseWriter, r *http.Request) {
	id, ok := scheduleIDParam(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	sc, err := s.st.ScheduleByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.Redirect(w, r, "/admin#schedules", http.StatusSeeOther)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	enable := !sc.Enabled
	var next *int64
	if enable {
		next = scheduler.NextRun(sc.Cron, time.Now())
	}
	if err := s.st.SetScheduleEnabled(r.Context(), id, enable, next); err != nil {
		s.serverError(w, r, err)
		return
	}
	_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "schedule_toggled", map[string]any{"schedule": id, "enabled": enable})
	key := "schedule_paused"
	if enable {
		key = "schedule_resumed"
	}
	http.Redirect(w, r, "/admin?ok="+key+"#schedules", http.StatusSeeOther)
}

func (s *Server) adminRunSchedule(w http.ResponseWriter, r *http.Request) {
	id, ok := scheduleIDParam(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	jobID, note, err := s.sched.RunNow(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.Redirect(w, r, "/admin#schedules", http.StatusSeeOther)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "schedule_run_now", map[string]any{"schedule": id, "job": jobID})
	if jobID == nil {
		s.renderAdmin(w, r, http.StatusOK, note)
		return
	}
	http.Redirect(w, r, "/run?job="+strconv.FormatInt(*jobID, 10), http.StatusSeeOther)
}

func (s *Server) adminDeleteSchedule(w http.ResponseWriter, r *http.Request) {
	id, ok := scheduleIDParam(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := s.st.DeleteSchedule(r.Context(), id); err != nil {
		s.serverError(w, r, err)
		return
	}
	_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "schedule_deleted", map[string]any{"schedule": id})
	http.Redirect(w, r, "/admin?ok=schedule_deleted#schedules", http.StatusSeeOther)
}

// apiSchedulePreview checks a cron expression and lists its next runs.
func (s *Server) apiSchedulePreview(w http.ResponseWriter, r *http.Request) {
	expr := r.URL.Query().Get("cron")
	if len(expr) > 200 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "too long"})
		return
	}
	lim, err := s.st.GetLimits(r.Context(), s.box)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	now := time.Now()
	if err := scheduler.Validate(expr, lim.MinRecheckMinutes, now); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": capitalize(err.Error()) + "."})
		return
	}
	runs, _ := scheduler.NextRuns(expr, now, 3)
	out := make([]string, len(runs))
	for i, t := range runs {
		out[i] = t.Local().Format("Mon 2 Jan 15:04")
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "next": out})
}

type saveScheduleRequest struct {
	runRequest
	Name string `json:"name"`
	Cron string `json:"cron"`
}

// apiSaveSchedule saves the Run page's selection as a schedule. Pasted lines
// are added as targets first. "Every enabled YouTube target" alone becomes
// a schedule of every enabled target.
func (s *Server) apiSaveSchedule(w http.ResponseWriter, r *http.Request) {
	var req saveScheduleRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	in := scheduleInput{Name: req.Name, Cron: req.Cron, CheckTypes: req.CheckTypes, Regions: req.Regions,
		Concurrency: req.Concurrency, Enabled: true}
	if len(in.CheckTypes) == 0 {
		in.CheckTypes = []string{jobs.CheckAPI}
	}
	// Check the name and timing before any pasted line is saved as a target.
	probe := in
	probe.Scope, probe.TargetIDs = store.ScopeTargets, []int64{1}
	if _, err := s.buildSchedule(r, probe); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": capitalize(err.Error()) + "."})
		return
	}
	var notes []runNote
	if req.All && strings.TrimSpace(req.Lines) == "" && len(req.TargetIDs) == 0 {
		in.Scope = store.ScopeAll
	} else {
		all := req.All
		req.All = false
		ids, n, ok := s.resolveRunTargets(w, r, req.runRequest)
		if !ok {
			return
		}
		notes = n
		if all {
			in.Scope = store.ScopeAll
		} else {
			in.Scope, in.TargetIDs = store.ScopeTargets, dedupeIDs(ids)
		}
	}
	sc, err := s.buildSchedule(r, in)
	if err != nil {
		msg := capitalize(err.Error()) + "."
		if in.Scope == store.ScopeTargets && len(in.TargetIDs) == 0 {
			msg = "Nothing to schedule: no line resolved to a target."
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": msg, "notes": notes})
		return
	}
	sess := auth.FromContext(r.Context())
	sc.CreatedBy = &sess.UserID
	id, err := s.st.SaveSchedule(r.Context(), sc)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	_ = s.st.Audit(r.Context(), sess.UserID, "schedule_saved", map[string]any{"schedule": id, "name": sc.Name, "cron": sc.Cron, "scope": sc.Scope})
	next := ""
	if sc.NextRunAt != nil {
		next = time.Unix(*sc.NextRunAt, 0).Local().Format("Mon 2 Jan 15:04")
	}
	writeJSON(w, http.StatusOK, map[string]any{"schedule_id": id, "next_run": next, "notes": notes})
}

func dedupeIDs(ids []int64) []int64 {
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

// scheduleView is a schedule as listed in Admin.
type scheduleView struct {
	store.Schedule
	What  string // "3 targets", "tag “music”", "every enabled target"
	When  string // preset label or the cron expression
	Types string
}

func describeSchedule(sc store.Schedule) scheduleView {
	v := scheduleView{Schedule: sc, When: sc.Cron}
	switch sc.Scope {
	case store.ScopeAll:
		v.What = "every enabled target"
	case store.ScopeTag:
		v.What = "targets tagged “" + sc.Tag + "”"
	default:
		v.What = fmt.Sprintf("%d %s", len(sc.TargetIDs), map[bool]string{true: "target", false: "targets"}[len(sc.TargetIDs) == 1])
	}
	for _, p := range cronPresets {
		if p.Cron == sc.Cron {
			v.When = p.Label
		}
	}
	labels := map[string]string{}
	for _, c := range defaultCheckTypes {
		labels[c.Code] = c.Label
	}
	var types []string
	for _, t := range strings.Split(sc.CheckTypes, ",") {
		if l, ok := labels[t]; ok {
			types = append(types, l)
		}
	}
	v.Types = strings.Join(types, ", ")
	if sc.Regions != "" && sc.CheckTypes != jobs.CheckAPI {
		v.Types += " · " + strings.ReplaceAll(sc.Regions, ",", ", ")
	}
	return v
}
