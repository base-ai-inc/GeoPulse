package agents

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"geopulse/internal/store"
)

// FlyRegion is a Fly.io region an agent can run in.
type FlyRegion struct {
	Code, Label string
	Default     bool // in the deploy script's default set
}

// FlyRegions are the regions Fly.io offers (it cut its list to these six in
// 2026; `fly platform regions` shows the current set).
var FlyRegions = []FlyRegion{
	{"iad", "Ashburn, Virginia (US East)", true},
	{"sjc", "San Jose, California (US West)", true},
	{"lhr", "London (UK)", true},
	{"fra", "Frankfurt (Germany)", true},
	{"sin", "Singapore", true},
	{"nrt", "Tokyo (Japan)", true},
}

var reFlyApp = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)

// FlyAppURL validates a Fly app name (or its https://<app>.fly.dev URL) and
// returns the app's base URL.
func FlyAppURL(app string) (string, error) {
	app = strings.ToLower(strings.TrimSpace(app))
	app = strings.TrimPrefix(app, "https://")
	app = strings.TrimSuffix(strings.TrimSuffix(app, "/"), ".fly.dev")
	if !reFlyApp.MatchString(app) {
		return "", errors.New("enter the Fly app name, like geopulse-agents (lowercase letters, digits and dashes)")
	}
	return "https://" + app + ".fly.dev", nil
}

func flyLabel(code string) (string, bool) {
	for _, r := range FlyRegions {
		if r.Code == code {
			return r.Label, true
		}
	}
	return "", false
}

// FlyAddResult reports one region of AddFlyAgents.
type FlyAddResult struct {
	Region string
	Added  bool   // false: it was already registered
	Err    string // ping problem, if any
}

// AddFlyAgents registers one agent per region of a Fly app and pings each
// once (that wakes it; afterwards it's left to sleep). Ping failures are
// recorded on the agent and returned, not treated as errors.
func (s *Service) AddFlyAgents(ctx context.Context, app string, regions []string) ([]FlyAddResult, error) {
	base, err := FlyAppURL(app)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var codes []string
	for _, r := range regions {
		r = strings.ToLower(strings.TrimSpace(r))
		if r == "" || seen[r] {
			continue
		}
		if _, ok := flyLabel(r); !ok {
			return nil, fmt.Errorf("unknown Fly region %q", r)
		}
		seen[r] = true
		codes = append(codes, r)
	}
	if len(codes) == 0 {
		return nil, errors.New("tick at least one region")
	}
	host := strings.TrimSuffix(strings.TrimPrefix(base, "https://"), ".fly.dev")
	out := make([]FlyAddResult, len(codes))
	var toPing []store.Agent
	for i, code := range codes {
		out[i].Region = code
		label, _ := flyLabel(code)
		id, err := s.st.CreateRoutedAgent(ctx, "Fly "+host+" · "+label, base, code)
		switch {
		case errors.Is(err, store.ErrDuplicate):
			continue
		case err != nil:
			return nil, err
		}
		out[i].Added = true
		if a, err := s.st.AgentByID(ctx, id); err == nil {
			toPing = append(toPing, *a)
		}
	}
	// Ping new agents in parallel; a cold Machine takes a few seconds to start.
	var wg sync.WaitGroup
	errs := make(map[string]string)
	var mu sync.Mutex
	for _, a := range toPing {
		wg.Add(1)
		go func(a store.Agent) {
			defer wg.Done()
			if err := s.Ping(ctx, a); err != nil {
				mu.Lock()
				errs[a.RouteRegion] = shortErr(err)
				mu.Unlock()
			}
		}(a)
	}
	wg.Wait()
	for i := range out {
		out[i].Err = errs[out[i].Region]
	}
	return out, nil
}
