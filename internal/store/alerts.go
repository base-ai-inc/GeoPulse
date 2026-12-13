package store

import (
	"context"
	"database/sql"
	"errors"
)

// AlertState is an alert condition as last seen.
type AlertState struct {
	Rule      string
	Subject   string // "target:<id>" or "cred:<id>"
	Active    bool
	Detail    string
	ChangedAt int64
}

// AlertStates loads every stored condition, keyed by rule + "|" + subject.
func (s *Store) AlertStates(ctx context.Context) (map[string]AlertState, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT rule, subject, active, detail, changed_at FROM alert_state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]AlertState{}
	for rows.Next() {
		var a AlertState
		if err := rows.Scan(&a.Rule, &a.Subject, &a.Active, &a.Detail, &a.ChangedAt); err != nil {
			return nil, err
		}
		out[a.Rule+"|"+a.Subject] = a
	}
	return out, rows.Err()
}

func (s *Store) SetAlertState(ctx context.Context, a AlertState) error {
	if a.ChangedAt == 0 {
		a.ChangedAt = now()
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO alert_state(rule, subject, active, detail, changed_at) VALUES(?, ?, ?, ?, ?)
		ON CONFLICT(rule, subject) DO UPDATE SET active = excluded.active, detail = excluded.detail, changed_at = excluded.changed_at`,
		a.Rule, a.Subject, a.Active, a.Detail, a.ChangedAt)
	return err
}

func (s *Store) DeleteAlertState(ctx context.Context, rule, subject string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM alert_state WHERE rule = ? AND subject = ?`, rule, subject)
	return err
}

// Alert is one delivery attempt of one alert to one channel.
type Alert struct {
	ID          int64  `json:"id"`
	Rule        string `json:"rule"`
	TargetID    *int64 `json:"target_id,omitempty"`
	PayloadJSON string `json:"-"`
	SentAt      int64  `json:"sent_at"`
	Channel     string `json:"channel"`
	Status      string `json:"status"` // sent | failed
	Error       string `json:"error"`
	Kind        string `json:"kind"` // start | clear | test
	Text        string `json:"text"` // from the payload, for display
}

func (s *Store) InsertAlert(ctx context.Context, a Alert) error {
	if a.SentAt == 0 {
		a.SentAt = now()
	}
	if a.PayloadJSON == "" {
		a.PayloadJSON = "{}"
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO alerts(rule, target_id, payload_json, sent_at, channel, status, error, kind)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?)`, a.Rule, a.TargetID, a.PayloadJSON, a.SentAt, a.Channel, a.Status, a.Error, a.Kind)
	return err
}

func (s *Store) ListAlerts(ctx context.Context, limit int) ([]Alert, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, rule, target_id, payload_json, sent_at, channel, status, error, kind
		FROM alerts ORDER BY sent_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Alert
	for rows.Next() {
		var a Alert
		var tid sql.NullInt64
		if err := rows.Scan(&a.ID, &a.Rule, &tid, &a.PayloadJSON, &a.SentAt, &a.Channel, &a.Status, &a.Error, &a.Kind); err != nil {
			return nil, err
		}
		a.TargetID = nullInt(tid)
		out = append(out, a)
	}
	return out, rows.Err()
}

// MaxResultID is the newest check_results ID (0 when there are none).
func (s *Store) MaxResultID(ctx context.Context) (int64, error) {
	var id sql.NullInt64
	err := s.DB.QueryRowContext(ctx, `SELECT MAX(id) FROM check_results`).Scan(&id)
	return id.Int64, err
}

// TargetsWithResults lists targets that got a result with afterID < id <= upToID.
func (s *Store) TargetsWithResults(ctx context.Context, afterID, upToID int64) ([]int64, error) {
	return s.ids(ctx, `SELECT DISTINCT target_id FROM check_results WHERE id > ? AND id <= ? ORDER BY target_id`, afterID, upToID)
}

// LatestRegionResults returns the newest real result (ok, warn or fail; not a
// check that itself errored) per region for a target and check type since
// sinceUnix.
func (s *Store) LatestRegionResults(ctx context.Context, targetID int64, checkType string, sinceUnix int64) ([]CheckResult, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+resultCols+` FROM (
		SELECT *, ROW_NUMBER() OVER (PARTITION BY region ORDER BY created_at DESC, id DESC) AS rn
		FROM check_results WHERE target_id = ? AND check_type = ? AND created_at >= ? AND status <> 'error') WHERE rn = 1 ORDER BY region`,
		targetID, checkType, sinceUnix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CheckResult
	for rows.Next() {
		r, err := scanResult(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// LatestResultIn is LatestResult limited to one region.
func (s *Store) LatestResultIn(ctx context.Context, targetID int64, region, checkType string) (*CheckResult, error) {
	r, err := scanResult(s.DB.QueryRowContext(ctx, `SELECT `+resultCols+` FROM check_results
		WHERE target_id = ? AND region = ? AND check_type = ? ORDER BY created_at DESC, id DESC LIMIT 1`, targetID, region, checkType))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return r, err
}
