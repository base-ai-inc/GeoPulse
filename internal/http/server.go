// Package server wires the HTTP routes, middleware and page handlers.
package server

import (
	"context"
	"encoding/json"
	"geopulse"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"geopulse/internal/agents"
	"geopulse/internal/alerts"
	"geopulse/internal/auth"
	"geopulse/internal/checker"
	"geopulse/internal/checks"
	"geopulse/internal/config"
	"geopulse/internal/crypto"
	"geopulse/internal/jobs"
	"geopulse/internal/maintenance"
	"geopulse/internal/scheduler"
	"geopulse/internal/store"
	"geopulse/web"
)

type Options struct {
	Config  *config.Config
	Store   *store.Store
	Box     *crypto.Box
	Logger  *slog.Logger
	Build   geopulse.Build  // version shown in the footer, Admin and /healthz
	Assets  fs.FS           // defaults to the embedded web.FS
	Checker *checker.Client // defaults to cfg.APICheckerURL / cfg.CheckerToken
	Sender  alerts.Sender   // defaults to email + webhooks over the network
}

type Server struct {
	cfg     *config.Config
	st      *store.Store
	box     *crypto.Box
	log     *slog.Logger
	auth    *auth.Manager
	views   *renderer
	static  fs.FS
	limiter *auth.FailureLimiter
	build   geopulse.Build
	checker *checker.Client
	yt      *checks.Service
	jobs    *jobs.Manager
	agents  *agents.Service
	sched   *scheduler.Scheduler
	alerts  *alerts.Engine
	maint   *maintenance.Service

	backupMu sync.Mutex
}

func New(o Options) (*Server, error) {
	assets := o.Assets
	if assets == nil {
		assets = web.FS
	}
	views, err := newRenderer(assets)
	if err != nil {
		return nil, err
	}
	static, err := fs.Sub(assets, "static")
	if err != nil {
		return nil, err
	}
	cli := o.Checker
	if cli == nil {
		cli = checker.New(o.Config.APICheckerURL, o.Config.CheckerToken)
	}
	yt := checks.NewService(o.Store, o.Box, cli, o.Logger)
	ag := agents.NewService(o.Store, o.Box, agents.NewClient(o.Config.AgentSecret), o.Config.DataDir, o.Logger)
	jm := jobs.NewManager(o.Store, o.Box, yt, o.Logger)
	jm.SetRegional(ag)
	sender := o.Sender
	if sender == nil {
		sender = alerts.NewNetSender()
	}
	return &Server{
		cfg:     o.Config,
		st:      o.Store,
		box:     o.Box,
		log:     o.Logger,
		auth:    auth.NewManager(o.Store, o.Config.SecureCookies, o.Config.SessionTTL, o.Logger),
		views:   views,
		static:  static,
		limiter: auth.NewFailureLimiter(10, 15*time.Minute),
		build:   o.Build,
		checker: cli,
		yt:      yt,
		jobs:    jm,
		agents:  ag,
		sched:   scheduler.New(o.Store, o.Box, jm, o.Logger),
		alerts:  alerts.NewEngine(o.Store, o.Box, sender, o.Logger),
		maint:   maintenance.New(o.Store, o.Box, o.Config.DataDir, o.Logger),
	}, nil
}

// Start runs the job queue until ctx ends (re-queuing tasks a previous run
// left unfinished). Wait blocks until it has stopped.
func (s *Server) Start(ctx context.Context) error {
	if u := s.cfg.LocalAgentURL; u != "" {
		if err := s.agents.EnsureAgent(ctx, "Local agent", u); err != nil {
			s.log.Warn("GEOPULSE_LOCAL_AGENT_URL not registered", "url", u, "err", err)
		}
	}
	if err := s.jobs.Start(ctx); err != nil {
		return err
	}
	if !s.cfg.DisableAgentPings {
		go s.agents.PingLoop(ctx)
	}
	go s.sched.Loop(ctx)
	go s.alerts.Loop(ctx)
	if !s.cfg.DisableAgentPings { // tests run without background loops
		go s.maint.Loop(ctx)
	}
	return nil
}
func (s *Server) Wait() { s.jobs.Wait() }

func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(s.logRequests)
	r.Use(middleware.Recoverer)
	r.Use(securityHeaders)

	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": s.build.Version})
	})
	r.Handle("/static/*", http.StripPrefix("/static/", staticCache(http.FileServer(http.FS(s.static)))))

	r.Group(func(r chi.Router) {
		r.Use(s.auth.LoadSession)
		r.Use(s.auth.CSRF)

		r.Get("/login", s.loginPage)
		r.Post("/login", s.loginSubmit)
		r.Post("/logout", s.logout)

		r.Group(func(r chi.Router) {
			r.Use(auth.RequireUser)
			r.Get("/", s.wallPage)
			r.Get("/view", s.wallPage)
			r.Get("/dashboard", s.dashboard)
			r.Get("/run", s.runPage)
			r.Get("/targets", s.targetsPage)
			r.Get("/targets/{id}", s.targetDetail)

			r.Get("/api/me", s.apiMe)
			r.Get("/api/status", s.apiStatus)
			r.Get("/api/targets", s.apiTargets)
			r.Get("/api/regions", s.apiRegions)
			r.Get("/api/charts", s.apiCharts)
			r.Get("/api/geo/{id}", s.apiGeo)
			r.Get("/targets/{id}/drawer", s.targetDrawer)
			r.Get("/api/quota", s.apiQuota)
			r.Get("/api/jobs", s.apiJobs)
			r.Get("/api/jobs/{id}", s.apiJob)
			r.Get("/api/jobs/{id}/events", s.apiJobEvents)
			r.Get("/screenshots/{id}", s.screenshot)
			r.Get("/api/schedules/preview", s.apiSchedulePreview)
			r.Get("/partials/location", s.locationPartial)
		})

		r.Group(func(r chi.Router) {
			r.Use(auth.RequireAdmin)
			r.Get("/admin", s.adminPage)
			r.Get("/admin/vpn", s.vpnReportPage)
			r.Post("/admin/vpn/{id}/note", s.vpnNoteSave)
			r.Post("/admin/password", s.adminChangePassword)
			r.Post("/admin/viewer", s.adminSaveViewer)
			r.Post("/admin/viewer/delete", s.adminDeleteViewer)
			r.Post("/admin/credentials/youtube", s.adminSaveYouTubeKey)
			r.Post("/admin/credentials/meta-app", s.adminSaveMetaApp)
			r.Post("/admin/credentials/twitch-app", s.adminSaveTwitchApp)
			r.Post("/admin/credentials/facebook", s.adminAddFacebookToken)
			r.Post("/admin/credentials/{id}/test", s.adminTestCredential)
			r.Post("/admin/credentials/{id}/delete", s.adminDeleteCredential)
			r.Post("/admin/limits", s.adminSaveLimits)
			r.Post("/admin/wall", s.adminSaveWall)
			r.Post("/admin/schedules", s.adminSaveSchedule)
			r.Post("/admin/schedules/{id}/toggle", s.adminToggleSchedule)
			r.Post("/admin/schedules/{id}/run", s.adminRunSchedule)
			r.Post("/admin/schedules/{id}/delete", s.adminDeleteSchedule)
			r.Post("/api/schedules", s.apiSaveSchedule)
			r.Post("/admin/alerts", s.adminSaveAlerts)
			r.Post("/admin/data/retention", s.adminSaveRetention)
			r.Post("/admin/data/cleanup", s.adminRunCleanup)
			r.Get("/admin/backup", s.adminBackup)
			r.Get("/admin/export/{name}", s.adminExport)
			r.Post("/admin/alerts/test/{channel}", s.adminTestAlert)
			r.Get("/admin/agents", func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/admin#agents", http.StatusSeeOther)
			})
			r.Post("/admin/agents", s.adminAddAgent)
			r.Post("/admin/agents/fly", s.adminAddFlyAgents)
			r.Post("/admin/agents/{id}", s.adminUpdateAgent)
			r.Post("/admin/agents/{id}/ping", s.adminPingAgent)
			r.Post("/admin/agents/{id}/locate", s.adminLocateAgent)
			r.Post("/admin/agents/{id}/delete", s.adminDeleteAgent)

			r.Post("/targets/detect", s.targetsDetect)
			r.Post("/targets/add", s.targetsAdd)
			r.Post("/targets/confirm-channel", s.targetsConfirmChannel)
			r.Post("/targets/{id}", s.targetUpdate)
			r.Post("/targets/{id}/check", s.targetCheck)
			r.Post("/targets/{id}/delete", s.targetDelete)
			r.Post("/api/targets/check", s.apiCheckTargets)
			r.Post("/api/targets/delete", s.apiDeleteTargets)
			r.Post("/api/jobs", s.apiRunJob)
			r.Post("/api/jobs/{id}/cancel", s.apiJobCancel)
			r.Post("/api/jobs/{id}/retry", s.apiJobRetry)
		})
	})
	return r
}

func (s *Server) page(r *http.Request, title, active string, data any) PageData {
	u := auth.FromContext(r.Context())
	var loc *locationView
	if u != nil {
		loc = s.localLocation(r.Context(), u.IsAdmin())
	}
	return PageData{
		Location: loc,
		Title:    title,
		Active:   active,
		User:     u,
		CSRF:     s.auth.CSRFToken(r),
		Flash:    flashMessages[r.URL.Query().Get("ok")],
		Version:  s.build.Version,
		Data:     data,
	}
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, page string, data PageData) {
	if err := s.views.render(w, status, page, data); err != nil {
		s.log.Error("render", "page", page, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	s.log.Error("request failed", "path", r.URL.Path, "err", err)
	if len(r.URL.Path) >= 5 && r.URL.Path[:5] == "/api/" {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}
	http.Error(w, "internal error", http.StatusInternalServerError)
}

// Flash messages are looked up by key so no user input is reflected into pages.
var flashMessages = map[string]string{
	"password_changed":    "Password changed. Your other sessions were signed out.",
	"viewer_saved":        "Viewer account saved.",
	"viewer_deleted":      "Viewer account removed.",
	"key_saved":           "YouTube API key saved and verified.",
	"key_saved_untest":    "YouTube API key saved, but it could not be tested yet — see the credential row.",
	"agent_located":       "Location detected — see the agent's region and location below. Checks from it are filed under that region.",
	"cred_tested":         "Credential tested — see the result in the list.",
	"meta_saved":          "Meta app saved and tested. Next, paste a token below to connect your Pages.",
	"meta_saved_untest":   "Meta app saved, but it could not be tested yet — see the result in the Meta app card.",
	"twitch_saved":        "Twitch app saved and tested. Twitch channels, videos and clips now get an API check.",
	"twitch_saved_untest": "Twitch app saved, but it could not be tested yet — see the result in the Twitch card.",
	"fb_pages_saved":      "Facebook Page token saved. Its Pages were added as targets — check them on Targets.",
	"cred_deleted":        "Credential deleted.",
	"limits_saved":        "Limits saved.",
	"wall_saved":          "Wall saved. Open it with “Open wall”.",
	"agent_added":         "Agent added.",
	"fly_added":           "Fly.io agents added and pinged once — they now sleep until a check needs them.",
	"fly_added_problems":  "Fly.io agents added, but some didn't answer — see their status and the hint below each.",
	"fly_none_new":        "Those Fly.io regions were already registered.",
	"agent_saved":         "Agent saved.",
	"agent_pinged":        "Agent answered — details below.",
	"agent_deleted":       "Agent removed.",
	"target_saved":        "Target saved.",
	"target_deleted":      "Target deleted.",
	"schedule_saved":      "Schedule saved.",
	"schedule_paused":     "Schedule paused.",
	"schedule_resumed":    "Schedule resumed.",
	"schedule_deleted":    "Schedule deleted.",
	"alerts_saved":        "Alert settings saved. Use the Test buttons to check each channel.",
	"alert_test_sent":     "Test message sent. Check that it arrived.",
	"retention_saved":     "Retention saved. The next cleanup (every 6 hours, or “Clean up now”) applies it.",
	"cleanup_done":        "Cleanup finished — see “Last cleanup” below.",
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

const csp = "default-src 'self'; " +
	"script-src 'self' https://cdn.jsdelivr.net 'unsafe-eval'; " + // Alpine evaluates x-* expressions
	"style-src 'self' https://cdn.jsdelivr.net 'unsafe-inline'; " + // AG Grid / HTMX inline styles
	"img-src 'self' data: https:; font-src 'self' https://cdn.jsdelivr.net data:; " +
	"connect-src 'self' https://cdn.jsdelivr.net; frame-ancestors 'none'; base-uri 'self'; form-action 'self'; object-src 'none'"

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		next.ServeHTTP(w, r)
	})
}

func staticCache(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=300")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		if r.URL.Path == "/healthz" || r.URL.Path == "/partials/location" || strings.HasPrefix(r.URL.Path, "/static/") {
			return
		}
		s.log.Info("http", "method", r.Method, "path", r.URL.Path, "status", ww.Status(),
			"dur_ms", time.Since(start).Milliseconds(), "req_id", middleware.GetReqID(r.Context()))
	})
}
