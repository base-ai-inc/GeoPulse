package alerts

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/mail"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"geopulse/internal/crypto"
	"geopulse/internal/store"
)

type sent struct {
	channel string
	msg     Message
}

type fakeSender struct {
	got  []sent
	fail map[string]error
}

func (f *fakeSender) Send(_ context.Context, _ Config, ch string, m Message) error {
	f.got = append(f.got, sent{ch, m})
	return f.fail[ch]
}

type env struct {
	st   *store.Store
	box  *crypto.Box
	eng  *Engine
	snd  *fakeSender
	now  time.Time
	tgt  int64
	ctx  context.Context
	test *testing.T
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	k, _ := crypto.GenerateKey()
	key, _ := crypto.ParseKey(k)
	box, _ := crypto.NewBox(key)
	e := &env{st: st, box: box, snd: &fakeSender{fail: map[string]error{}}, now: time.Now(), ctx: ctx, test: t}
	e.eng = NewEngine(st, box, e.snd, slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.eng.SetClock(func() time.Time { return e.now })
	e.tgt, _, err = st.UpsertTarget(ctx, store.Target{Platform: "youtube", Kind: "video", ExternalID: "AAAAAAAAAAA",
		DisplayName: "Launch trailer", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.DiscordURL = "https://discord.com/api/webhooks/1/abc"
	cfg.SlackURL = "https://hooks.slack.com/services/T/B/x"
	if err := SaveConfig(ctx, st, box, cfg); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) api(status string, issues string) {
	e.test.Helper()
	e.now = e.now.Add(time.Minute)
	if _, err := e.st.InsertResult(e.ctx, store.CheckResult{TargetID: e.tgt, Region: "central", CheckType: "api", Status: status,
		DetailsJSON: `{"issues":[` + issues + `]}`, CreatedAt: e.now.Unix()}); err != nil {
		e.test.Fatal(err)
	}
}

func (e *env) render(region, status string) {
	e.test.Helper()
	if _, err := e.st.InsertResult(e.ctx, store.CheckResult{TargetID: e.tgt, Region: region, CheckType: "render", Status: status,
		CreatedAt: e.now.Unix()}); err != nil {
		e.test.Fatal(err)
	}
}

func (e *env) eval() []Event {
	e.test.Helper()
	ev, err := e.eng.Evaluate(e.ctx)
	if err != nil {
		e.test.Fatal(err)
	}
	return ev
}

func kinds(evs []Event) string {
	var out []string
	for _, ev := range evs {
		out = append(out, ev.Kind+":"+ev.Rule)
	}
	return strings.Join(out, ",")
}

const (
	issPrivate = `{"code":"private","severity":"fail","text":"Private"}`
	issBlocked = `{"code":"region_blocked","severity":"warn","text":"Blocked in 1 country (DE)"}`
	issBlock2  = `{"code":"region_blocked","severity":"warn","text":"Blocked in 2 countries (DE, FR)"}`
	issEmbed   = `{"code":"embed_disabled","severity":"warn","text":"Embedding disabled"}`
)

func TestEngine(t *testing.T) {
	e := newEnv(t)

	// First pass: an existing problem is recorded quietly.
	e.api("warn", issEmbed)
	if ev := e.eval(); len(ev) != 0 || len(e.snd.got) != 0 {
		t.Fatalf("baseline sent %v", kinds(ev))
	}

	// Nothing new: nothing sent.
	if ev := e.eval(); len(ev) != 0 {
		t.Fatalf("no new results but got %v", kinds(ev))
	}

	// Becomes private and region-blocked: one message per channel listing both.
	e.api("fail", issPrivate+","+issBlocked+","+issEmbed)
	ev := e.eval()
	if kinds(ev) != "start:private,start:region_blocked" {
		t.Fatalf("got %v", kinds(ev))
	}
	if len(e.snd.got) != 2 || e.snd.got[0].channel != ChannelDiscord || e.snd.got[1].channel != ChannelSlack {
		t.Fatalf("sent %+v", e.snd.got)
	}
	m := e.snd.got[0].msg
	if m.Subject != "GeoView alert: 2 new problems" || !strings.Contains(m.Body, "[Private] Launch trailer") ||
		!strings.Contains(m.Body, "Blocked in 1 country (DE)") || !strings.Contains(m.Body, "http://localhost:8080/targets/") {
		t.Errorf("message %+v", m)
	}

	// Same problems again: no repeat.
	e.api("fail", issPrivate+","+issBlocked+","+issEmbed)
	if ev := e.eval(); len(ev) != 0 {
		t.Fatalf("repeat sent %v", kinds(ev))
	}

	// A check that itself failed changes nothing.
	e.api("error", "")
	if ev := e.eval(); len(ev) != 0 {
		t.Fatalf("error result sent %v", kinds(ev))
	}

	// More countries blocked: region_blocked alerts again. Private clears.
	e.api("warn", issBlock2+","+issEmbed)
	ev = e.eval()
	if kinds(ev) != "clear:private,start:region_blocked" {
		t.Fatalf("got %v", kinds(ev))
	}

	// Without clear messages, fixing everything sends nothing.
	cfg, _ := LoadConfig(e.ctx, e.st, e.box)
	cfg.SendClears = false
	_ = SaveConfig(e.ctx, e.st, e.box, cfg)
	e.api("ok", "")
	if ev := e.eval(); len(ev) != 0 {
		t.Fatalf("clears sent while switched off: %v", kinds(ev))
	}

	// A switched-off rule records state but doesn't send.
	cfg.EmbedDisabled = false
	_ = SaveConfig(e.ctx, e.st, e.box, cfg)
	e.api("warn", issEmbed)
	if ev := e.eval(); len(ev) != 0 {
		t.Fatalf("disabled rule sent %v", kinds(ev))
	}

	log, _ := e.st.ListAlerts(e.ctx, 100)
	if len(log) != 2*(2+2) {
		t.Errorf("logged %d alert rows, want 8", len(log))
	}
}

func TestRenderRule(t *testing.T) {
	e := newEnv(t)
	e.api("ok", "")
	e.eval() // baseline

	e.render("lhr", "fail")
	e.render("iad", "ok")
	if ev := e.eval(); len(ev) != 0 {
		t.Fatalf("1 failing region (N=2) sent %v", kinds(ev))
	}
	e.now = e.now.Add(time.Minute)
	e.render("iad", "fail")
	ev := e.eval()
	if kinds(ev) != "start:render_failed" || !strings.Contains(ev[0].Text, "2 regions (iad, lhr)") {
		t.Fatalf("got %v %+v", kinds(ev), ev)
	}
	// A render that itself errored doesn't count either way.
	e.now = e.now.Add(time.Minute)
	e.render("iad", "error")
	if ev := e.eval(); len(ev) != 0 {
		t.Fatalf("error render sent %v", kinds(ev))
	}
	e.now = e.now.Add(time.Minute)
	e.render("lhr", "ok")
	if ev := e.eval(); kinds(ev) != "clear:render_failed" {
		t.Fatalf("got %v", kinds(ev))
	}
}

func TestTokenRuleAndDelivery(t *testing.T) {
	e := newEnv(t)
	e.eval() // baseline with no token
	exp := e.now.Add(3 * 24 * time.Hour).Unix()
	if _, err := e.st.ReplaceCredential(e.ctx, e.box, "facebook", "123", "EAAtoken", map[string]any{"page_name": "My Page"}, &exp); err != nil {
		t.Fatal(err)
	}
	e.snd.fail[ChannelSlack] = errors.New("webhook answered 404: no_service")
	ev := e.eval()
	if kinds(ev) != "start:token_expiring" || ev[0].Name != "My Page" || !strings.Contains(ev[0].Link, "/admin#credentials") {
		t.Fatalf("got %+v", ev)
	}
	if !strings.HasPrefix(e.snd.got[0].msg.Subject, "GeoView alert: Page token expiring, My Page") {
		t.Errorf("subject %q", e.snd.got[0].msg.Subject)
	}
	log, _ := e.st.ListAlerts(e.ctx, 10)
	var okN, failN int
	for _, a := range log {
		switch a.Status {
		case "sent":
			okN++
		case "failed":
			failN++
			if !strings.Contains(a.Error, "no_service") {
				t.Errorf("error %q", a.Error)
			}
		}
	}
	if okN != 1 || failN != 1 {
		t.Errorf("sent %d failed %d", okN, failN)
	}
	if e.eval(); len(e.snd.got) != 2 {
		t.Error("token alert repeated")
	}
}

func TestNoChannelStillLogged(t *testing.T) {
	e := newEnv(t)
	_ = SaveConfig(e.ctx, e.st, e.box, DefaultConfig())
	e.eval()
	e.api("fail", issPrivate)
	if ev := e.eval(); len(ev) != 1 || len(e.snd.got) != 0 {
		t.Fatalf("events %v sent %d", kinds(ev), len(e.snd.got))
	}
	log, _ := e.st.ListAlerts(e.ctx, 10)
	if len(log) != 1 || log[0].Status != "not_sent" {
		t.Fatalf("log %+v", log)
	}
}

func TestConfigValidate(t *testing.T) {
	good := []string{"https://discord.com/api/webhooks/1/abc", "https://discordapp.com/api/webhooks/1/abc"}
	for _, u := range good {
		if err := CheckDiscordURL(u); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}
	for _, u := range []string{"http://discord.com/api/webhooks/1/x", "https://discord.com.evil.io/api/webhooks/1", "https://discord.com:8443/api/webhooks/1",
		"https://discord.com/channels/1", "https://user@discord.com/api/webhooks/1", "https://127.0.0.1/api/webhooks/1"} {
		if CheckDiscordURL(u) == nil {
			t.Errorf("accepted %s", u)
		}
	}
	if CheckSlackURL("https://hooks.slack.com/services/T/B/x") != nil || CheckSlackURL("https://hooks.slack.com.evil.io/services/x") == nil ||
		CheckSlackURL("https://slack.com/api/chat.postMessage") == nil {
		t.Error("slack URL check")
	}
	c := DefaultConfig()
	c.SMTP = SMTP{Host: "smtp.gmail.com", Port: 587, From: "a@example.com", To: "b@example.com, c@example.com"}
	if err := c.Validate(); err != nil {
		t.Error(err)
	}
	c.SMTP.To = "not an address"
	if c.Validate() == nil {
		t.Error("bad To accepted")
	}
	c.SMTP.To, c.SMTP.Host = "b@example.com", "smtp.gmail.com:587"
	if c.Validate() == nil {
		t.Error("host with port accepted")
	}
}

func TestBuildMail(t *testing.T) {
	from := &mail.Address{Name: "GeoView", Address: "a@example.com"}
	b := string(buildMail(from, []*mail.Address{{Address: "b@example.com"}}, Message{Subject: "Hi\r\nBcc: evil@example.com", Body: "line 1\nline 2"}))
	if strings.Contains(b, "\r\nBcc:") {
		t.Fatal("header injection through the subject")
	}
	if !strings.Contains(b, "line 1\r\nline 2") || !strings.Contains(b, "To: <b@example.com>") {
		t.Errorf("mail:\n%s", b)
	}
}

func TestCompose(t *testing.T) {
	var evs []Event
	for i := 0; i < maxListed+5; i++ {
		evs = append(evs, Event{Rule: RulePrivate, Kind: "start", Name: "v"})
	}
	m := Compose(evs)
	if !strings.Contains(m.Body, "…and 5 more") {
		t.Errorf("body tail: %q", m.Body[len(m.Body)-80:])
	}
	m = Compose([]Event{{Rule: RulePrivate, Kind: "clear", Name: "Clip"}})
	if m.Subject != "GeoView: cleared, Private, Clip" {
		t.Errorf("subject %q", m.Subject)
	}
}
