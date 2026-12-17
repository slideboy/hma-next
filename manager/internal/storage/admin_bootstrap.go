package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrAdminBootstrapAlreadyInitialized means that
// at least one administrator already exists.
var ErrAdminBootstrapAlreadyInitialized = errors.New(
	"storage: initial administrator already exists",
)

// CreateInitialAdministrator inserts an administrator
// only if the entire admin_users table is empty.
//
// It uses a single conditional SQL INSERT so that two
// concurrent bootstrap attempts cannot both succeed.
//
// This method never resets or replaces an existing user.
func (s *AdminUserStore) CreateInitialAdministrator(
	ctx context.Context,
	user AdminUser,
) error {
	if s == nil || s.db == nil {
		return errors.New(
			"initial administrator storage is unavailable",
		)
	}

	if user.ID == "" ||
		strings.TrimSpace(user.ID) != user.ID ||
		len(user.ID) > 128 {
		return errors.New(
			"invalid administrator ID",
		)
	}

	if !adminUsernamePattern.MatchString(user.Username) {
		return errors.New(
			"invalid administrator username",
		)
	}

	if !strings.HasPrefix(
		user.PasswordHash,
		"$argon2id$",
	) ||
		len(user.PasswordHash) < 20 ||
		len(user.PasswordHash) > 1024 {
		return errors.New(
			"invalid administrator password hash format",
		)
	}

	if user.CreatedAt.IsZero() ||
		user.UpdatedAt.IsZero() {
		return errors.New(
			"administrator timestamps are required",
		)
	}

	// The emptiness check and insertion are one
	// SQLite statement, not two application requests.
	result, err := s.db.ExecContext(
		ctx,
		`
        INSERT INTO admin_users (
            id,
            username,
            password_hash,
            created_at,
            updated_at
        )
        SELECT ?, ?, ?, ?, ?
        WHERE NOT EXISTS (
            SELECT 1 FROM admin_users
        )
        `,
		user.ID,
		user.Username,
		user.PasswordHash,
		user.CreatedAt.UTC().Format(time.RFC3339Nano),
		user.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)

	if err != nil {
		return fmt.Errorf(
			"create initial administrator: %w",
			err,
		)
	}

	affected, err := result.RowsAffected()

	if err != nil {
		return fmt.Errorf(
			"read initial administrator creation result: %w",
			err,
		)
	}

	if affected == 0 {
		return ErrAdminBootstrapAlreadyInitialized
	}

	if affected != 1 {
		return errors.New(
			"unexpected initial administrator insertion count",
		)
	}

	return nil
}
