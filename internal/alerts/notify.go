package alerts

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// Message is what gets sent to one channel.
type Message struct {
	Subject string
	Body    string // plain text
}

// Sender delivers a message to a channel.
type Sender interface {
	Send(ctx context.Context, cfg Config, channel string, m Message) error
}

// NetSender sends over SMTP and HTTPS webhooks.
type NetSender struct {
	HTTP *http.Client
}

func NewNetSender() *NetSender {
	return &NetSender{HTTP: &http.Client{
		Timeout: 15 * time.Second,
		// Webhook hosts are checked before sending; never follow a redirect elsewhere.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (n *NetSender) Send(ctx context.Context, cfg Config, channel string, m Message) error {
	switch channel {
	case ChannelEmail:
		return sendMail(ctx, cfg.SMTP, m)
	case ChannelDiscord:
		if err := CheckDiscordURL(cfg.DiscordURL); err != nil {
			return err
		}
		return n.post(ctx, cfg.DiscordURL, map[string]any{
			"content":          clip(m.Subject+"\n"+m.Body, 1990),
			"allowed_mentions": map[string]any{"parse": []string{}}, // never ping @everyone from a video title
		})
	case ChannelSlack:
		if err := CheckSlackURL(cfg.SlackURL); err != nil {
			return err
		}
		return n.post(ctx, cfg.SlackURL, map[string]any{"text": clip("*"+slackEscape(m.Subject)+"*\n"+slackEscape(m.Body), 3900)})
	}
	return fmt.Errorf("unknown channel %q", channel)
}

func (n *NetSender) post(ctx context.Context, u string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "GeoView-alerts")
	res, err := n.HTTP.Do(req)
	if err != nil {
		return errors.New("webhook request failed: " + redactURL(err.Error(), u))
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 512))
	if res.StatusCode < 200 || res.StatusCode > 299 {
		msg := strings.TrimSpace(string(body))
		if msg == "" {
			msg = http.StatusText(res.StatusCode)
		}
		return fmt.Errorf("webhook answered %d: %s", res.StatusCode, clip(msg, 200))
	}
	return nil
}

// redactURL keeps webhook tokens out of error messages and logs.
func redactURL(s, u string) string { return strings.ReplaceAll(s, u, "[webhook]") }

func slackEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func isLocalHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// sendMail sends a plain-text email. Port 465 uses TLS from the start; any
// other port must offer STARTTLS (except a mail server on this machine).
func sendMail(ctx context.Context, s SMTP, m Message) error {
	if !s.Configured() {
		return errors.New("email isn't set up")
	}
	from, err := mail.ParseAddress(s.From)
	if err != nil {
		return errors.New("invalid From address")
	}
	to, err := mail.ParseAddressList(s.To)
	if err != nil || len(to) == 0 {
		return errors.New("invalid To addresses")
	}
	addr := net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
	deadline := time.Now().Add(30 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	tlsCfg := &tls.Config{ServerName: s.Host, MinVersion: tls.VersionTLS12}

	var conn net.Conn
	if s.Port == 465 {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("can't reach %s: %v", addr, err)
	}
	_ = conn.SetDeadline(deadline)
	c, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("SMTP greeting: %v", err)
	}
	defer c.Close()
	if s.Port != 465 {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(tlsCfg); err != nil {
				return fmt.Errorf("STARTTLS: %v", err)
			}
		} else if !isLocalHost(s.Host) {
			return errors.New("the mail server doesn't offer STARTTLS; use port 587 or 465")
		}
	}
	if s.Username != "" {
		if ok, _ := c.Extension("AUTH"); !ok {
			return errors.New("the mail server doesn't accept a login on this port")
		}
		if err := c.Auth(smtp.PlainAuth("", s.Username, s.Password, s.Host)); err != nil {
			return fmt.Errorf("login refused: %v", err)
		}
	}
	if err := c.Mail(from.Address); err != nil {
		return fmt.Errorf("MAIL FROM: %v", err)
	}
	for _, a := range to {
		if err := c.Rcpt(a.Address); err != nil {
			return fmt.Errorf("recipient %s refused: %v", a.Address, err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("DATA: %v", err)
	}
	if _, err := w.Write(buildMail(from, to, m)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("message refused: %v", err)
	}
	return c.Quit()
}

func buildMail(from *mail.Address, to []*mail.Address, m Message) []byte {
	var b bytes.Buffer
	addrs := make([]string, len(to))
	for i, a := range to {
		addrs[i] = a.String()
	}
	id := make([]byte, 12)
	_, _ = rand.Read(id)
	host := "geoview.local"
	if at := strings.LastIndex(from.Address, "@"); at >= 0 {
		host = from.Address[at+1:]
	}
	subject := strings.NewReplacer("\r", " ", "\n", " ").Replace(m.Subject)
	fmt.Fprintf(&b, "From: %s\r\n", from.String())
	fmt.Fprintf(&b, "To: %s\r\n", strings.Join(addrs, ", "))
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", subject))
	fmt.Fprintf(&b, "Date: %s\r\n", time.Now().Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Message-ID: <%s@%s>\r\n", hex.EncodeToString(id), host)
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n")
	body := strings.ReplaceAll(strings.ReplaceAll(m.Body, "\r\n", "\n"), "\n", "\r\n")
	// A line holding a single "." would end the message early; dot-stuffing
	// is done by net/smtp's DATA writer, so only line endings are fixed here.
	b.WriteString(body)
	b.WriteString("\r\n")
	return b.Bytes()
}
