package store

import (
	"context"
	"database/sql"
	"errors"
)

type Session struct {
	IDHash     string
	UserID     int64
	Username   string
	Role       string
	CSRF       string
	CreatedAt  int64
	LastSeenAt int64
	ExpiresAt  int64
}

func (s *Session) IsAdmin() bool { return s != nil && s.Role == RoleAdmin }

func (s *Store) CreateSession(ctx context.Context, sess Session, ip, userAgent string) error {
	if len(userAgent) > 300 {
		userAgent = userAgent[:300]
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO sessions(id_hash, user_id, csrf_token, ip, user_agent, created_at, last_seen_at, expires_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
		sess.IDHash, sess.UserID, sess.CSRF, ip, userAgent, sess.CreatedAt, sess.LastSeenAt, sess.ExpiresAt)
	return err
}

func (s *Store) SessionByHash(ctx context.Context, idHash string) (*Session, error) {
	var x Session
	err := s.DB.QueryRowContext(ctx, `SELECT s.id_hash, s.user_id, u.username, u.role, s.csrf_token, s.created_at, s.last_seen_at, s.expires_at
		FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.id_hash = ?`, idHash).
		Scan(&x.IDHash, &x.UserID, &x.Username, &x.Role, &x.CSRF, &x.CreatedAt, &x.LastSeenAt, &x.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &x, nil
}

func (s *Store) TouchSession(ctx context.Context, idHash string, at int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ? WHERE id_hash = ?`, at, idHash)
	return err
}

func (s *Store) DeleteSession(ctx context.Context, idHash string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE id_hash = ?`, idHash)
	return err
}

// DeleteUserSessions signs a user out everywhere except the session exceptHash.
func (s *Store) DeleteUserSessions(ctx context.Context, userID int64, exceptHash string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND id_hash <> ?`, userID, exceptHash)
	return err
}

func (s *Store) PurgeExpiredSessions(ctx context.Context) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, now())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
