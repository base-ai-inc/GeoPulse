// Package alerts watches check results and sends a message by email,
// Discord or Slack when a problem starts (and, if wanted, when it clears).
package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"strings"

	"geopulse/internal/crypto"
	"geopulse/internal/store"
)

// Rules.
const (
	RuleUnavailable   = "unavailable"
	RulePrivate       = "private"
	RuleRegionBlocked = "region_blocked"
	RuleEmbedDisabled = "embed_disabled"
	RuleRenderFailed  = "render_failed"
	RuleTokenExpiring = "token_expiring"
)

// RuleLabels names each rule for messages and the Admin page.
var RuleLabels = map[string]string{
	RuleUnavailable:   "Unavailable",
	RulePrivate:       "Private",
	RuleRegionBlocked: "Region-blocked",
	RuleEmbedDisabled: "Embedding disabled",
	RuleRenderFailed:  "Render failed",
	RuleTokenExpiring: "Page token expiring",
	"test":            "Test",
}

// Channels.
const (
	ChannelEmail   = "email"
	ChannelDiscord = "discord"
	ChannelSlack   = "slack"
)

type SMTP struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
	From     string `json:"from"`
	To       string `json:"to"` // comma-separated
}

func (s SMTP) Configured() bool { return s.Host != "" && s.From != "" && s.To != "" }

type Config struct {
	SMTP       SMTP   `json:"smtp"`
	DiscordURL string `json:"discord_url"`
	SlackURL   string `json:"slack_url"`
	BaseURL    string `json:"base_url"` // for links in messages

	Unavailable   bool `json:"unavailable"`
	Private       bool `json:"private"`
	RegionBlocked bool `json:"region_blocked"`
	EmbedDisabled bool `json:"embed_disabled"`
	RenderFailed  bool `json:"render_failed"`
	RenderRegions int  `json:"render_regions"` // N for "render failed in ≥ N regions"
	TokenExpiring bool `json:"token_expiring"`
	SendClears    bool `json:"send_clears"`
}

func DefaultConfig() Config {
	return Config{SMTP: SMTP{Port: 587}, BaseURL: "http://localhost:8080",
		Unavailable: true, Private: true, RegionBlocked: true, EmbedDisabled: true,
		RenderFailed: true, RenderRegions: 2, TokenExpiring: true, SendClears: true}
}

// RuleOn reports whether alerts for a rule are switched on.
func (c Config) RuleOn(rule string) bool {
	switch rule {
	case RuleUnavailable:
		return c.Unavailable
	case RulePrivate:
		return c.Private
	case RuleRegionBlocked:
		return c.RegionBlocked
	case RuleEmbedDisabled:
		return c.EmbedDisabled
	case RuleRenderFailed:
		return c.RenderFailed
	case RuleTokenExpiring:
		return c.TokenExpiring
	}
	return false
}

// Channels lists the configured channels.
func (c Config) Channels() []string {
	var out []string
	if c.SMTP.Configured() {
		out = append(out, ChannelEmail)
	}
	if c.DiscordURL != "" {
		out = append(out, ChannelDiscord)
	}
	if c.SlackURL != "" {
		out = append(out, ChannelSlack)
	}
	return out
}

func (c *Config) Normalize() {
	c.SMTP.Host = strings.TrimSpace(c.SMTP.Host)
	c.SMTP.Username = strings.TrimSpace(c.SMTP.Username)
	c.SMTP.From = strings.TrimSpace(c.SMTP.From)
	c.SMTP.To = strings.TrimSpace(c.SMTP.To)
	c.DiscordURL = strings.TrimSpace(c.DiscordURL)
	c.SlackURL = strings.TrimSpace(c.SlackURL)
	c.BaseURL = strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if c.SMTP.Port == 0 {
		c.SMTP.Port = 587
	}
	if c.RenderRegions < 1 {
		c.RenderRegions = 1
	}
}

func (c Config) Validate() error {
	s := c.SMTP
	if s.Host != "" || s.From != "" || s.To != "" || s.Username != "" {
		if s.Host == "" || strings.ContainsAny(s.Host, " /:\r\n") {
			return errors.New("enter the SMTP server's host name, e.g. smtp.gmail.com")
		}
		if s.Port < 1 || s.Port > 65535 {
			return errors.New("SMTP port must be between 1 and 65535 (usually 587, or 465)")
		}
		if _, err := mail.ParseAddress(s.From); err != nil {
			return errors.New("the From address isn't a valid email address")
		}
		list, err := mail.ParseAddressList(s.To)
		if err != nil || len(list) == 0 {
			return errors.New("the To addresses aren't valid (separate several with commas)")
		}
		if len(list) > 20 {
			return errors.New("at most 20 To addresses")
		}
	}
	if c.DiscordURL != "" {
		if err := CheckDiscordURL(c.DiscordURL); err != nil {
			return err
		}
	}
	if c.SlackURL != "" {
		if err := CheckSlackURL(c.SlackURL); err != nil {
			return err
		}
	}
	if c.BaseURL != "" {
		u, err := url.Parse(c.BaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return errors.New("the GeoView address must start with http:// or https://")
		}
	}
	if c.RenderRegions < 1 || c.RenderRegions > 50 {
		return errors.New("“render failed in at least N regions” must be between 1 and 50")
	}
	return nil
}

// CheckDiscordURL accepts only Discord webhook addresses, so the server can't
// be pointed at other hosts.
func CheckDiscordURL(raw string) error {
	u, err := url.Parse(raw)
	ok := err == nil && u.Scheme == "https" && u.User == nil && u.Port() == "" &&
		(u.Host == "discord.com" || u.Host == "discordapp.com" || u.Host == "ptb.discord.com" || u.Host == "canary.discord.com") &&
		strings.HasPrefix(u.Path, "/api/webhooks/")
	if !ok {
		return errors.New("the Discord webhook must look like https://discord.com/api/webhooks/…")
	}
	return nil
}

// CheckSlackURL accepts only Slack incoming-webhook addresses.
func CheckSlackURL(raw string) error {
	u, err := url.Parse(raw)
	ok := err == nil && u.Scheme == "https" && u.User == nil && u.Port() == "" && u.Host == "hooks.slack.com" &&
		(strings.HasPrefix(u.Path, "/services/") || strings.HasPrefix(u.Path, "/triggers/") || strings.HasPrefix(u.Path, "/workflows/"))
	if !ok {
		return errors.New("the Slack webhook must look like https://hooks.slack.com/services/…")
	}
	return nil
}

const configKey = "alerts.config"

// LoadConfig reads the alert settings (stored encrypted: they hold the SMTP
// password and webhook addresses).
func LoadConfig(ctx context.Context, st *store.Store, box *crypto.Box) (Config, error) {
	c := DefaultConfig()
	v, ok, err := st.GetSetting(ctx, box, configKey)
	if err != nil || !ok {
		return c, err
	}
	if err := json.Unmarshal([]byte(v), &c); err != nil {
		return DefaultConfig(), fmt.Errorf("alert settings: %w", err)
	}
	c.Normalize()
	return c, nil
}

func SaveConfig(ctx context.Context, st *store.Store, box *crypto.Box, c Config) error {
	c.Normalize()
	if err := c.Validate(); err != nil {
		return err
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return st.SetSetting(ctx, box, configKey, string(b))
}
