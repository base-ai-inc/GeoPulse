// Package agentproto is the wire protocol between the server and region
// agents: request/response types and HMAC-SHA256 request signing.
package agentproto

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	HeaderTimestamp = "X-GeoPulse-Timestamp"
	HeaderSignature = "X-GeoPulse-Signature"
	HeaderNonce     = "X-GeoPulse-Nonce" // random per request, so identical requests sign differently
	MaxSkew         = 60 * time.Second
	MinSecretLen    = 32
)

// Check types an agent runs.
const (
	CheckReachability = "reachability"
	CheckRender       = "render"
)

// CheckRequest is POST /check.
type CheckRequest struct {
	TaskID     int64    `json:"task_id"`
	URL        string   `json:"url"`
	Platform   string   `json:"platform"`
	CheckTypes []string `json:"check_types"`
	TimeoutMS  int      `json:"timeout_ms"`
	// Headed asks for a visible browser window for the render check. Agents
	// honour it only when started with GEOPULSE_AGENT_ALLOW_HEADED=1 (a local
	// agent on a desktop). Media stays blocked either way.
	Headed bool `json:"headed,omitempty"`
}

// CheckResult is one check's outcome.
type CheckResult struct {
	CheckType     string         `json:"check_type"`
	Status        string         `json:"status"` // ok | warn | fail | error
	Summary       string         `json:"summary"`
	HTTPCode      int            `json:"http_code,omitempty"`
	LatencyMS     int            `json:"latency_ms"`
	Details       map[string]any `json:"details,omitempty"`
	ScreenshotJPG []byte         `json:"screenshot_jpg,omitempty"` // base64 in JSON
}

// CheckResponse is the reply to POST /check.
type CheckResponse struct {
	Region   string        `json:"region"`
	PublicIP string        `json:"public_ip"`
	Country  string        `json:"country,omitempty"`
	City     string        `json:"city,omitempty"`
	State    string        `json:"state,omitempty"` // state or province
	Results  []CheckResult `json:"results"`
}

// Health is GET /health.
type Health struct {
	Region      string `json:"region"`
	PublicIP    string `json:"public_ip"`
	Country     string `json:"country"`
	City        string `json:"city"`
	State       string `json:"state,omitempty"` // state or province, e.g. "Illinois"
	Version     string `json:"version"`
	UptimeSec   int64  `json:"uptime"`
	Render      bool   `json:"render"`       // a render worker is configured
	AllowHeaded bool   `json:"allow_headed"` // visible-browser renders allowed
	// FollowsLocation: the region is "local-<country>" and moves with the
	// machine's public IP, e.g. when a VPN app switches country.
	FollowsLocation bool `json:"follows_location,omitempty"`
}

// RegionFollowing is GEOPULSE_AGENT_REGION's value for an agent whose region
// follows its current public IP country (a desktop agent behind a VPN app).
const RegionFollowing = "auto"

// FollowRegion is the region name of a location-following agent in country cc.
func FollowRegion(cc string) string {
	if cc == "" {
		return "local"
	}
	return "local-" + strings.ToLower(cc)
}

// Sign returns the hex HMAC-SHA256 of timestamp, nonce and body.
func Sign(secret []byte, ts, nonce string, body []byte) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(ts + "\n" + nonce + "\n"))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

// SignRequest sets the timestamp, nonce and signature headers on req for body.
func SignRequest(req *http.Request, secret []byte, body []byte, now time.Time) {
	ts := strconv.FormatInt(now.Unix(), 10)
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	nonce := hex.EncodeToString(b[:])
	req.Header.Set(HeaderTimestamp, ts)
	req.Header.Set(HeaderNonce, nonce)
	req.Header.Set(HeaderSignature, Sign(secret, ts, nonce, body))
}

var (
	ErrMissing   = errors.New("missing signature")
	ErrSkew      = errors.New("timestamp outside the allowed clock skew")
	ErrSignature = errors.New("bad signature")
	ErrReplay    = errors.New("request already seen")
)

// Verifier checks signatures and rejects replays inside the skew window.
type Verifier struct {
	secret []byte
	now    func() time.Time
	mu     sync.Mutex
	seen   map[string]int64 // signature -> timestamp
}

func NewVerifier(secret []byte) *Verifier {
	return &Verifier{secret: secret, now: time.Now, seen: map[string]int64{}}
}

// Verify checks the headers against body.
func (v *Verifier) Verify(h http.Header, body []byte) error {
	ts, nonce, sig := h.Get(HeaderTimestamp), h.Get(HeaderNonce), h.Get(HeaderSignature)
	if ts == "" || sig == "" || len(nonce) < 16 || len(nonce) > 64 {
		return ErrMissing
	}
	n, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return ErrSkew
	}
	now := v.now()
	if d := now.Sub(time.Unix(n, 0)); d > MaxSkew || d < -MaxSkew {
		return ErrSkew
	}
	want := Sign(v.secret, ts, nonce, body)
	if !hmac.Equal([]byte(want), []byte(sig)) {
		return ErrSignature
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	cutoff := now.Add(-2 * MaxSkew).Unix()
	for k, t := range v.seen {
		if t < cutoff {
			delete(v.seen, k)
		}
	}
	if _, dup := v.seen[sig]; dup {
		return ErrReplay
	}
	v.seen[sig] = n
	return nil
}
