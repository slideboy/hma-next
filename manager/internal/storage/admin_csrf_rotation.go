package storage

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// RotateCSRF atomically replaces the stored CSRF token
// hash for an existing, unexpired, non-revoked session.
//
// The caller must provide SHA-256 hashes of independently
// generated cryptographically random tokens.
//
// No plaintext token is stored in SQLite.
//
// ErrNotFound is returned for missing, expired, revoked,
// future-dated sessions and unchanged CSRF hashes.
func (s *AdminSessionStore) RotateCSRF(
	ctx context.Context,
	tokenHash []byte,
	newCSRFHash []byte,
	now time.Time,
) error {
	if s == nil || s.db == nil {
		return errors.New(
			"administrator session store is required",
		)
	}

	if len(tokenHash) != 32 {
		return errors.New(
			"session token hash must be 32 bytes",
		)
	}

	if len(newCSRFHash) != 32 {
		return errors.New(
			"CSRF token hash must be 32 bytes",
		)
	}

	if now.IsZero() {
		return errors.New(
			"CSRF rotation time is required",
		)
	}

	timestamp := formatAdminSessionTime(now)

	result, err := s.db.ExecContext(ctx, `
        UPDATE admin_sessions
        SET csrf_token_hash = ?
        WHERE token_hash = ?
          AND revoked_at IS NULL
          AND created_at <= ?
          AND expires_at > ?
          AND csrf_token_hash <> ?
    `,
		newCSRFHash,
		tokenHash,
		timestamp,
		timestamp,
		newCSRFHash,
	)

	if err != nil {
		return fmt.Errorf(
			"rotate administrator CSRF token: %w",
			err,
		)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf(
			"count administrator CSRF rotations: %w",
			err,
		)
	}

	if affected == 0 {
		return ErrNotFound
	}

	if affected != 1 {
		return errors.New(
			"unexpected administrator CSRF rotation count",
		)
	}

	return nil
}
