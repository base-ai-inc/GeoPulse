package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"geopulse/internal/crypto"
)

// GetSetting decrypts a setting. ok is false when the key doesn't exist.
func (s *Store) GetSetting(ctx context.Context, box *crypto.Box, key string) (value string, ok bool, err error) {
	var enc string
	err = s.DB.QueryRowContext(ctx, `SELECT value_encrypted FROM settings WHERE key = ?`, key).Scan(&enc)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	value, err = box.DecryptString(enc, "setting:"+key)
	if err != nil {
		return "", false, fmt.Errorf("setting %q: %w", key, err)
	}
	return value, true, nil
}

func (s *Store) SetSetting(ctx context.Context, box *crypto.Box, key, value string) error {
	enc, err := box.EncryptString(value, "setting:"+key)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO settings(key, value_encrypted, updated_at) VALUES(?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_encrypted = excluded.value_encrypted, updated_at = excluded.updated_at`,
		key, enc, now())
	return err
}

const canaryKey = "_master_key_check"

// VerifyMasterKey stores an encrypted canary on first run and checks it on
// later runs, so a wrong GEOPULSE_MASTER_KEY fails fast at startup instead of
// silently breaking every stored credential.
func (s *Store) VerifyMasterKey(ctx context.Context, box *crypto.Box) error {
	v, ok, err := s.GetSetting(ctx, box, canaryKey)
	if err != nil {
		return errors.New("GEOPULSE_MASTER_KEY does not match the key this database was created with")
	}
	if !ok {
		return s.SetSetting(ctx, box, canaryKey, "geopulse")
	}
	if v != "geopulse" {
		return errors.New("master key canary mismatch")
	}
	return nil
}
