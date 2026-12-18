// Package agent is the region agent: a small HTTP service that runs
// reachability and page-render checks from its own location, for requests
// signed by the GeoPulse server.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"geopulse/internal/agentproto"
)

type Config struct {
	Secret        []byte
	Region        string
	Version       string
	RenderCmd     []string // e.g. ["node", "/app/workers/render/render.js"]; empty = no render
	RenderChannel string   // Playwright browser channel ("" = bundled Chromium, "msedge", "chrome")
	AllowHeaded   bool     // allow visible browser windows (local desktop agent only)
	MaxRenders    int      // concurrent renders (Chromium needs ~300 MB each)
	GeoIPURL      string   // IP-geo lookup ("" = skip)
	// FollowLocation makes the region "local-<country>" of the current public
	// IP, re-checked often, so a VPN app's country switch moves the agent.
	FollowLocation bool
	Logger         *slog.Logger
}

type Agent struct {
	cfg         Config
	verifier    *agentproto.Verifier
	http        *http.Client
	started     time.Time
	renderSlots chan struct{}
	allowAny    bool // tests only: skip the URL allowlist and private-IP guard

	mu      sync.RWMutex
	ip      string
	country string
	city    string
	state   string    // state or province, e.g. "Illinois"
	geoAt   time.Time // last successful lookup
	geoErr  string    // last lookup's error ("" = ok)
	lookMu  sync.Mutex
}

// How stale the location may get before a follow-location agent looks again.
const (
	geoMaxAgeHealth = 2 * time.Minute  // server pings every 60 s
	geoMaxAgeCheck  = 30 * time.Second // results must carry the right country
)

func New(cfg Config) *Agent {
	if cfg.MaxRenders < 1 {
		cfg.MaxRenders = 2
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Agent{
		cfg:         cfg,
		verifier:    agentproto.NewVerifier(cfg.Secret),
		http:        newHTTPClient(false),
		started:     time.Now(),
		renderSlots: make(chan struct{}, cfg.MaxRenders),
	}
}

// region is the agent's current region name.
func (a *Agent) region() string {
	if !a.cfg.FollowLocation {
		return a.cfg.Region
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.geoErr != "" {
		return "local"
	}
	return agentproto.FollowRegion(a.country)
}

// refreshGeo looks the location up again when it is older than maxAge
// (follow-location agents only). Concurrent callers share one lookup.
func (a *Agent) refreshGeo(ctx context.Context, maxAge time.Duration) {
	if !a.cfg.FollowLocation {
		return
	}
	a.lookMu.Lock()
	defer a.lookMu.Unlock()
	a.mu.RLock()
	fresh := !a.geoAt.IsZero() && time.Since(a.geoAt) < maxAge && a.geoErr == ""
	a.mu.RUnlock()
	if !fresh {
		a.LookupGeo(ctx)
	}
}

// LookupGeo fills in the public IP, country, state and city (best effort).
func (a *Agent) LookupGeo(ctx context.Context) {
	if a.cfg.GeoIPURL == "" {
		return
	}
	fail := func(msg string, err error) {
		a.cfg.Logger.Warn(msg, "err", err)
		a.mu.Lock()
		a.geoErr = msg
		a.mu.Unlock()
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, a.cfg.GeoIPURL, nil)
	req.Header.Set("Accept", "application/json")
	// A fresh connection each time: after a VPN switch, a kept-alive one may
	// still leave through the old route.
	cl := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, Proxy: http.ProxyFromEnvironment}}
	res, err := cl.Do(req)
	if err != nil {
		fail("ip-geo lookup failed", err)
		return
	}
	defer res.Body.Close()
	var g struct{ IP, Country, City, Region string } // ipinfo's "region" is the state
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&g); err != nil || res.StatusCode != http.StatusOK || g.Country == "" {
		fail("ip-geo lookup: bad response", fmt.Errorf("HTTP %d: %v", res.StatusCode, err))
		return
	}
	a.mu.Lock()
	moved := a.country != "" && (a.country != g.Country || a.ip != g.IP)
	old := a.country
	a.ip, a.country, a.city, a.state, a.geoAt, a.geoErr = g.IP, g.Country, g.City, g.Region, time.Now(), ""
	a.mu.Unlock()
	if moved {
		a.cfg.Logger.Info("agent location changed", "from", old, "to", g.Country, "ip", g.IP, "city", g.City, "region", a.region())
		return
	}
	a.cfg.Logger.Info("agent location", "ip", g.IP, "country", g.Country, "city", g.City, "region", a.region())
}

func (a *Agent) health() agentproto.Health {
	region := a.region()
	a.mu.RLock()
	defer a.mu.RUnlock()
	return agentproto.Health{
		Region: region, PublicIP: a.ip, Country: a.country, City: a.city, State: a.state, Version: a.cfg.Version,
		UptimeSec: int64(time.Since(a.started).Seconds()), Render: len(a.cfg.RenderCmd) > 0, AllowHeaded: a.cfg.AllowHeaded,
		FollowsLocation: a.cfg.FollowLocation,
	}
}

func (a *Agent) Handler() http.Handler {
	mux := http.NewServeMux()
	// Unsigned liveness probe for the platform's health checks; reveals nothing.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]bool{"ok": true}) })
	mux.HandleFunc("GET /health", a.signed(func(w http.ResponseWriter, r *http.Request, _ []byte) {
		a.refreshGeo(r.Context(), geoMaxAgeHealth)
		writeJSON(w, http.StatusOK, a.health())
	}))
	// Look the location up right now (Admin's "Detect location" button).
	mux.HandleFunc("POST /locate", a.signed(func(w http.ResponseWriter, r *http.Request, _ []byte) {
		if a.cfg.FollowLocation {
			a.refreshGeo(r.Context(), 0)
		} else {
			a.LookupGeo(r.Context())
		}
		writeJSON(w, http.StatusOK, a.health())
	}))
	mux.HandleFunc("POST /check", a.signed(a.check))
	return mux
}

// signed verifies the HMAC signature over the timestamp and body.
func (a *Agent) signed(h func(http.ResponseWriter, *http.Request, []byte)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "body too large"})
			return
		}
		if err := a.verifier.Verify(r.Header, body); err != nil {
			a.cfg.Logger.Warn("rejected request", "path", r.URL.Path, "remote", r.RemoteAddr, "err", err)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
			return
		}
		h(w, r, body)
	}
}

func (a *Agent) check(w http.ResponseWriter, r *http.Request, body []byte) {
	var req agentproto.CheckRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	u, err := checkURL(req.URL)
	if a.allowAny && err != nil {
		u, err = parseAny(req.URL)
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	timeout := time.Duration(req.TimeoutMS) * time.Millisecond
	if timeout < 5*time.Second || timeout > 60*time.Second {
		timeout = 30 * time.Second
	}
	platform := strings.ToLower(req.Platform)
	a.refreshGeo(r.Context(), geoMaxAgeCheck)
	resp := agentproto.CheckResponse{Region: a.region()}
	a.mu.RLock()
	resp.PublicIP, resp.Country, resp.City, resp.State = a.ip, a.country, a.city, a.state
	geoErr := a.geoErr
	a.mu.RUnlock()
	if a.cfg.FollowLocation && geoErr != "" {
		// Without a known location the result would be filed under the wrong country.
		for _, ct := range req.CheckTypes {
			resp.Results = append(resp.Results, agentproto.CheckResult{CheckType: ct, Status: "error",
				Summary: "couldn't confirm this computer's current location (IP lookup failed) — check the internet/VPN connection and run again"})
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}
	for _, ct := range req.CheckTypes {
		switch ct {
		case agentproto.CheckReachability:
			resp.Results = append(resp.Results, a.reachability(r.Context(), u, platform, timeout))
		case agentproto.CheckRender:
			resp.Results = append(resp.Results, a.render(r.Context(), u, platform, timeout, req.Headed))
		default:
			resp.Results = append(resp.Results, agentproto.CheckResult{CheckType: ct, Status: "error", Summary: "unknown check type"})
		}
	}
	a.cfg.Logger.Info("check", "task", req.TaskID, "host", u.Hostname(), "types", req.CheckTypes)
	writeJSON(w, http.StatusOK, resp)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
