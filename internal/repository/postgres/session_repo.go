package postgres

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

type SessionRepository struct {
	db *sql.DB
}

func NewSessionRepository(db *sql.DB) *SessionRepository {
	return &SessionRepository{
		db: db,
	}
}

func (sr *SessionRepository) CreateSession(ctx context.Context, userId string, sessionToken string, expiresAt time.Time, ipAddress string, userAgent string) (*types.Session, error) {
	query := `
		INSERT INTO sessions (user_id, session_token, expires_at, ip_address, user_agent, updated_at)
		VALUES ($1, $2, $3, NULLIF($4, ''), NULLIF($5, ''), now())
		RETURNING id, user_id, session_token, ip_address, user_agent, created_at, updated_at, expires_at
	`

	var session types.Session
	err := sr.db.QueryRowContext(ctx, query, userId, sessionToken, expiresAt, ipAddress, userAgent).Scan(&session.Id, &session.UserId, &session.SessionToken, &session.IpAddress, &session.UserAgent, &session.CreatedAt, &session.UpdatedAt, &session.ExpiresAt)

	if err != nil {
		return nil, err
	}
	return &session, nil
}

func (sr *SessionRepository) RotateSession(ctx context.Context, oldTokenHash, newToken string, newExpiresAt time.Time) (*types.Session, error) {
	query := `
		UPDATE sessions
		SET session_token = $1,
			expires_at = $2,
			updated_at = NOW()
		WHERE session_token = $3 AND expires_at > NOW()
		RETURNING id, user_id, session_token, ip_address, user_agent, created_at, updated_at, expires_at
	`

	var session types.Session
	err := sr.db.QueryRowContext(ctx, query, newToken, newExpiresAt, oldTokenHash).Scan(&session.Id, &session.UserId, &session.SessionToken, &session.IpAddress, &session.UserAgent, &session.CreatedAt, &session.UpdatedAt, &session.ExpiresAt)

	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, types.ErrInvalidRefreshToken
		}
		return nil, err
	}
	return &session, nil
}

func (sr *SessionRepository) DeleteSessionByToken(ctx context.Context, tokenHash string) error {
	query := `DELETE FROM sessions WHERE session_token = $1`
	_, err := sr.db.ExecContext(ctx, query, tokenHash)
	return err
}

func (sr *SessionRepository) DeleteSessionsByUserID(ctx context.Context, userId string) error {
	query := `DELETE FROM sessions WHERE user_id = $1`
	_, err := sr.db.ExecContext(ctx, query, userId)
	return err
}
