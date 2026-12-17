package storage

import (
	"context"
	"database/sql"
	"errors"
)

var ErrNotFound = errors.New("storage: not found")

// Auth-only schema. This does not import any schema/migration from the V4.4 repository.
func InitAuthSchema(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return errors.New("nil database")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	statements := []string{
		`CREATE TABLE IF NOT EXISTS admin_users (
            id TEXT PRIMARY KEY,
            username TEXT NOT NULL COLLATE NOCASE UNIQUE CHECK(length(username) BETWEEN 3 AND 64),
            password_hash TEXT NOT NULL CHECK(length(password_hash) BETWEEN 20 AND 1024),
            created_at TEXT NOT NULL,
            updated_at TEXT NOT NULL
        ) STRICT`,
		`CREATE TABLE IF NOT EXISTS admin_sessions (
            token_hash BLOB PRIMARY KEY NOT NULL CHECK(length(token_hash) = 32),
            admin_user_id TEXT NOT NULL,
            csrf_token_hash BLOB NOT NULL CHECK(length(csrf_token_hash) = 32),
            created_at TEXT NOT NULL,
            expires_at TEXT NOT NULL,
            revoked_at TEXT,
            FOREIGN KEY(admin_user_id) REFERENCES admin_users(id) ON DELETE CASCADE
        ) STRICT`,
		`CREATE INDEX IF NOT EXISTS idx_admin_sessions_user_expires ON admin_sessions(admin_user_id, expires_at)`,
	}
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}
