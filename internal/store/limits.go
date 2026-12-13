package store

import (
	"context"
	"fmt"
	"strconv"

	"geopulse/internal/crypto"
)

// RecheckFloorMinutes is the hard minimum re-check interval. It is applied on
// every read, so it can't be lowered from the UI or by editing settings.
const RecheckFloorMinutes = 5

type Limits struct {
	MinRecheckMinutes int // per target + region + check type
	SweepCount        int // latest N videos checked by a channel sweep
	YouTubeQuotaDaily int // units per day (Google default 10,000)
	QuotaAlarmPct     int // warn when usage reaches this share
	Concurrency       int // worker pool size (1–MaxConcurrency)
	RateYouTube       int // YouTube API calls per minute
	RateFacebook      int // Meta Graph / oEmbed calls per minute
	RateOther         int // calls per minute for every other platform
}

// MaxConcurrency is the hard cap on parallel workers.
const MaxConcurrency = 16

func DefaultLimits() Limits {
	return Limits{MinRecheckMinutes: 15, SweepCount: 25, YouTubeQuotaDaily: 10000, QuotaAlarmPct: 80,
		Concurrency: 4, RateYouTube: 60, RateFacebook: 30, RateOther: 30}
}

func (l Limits) Validate() error {
	switch {
	case l.MinRecheckMinutes < RecheckFloorMinutes || l.MinRecheckMinutes > 1440:
		return fmt.Errorf("minimum re-check interval must be between %d and 1440 minutes", RecheckFloorMinutes)
	case l.SweepCount < 1 || l.SweepCount > 200:
		return fmt.Errorf("channel sweep size must be between 1 and 200 videos")
	case l.YouTubeQuotaDaily < 100 || l.YouTubeQuotaDaily > 10_000_000:
		return fmt.Errorf("YouTube daily quota must be between 100 and 10,000,000 units")
	case l.QuotaAlarmPct < 1 || l.QuotaAlarmPct > 100:
		return fmt.Errorf("quota alarm must be between 1%% and 100%%")
	case l.Concurrency < 1 || l.Concurrency > MaxConcurrency:
		return fmt.Errorf("concurrency must be between 1 and %d", MaxConcurrency)
	case l.RateYouTube < 1 || l.RateYouTube > 600, l.RateFacebook < 1 || l.RateFacebook > 600, l.RateOther < 1 || l.RateOther > 600:
		return fmt.Errorf("rate limits must be between 1 and 600 calls per minute")
	}
	return nil
}

var limitKeys = []struct {
	key string
	get func(*Limits) *int
}{
	{"limits.min_recheck_minutes", func(l *Limits) *int { return &l.MinRecheckMinutes }},
	{"limits.youtube_sweep_count", func(l *Limits) *int { return &l.SweepCount }},
	{"limits.youtube_quota_daily", func(l *Limits) *int { return &l.YouTubeQuotaDaily }},
	{"limits.quota_alarm_pct", func(l *Limits) *int { return &l.QuotaAlarmPct }},
	{"limits.concurrency", func(l *Limits) *int { return &l.Concurrency }},
	{"limits.rate_youtube", func(l *Limits) *int { return &l.RateYouTube }},
	{"limits.rate_facebook", func(l *Limits) *int { return &l.RateFacebook }},
	{"limits.rate_other", func(l *Limits) *int { return &l.RateOther }},
}

func (s *Store) GetLimits(ctx context.Context, box *crypto.Box) (Limits, error) {
	l := DefaultLimits()
	for _, k := range limitKeys {
		v, ok, err := s.GetSetting(ctx, box, k.key)
		if err != nil {
			return l, err
		}
		if ok {
			if n, err := strconv.Atoi(v); err == nil {
				*k.get(&l) = n
			}
		}
	}
	if l.MinRecheckMinutes < RecheckFloorMinutes {
		l.MinRecheckMinutes = RecheckFloorMinutes
	}
	if l.Concurrency < 1 || l.Concurrency > MaxConcurrency {
		l.Concurrency = DefaultLimits().Concurrency
	}
	return l, nil
}

func (s *Store) SaveLimits(ctx context.Context, box *crypto.Box, l Limits) error {
	if err := l.Validate(); err != nil {
		return err
	}
	for _, k := range limitKeys {
		if err := s.SetSetting(ctx, box, k.key, strconv.Itoa(*k.get(&l))); err != nil {
			return err
		}
	}
	return nil
}
