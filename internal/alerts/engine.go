package alerts

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"geopulse/internal/crypto"
	"geopulse/internal/parse"
	"geopulse/internal/store"
)

// Issue codes (from the API checks) that make each rule active.
var ruleCodes = map[string][]string{
	RuleUnavailable: {"unavailable", "deleted", "upload_failed", "rejected", "channel_unavailable",
		"fb_missing", "fb_page_missing", "fb_not_public", "fb_expired", "fb_error", "fb_page_unpublished"},
	RulePrivate:       {"private", "channel_private"},
	RuleRegionBlocked: {"region_blocked", "blocked_everywhere"},
	RuleEmbedDisabled: {"embed_disabled", "fb_no_embed"},
}

var apiRules = []string{RuleUnavailable, RulePrivate, RuleRegionBlocked, RuleEmbedDisabled}

// renderWindow is how far back "render failed in ≥ N regions" looks.
const renderWindow = 24 * time.Hour

// tokenWarning is how early an expiring Page token is reported.
const tokenWarning = 7 * 24 * time.Hour

// maxListed caps the alerts listed in one message.
const maxListed = 40

const watermarkKey = "alerts.watermark"

// Event is a condition that started or cleared.
type Event struct {
	Rule     string `json:"rule"`
	Kind     string `json:"kind"` // start | clear
	Subject  string `json:"subject"`
	TargetID *int64 `json:"target_id,omitempty"`
	Name     string `json:"name"`
	Text     string `json:"text"`
	Link     string `json:"link,omitempty"`
}

type cond struct {
	known  bool // false: no data, leave the stored state alone
	active bool
	detail string
	text   string
}

type Engine struct {
	st     *store.Store
	box    *crypto.Box
	log    *slog.Logger
	sender Sender
	now    func() time.Time
	mu     sync.Mutex
}

func NewEngine(st *store.Store, box *crypto.Box, sender Sender, log *slog.Logger) *Engine {
	return &Engine{st: st, box: box, sender: sender, log: log, now: time.Now}
}

// SetClock replaces the clock (tests).
func (e *Engine) SetClock(now func() time.Time) { e.now = now }

// Loop evaluates new results every minute until ctx ends.
func (e *Engine) Loop(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		if _, err := e.Evaluate(ctx); err != nil && ctx.Err() == nil {
			e.log.Error("alerts", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Evaluate looks at targets with results newer than the last pass, and at
// Page token expiry, and sends one message per channel listing what started
// or cleared. The first pass only records the current state, so existing
// problems don't all alert at once.
func (e *Engine) Evaluate(ctx context.Context) ([]Event, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	cfg, err := LoadConfig(ctx, e.st, e.box)
	if err != nil {
		return nil, err
	}
	wmRaw, haveWM, err := e.st.GetSetting(ctx, e.box, watermarkKey)
	if err != nil {
		return nil, err
	}
	baseline := !haveWM
	after, _ := strconv.ParseInt(wmRaw, 10, 64)
	upTo, err := e.st.MaxResultID(ctx)
	if err != nil {
		return nil, err
	}
	states, err := e.st.AlertStates(ctx)
	if err != nil {
		return nil, err
	}
	now := e.now()
	var events []Event
	apply := func(rule, subject string, tid *int64, name, link string, c cond) error {
		if !c.known {
			return nil
		}
		old, had := states[rule+"|"+subject]
		if had && old.Active == c.active && old.Detail == c.detail {
			return nil
		}
		if err := e.st.SetAlertState(ctx, store.AlertState{Rule: rule, Subject: subject, Active: c.active, Detail: c.detail, ChangedAt: now.Unix()}); err != nil {
			return err
		}
		if baseline || !cfg.RuleOn(rule) {
			return nil
		}
		ev := Event{Rule: rule, Subject: subject, TargetID: tid, Name: name, Text: c.text, Link: link}
		wasActive := had && old.Active
		switch {
		case c.active && !wasActive:
			ev.Kind = "start"
		case c.active && rule == RuleRegionBlocked: // the blocked list changed
			ev.Kind = "start"
		case !c.active && wasActive && cfg.SendClears:
			ev.Kind = "clear"
		default:
			return nil
		}
		events = append(events, ev)
		return nil
	}

	if upTo > after {
		ids, err := e.st.TargetsWithResults(ctx, after, upTo)
		if err != nil {
			return nil, err
		}
		targets, err := e.st.TargetsByIDs(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, t := range targets {
			conds, err := e.targetConds(ctx, cfg, t, now)
			if err != nil {
				return nil, err
			}
			tid := t.ID
			name := targetName(t)
			link := ""
			if cfg.BaseURL != "" {
				link = cfg.BaseURL + "/targets/" + strconv.FormatInt(t.ID, 10)
			}
			for _, rule := range append(apiRules, RuleRenderFailed) {
				if err := apply(rule, "target:"+strconv.FormatInt(t.ID, 10), &tid, name, link, conds[rule]); err != nil {
					return nil, err
				}
			}
		}
	}

	// Page tokens.
	creds, err := e.st.CredentialsFor(ctx, parse.Facebook)
	if err != nil {
		return nil, err
	}
	live := map[string]bool{}
	for _, c := range creds {
		subject := "cred:" + strconv.FormatInt(c.ID, 10)
		live[subject] = true
		name, _ := c.Meta["page_name"].(string)
		if name == "" {
			name = "Page " + c.Label
		}
		link := ""
		if cfg.BaseURL != "" {
			link = cfg.BaseURL + "/admin#credentials"
		}
		if err := apply(RuleTokenExpiring, subject, nil, name, link, tokenCond(c.ExpiresAt, now)); err != nil {
			return nil, err
		}
	}
	for k, s := range states {
		if s.Rule == RuleTokenExpiring && !live[s.Subject] {
			_ = e.st.DeleteAlertState(ctx, s.Rule, s.Subject)
			delete(states, k)
		}
	}

	if err := e.st.SetSetting(ctx, e.box, watermarkKey, strconv.FormatInt(upTo, 10)); err != nil {
		return nil, err
	}
	if len(events) > 0 {
		e.deliver(ctx, cfg, events)
	}
	return events, nil
}

func targetName(t store.Target) string {
	if t.DisplayName != "" {
		return t.DisplayName
	}
	if t.URL != "" {
		return t.URL
	}
	return t.Platform + " " + t.ExternalID
}

func tokenCond(expiresAt *int64, now time.Time) cond {
	if expiresAt == nil || *expiresAt <= 0 {
		return cond{known: true}
	}
	exp := time.Unix(*expiresAt, 0)
	left := exp.Sub(now)
	switch {
	case left <= 0:
		return cond{known: true, active: true, detail: "expired", text: "Page token expired " + exp.Local().Format("2 Jan 15:04") + "; paste a new one in Admin → Credentials"}
	case left < tokenWarning:
		return cond{known: true, active: true, detail: "expiring", text: "Page token expires " + exp.Local().Format("2 Jan 15:04") + "; replace it in Admin → Credentials"}
	}
	return cond{known: true}
}

// targetConds works out each rule's condition for one target from its newest
// central API result and its newest render result per region.
func (e *Engine) targetConds(ctx context.Context, cfg Config, t store.Target, now time.Time) (map[string]cond, error) {
	out := map[string]cond{}
	r, err := e.st.LatestResultIn(ctx, t.ID, "central", "api")
	if err != nil {
		return nil, err
	}
	// A check that itself failed (quota, network) says nothing about the target.
	if r != nil && r.Status != "error" {
		var d struct {
			Issues []struct {
				Code string `json:"code"`
				Text string `json:"text"`
			} `json:"issues"`
		}
		_ = json.Unmarshal([]byte(r.DetailsJSON), &d)
		for _, rule := range apiRules {
			c := cond{known: true}
			for _, is := range d.Issues {
				if contains(ruleCodes[rule], is.Code) {
					c.active = true
					if c.text != "" {
						c.text += "; "
					}
					c.text += is.Text
				}
			}
			if c.active && rule == RuleRegionBlocked {
				c.detail = c.text
			}
			out[rule] = c
		}
	}

	rs, err := e.st.LatestRegionResults(ctx, t.ID, "render", now.Add(-renderWindow).Unix())
	if err != nil {
		return nil, err
	}
	var failing []string
	known := false
	for _, x := range rs {
		if x.Status == "error" {
			continue
		}
		known = true
		if x.Status == "fail" {
			failing = append(failing, x.Region)
		}
	}
	if known {
		sort.Strings(failing)
		c := cond{known: true, active: len(failing) >= cfg.RenderRegions}
		if c.active {
			c.detail = strings.Join(failing, ",")
			c.text = fmt.Sprintf("Page render failed in %d %s (%s)", len(failing), plural(len(failing), "region", "regions"), strings.Join(failing, ", "))
		}
		out[RuleRenderFailed] = c
	}
	return out, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// Compose builds the message for a batch of events.
func Compose(events []Event) Message {
	var starts, clears []Event
	for _, ev := range events {
		if ev.Kind == "clear" {
			clears = append(clears, ev)
		} else {
			starts = append(starts, ev)
		}
	}
	var subj string
	switch {
	case len(events) == 1 && len(starts) == 1:
		subj = fmt.Sprintf("GeoView alert: %s, %s", RuleLabels[starts[0].Rule], starts[0].Name)
	case len(events) == 1:
		subj = fmt.Sprintf("GeoView: cleared, %s, %s", RuleLabels[clears[0].Rule], clears[0].Name)
	case len(clears) == 0:
		subj = fmt.Sprintf("GeoView alert: %d new problems", len(starts))
	case len(starts) == 0:
		subj = fmt.Sprintf("GeoView: %d problems cleared", len(clears))
	default:
		subj = fmt.Sprintf("GeoView alert: %d new problems, %d cleared", len(starts), len(clears))
	}
	var b strings.Builder
	listed := 0
	write := func(head string, list []Event) {
		if len(list) == 0 || listed >= maxListed {
			return
		}
		b.WriteString(head + "\n")
		for _, ev := range list {
			if listed >= maxListed {
				break
			}
			listed++
			fmt.Fprintf(&b, "- [%s] %s", RuleLabels[ev.Rule], oneLine(ev.Name))
			if ev.Kind != "clear" && ev.Text != "" {
				b.WriteString(": " + oneLine(ev.Text))
			}
			b.WriteString("\n")
			if ev.Link != "" {
				b.WriteString("  " + ev.Link + "\n")
			}
		}
		b.WriteString("\n")
	}
	write("New problems:", starts)
	write("Cleared:", clears)
	if rest := len(events) - listed; rest > 0 {
		fmt.Fprintf(&b, "…and %d more. See Admin → Alerts in GeoView.\n", rest)
	}
	return Message{Subject: subj, Body: strings.TrimRight(b.String(), "\n")}
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// deliver sends one message per configured channel and logs every event per
// channel. With no channel set up, events are still listed in Admin → Alerts.
func (e *Engine) deliver(ctx context.Context, cfg Config, events []Event) {
	msg := Compose(events)
	channels := cfg.Channels()
	results := map[string]error{}
	for _, ch := range channels {
		sctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		err := e.sender.Send(sctx, cfg, ch, msg)
		cancel()
		results[ch] = err
		if err != nil {
			e.log.Warn("alert not delivered", "channel", ch, "err", err)
		}
	}
	if len(channels) == 0 {
		channels = []string{""}
	}
	for _, ev := range events {
		payload, _ := json.Marshal(ev)
		for _, ch := range channels {
			a := store.Alert{Rule: ev.Rule, TargetID: ev.TargetID, PayloadJSON: string(payload), Channel: ch, Kind: ev.Kind, Status: "sent", SentAt: e.now().Unix()}
			if ch == "" {
				a.Status, a.Error = "not_sent", "no alert channel set up"
			} else if err := results[ch]; err != nil {
				a.Status, a.Error = "failed", clip(err.Error(), 300)
			}
			if err := e.st.InsertAlert(ctx, a); err != nil {
				e.log.Error("record alert", "err", err)
			}
		}
	}
}

// SendTest sends a test message to one channel and logs it.
func (e *Engine) SendTest(ctx context.Context, channel string) error {
	cfg, err := LoadConfig(ctx, e.st, e.box)
	if err != nil {
		return err
	}
	if !contains(cfg.Channels(), channel) {
		return fmt.Errorf("%s isn't set up yet", channel)
	}
	msg := Message{Subject: "GeoView test alert",
		Body: "This is a test from GeoView. Alerts for new problems will arrive here." + linkLine(cfg)}
	sctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	sendErr := e.sender.Send(sctx, cfg, channel, msg)
	payload, _ := json.Marshal(Event{Rule: "test", Kind: "test", Name: "Test message", Text: msg.Body})
	a := store.Alert{Rule: "test", PayloadJSON: string(payload), Channel: channel, Kind: "test", Status: "sent", SentAt: e.now().Unix()}
	if sendErr != nil {
		a.Status, a.Error = "failed", clip(sendErr.Error(), 300)
	}
	_ = e.st.InsertAlert(ctx, a)
	return sendErr
}

func linkLine(cfg Config) string {
	if cfg.BaseURL == "" {
		return ""
	}
	return "\n" + cfg.BaseURL + "/dashboard"
}

// AlertText pulls the display text out of a logged alert's payload.
func AlertText(a store.Alert) (name, text, link string) {
	var ev Event
	_ = json.Unmarshal([]byte(a.PayloadJSON), &ev)
	return ev.Name, ev.Text, ev.Link
}
