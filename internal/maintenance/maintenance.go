// Package maintenance runs the retention job: it deletes old check results,
// screenshot files, finished runs, sent alerts, old audit entries and expired
// sessions, as set in Admin → Data.
package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"geopulse/internal/crypto"
	"geopulse/internal/store"
)

const (
	// Interval between automatic passes; the first runs a minute after start.
	Interval   = 6 * time.Hour
	batch      = 500
	lastRunKey = "retention.last_run"
)

// LastRun is the outcome of the latest pass, shown in Admin → Data.
type LastRun struct {
	At      int64             `json:"at"`
	Counts  store.PruneCounts `json:"counts"`
	Error   string            `json:"error,omitempty"`
	Manual  bool              `json:"manual,omitempty"`
	Seconds float64           `json:"seconds"`
}

type Service struct {
	st      *store.Store
	box     *crypto.Box
	dataDir string
	log     *slog.Logger
	now     func() time.Time
	mu      sync.Mutex // one pass at a time
}

func New(st *store.Store, box *crypto.Box, dataDir string, log *slog.Logger) *Service {
	return &Service{st: st, box: box, dataDir: dataDir, log: log, now: time.Now}
}

// SetClock replaces the clock (tests).
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// Loop runs a pass shortly after start and then every Interval.
func (s *Service) Loop(ctx context.Context) {
	t := time.NewTimer(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := s.Run(ctx, false); err != nil && ctx.Err() == nil {
				s.log.Error("retention pass", "err", err)
			}
			t.Reset(Interval)
		}
	}
}

// Run does one retention pass and records it.
func (s *Service) Run(ctx context.Context, manual bool) (LastRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	start := s.now()
	c, err := s.prune(ctx)
	lr := LastRun{At: start.Unix(), Counts: c, Manual: manual, Seconds: s.now().Sub(start).Seconds()}
	if err != nil {
		lr.Error = err.Error()
	}
	if b, jerr := json.Marshal(lr); jerr == nil {
		if serr := s.st.SetSetting(context.WithoutCancel(ctx), s.box, lastRunKey, string(b)); serr != nil && err == nil {
			err = serr
		}
	}
	if c.Total() > 0 {
		s.log.Info("retention pass", "results", c.Results, "screenshots", c.Screenshots, "jobs", c.Jobs,
			"alerts", c.Alerts, "audit", c.Audit, "sessions", c.Sessions)
	}
	return lr, err
}

// Last returns the latest recorded pass, or nil before the first one.
func (s *Service) Last(ctx context.Context) (*LastRun, error) {
	v, ok, err := s.st.GetSetting(ctx, s.box, lastRunKey)
	if err != nil || !ok {
		return nil, err
	}
	var lr LastRun
	if err := json.Unmarshal([]byte(v), &lr); err != nil {
		return nil, nil
	}
	return &lr, nil
}

func (s *Service) prune(ctx context.Context) (store.PruneCounts, error) {
	var c store.PruneCounts
	r, err := s.st.GetRetention(ctx, s.box)
	if err != nil {
		return c, err
	}
	now := s.now()
	day := 24 * time.Hour
	shotCutoff := now.Add(-time.Duration(r.ScreenshotsDays) * day).Unix()
	resCutoff := now.Add(-time.Duration(r.ResultsDays) * day).Unix()

	// Screenshot files first: results kept longer than screenshots lose only
	// the picture. ScreenshotsDays <= ResultsDays, so every result about to
	// be deleted below has had its file removed here.
	for {
		shots, err := s.st.ScreenshotsBefore(ctx, shotCutoff, batch)
		if err != nil {
			return c, err
		}
		if len(shots) == 0 {
			break
		}
		ids := make([]int64, 0, len(shots))
		for _, sc := range shots {
			if err := s.removeShot(sc.Path); err != nil {
				s.log.Warn("remove screenshot", "path", sc.Path, "err", err)
			}
			ids = append(ids, sc.ResultID)
		}
		if err := s.st.ClearScreenshots(ctx, ids); err != nil {
			return c, err
		}
		c.Screenshots += int64(len(ids))
		if len(shots) < batch {
			break
		}
	}
	steps := []struct {
		dst *int64
		run func() (int64, error)
	}{
		{&c.Results, func() (int64, error) { return s.st.DeleteResultsBefore(ctx, resCutoff) }},
		{&c.Jobs, func() (int64, error) { return s.st.DeleteJobsBefore(ctx, resCutoff) }},
		{&c.Alerts, func() (int64, error) { return s.st.DeleteAlertsBefore(ctx, resCutoff) }},
		{&c.Audit, func() (int64, error) {
			return s.st.DeleteAuditBefore(ctx, now.Add(-store.AuditDays*day).Unix())
		}},
		{&c.Sessions, func() (int64, error) { return s.st.PurgeExpiredSessions(ctx) }},
	}
	for _, st := range steps {
		n, err := st.run()
		if err != nil {
			return c, err
		}
		*st.dst += n
	}
	c.Screenshots += s.sweepOrphans(ctx, shotCutoff)
	if c.Total() > 0 {
		// Give the space of deleted rows back to the WAL file's next cycle.
		_, _ = s.st.DB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	}
	return c, nil
}

// shotFile maps a stored path to a file inside DATA_DIR/screenshots.
func (s *Service) shotFile(rel string) (string, bool) {
	if rel == "" || strings.Contains(rel, "..") || !strings.HasPrefix(rel, "screenshots/") {
		return "", false
	}
	return filepath.Join(s.dataDir, filepath.FromSlash(rel)), true
}

func (s *Service) removeShot(rel string) error {
	full, ok := s.shotFile(rel)
	if !ok {
		return nil
	}
	if err := os.Remove(full); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// sweepOrphans removes screenshot files older than the cutoff that no result
// points to (left behind by deleted targets or an interrupted pass), and
// empty month folders.
func (s *Service) sweepOrphans(ctx context.Context, cutoff int64) int64 {
	root := filepath.Join(s.dataDir, "screenshots")
	months, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	var n int64
	for _, m := range months {
		if !m.IsDir() {
			continue
		}
		dir := filepath.Join(root, m.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		left := len(files)
		for _, f := range files {
			if ctx.Err() != nil {
				return n
			}
			info, err := f.Info()
			if err != nil || f.IsDir() || !strings.HasSuffix(f.Name(), ".jpg") || info.ModTime().Unix() >= cutoff {
				continue
			}
			rel := "screenshots/" + m.Name() + "/" + f.Name()
			if used, err := s.st.ScreenshotReferenced(ctx, rel); err != nil || used {
				continue
			}
			if os.Remove(filepath.Join(dir, f.Name())) == nil {
				n++
				left--
			}
		}
		if left == 0 {
			_ = os.Remove(dir) // only succeeds when empty
		}
	}
	return n
}
