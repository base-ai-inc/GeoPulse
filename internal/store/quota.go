package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
	_ "time/tzdata" // embed tz database: Windows and distroless have none
)

var pacific = func() *time.Location {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		return time.FixedZone("PT", -8*3600)
	}
	return loc
}()

// YouTubeQuotaDay is the current YouTube quota day; quotas reset at midnight Pacific time.
func YouTubeQuotaDay(t time.Time) string { return t.In(pacific).Format("2006-01-02") }

// NextYouTubeQuotaReset is when the current quota day ends.
func NextYouTubeQuotaReset(t time.Time) time.Time {
	p := t.In(pacific)
	return time.Date(p.Year(), p.Month(), p.Day()+1, 0, 0, 0, 0, pacific)
}

func (s *Store) AddQuota(ctx context.Context, day, platform string, units int) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO quota_usage(day, platform, units, calls) VALUES(?, ?, ?, 1)
		ON CONFLICT(day, platform) DO UPDATE SET units = units + excluded.units, calls = calls + 1`, day, platform, units)
	return err
}

func (s *Store) QuotaUsed(ctx context.Context, day, platform string) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT units FROM quota_usage WHERE day = ? AND platform = ?`, day, platform).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return n, err
}

// MetaHour is the key for counting Meta API calls per clock hour (UTC).
func MetaHour(t time.Time) string { return t.UTC().Format("2006-01-02T15Z") }
