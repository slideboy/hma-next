package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var resetUsernamePattern = regexp.MustCompile(`^[a-zA-Z0-9_.-]{3,64}$`)

// ResetAdministratorPassword atomically replaces one password hash and
// revokes every existing session for that administrator.
// This operation does not create administrators or initialize schemas.
func ResetAdministratorPassword(ctx context.Context, db *sql.DB, username, hash string, now time.Time) error {
	if db == nil || !resetUsernamePattern.MatchString(username) || now.IsZero() {
		return errors.New("reset administrator: invalid arguments")
	}
	if !strings.HasPrefix(hash, "$argon2id$") || len(hash) < 20 || len(hash) > 1024 {
		return errors.New("reset administrator: invalid password hash")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("reset administrator: begin transaction: %w", err)
	}
	defer tx.Rollback()

	var id string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM admin_users WHERE username = ?`, username).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("reset administrator: find account: %w", err)
	}
	if id == "" {
		return errors.New("reset administrator: invalid stored account")
	}
	stamp := now.UTC().Format(time.RFC3339Nano)
	result, err := tx.ExecContext(ctx, `UPDATE admin_users SET password_hash = ?, updated_at = ? WHERE id = ?`, hash, stamp, id)
	if err != nil {
		return fmt.Errorf("reset administrator: update password: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("reset administrator: verify update: %w", err)
	}
	if affected != 1 {
		return errors.New("reset administrator: account update was not unique")
	}

	// Revoke, rather than delete, existing sessions in the same transaction.
	_, err = tx.ExecContext(ctx, `UPDATE admin_sessions SET revoked_at = ? WHERE admin_user_id = ? AND revoked_at IS NULL`, now.UTC().Format(adminSessionTimeFormat), id)
	if err != nil {
		return fmt.Errorf("reset administrator: revoke sessions: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("reset administrator: commit: %w", err)
	}
	return nil
}
