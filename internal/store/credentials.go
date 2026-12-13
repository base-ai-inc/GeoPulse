package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"geopulse/internal/crypto"
)

// Credential is the safe-to-display view of a stored secret.
type Credential struct {
	ID        int64
	Platform  string
	Label     string
	Hint      string // e.g. "••••AbCd"
	Meta      map[string]any
	ExpiresAt *int64
	CreatedAt int64
}

func credAAD(platform, label string) string { return "credential:" + platform + ":" + label }

// ReplaceCredential stores secret encrypted, replacing any existing
// credential with the same platform and label. Returns the new row ID.
func (s *Store) ReplaceCredential(ctx context.Context, box *crypto.Box, platform, label, secret string, meta map[string]any, expiresAt *int64) (int64, error) {
	enc, err := box.EncryptString(secret, credAAD(platform, label))
	if err != nil {
		return 0, err
	}
	if meta == nil {
		meta = map[string]any{}
	}
	meta["hint"] = crypto.Last4(secret)
	mj, err := json.Marshal(meta)
	if err != nil {
		return 0, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM credentials WHERE platform = ? AND label = ?`, platform, label); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO credentials(platform, label, secret_encrypted, meta_json, expires_at, created_at)
		VALUES(?, ?, ?, ?, ?, ?)`, platform, label, enc, string(mj), expiresAt, now())
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// CredentialSecret decrypts the newest credential for a platform.
// Returns ErrNotFound when there is none.
func (s *Store) CredentialSecret(ctx context.Context, box *crypto.Box, platform string) (string, error) {
	var label, enc string
	err := s.DB.QueryRowContext(ctx, `SELECT label, secret_encrypted FROM credentials WHERE platform = ? ORDER BY id DESC LIMIT 1`, platform).
		Scan(&label, &enc)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return box.DecryptString(enc, credAAD(platform, label))
}

func (s *Store) CredentialByID(ctx context.Context, id int64) (*Credential, error) {
	list, err := s.listCredentials(ctx, `WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return &list[0], nil
}

func (s *Store) ListCredentials(ctx context.Context) ([]Credential, error) {
	return s.listCredentials(ctx, ``)
}

func (s *Store) listCredentials(ctx context.Context, where string, args ...any) ([]Credential, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, platform, label, meta_json, expires_at, created_at FROM credentials `+where+` ORDER BY platform, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Credential
	for rows.Next() {
		var c Credential
		var mj string
		var exp sql.NullInt64
		if err := rows.Scan(&c.ID, &c.Platform, &c.Label, &mj, &exp, &c.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(mj), &c.Meta)
		if h, ok := c.Meta["hint"].(string); ok {
			c.Hint = h
		}
		if exp.Valid {
			v := exp.Int64
			c.ExpiresAt = &v
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) DeleteCredential(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM credentials WHERE id = ?`, id)
	return err
}

// SetCredentialMeta merges keys into a credential's meta (e.g. last test result).
func (s *Store) SetCredentialMeta(ctx context.Context, id int64, kv map[string]any) error {
	c, err := s.CredentialByID(ctx, id)
	if err != nil {
		return err
	}
	if c.Meta == nil {
		c.Meta = map[string]any{}
	}
	for k, v := range kv {
		c.Meta[k] = v
	}
	mj, err := json.Marshal(c.Meta)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `UPDATE credentials SET meta_json = ? WHERE id = ?`, string(mj), id)
	return err
}

// CredentialSecretFor decrypts the credential with this platform and label.
// Returns ErrNotFound when there is none.
func (s *Store) CredentialSecretFor(ctx context.Context, box *crypto.Box, platform, label string) (string, error) {
	var enc string
	err := s.DB.QueryRowContext(ctx, `SELECT secret_encrypted FROM credentials WHERE platform = ? AND label = ? ORDER BY id DESC LIMIT 1`, platform, label).
		Scan(&enc)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return box.DecryptString(enc, credAAD(platform, label))
}

// CredentialsFor lists one platform's credentials (without secrets).
func (s *Store) CredentialsFor(ctx context.Context, platform string) ([]Credential, error) {
	return s.listCredentials(ctx, `WHERE platform = ?`, platform)
}

// SetCredentialExpiry updates when a credential expires (nil = never or unknown).
func (s *Store) SetCredentialExpiry(ctx context.Context, id int64, expiresAt *int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE credentials SET expires_at = ? WHERE id = ?`, expiresAt, id)
	return err
}
