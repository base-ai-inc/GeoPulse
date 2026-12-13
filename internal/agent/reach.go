package agent

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"time"

	"geopulse/internal/agentproto"
)

const maxBody = 3 << 20

// userAgent identifies the agent while looking like a normal browser, so
// platforms serve the same page a visitor would get.
func userAgent(version string) string {
	return "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 GeoPulse-Agent/" + version
}

func newHTTPClient(allowPrivate bool) *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second}
	if !allowPrivate {
		d.Control = publicOnly
	}
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           d.DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{Transport: tr}
}

// reachability does one GET of the URL (following allowed redirects) and
// reports status, timings, TLS and any "unavailable" text in the page.
func (a *Agent) reachability(ctx context.Context, u *url.URL, platform string, timeout time.Duration) agentproto.CheckResult {
	res := agentproto.CheckResult{CheckType: agentproto.CheckReachability, Details: map[string]any{"url": u.String()}}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var start, firstByte time.Time
	var hops []string
	trace := &httptrace.ClientTrace{GotFirstResponseByte: func() {
		if firstByte.IsZero() {
			firstByte = time.Now()
		}
	}}
	req, _ := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodGet, u.String(), nil)
	req.Header.Set("User-Agent", userAgent(a.cfg.Version))
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	client := *a.http
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		if !a.redirectOK(r.URL) {
			return fmt.Errorf("redirected to a host outside the allowlist (%s)", r.URL.Hostname())
		}
		hops = append(hops, r.URL.String())
		return nil
	}

	start = time.Now()
	resp, err := client.Do(req)
	if err != nil {
		res.LatencyMS = int(time.Since(start).Milliseconds())
		res.Status, res.Summary = "error", "Request failed: "+cleanErr(err)
		return res
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	total := time.Since(start)

	res.HTTPCode = resp.StatusCode
	res.LatencyMS = int(total.Milliseconds())
	res.Details["final_url"] = resp.Request.URL.String()
	res.Details["redirects"] = hops
	res.Details["total_ms"] = total.Milliseconds()
	if !firstByte.IsZero() {
		res.Details["ttfb_ms"] = firstByte.Sub(start).Milliseconds()
	}
	res.Details["bytes_read"] = len(body)
	if s := resp.TLS; s != nil {
		t := map[string]any{"version": tls.VersionName(s.Version), "cipher": tls.CipherSuiteName(s.CipherSuite)}
		if len(s.PeerCertificates) > 0 {
			c := s.PeerCertificates[0]
			t["issuer"] = c.Issuer.CommonName
			t["subject"] = c.Subject.CommonName
			t["not_after"] = c.NotAfter.UTC().Format(time.RFC3339)
		}
		res.Details["tls"] = t
	}
	if readErr != nil {
		res.Details["read_error"] = cleanErr(readErr)
	}

	consent := isConsentHost(resp.Request.URL.Hostname())
	res.Details["consent_wall"] = consent
	switch c := resp.StatusCode; {
	case c == http.StatusNotFound || c == http.StatusGone:
		res.Status, res.Summary = "fail", fmt.Sprintf("Not found (HTTP %d)", c)
		return res
	case c == http.StatusForbidden || c == http.StatusTooManyRequests:
		res.Status, res.Summary = "warn", fmt.Sprintf("Refused by the platform from this region (HTTP %d)", c)
		return res
	case c >= 500:
		res.Status, res.Summary = "fail", fmt.Sprintf("Platform error (HTTP %d)", c)
		return res
	case c >= 400:
		res.Status, res.Summary = "fail", fmt.Sprintf("HTTP %d", c)
		return res
	}
	if st, reason, ok := youtubePlayability(string(body)); ok && platform == "youtube" && !consent {
		res.Details["playability"] = map[string]string{"status": st, "reason": reason}
		if st != "OK" {
			res.Status, res.Summary = classifyPlayability(platform, st, reason)
			return res
		}
	} else if m, ok := findMarker(platform, string(body)); ok && !consent {
		res.Status, res.Summary = m.Status, m.Summary
		res.Details["marker"] = m.Text
		return res
	}
	res.Status = "ok"
	res.Summary = fmt.Sprintf("Reachable (HTTP %d, %d ms)", resp.StatusCode, total.Milliseconds())
	if consent {
		res.Summary = "Reachable; a cookie-consent page was shown, so the content itself wasn't inspected"
	}
	return res
}

func (a *Agent) redirectOK(u *url.URL) bool {
	if a.allowAny {
		return true
	}
	return redirectAllowed(u)
}

func cleanErr(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	s := err.Error()
	if errors.Is(err, context.DeadlineExceeded) {
		s = "timed out"
	}
	return strings.TrimSpace(s)
}
