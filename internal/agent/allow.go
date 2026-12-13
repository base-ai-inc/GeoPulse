package agent

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
)

// platformDomains are the only sites an agent will check. A host matches a
// domain itself or any subdomain of it.
var platformDomains = []string{
	"youtube.com", "youtu.be", "youtube-nocookie.com",
	"facebook.com", "fb.com", "fb.watch",
	"instagram.com", "tiktok.com", "vimeo.com",
	"x.com", "twitter.com", "twitch.tv",
}

// redirectDomains may additionally appear after a redirect (cookie consent and
// sign-in walls), never as the requested URL.
var redirectDomains = []string{"consent.google.com", "accounts.google.com", "consent.youtube.com"}

// AllowedDomains returns the platform domains (for the render worker).
func AllowedDomains() []string {
	return append(append([]string(nil), platformDomains...), redirectDomains...)
}

func hostMatches(host string, domains []string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, d := range domains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

var errNotAllowed = errors.New("URL is not on a supported platform domain")

// checkURL is the allowlist for requested URLs: https, a platform domain,
// default port, no credentials.
func checkURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid URL")
	}
	if u.Scheme != "https" {
		return nil, fmt.Errorf("only https URLs are checked")
	}
	if u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return nil, errNotAllowed
	}
	if _, err := netip.ParseAddr(strings.Trim(u.Hostname(), "[]")); err == nil {
		return nil, errNotAllowed // IP literals
	}
	if !hostMatches(u.Hostname(), platformDomains) {
		return nil, errNotAllowed
	}
	return u, nil
}

// redirectAllowed is the allowlist for redirect hops.
func redirectAllowed(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	return hostMatches(u.Hostname(), platformDomains) || hostMatches(u.Hostname(), redirectDomains)
}

// publicOnly is a net.Dialer Control func refusing non-public addresses, so a
// DNS answer can't point the agent at a private network (SSRF).
func publicOnly(network, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	if !isPublic(ip) {
		return fmt.Errorf("refusing to connect to non-public address %s", ip)
	}
	return nil
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

func isPublic(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsValid() && !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsLinkLocalUnicast() &&
		!ip.IsLinkLocalMulticast() && !ip.IsMulticast() && !ip.IsUnspecified() && !cgnat.Contains(ip)
}

// parseAny is used only by tests (allowAny) to reach httptest servers.
func parseAny(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid URL")
	}
	return u, nil
}
