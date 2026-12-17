package server

import (
	"context"
	"geopulse"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"geopulse/internal/agents"
	"geopulse/internal/auth"
	"geopulse/internal/checks"
	"geopulse/internal/parse"
	"geopulse/internal/store"
	"geopulse/internal/wall"
)

// ---------- auth ----------

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if auth.FromContext(r.Context()) != nil {
		http.Redirect(w, r, auth.SafeNext(r.URL.Query().Get("next")), http.StatusSeeOther)
		return
	}
	pd := s.page(r, "Sign in", "login", map[string]string{"Next": auth.SafeNext(r.URL.Query().Get("next"))})
	s.render(w, r, http.StatusOK, "admin/login.html", pd)
}

func (s *Server) loginSubmit(w http.ResponseWriter, r *http.Request) {
	ip := auth.ClientIP(r)
	next := auth.SafeNext(r.PostFormValue("next"))
	fail := func(status int, msg string) {
		pd := s.page(r, "Sign in", "login", map[string]string{"Next": next, "Username": r.PostFormValue("username")})
		pd.Error = msg
		s.render(w, r, status, "admin/login.html", pd)
	}
	if s.limiter.Blocked(ip) {
		fail(http.StatusTooManyRequests, "Too many failed attempts. Try again in 15 minutes.")
		return
	}
	u, err := s.auth.Authenticate(r.Context(), r.PostFormValue("username"), r.PostFormValue("password"))
	if err != nil {
		s.limiter.Fail(ip)
		_ = s.st.Audit(r.Context(), 0, "login_failed", map[string]any{"username": r.PostFormValue("username"), "ip": ip})
		fail(http.StatusUnauthorized, "Invalid username or password.")
		return
	}
	s.limiter.Reset(ip)
	if _, err := s.auth.Login(w, r, u); err != nil {
		s.serverError(w, r, err)
		return
	}
	_ = s.st.Audit(r.Context(), u.ID, "login", map[string]any{"ip": ip})
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if sess := auth.FromContext(r.Context()); sess != nil {
		_ = s.st.Audit(r.Context(), sess.UserID, "logout", nil)
	}
	s.auth.Logout(w, r)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// ---------- pages ----------

type dashboardData struct {
	Stats      store.DashboardStats
	HealthyPct int
	Quota      checks.QuotaStatus
	MetaCalls  int
	MetaBudget int
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	st, err := s.st.DashboardStats(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	q, err := s.yt.Quota(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	mc, err := s.yt.MetaCallsThisHour(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "dashboard/index.html",
		s.page(r, "Dashboard", "dashboard", dashboardData{Stats: st, HealthyPct: st.HealthyPct(), Quota: q,
			MetaCalls: mc, MetaBudget: checks.MetaHourlyBudget}))
}

type runData struct {
	Regions        []regionOption
	CanHeaded      bool // some enabled agent allows a visible browser window
	CheckTypes     []checkTypeOption
	CanRun         bool
	JobID          int64
	PoolSize       int
	MaxConcurrency int
	MinRecheck     int
	CronPresets    []struct{ Cron, Label string }
}

type regionOption struct{ Code, Label, Hint string }
type checkTypeOption struct{ Code, Label, Hint string }

var defaultRegions = []regionOption{
	{"iad", "US East (iad)", ""}, {"sjc", "US West (sjc)", ""}, {"lhr", "London (lhr)", ""}, {"fra", "Frankfurt (fra)", ""},
	{"sin", "Singapore (sin)", ""}, {"nrt", "Tokyo (nrt)", ""},
}

var defaultCheckTypes = []checkTypeOption{
	{"api", "API status", "Privacy, embeddable, region restrictions (central, once)"},
	{"reachability", "Reachability", "One HTTP GET per region"},
	{"render", "Page render", "One headless load per region, all media blocked"},
}

func (s *Server) runPage(w http.ResponseWriter, r *http.Request) {
	lim, err := s.st.GetLimits(r.Context(), s.box)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := runData{CheckTypes: defaultCheckTypes, CanRun: auth.FromContext(r.Context()).IsAdmin(),
		PoolSize: lim.Concurrency, MaxConcurrency: store.MaxConcurrency, MinRecheck: lim.MinRecheckMinutes, CronPresets: cronPresets}
	if d.Regions, d.CanHeaded, err = s.regionOptions(r.Context()); err != nil {
		s.serverError(w, r, err)
		return
	}
	d.JobID, _ = strconv.ParseInt(r.URL.Query().Get("job"), 10, 64)
	s.render(w, r, http.StatusOK, "run/index.html", s.page(r, "Run checks", "run", d))
}

// regionOptions lists regions with an enabled agent, for the region pickers.
func (s *Server) regionOptions(ctx context.Context) (out []regionOption, canHeaded bool, err error) {
	byRegion, err := s.agents.EnabledAgents(ctx)
	if err != nil {
		return nil, false, err
	}
	for region, list := range byRegion {
		label := region
		var where, names []string
		for _, a := range list {
			names = append(names, a.Name)
			if a.City != "" {
				where = append(where, a.City)
			}
			canHeaded = canHeaded || a.AllowHeaded
		}
		if len(where) > 0 {
			label += " — " + where[0]
		}
		out = append(out, regionOption{Code: region, Label: label, Hint: strings.Join(names, ", ")})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out, canHeaded, nil
}

func (s *Server) targetsPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "targets/index.html", s.page(r, "Targets", "targets", nil))
}

// ---------- admin ----------

type adminData struct {
	Build          geopulse.Build // version and git commit, shown as a badge
	Users          []store.User
	Viewer         *store.User
	Audit          []store.AuditEntry
	AuditAction    string              // audit log filter ("" = everything)
	AuditActions   []auditActionOption // filter choices
	AuditTotal     int64               // entries matching the filter
	AuditMore      bool                // more match than are shown
	Locations      []locationRow       // local agent's VPN location history, newest first
	FloorRecheck   int
	MaxConcurrency int
	Limits         store.Limits
	Credentials    []store.Credential
	YouTubeKey     *store.Credential
	MetaApp        *store.Credential
	TwitchApp      *store.Credential
	PageTokens     []store.Credential
	MetaCalls      int
	MetaBudget     int
	Quota          checks.QuotaStatus
	CheckerOK      bool
	CheckerError   string
	Tab            string // section to show when the URL has no #hash
	Wall           wall.Config
	Agents         []store.Agent
	AgentSecret    bool
	FlyRegions     []agents.FlyRegion
	WallMaxCols    int
	WallMaxRows    int
	Schedules      []scheduleView
	Tags           []string
	Regions        []regionOption
	CheckTypes     []checkTypeOption
	CronPresets    []struct{ Cron, Label string }
	Alerts         alertsView
	Data           dataView
}

func (s *Server) adminData(r *http.Request) (adminData, error) {
	var d adminData
	var err error
	d.Build = s.build
	if d.Users, err = s.st.ListUsers(r.Context()); err != nil {
		return d, err
	}
	for i := range d.Users {
		if d.Users[i].Role == store.RoleViewer {
			d.Viewer = &d.Users[i]
		}
	}
	if err = s.auditData(r, &d); err != nil {
		return d, err
	}
	if d.Locations, err = s.locationHistory(r.Context()); err != nil {
		return d, err
	}
	d.FloorRecheck, d.MaxConcurrency = store.RecheckFloorMinutes, store.MaxConcurrency
	if d.Limits, err = s.st.GetLimits(r.Context(), s.box); err != nil {
		return d, err
	}
	if d.Credentials, err = s.st.ListCredentials(r.Context()); err != nil {
		return d, err
	}
	for i := range d.Credentials {
		switch c := &d.Credentials[i]; c.Platform {
		case "youtube":
			d.YouTubeKey = c
		case checks.PlatformMeta:
			d.MetaApp = c
		case parse.Twitch:
			d.TwitchApp = c
		case "facebook":
			d.PageTokens = append(d.PageTokens, *c)
		}
	}
	if d.Quota, err = s.yt.Quota(r.Context()); err != nil {
		return d, err
	}
	if d.MetaCalls, err = s.yt.MetaCallsThisHour(r.Context()); err != nil {
		return d, err
	}
	d.MetaBudget = checks.MetaHourlyBudget
	if d.Wall, err = wall.Load(r.Context(), s.st, s.box); err != nil {
		return d, err
	}
	if d.Agents, err = s.st.ListAgents(r.Context()); err != nil {
		return d, err
	}
	sortAgentsBySeen(d.Agents)
	d.AgentSecret = s.agents.Configured()
	d.FlyRegions = agents.FlyRegions
	d.WallMaxCols, d.WallMaxRows = wall.MaxCols, wall.MaxRows
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	switch err := s.checker.Health(ctx); {
	case !s.checker.Configured():
		d.CheckerError = "GEOPULSE_CHECKER_TOKEN is not set in .env (16+ characters)."
	case err != nil:
		d.CheckerError = "api-checker is not reachable at " + s.cfg.APICheckerURL + "."
	default:
		d.CheckerOK = true
	}
	scheds, err := s.st.ListSchedules(r.Context())
	if err != nil {
		return d, err
	}
	for _, sc := range scheds {
		d.Schedules = append(d.Schedules, describeSchedule(sc))
	}
	if d.Tags, err = s.st.AllTags(r.Context()); err != nil {
		return d, err
	}
	if d.Regions, _, err = s.regionOptions(r.Context()); err != nil {
		return d, err
	}
	d.CheckTypes, d.CronPresets = defaultCheckTypes, cronPresets
	if d.Alerts, err = s.alertsData(r); err != nil {
		return d, err
	}
	if d.Data, err = s.dataView(r); err != nil {
		return d, err
	}
	return d, nil
}

func (s *Server) adminPage(w http.ResponseWriter, r *http.Request) {
	s.renderAdmin(w, r, http.StatusOK, "")
}

func (s *Server) renderAdmin(w http.ResponseWriter, r *http.Request, status int, errMsg string) {
	s.renderAdminWith(w, r, status, errMsg, nil)
}

// renderAdminWith lets a failed form put back what the user typed.
func (s *Server) renderAdminWith(w http.ResponseWriter, r *http.Request, status int, errMsg string, edit func(*adminData)) {
	d, err := s.adminData(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if edit != nil {
		edit(&d)
	}
	// Re-open the section the failed form came from.
	switch p := r.URL.Path; {
	case r.URL.Query().Has("audit"):
		d.Tab = "audit"
	case strings.HasPrefix(p, "/admin/credentials"):
		d.Tab = "credentials"
	case strings.HasPrefix(p, "/admin/agents"):
		d.Tab = "agents"
	case strings.HasPrefix(p, "/admin/limits"):
		d.Tab = "limits"
	case strings.HasPrefix(p, "/admin/schedules"):
		d.Tab = "schedules"
	case strings.HasPrefix(p, "/admin/alerts"):
		d.Tab = "alerts"
	case strings.HasPrefix(p, "/admin/data"):
		d.Tab = "data"
	case strings.HasPrefix(p, "/admin/password"), strings.HasPrefix(p, "/admin/viewer"):
		d.Tab = "users"
	default:
		d.Tab = "wall"
	}
	pd := s.page(r, "Admin", "admin", d)
	pd.Error = errMsg
	s.render(w, r, status, "admin/index.html", pd)
}

func (s *Server) adminChangePassword(w http.ResponseWriter, r *http.Request) {
	sess := auth.FromContext(r.Context())
	u, err := s.st.UserByID(r.Context(), sess.UserID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	cur, nw, confirm := r.PostFormValue("current"), r.PostFormValue("new"), r.PostFormValue("confirm")
	switch {
	case !auth.CheckPassword(u.PasswordHash, cur):
		s.renderAdmin(w, r, http.StatusBadRequest, "Current password is incorrect.")
		return
	case nw != confirm:
		s.renderAdmin(w, r, http.StatusBadRequest, "New passwords do not match.")
		return
	}
	if err := auth.ValidatePassword(nw); err != nil {
		s.renderAdmin(w, r, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	hash, err := auth.HashPassword(nw)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if err := s.st.SetPassword(r.Context(), u.ID, hash); err != nil {
		s.serverError(w, r, err)
		return
	}
	_ = s.st.DeleteUserSessions(r.Context(), u.ID, sess.IDHash)
	_ = s.st.Audit(r.Context(), u.ID, "password_changed", nil)
	http.Redirect(w, r, "/admin?ok=password_changed#users", http.StatusSeeOther)
}

func (s *Server) adminSaveViewer(w http.ResponseWriter, r *http.Request) {
	sess := auth.FromContext(r.Context())
	username := strings.TrimSpace(r.PostFormValue("username"))
	pw := r.PostFormValue("password")
	if username == "" || len(username) > 64 {
		s.renderAdmin(w, r, http.StatusBadRequest, "Viewer username is required (max 64 characters).")
		return
	}
	if err := auth.ValidatePassword(pw); err != nil {
		s.renderAdmin(w, r, http.StatusBadRequest, "Viewer "+err.Error()+".")
		return
	}
	if other, err := s.st.UserByUsername(r.Context(), username); err == nil && other.Role != store.RoleViewer {
		s.renderAdmin(w, r, http.StatusBadRequest, "That username belongs to an admin account.")
		return
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	viewer, err := s.st.ViewerUser(r.Context())
	switch {
	case err == store.ErrNotFound:
		_, err = s.st.CreateUser(r.Context(), username, hash, store.RoleViewer)
	case err == nil:
		if err = s.st.UpdateUserCredentials(r.Context(), viewer.ID, username, hash); err == nil {
			err = s.st.DeleteUserSessions(r.Context(), viewer.ID, "")
		}
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	_ = s.st.Audit(r.Context(), sess.UserID, "viewer_saved", map[string]any{"username": username})
	http.Redirect(w, r, "/admin?ok=viewer_saved#users", http.StatusSeeOther)
}

func (s *Server) adminDeleteViewer(w http.ResponseWriter, r *http.Request) {
	sess := auth.FromContext(r.Context())
	viewer, err := s.st.ViewerUser(r.Context())
	if err == store.ErrNotFound {
		http.Redirect(w, r, "/admin#users", http.StatusSeeOther)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if err := s.st.DeleteUser(r.Context(), viewer.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	_ = s.st.Audit(r.Context(), sess.UserID, "viewer_deleted", map[string]any{"username": viewer.Username})
	http.Redirect(w, r, "/admin?ok=viewer_deleted#users", http.StatusSeeOther)
}

// ---------- JSON API ----------

func (s *Server) apiMe(w http.ResponseWriter, r *http.Request) {
	sess := auth.FromContext(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"username": sess.Username, "role": sess.Role})
}

func (s *Server) apiTargets(w http.ResponseWriter, r *http.Request) {
	rows, err := s.st.ListTargets(r.Context(), false)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rows": rows})
}

func (s *Server) apiRegions(w http.ResponseWriter, r *http.Request) {
	hours, _ := strconv.Atoi(r.URL.Query().Get("hours"))
	if hours <= 0 || hours > 24*90 {
		hours = 24
	}
	rows, err := s.st.ChecksByRegion(r.Context(), time.Now().Add(-time.Duration(hours)*time.Hour).Unix())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rows": rows, "hours": hours})
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
