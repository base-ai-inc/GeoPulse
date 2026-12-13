package server

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"geopulse/internal/alerts"
	"geopulse/internal/auth"
	"geopulse/internal/crypto"
	"geopulse/internal/store"
)

// alertsView is the Alerts tab. Secrets (SMTP password, webhook addresses)
// are never sent back to the page; only whether they're set and a hint.
type alertsView struct {
	SMTPHost, SMTPUser, SMTPFrom, SMTPTo string
	SMTPPort                             int
	HasSMTPPassword                      bool
	EmailOn                              bool
	DiscordHint, SlackHint               string // "" when not set
	BaseURL                              string
	Rules                                []alertRuleView
	RenderRegions                        int
	SendClears                           bool
	Log                                  []alertLogRow
}

type alertRuleView struct {
	Field, Label, Hint string
	On                 bool
}

type alertLogRow struct {
	store.Alert
	RuleLabel, Name, Text, Link string
}

func (s *Server) alertsData(r *http.Request) (alertsView, error) {
	cfg, err := alerts.LoadConfig(r.Context(), s.st, s.box)
	if err != nil {
		return alertsView{}, err
	}
	v := alertsView{
		SMTPHost: cfg.SMTP.Host, SMTPPort: cfg.SMTP.Port, SMTPUser: cfg.SMTP.Username, SMTPFrom: cfg.SMTP.From, SMTPTo: cfg.SMTP.To,
		HasSMTPPassword: cfg.SMTP.Password != "", EmailOn: cfg.SMTP.Configured(),
		BaseURL: cfg.BaseURL, RenderRegions: cfg.RenderRegions, SendClears: cfg.SendClears,
	}
	if cfg.DiscordURL != "" {
		v.DiscordHint = crypto.Last4(cfg.DiscordURL)
	}
	if cfg.SlackURL != "" {
		v.SlackHint = crypto.Last4(cfg.SlackURL)
	}
	v.Rules = []alertRuleView{
		{"unavailable", "Became unavailable", "Removed, deleted, rejected, or not public on Facebook", cfg.Unavailable},
		{"private", "Became private", "", cfg.Private},
		{"region_blocked", "Region-blocked", "Also alerts again when the list of blocked countries changes", cfg.RegionBlocked},
		{"embed_disabled", "Embedding disabled", "", cfg.EmbedDisabled},
		{"render_failed", "Page render failed in at least N regions", "Newest render per region in the last 24 hours", cfg.RenderFailed},
		{"token_expiring", "Facebook Page token expires within 7 days", "", cfg.TokenExpiring},
	}
	log, err := s.st.ListAlerts(r.Context(), 100)
	if err != nil {
		return v, err
	}
	for _, a := range log {
		name, text, link := alerts.AlertText(a)
		v.Log = append(v.Log, alertLogRow{Alert: a, RuleLabel: alerts.RuleLabels[a.Rule], Name: name, Text: text, Link: link})
	}
	return v, nil
}

func (s *Server) adminSaveAlerts(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	cfg, err := alerts.LoadConfig(r.Context(), s.st, s.box)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	f := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	cfg.SMTP.Host, cfg.SMTP.Username, cfg.SMTP.From, cfg.SMTP.To = f("smtp_host"), f("smtp_user"), f("smtp_from"), f("smtp_to")
	cfg.SMTP.Port, _ = strconv.Atoi(f("smtp_port"))
	// Blank secret fields keep the stored value; "remove" boxes clear it.
	if p := r.PostFormValue("smtp_password"); p != "" {
		cfg.SMTP.Password = strings.ReplaceAll(p, " ", "") // Gmail shows app passwords in groups of four
	}
	if r.PostFormValue("smtp_clear") != "" {
		cfg.SMTP = alerts.SMTP{Port: 587}
	}
	if u := f("discord_url"); u != "" {
		cfg.DiscordURL = u
	}
	if r.PostFormValue("discord_clear") != "" {
		cfg.DiscordURL = ""
	}
	if u := f("slack_url"); u != "" {
		cfg.SlackURL = u
	}
	if r.PostFormValue("slack_clear") != "" {
		cfg.SlackURL = ""
	}
	cfg.BaseURL = f("base_url")
	on := func(k string) bool { return r.PostFormValue(k) != "" }
	cfg.Unavailable, cfg.Private, cfg.RegionBlocked = on("unavailable"), on("private"), on("region_blocked")
	cfg.EmbedDisabled, cfg.RenderFailed, cfg.TokenExpiring = on("embed_disabled"), on("render_failed"), on("token_expiring")
	cfg.SendClears = on("send_clears")
	cfg.RenderRegions, _ = strconv.Atoi(f("render_regions"))
	if err := alerts.SaveConfig(r.Context(), s.st, s.box, cfg); err != nil {
		s.renderAdmin(w, r, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "alerts_saved", map[string]any{"channels": cfg.Channels()})
	http.Redirect(w, r, "/admin?ok=alerts_saved#alerts", http.StatusSeeOther)
}

func (s *Server) adminTestAlert(w http.ResponseWriter, r *http.Request) {
	ch := chi.URLParam(r, "channel")
	if ch != alerts.ChannelEmail && ch != alerts.ChannelDiscord && ch != alerts.ChannelSlack {
		http.NotFound(w, r)
		return
	}
	err := s.alerts.SendTest(r.Context(), ch)
	_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "alert_test", map[string]any{"channel": ch, "ok": err == nil})
	if err != nil {
		s.renderAdmin(w, r, http.StatusOK, "Test "+ch+" message not delivered: "+err.Error())
		return
	}
	http.Redirect(w, r, "/admin?ok=alert_test_sent#alerts", http.StatusSeeOther)
}
