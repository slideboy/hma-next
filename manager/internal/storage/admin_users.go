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

var ErrAdminUsernameTaken = errors.New(
	"storage: administrator username already exists",
)

var adminUsernamePattern = regexp.MustCompile(
	`^[a-zA-Z0-9_.-]{3,64}$`,
)

// AdminUser is an administrator database record.
// PasswordHash must never be serialized to an API response.
type AdminUser struct {
	ID           string    `json:"id"`
	Username     string    `json:"username"`
	PasswordHash string    `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type AdminUserStore struct {
	db *sql.DB
}

func NewAdminUserStore(db *sql.DB) *AdminUserStore {
	return &AdminUserStore{db: db}
}

func (s *AdminUserStore) Create(
	ctx context.Context,
	user AdminUser,
) error {
	if user.ID == "" ||
		strings.TrimSpace(user.ID) != user.ID ||
		len(user.ID) > 128 {
		return errors.New("invalid administrator ID")
	}

	if !adminUsernamePattern.MatchString(user.Username) {
		return errors.New("invalid administrator username")
	}

	// The authentication service will be responsible for
	// producing and verifying a real Argon2id PHC string.
	if !strings.HasPrefix(user.PasswordHash, "$argon2id$") ||
		len(user.PasswordHash) < 20 ||
		len(user.PasswordHash) > 1024 {
		return errors.New("invalid administrator password hash format")
	}

	if user.CreatedAt.IsZero() || user.UpdatedAt.IsZero() {
		return errors.New("administrator timestamps are required")
	}

	result, err := s.db.ExecContext(ctx, `
        INSERT INTO admin_users (
            id,
            username,
            password_hash,
            created_at,
            updated_at
        ) VALUES (?, ?, ?, ?, ?)
        ON CONFLICT(username) DO NOTHING
    `,
		user.ID,
		user.Username,
		user.PasswordHash,
		user.CreatedAt.UTC().Format(time.RFC3339Nano),
		user.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("create administrator: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read administrator insertion result: %w", err)
	}

	if affected == 0 {
		return ErrAdminUsernameTaken
	}

	if affected != 1 {
		return errors.New("unexpected administrator insertion count")
	}

	return nil
}

func (s *AdminUserStore) FindByUsername(
	ctx context.Context,
	username string,
) (AdminUser, error) {
	var user AdminUser

	if !adminUsernamePattern.MatchString(username) {
		return user, ErrNotFound
	}

	var createdAt string
	var updatedAt string

	err := s.db.QueryRowContext(ctx, `
        SELECT
            id,
            username,
            password_hash,
            created_at,
            updated_at
        FROM admin_users
        WHERE username = ?
    `, username).Scan(
		&user.ID,
		&user.Username,
		&user.PasswordHash,
		&createdAt,
		&updatedAt,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return AdminUser{}, ErrNotFound
	}

	if err != nil {
		return AdminUser{}, fmt.Errorf(
			"find administrator by username: %w",
			err,
		)
	}

	user.CreatedAt, err = time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		return AdminUser{}, fmt.Errorf(
			"parse administrator creation time: %w",
			err,
		)
	}

	user.UpdatedAt, err = time.Parse(time.RFC3339Nano, updatedAt)
	if err != nil {
		return AdminUser{}, fmt.Errorf(
			"parse administrator update time: %w",
			err,
		)
	}

	return user, nil
}
