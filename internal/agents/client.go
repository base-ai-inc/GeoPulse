// Package agents is the server side of region agents: a signed HTTP client,
// the registry with health pings, and the runner for regional tasks.
package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"geopulse/internal/agentproto"
)

// Client calls agents with HMAC-signed requests.
type Client struct {
	secret []byte
	http   *http.Client
	now    func() time.Time
}

func NewClient(secret string) *Client {
	return &Client{secret: []byte(secret), http: &http.Client{Timeout: 3 * time.Minute}, now: time.Now}
}

// Configured reports whether a usable shared secret is set.
func (c *Client) Configured() bool { return len(c.secret) >= agentproto.MinSecretLen }

var ErrNoSecret = fmt.Errorf("GEOPULSE_AGENT_SECRET is not set (at least %d characters) — add it to .env on the server and the agents, then restart", agentproto.MinSecretLen)

// FlyPreferRegion asks Fly.io's proxy to send the request to a Machine in that
// region (all regions of one app share the same address).
const FlyPreferRegion = "Fly-Prefer-Region"

func (c *Client) do(ctx context.Context, method, base, route, path string, body []byte, out any) error {
	if !c.Configured() {
		return ErrNoSecret
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if route != "" {
		req.Header.Set(FlyPreferRegion, route)
	}
	agentproto.SignRequest(req, c.secret, body, c.now())
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		var e struct{ Error string }
		_ = json.Unmarshal(raw, &e)
		if res.StatusCode == http.StatusUnauthorized {
			return fmt.Errorf("agent rejected the signature (%s) — GEOPULSE_AGENT_SECRET must match and clocks must be within 60 s", e.Error)
		}
		if e.Error == "" {
			e.Error = http.StatusText(res.StatusCode)
		}
		return fmt.Errorf("agent returned HTTP %d: %s", res.StatusCode, e.Error)
	}
	return json.Unmarshal(raw, out)
}

// Health asks an agent for its status. route is the agent's RouteRegion.
func (c *Client) Health(ctx context.Context, base, route string) (agentproto.Health, error) {
	var h agentproto.Health
	err := c.do(ctx, http.MethodGet, base, route, "/health", nil, &h)
	return h, err
}

// Locate makes an agent look up its public IP location now and returns its health.
func (c *Client) Locate(ctx context.Context, base, route string) (agentproto.Health, error) {
	var h agentproto.Health
	err := c.do(ctx, http.MethodPost, base, route, "/locate", []byte("{}"), &h)
	return h, err
}

func (c *Client) Check(ctx context.Context, base, route string, req agentproto.CheckRequest) (agentproto.CheckResponse, error) {
	var out agentproto.CheckResponse
	body, err := json.Marshal(req)
	if err != nil {
		return out, err
	}
	err = c.do(ctx, http.MethodPost, base, route, "/check", body, &out)
	return out, err
}
