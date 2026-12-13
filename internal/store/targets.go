package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

type Target struct {
	ID          int64  `json:"id"`
	Platform    string `json:"platform"`
	Kind        string `json:"kind"`
	ExternalID  string `json:"external_id"`
	URL         string `json:"url"`
	DisplayName string `json:"display_name"`
	Tags        string `json:"tags"`
	Enabled     bool   `json:"enabled"`
	MetaJSON    string `json:"-"`
	CreatedAt   int64  `json:"created_at"`
}

const targetCols = `id, platform, kind, external_id, url, display_name, tags, enabled, meta_json, created_at`

func scanTarget(row scanner) (*Target, error) {
	var t Target
	if err := row.Scan(&t.ID, &t.Platform, &t.Kind, &t.ExternalID, &t.URL, &t.DisplayName, &t.Tags, &t.Enabled, &t.MetaJSON, &t.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &t, nil
}

// NormalizeTags trims, lowercases nothing (tags keep their case), dedupes and
// joins with ", ".
func NormalizeTags(s string) string {
	seen := map[string]bool{}
	var out []string
	for _, t := range strings.Split(s, ",") {
		t = strings.TrimSpace(t)
		if t == "" || len(t) > 60 || seen[strings.ToLower(t)] {
			continue
		}
		seen[strings.ToLower(t)] = true
		out = append(out, t)
	}
	return strings.Join(out, ", ")
}

// UpsertTarget inserts a target, or returns the existing one with the same
// platform/kind/external_id. created reports whether a row was inserted. For
// an existing target, new tags are merged in.
func (s *Store) UpsertTarget(ctx context.Context, t Target) (id int64, created bool, err error) {
	if t.MetaJSON == "" {
		t.MetaJSON = "{}"
	}
	t.Tags = NormalizeTags(t.Tags)
	res, err := s.DB.ExecContext(ctx, `INSERT INTO targets(platform, kind, external_id, url, display_name, tags, enabled, meta_json, created_at)
		VALUES(?, ?, ?, ?, ?, ?, 1, ?, ?) ON CONFLICT(platform, kind, external_id) DO NOTHING`,
		t.Platform, t.Kind, t.ExternalID, t.URL, t.DisplayName, t.Tags, t.MetaJSON, now())
	if err != nil {
		return 0, false, err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		id, err = res.LastInsertId()
		return id, true, err
	}
	var existing Target
	if err := s.DB.QueryRowContext(ctx, `SELECT id, tags FROM targets WHERE platform = ? AND kind = ? AND external_id = ?`,
		t.Platform, t.Kind, t.ExternalID).Scan(&existing.ID, &existing.Tags); err != nil {
		return 0, false, err
	}
	if t.Tags != "" {
		merged := NormalizeTags(existing.Tags + "," + t.Tags)
		if merged != existing.Tags {
			if _, err := s.DB.ExecContext(ctx, `UPDATE targets SET tags = ? WHERE id = ?`, merged, existing.ID); err != nil {
				return 0, false, err
			}
		}
	}
	return existing.ID, false, nil
}

func (s *Store) TargetByID(ctx context.Context, id int64) (*Target, error) {
	return scanTarget(s.DB.QueryRowContext(ctx, `SELECT `+targetCols+` FROM targets WHERE id = ?`, id))
}

func (s *Store) TargetsByIDs(ctx context.Context, ids []int64) ([]Target, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	q, args := inClause(`SELECT `+targetCols+` FROM targets WHERE id IN (%s) ORDER BY id`, ids)
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Target
	for rows.Next() {
		t, err := scanTarget(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

func (s *Store) EnabledTargetIDs(ctx context.Context, platform string) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id FROM targets WHERE enabled = 1 AND platform = ? ORDER BY id`, platform)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *Store) UpdateTarget(ctx context.Context, id int64, displayName, tags string, enabled bool) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE targets SET display_name = ?, tags = ?, enabled = ? WHERE id = ?`,
		displayName, NormalizeTags(tags), enabled, id)
	return err
}

func (s *Store) UpdateTargetMeta(ctx context.Context, id int64, displayName, metaJSON string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE targets SET display_name = CASE WHEN ? <> '' THEN ? ELSE display_name END, meta_json = ? WHERE id = ?`,
		displayName, displayName, metaJSON, id)
	return err
}

func (s *Store) DeleteTargets(ctx context.Context, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	q, args := inClause(`DELETE FROM targets WHERE id IN (%s)`, ids)
	res, err := s.DB.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func inClause(format string, ids []int64) (string, []any) {
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return strings.Replace(format, "%s", ph, 1), args
}

// FindTarget looks a target up by platform, kind and external ID, ignoring
// the ID's case (Facebook Page usernames are case-insensitive).
func (s *Store) FindTarget(ctx context.Context, platform, kind, externalID string) (*Target, error) {
	return scanTarget(s.DB.QueryRowContext(ctx, `SELECT `+targetCols+` FROM targets
		WHERE platform = ? AND kind = ? AND external_id = ? COLLATE NOCASE ORDER BY id LIMIT 1`, platform, kind, externalID))
}
