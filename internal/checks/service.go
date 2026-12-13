package checks

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"geopulse/internal/checker"
	"geopulse/internal/crypto"
	"geopulse/internal/parse"
	"geopulse/internal/store"
)

const (
	CheckTypeAPI  = "api"
	RegionCentral = "central"
)

var (
	ErrNoKey          = errors.New("no YouTube API key configured — add one in Admin → Credentials")
	ErrQuotaExhausted = errors.New("YouTube daily quota is used up — checks resume after midnight Pacific time")
)

// Service runs YouTube API checks centrally through the api-checker.
type Service struct {
	st  *store.Store
	box *crypto.Box
	cli *checker.Client
	log *slog.Logger
	now func() time.Time
}

func NewService(st *store.Store, box *crypto.Box, cli *checker.Client, log *slog.Logger) *Service {
	return &Service{st: st, box: box, cli: cli, log: log, now: time.Now}
}

func (s *Service) apiKey(ctx context.Context) (string, error) {
	k, err := s.st.CredentialSecret(ctx, s.box, parse.YouTube)
	if errors.Is(err, store.ErrNotFound) {
		return "", ErrNoKey
	}
	return k, err
}

// spend records quota units, including units spent by failed calls.
func (s *Service) spend(ctx context.Context, units int) {
	if units <= 0 {
		return
	}
	if err := s.st.AddQuota(ctx, store.YouTubeQuotaDay(s.now()), parse.YouTube, units); err != nil {
		s.log.Error("record quota", "err", err)
	}
}

type QuotaStatus struct {
	Used     int       `json:"used"`
	Limit    int       `json:"limit"`
	Pct      int       `json:"pct"`
	AlarmPct int       `json:"alarm_pct"`
	Alarm    bool      `json:"alarm"`
	ResetAt  time.Time `json:"reset_at"`
}

func (s *Service) Quota(ctx context.Context) (QuotaStatus, error) {
	lim, err := s.st.GetLimits(ctx, s.box)
	if err != nil {
		return QuotaStatus{}, err
	}
	used, err := s.st.QuotaUsed(ctx, store.YouTubeQuotaDay(s.now()), parse.YouTube)
	if err != nil {
		return QuotaStatus{}, err
	}
	q := QuotaStatus{Used: used, Limit: lim.YouTubeQuotaDaily, AlarmPct: lim.QuotaAlarmPct, ResetAt: store.NextYouTubeQuotaReset(s.now())}
	q.Pct = used * 100 / q.Limit
	q.Alarm = q.Pct >= q.AlarmPct
	return q, nil
}

// ensureQuota refuses work once today's budget is used up.
func (s *Service) ensureQuota(ctx context.Context, need int) error {
	q, err := s.Quota(ctx)
	if err != nil {
		return err
	}
	if q.Used+need > q.Limit {
		return ErrQuotaExhausted
	}
	return nil
}

// TestKey makes one 1-unit call with key.
func (s *Service) TestKey(ctx context.Context, key string) error {
	units, err := s.cli.TestKey(ctx, key)
	s.spend(ctx, units)
	return err
}

// Outcome is the per-target result of a check request.
type Outcome struct {
	TargetID    int64      `json:"target_id"`
	Name        string     `json:"name"`
	Status      string     `json:"status"` // ok | warn | fail | error | skipped
	Summary     string     `json:"summary"`
	NextAllowed *time.Time `json:"next_allowed,omitempty"`
}

// CheckTargets runs API checks for the given targets. Targets checked within
// the minimum re-check interval are skipped ("too soon"); this can't be
// bypassed. Video targets are batched into a single videos.list call per 50.
func (s *Service) CheckTargets(ctx context.Context, ids []int64) ([]Outcome, error) {
	targets, err := s.st.TargetsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	lim, err := s.st.GetLimits(ctx, s.box)
	if err != nil {
		return nil, err
	}
	now := s.now()
	var out []Outcome
	var videos []store.Target
	var channels []store.Target
	var facebook []store.Target
	var others []store.Target // TikTok, Vimeo, X, Instagram, Twitch
	for _, t := range targets {
		o := Outcome{TargetID: t.ID, Name: t.DisplayName}
		if ok, why := APICheckable(t.Platform, t.Kind); !ok {
			o.Status, o.Summary = StatusSkipped, why
			out = append(out, o)
			continue
		}
		last, err := s.st.LastCheckAt(ctx, t.ID, RegionCentral, CheckTypeAPI)
		if err != nil {
			return nil, err
		}
		if soon, next := TooSoon(last, now, lim.MinRecheckMinutes); soon {
			o.Status, o.NextAllowed = StatusSkipped, &next
			o.Summary = "skipped – too soon (next check allowed at " + next.Local().Format("15:04") + ")"
			out = append(out, o)
			continue
		}
		switch {
		case t.Platform == parse.Facebook:
			facebook = append(facebook, t)
		case t.Platform != parse.YouTube:
			others = append(others, t)
		case t.Kind == "video":
			videos = append(videos, t)
		case t.Kind == "channel":
			channels = append(channels, t)
		default:
			o.Status, o.Summary = StatusSkipped, "unsupported YouTube target kind: "+t.Kind
			out = append(out, o)
		}
	}
	for _, t := range facebook {
		out = append(out, s.checkFacebook(ctx, t, lim.SweepCount))
	}
	for _, t := range others {
		out = append(out, s.checkPlatform(ctx, t))
	}
	if len(videos)+len(channels) == 0 {
		return out, nil
	}

	key, err := s.apiKey(ctx)
	if err == nil {
		err = s.ensureQuota(ctx, (len(videos)+49)/50+len(channels)*3)
	}
	if err != nil {
		if len(facebook)+len(others) == 0 {
			return nil, err
		}
		// Keep the other results; report the YouTube problem per target.
		for _, t := range append(videos, channels...) {
			out = append(out, Outcome{TargetID: t.ID, Name: t.DisplayName, Status: StatusError, Summary: err.Error()})
		}
		return out, nil
	}

	if len(videos) > 0 {
		out = append(out, s.checkVideos(ctx, key, videos)...)
	}
	for _, t := range channels {
		out = append(out, s.checkChannel(ctx, key, t, lim.SweepCount))
	}
	return out, nil
}

func (s *Service) checkVideos(ctx context.Context, key string, targets []store.Target) []Outcome {
	ids := make([]string, len(targets))
	for i, t := range targets {
		ids[i] = t.ExternalID
	}
	start := s.now()
	vids, units, err := s.cli.Videos(ctx, key, ids)
	s.spend(ctx, units)
	latency := int(s.now().Sub(start).Milliseconds())
	byID := map[string]checker.Video{}
	for _, v := range vids {
		byID[v.ID] = v
	}

	out := make([]Outcome, 0, len(targets))
	for _, t := range targets {
		o := Outcome{TargetID: t.ID, Name: t.DisplayName}
		if err != nil {
			o.Status, o.Summary = StatusError, err.Error()
			s.save(ctx, t.ID, o.Status, o.Summary, latency, map[string]any{"error": err.Error()})
			out = append(out, o)
			continue
		}
		v, ok := byID[t.ExternalID]
		if !ok {
			v = checker.Video{ID: t.ExternalID}
		}
		st, issues := ClassifyVideo(v)
		o.Status, o.Summary = st, Summary(issues)
		details := map[string]any{"video": v, "issues": issues}
		if v.RegionRestriction != nil {
			details["blocked_countries"] = BlockedCountries(&RegionRestriction{Allowed: v.RegionRestriction.Allowed, Blocked: v.RegionRestriction.Blocked})
		}
		s.save(ctx, t.ID, st, o.Summary, latency, details)
		if v.Found {
			meta, _ := json.Marshal(map[string]any{"thumbnail": v.Thumbnail, "channel_id": v.ChannelID, "channel_title": v.ChannelTitle})
			if err := s.st.UpdateTargetMeta(ctx, t.ID, v.Title, string(meta)); err == nil && v.Title != "" {
				o.Name = v.Title
			}
		}
		out = append(out, o)
	}
	return out
}

func (s *Service) checkChannel(ctx context.Context, key string, t store.Target, sweep int) Outcome {
	o := Outcome{TargetID: t.ID, Name: t.DisplayName}
	start := s.now()
	ch, vids, units, err := s.cli.ChannelSweep(ctx, key, t.ExternalID, sweep)
	s.spend(ctx, units)
	latency := int(s.now().Sub(start).Milliseconds())
	if err != nil {
		o.Status, o.Summary = StatusError, err.Error()
		s.save(ctx, t.ID, o.Status, o.Summary, latency, map[string]any{"error": err.Error()})
		return o
	}
	st, issues, sv := ClassifyChannel(ch, vids)
	o.Status, o.Summary = st, Summary(issues)
	s.save(ctx, t.ID, st, o.Summary, latency, map[string]any{"channel": ch, "issues": issues, "videos": sv, "sweep_size": sweep})
	if ch != nil && ch.Found {
		meta, _ := json.Marshal(map[string]any{"thumbnail": ch.Thumbnail, "handle": ch.Handle})
		if err := s.st.UpdateTargetMeta(ctx, t.ID, ch.Title, string(meta)); err == nil && ch.Title != "" {
			o.Name = ch.Title
		}
	}
	return o
}

func (s *Service) save(ctx context.Context, targetID int64, status, summary string, latency int, details map[string]any) {
	b, err := json.Marshal(details)
	if err != nil {
		b = []byte("{}")
	}
	if _, err := s.st.InsertResult(ctx, store.CheckResult{
		TargetID: targetID, Region: RegionCentral, CheckType: CheckTypeAPI, Status: status, Summary: summary,
		LatencyMS: &latency, DetailsJSON: string(b), CreatedAt: s.now().Unix(),
	}); err != nil {
		s.log.Error("save result", "target", targetID, "err", err)
	}
}
