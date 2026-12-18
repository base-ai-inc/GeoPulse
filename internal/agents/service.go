package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"geopulse/internal/agentproto"
	"geopulse/internal/checks"
	"geopulse/internal/crypto"
	"geopulse/internal/store"
)

const (
	PingInterval = 60 * time.Second
	// A sleeping-capable agent counts as online this long after its last contact.
	awakeWindow   = 5 * time.Minute
	checkTimeout  = 30 * time.Second
	maxScreenshot = 8 << 20
)

type Service struct {
	st      *store.Store
	box     *crypto.Box
	cli     *Client
	log     *slog.Logger
	dataDir string
	now     func() time.Time
}

func NewService(st *store.Store, box *crypto.Box, cli *Client, dataDir string, log *slog.Logger) *Service {
	return &Service{st: st, box: box, cli: cli, log: log, dataDir: dataDir, now: time.Now}
}

func (s *Service) Configured() bool { return s.cli.Configured() }

// ValidateURL accepts https anywhere, and plain http only for local or
// Compose-internal hosts (localhost, loopback, single-label names like "agent").
func ValidateURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
		return "", errors.New("enter the agent's base URL, like https://geopulse-agents.fly.dev or http://127.0.0.1:8081")
	}
	host := u.Hostname()
	switch u.Scheme {
	case "https":
	case "http":
		ip := net.ParseIP(host)
		if !(host == "localhost" || (ip != nil && ip.IsLoopback()) || (ip == nil && !strings.Contains(host, "."))) {
			return "", errors.New("use https for agents outside this machine (plain http is only allowed for localhost or a Compose service name)")
		}
	default:
		return "", errors.New("the agent URL must start with https:// (or http:// for a local agent)")
	}
	return u.Scheme + "://" + u.Host, nil
}

// wrongRegion reports a routed agent answered from another region: Fly sends a
// request elsewhere when the app has no running-or-startable Machine there.
func wrongRegion(a store.Agent, got string) error {
	if a.RouteRegion == "" || got == a.RouteRegion {
		return nil
	}
	return fmt.Errorf("asked Fly.io for region %s but %q answered — is there a Machine in %s? (fly scale count 1 --region %s)",
		a.RouteRegion, got, a.RouteRegion, a.RouteRegion)
}

// AutoSleepFor guesses whether an agent's platform stops it when idle.
func AutoSleepFor(base string) bool {
	u, err := url.Parse(base)
	return err == nil && strings.HasSuffix(strings.ToLower(u.Hostname()), ".fly.dev")
}

// EnsureAgent registers base under name if it isn't registered yet.
func (s *Service) EnsureAgent(ctx context.Context, name, base string) error {
	base, err := ValidateURL(base)
	if err != nil {
		return err
	}
	if _, err := s.st.AgentByURL(ctx, base); err == nil {
		return nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	_, err = s.st.CreateAgent(ctx, name, base, "", AutoSleepFor(base))
	if errors.Is(err, store.ErrDuplicate) {
		return nil
	}
	return err
}

// EnabledAgents groups enabled agents with a known region.
func (s *Service) EnabledAgents(ctx context.Context) (map[string][]store.Agent, error) {
	list, err := s.st.ListAgents(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string][]store.Agent{}
	for _, a := range list {
		if a.Enabled && a.Region != "" {
			out[a.Region] = append(out[a.Region], a)
		}
	}
	return out, nil
}

// Ping asks one agent for its health and records the answer.
func (s *Service) Ping(ctx context.Context, a store.Agent) error {
	return s.pingWith(ctx, a, func(ctx context.Context) (agentproto.Health, error) {
		return s.cli.Health(ctx, a.BaseURL, a.RouteRegion)
	})
}

// Locate makes an agent look its location up right now (after switching a
// VPN app to another country) and records the answer.
func (s *Service) Locate(ctx context.Context, a store.Agent) (agentproto.Health, error) {
	var h agentproto.Health
	err := s.pingWith(ctx, a, func(ctx context.Context) (agentproto.Health, error) {
		var err error
		h, err = s.cli.Locate(ctx, a.BaseURL, a.RouteRegion)
		return h, err
	})
	return h, err
}

func (s *Service) pingWith(ctx context.Context, a store.Agent, call func(context.Context) (agentproto.Health, error)) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	h, err := call(ctx)
	if err != nil {
		_ = s.st.SetAgentStatus(context.WithoutCancel(ctx), a.ID, store.AgentDown, shortErr(err))
		return err
	}
	if err := wrongRegion(a, h.Region); err != nil {
		_ = s.st.SetAgentStatus(context.WithoutCancel(ctx), a.ID, store.AgentDown, err.Error())
		return err
	}
	return s.st.MarkAgentSeen(ctx, a.ID, &store.AgentHealth{Region: h.Region, PublicIP: h.PublicIP, Country: h.Country,
		City: h.City, State: h.State, Version: h.Version, Render: h.Render, AllowHeaded: h.AllowHeaded})
}

// PingAll pings enabled agents. Agents that sleep when idle (Fly Machines) are
// never pinged here — a request would wake them — and are shown as sleeping
// once they've been idle for a few minutes.
func (s *Service) PingAll(ctx context.Context) {
	list, err := s.st.ListAgents(ctx)
	if err != nil {
		s.log.Error("list agents", "err", err)
		return
	}
	for _, a := range list {
		if !a.Enabled {
			continue
		}
		if a.AutoSleep {
			if a.Status == store.AgentOnline && (a.LastSeenAt == nil || s.now().Sub(time.Unix(*a.LastSeenAt, 0)) > awakeWindow) {
				_ = s.st.SetAgentStatus(ctx, a.ID, store.AgentSleeping, "")
			}
			continue
		}
		if err := s.Ping(ctx, a); err != nil && ctx.Err() == nil {
			s.log.Warn("agent ping failed", "agent", a.Name, "err", err)
		}
	}
}

// PingLoop runs PingAll now and every PingInterval until ctx ends.
func (s *Service) PingLoop(ctx context.Context) {
	t := time.NewTicker(PingInterval)
	defer t.Stop()
	for {
		s.PingAll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// TargetURL is the public page an agent should load for a target.
func TargetURL(t *store.Target) string {
	if strings.HasPrefix(t.URL, "https://") {
		return t.URL
	}
	switch {
	case t.Platform == "youtube" && t.Kind == "video":
		return "https://www.youtube.com/watch?v=" + url.QueryEscape(t.ExternalID)
	case t.Platform == "youtube" && t.Kind == "channel":
		return "https://www.youtube.com/channel/" + url.PathEscape(t.ExternalID)
	}
	return t.URL
}

// RunRegional runs one reachability or render task on its agent.
func (s *Service) RunRegional(ctx context.Context, task store.QueuedTask) checks.Outcome {
	o := checks.Outcome{TargetID: task.TargetID}
	fail := func(msg string) checks.Outcome { o.Status, o.Summary = checks.StatusError, msg; return o }

	t, err := s.st.TargetByID(ctx, task.TargetID)
	if err != nil {
		return fail("target not found")
	}
	o.Name = t.DisplayName
	a, err := s.st.AgentByID(ctx, task.AgentID)
	if err != nil {
		return fail("the agent for this task was removed")
	}
	if !a.Enabled {
		o.Status, o.Summary = checks.StatusSkipped, "agent "+a.Name+" is disabled"
		return o
	}
	lim, err := s.st.GetLimits(ctx, s.box)
	if err != nil {
		return fail(err.Error())
	}
	last, err := s.st.LastCheckAt(ctx, t.ID, task.Region, task.CheckType)
	if err != nil {
		return fail(err.Error())
	}
	if soon, next := checks.TooSoon(last, s.now(), lim.MinRecheckMinutes); soon {
		o.Status, o.Summary = checks.StatusSkipped, "skipped – too soon (next check allowed at "+next.Local().Format("15:04")+")"
		return o
	}
	target := TargetURL(t)
	if target == "" {
		return fail("this target has no public URL to load")
	}

	req := agentproto.CheckRequest{TaskID: task.ID, URL: target, Platform: t.Platform, CheckTypes: []string{task.CheckType},
		TimeoutMS: int(checkTimeout.Milliseconds()), Headed: task.Headed && task.CheckType == agentproto.CheckRender}
	cctx, cancel := context.WithTimeout(ctx, checkTimeout+45*time.Second)
	defer cancel()
	resp, err := s.cli.Check(cctx, a.BaseURL, a.RouteRegion, req)
	if err != nil {
		if ctx.Err() != nil {
			return fail("cancelled")
		}
		_ = s.st.SetAgentStatus(context.WithoutCancel(ctx), a.ID, store.AgentDown, shortErr(err))
		return fail("agent " + a.Name + " unreachable: " + shortErr(err))
	}
	if err := wrongRegion(*a, resp.Region); err != nil {
		// Don't record a result under the wrong region.
		_ = s.st.SetAgentStatus(context.WithoutCancel(ctx), a.ID, store.AgentDown, err.Error())
		return fail(err.Error())
	}
	if a.RouteRegion == "" && resp.Region != task.Region {
		// A location-following agent moved (its VPN app switched country)
		// after this task was queued: the result belongs to another region.
		_ = s.st.MarkAgentSeen(ctx, a.ID, &store.AgentHealth{Region: resp.Region, PublicIP: resp.PublicIP, Country: resp.Country,
			City: resp.City, State: resp.State, Version: a.Version, Render: a.Render, AllowHeaded: a.AllowHeaded})
		return fail(fmt.Sprintf("agent %s is now in region %s, not %s (did the VPN switch country?) — run again to check from %s",
			a.Name, resp.Region, task.Region, resp.Region))
	}
	_ = s.st.MarkAgentSeen(ctx, a.ID, nil)
	if len(resp.Results) == 0 {
		return fail("agent returned no result")
	}
	r := resp.Results[0]
	if r.Details == nil {
		r.Details = map[string]any{}
	}
	if resp.Country != "" {
		r.Details["agent_country"], r.Details["agent_city"] = resp.Country, resp.City
	}
	details, _ := json.Marshal(r.Details)
	res := store.CheckResult{TaskID: &task.ID, TargetID: t.ID, AgentID: &a.ID, Region: task.Region, PublicIP: resp.PublicIP,
		CheckType: task.CheckType, Status: r.Status, Summary: r.Summary, DetailsJSON: string(details), CreatedAt: s.now().Unix()}
	if r.HTTPCode > 0 {
		res.HTTPCode = &r.HTTPCode
	}
	lat := r.LatencyMS
	res.LatencyMS = &lat
	id, err := s.st.InsertResult(ctx, res)
	if err != nil {
		return fail("saving the result failed: " + err.Error())
	}
	if len(r.ScreenshotJPG) > 0 {
		if p, err := s.saveScreenshot(id, r.ScreenshotJPG); err != nil {
			s.log.Error("save screenshot", "result", id, "err", err)
		} else {
			_ = s.st.SetResultScreenshot(ctx, id, p)
		}
	}
	o.Status, o.Summary = r.Status, r.Summary
	if r.Status != checks.StatusOK && r.Status != checks.StatusWarn && r.Status != checks.StatusFail {
		o.Status = checks.StatusError
	}
	return o
}

// saveScreenshot writes a JPEG under DATA_DIR/screenshots/YYYY-MM/ and
// returns its path relative to the data directory (forward slashes).
func (s *Service) saveScreenshot(resultID int64, jpg []byte) (string, error) {
	if len(jpg) > maxScreenshot || !bytes.HasPrefix(jpg, []byte{0xFF, 0xD8}) {
		return "", errors.New("not a JPEG or too large")
	}
	rel := fmt.Sprintf("screenshots/%s/%d.jpg", s.now().UTC().Format("2006-01"), resultID)
	full := filepath.Join(s.dataDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		return "", err
	}
	return rel, os.WriteFile(full, jpg, 0o640)
}

// ScreenshotFile maps a stored relative path to a file inside the data
// directory, refusing anything that would escape it.
func (s *Service) ScreenshotFile(rel string) (string, error) {
	if rel == "" || strings.Contains(rel, "..") || !strings.HasPrefix(rel, "screenshots/") {
		return "", errors.New("no screenshot")
	}
	return filepath.Join(s.dataDir, filepath.FromSlash(rel)), nil
}

func shortErr(err error) string {
	s := err.Error()
	var ue *url.Error
	if errors.As(err, &ue) {
		s = ue.Err.Error()
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}
