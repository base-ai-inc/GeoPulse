package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"geopulse/internal/agentproto"
)

// renderInput is what the Node render worker reads on stdin.
type renderInput struct {
	URL       string   `json:"url"`
	TimeoutMS int      `json:"timeout_ms"`
	Headed    bool     `json:"headed"`
	HoldMS    int      `json:"hold_ms"` // keep a visible window open this long
	Channel   string   `json:"channel,omitempty"`
	Markers   []string `json:"markers"`
	Consent   []string `json:"consent_markers"`
	Allowed   []string `json:"allowed_domains"`
	MaxHeight int      `json:"max_height"`
	UserAgent string   `json:"user_agent"`
}

// renderOutput is what it writes on stdout.
type renderOutput struct {
	OK            bool     `json:"ok"`
	Error         string   `json:"error"`
	HTTPStatus    int      `json:"http_status"`
	FinalURL      string   `json:"final_url"`
	Title         string   `json:"title"`
	LoadMS        int      `json:"load_ms"`
	ConsoleErrors []string `json:"console_errors"`
	ConsentWall   bool     `json:"consent_wall"`
	Marker        string   `json:"marker"`
	Playability   *struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	} `json:"playability"` // YouTube's own verdict from the watch page
	BlockedMedia int    `json:"blocked_media"`
	Screenshot   string `json:"screenshot"` // base64 JPEG
	Headed       bool   `json:"headed"`
}

// render runs one headless (or, if allowed, visible) page load in the Node
// Playwright worker with every media request aborted.
func (a *Agent) render(ctx context.Context, u *url.URL, platform string, timeout time.Duration, headed bool) agentproto.CheckResult {
	res := agentproto.CheckResult{CheckType: agentproto.CheckRender, Details: map[string]any{"url": u.String()}}
	if len(a.cfg.RenderCmd) == 0 {
		res.Status, res.Summary = "error", "This agent has no render worker configured"
		return res
	}
	if headed && !a.cfg.AllowHeaded {
		res.Details["headed_refused"] = "this agent doesn't allow visible browser windows; ran headless"
		headed = false
	}

	// One render at a time per slot; wait for a slot within the timeout.
	wait, cancelWait := context.WithTimeout(ctx, timeout)
	defer cancelWait()
	select {
	case a.renderSlots <- struct{}{}:
		defer func() { <-a.renderSlots }()
	case <-wait.Done():
		res.Status, res.Summary = "error", "Agent busy: no render slot free in time"
		return res
	}

	in := renderInput{
		URL: u.String(), TimeoutMS: int(timeout.Milliseconds()), Headed: headed, Channel: a.cfg.RenderChannel,
		Markers: markerTexts(platform), Consent: consentMarkers, Allowed: AllowedDomains(),
		MaxHeight: 4000, UserAgent: userAgent(a.cfg.Version),
	}
	if headed {
		in.HoldMS = 4000
	}
	if a.allowAny {
		in.Allowed = nil // tests
	}
	payload, _ := json.Marshal(in)

	runCtx, cancel := context.WithTimeout(ctx, timeout+time.Duration(in.HoldMS)*time.Millisecond+20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, a.cfg.RenderCmd[0], a.cfg.RenderCmd[1:]...)
	cmd.WaitDelay = 5 * time.Second
	cmd.Stdin = bytes.NewReader(payload)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	start := time.Now()
	err := cmd.Run()
	res.LatencyMS = int(time.Since(start).Milliseconds())

	var out renderOutput
	if jerr := json.Unmarshal(lastJSONLine(stdout.Bytes()), &out); jerr != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 300 {
			msg = msg[len(msg)-300:]
		}
		if err == nil {
			err = jerr
		}
		res.Status, res.Summary = "error", fmt.Sprintf("Render worker failed: %v %s", err, msg)
		return res
	}
	res.HTTPCode = out.HTTPStatus
	if out.LoadMS > 0 {
		res.LatencyMS = out.LoadMS
	}
	res.Details["final_url"] = out.FinalURL
	res.Details["title"] = out.Title
	res.Details["load_ms"] = out.LoadMS
	res.Details["console_errors"] = out.ConsoleErrors
	res.Details["consent_wall"] = out.ConsentWall
	res.Details["blocked_media_requests"] = out.BlockedMedia
	res.Details["headed"] = out.Headed
	if out.Playability != nil {
		res.Details["playability"] = out.Playability
	}
	if out.Screenshot != "" {
		if b, err := base64.StdEncoding.DecodeString(out.Screenshot); err == nil {
			res.ScreenshotJPG = b
		}
	}
	switch {
	case !out.OK:
		res.Status, res.Summary = "error", "Page did not load: "+out.Error
	case out.HTTPStatus == 404 || out.HTTPStatus == 410:
		res.Status, res.Summary = "fail", fmt.Sprintf("Not found (HTTP %d)", out.HTTPStatus)
	case out.HTTPStatus >= 500:
		res.Status, res.Summary = "fail", fmt.Sprintf("Platform error (HTTP %d)", out.HTTPStatus)
	case out.Playability != nil && out.Playability.Status != "" && out.Playability.Status != "OK":
		res.Status, res.Summary = classifyPlayability(platform, out.Playability.Status, out.Playability.Reason)
	case out.Marker != "" && (out.Playability == nil || out.Playability.Status != "OK"):
		m, _ := findMarker(platform, out.Marker)
		res.Status, res.Summary = m.Status, m.Summary
		if m.Status == "" {
			res.Status, res.Summary = "fail", "Page says: "+out.Marker
		}
		res.Details["marker"] = out.Marker
	case out.ConsentWall:
		res.Status, res.Summary = "ok", fmt.Sprintf("Loaded in %d ms; a cookie-consent wall covers the content", out.LoadMS)
	default:
		res.Status, res.Summary = "ok", fmt.Sprintf("Rendered in %d ms", out.LoadMS)
		if n := len(out.ConsoleErrors); n > 0 {
			res.Summary += fmt.Sprintf(" (%d console errors)", n)
		}
	}
	return res
}

// lastJSONLine returns the last line starting with '{' (the worker's result),
// ignoring anything else a library may print.
func lastJSONLine(b []byte) []byte {
	lines := bytes.Split(bytes.TrimSpace(b), []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		if l := bytes.TrimSpace(lines[i]); len(l) > 0 && l[0] == '{' {
			return l
		}
	}
	return nil
}
