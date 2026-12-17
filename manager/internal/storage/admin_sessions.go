package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Fixed-width UTC timestamps preserve chronological ordering
// when SQLite compares their TEXT representations.
const adminSessionTimeFormat = "2006-01-02T15:04:05.000000000Z"

// AdminSession contains stored session metadata.
// Raw session and CSRF tokens must never be stored here.
type AdminSession struct {
	TokenHash     []byte    `json:"-"`
	AdminUserID   string    `json:"-"`
	CSRFTokenHash []byte    `json:"-"`
	CreatedAt     time.Time `json:"created_at"`
	ExpiresAt     time.Time `json:"expires_at"`
}

type AdminSessionStore struct {
	db *sql.DB
}

func NewAdminSessionStore(db *sql.DB) *AdminSessionStore {
	return &AdminSessionStore{db: db}
}

func validAdminSessionUserID(id string) bool {
	return id != "" &&
		len(id) <= 128 &&
		strings.TrimSpace(id) == id
}

func formatAdminSessionTime(value time.Time) string {
	return value.UTC().Format(adminSessionTimeFormat)
}

func (s *AdminSessionStore) Create(
	ctx context.Context,
	session AdminSession,
) error {
	if len(session.TokenHash) != 32 {
		return errors.New("session token hash must be 32 bytes")
	}

	if len(session.CSRFTokenHash) != 32 {
		return errors.New("CSRF token hash must be 32 bytes")
	}

	if !validAdminSessionUserID(session.AdminUserID) {
		return errors.New("invalid session administrator ID")
	}

	if session.CreatedAt.IsZero() ||
		session.ExpiresAt.IsZero() ||
		!session.ExpiresAt.After(session.CreatedAt) {
		return errors.New("invalid session timestamps")
	}

	_, err := s.db.ExecContext(ctx, `
        INSERT INTO admin_sessions (
            token_hash,
            admin_user_id,
            csrf_token_hash,
            created_at,
            expires_at
        ) VALUES (?, ?, ?, ?, ?)
    `,
		session.TokenHash,
		session.AdminUserID,
		session.CSRFTokenHash,
		formatAdminSessionTime(session.CreatedAt),
		formatAdminSessionTime(session.ExpiresAt),
	)

	if err != nil {
		return fmt.Errorf("create administrator session: %w", err)
	}

	return nil
}

// FindValid returns ErrNotFound for absent, expired,
// future-dated or revoked sessions.
func (s *AdminSessionStore) FindValid(
	ctx context.Context,
	tokenHash []byte,
	now time.Time,
) (AdminSession, error) {
	if len(tokenHash) != 32 {
		return AdminSession{}, errors.New(
			"session token hash must be 32 bytes",
		)
	}

	if now.IsZero() {
		return AdminSession{}, errors.New(
			"session validation time is required",
		)
	}

	var session AdminSession
	var createdAt, expiresAt string
	var revokedAt sql.NullString

	err := s.db.QueryRowContext(ctx, `
        SELECT
            admin_user_id,
            csrf_token_hash,
            created_at,
            expires_at,
            revoked_at
        FROM admin_sessions
        WHERE token_hash = ?
    `, tokenHash).Scan(
		&session.AdminUserID,
		&session.CSRFTokenHash,
		&createdAt,
		&expiresAt,
		&revokedAt,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return AdminSession{}, ErrNotFound
	}

	if err != nil {
		return AdminSession{}, fmt.Errorf(
			"find administrator session: %w",
			err,
		)
	}

	if revokedAt.Valid {
		return AdminSession{}, ErrNotFound
	}

	session.CreatedAt, err = time.Parse(
		adminSessionTimeFormat,
		createdAt,
	)
	if err != nil {
		return AdminSession{}, fmt.Errorf(
			"parse session creation time: %w",
			err,
		)
	}

	session.ExpiresAt, err = time.Parse(
		adminSessionTimeFormat,
		expiresAt,
	)
	if err != nil {
		return AdminSession{}, fmt.Errorf(
			"parse session expiration time: %w",
			err,
		)
	}

	if now.Before(session.CreatedAt) ||
		!now.Before(session.ExpiresAt) {
		return AdminSession{}, ErrNotFound
	}

	if len(session.CSRFTokenHash) != 32 {
		return AdminSession{}, errors.New(
			"stored CSRF token hash has invalid length",
		)
	}

	session.TokenHash = append([]byte(nil), tokenHash...)

	return session, nil
}

// Revoke is idempotent: revoking an absent or already
// revoked session does not disclose its existence.
func (s *AdminSessionStore) Revoke(
	ctx context.Context,
	tokenHash []byte,
	revokedAt time.Time,
) error {
	if len(tokenHash) != 32 {
		return errors.New("session token hash must be 32 bytes")
	}

	if revokedAt.IsZero() {
		return errors.New("session revocation time is required")
	}

	_, err := s.db.ExecContext(ctx, `
        UPDATE admin_sessions
        SET revoked_at = ?
        WHERE token_hash = ?
          AND revoked_at IS NULL
    `,
		formatAdminSessionTime(revokedAt),
		tokenHash,
	)

	if err != nil {
		return fmt.Errorf("revoke administrator session: %w", err)
	}

	return nil
}

// RevokeAllForUser supports future password resets,
// account recovery and administrator logout everywhere.
func (s *AdminSessionStore) RevokeAllForUser(
	ctx context.Context,
	adminUserID string,
	revokedAt time.Time,
) (int64, error) {
	if !validAdminSessionUserID(adminUserID) {
		return 0, errors.New("invalid administrator ID")
	}

	if revokedAt.IsZero() {
		return 0, errors.New("session revocation time is required")
	}

	result, err := s.db.ExecContext(ctx, `
        UPDATE admin_sessions
        SET revoked_at = ?
        WHERE admin_user_id = ?
          AND revoked_at IS NULL
    `,
		formatAdminSessionTime(revokedAt),
		adminUserID,
	)

	if err != nil {
		return 0, fmt.Errorf(
			"revoke administrator sessions: %w",
			err,
		)
	}

	count, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf(
			"count revoked administrator sessions: %w",
			err,
		)
	}

	return count, nil
}
