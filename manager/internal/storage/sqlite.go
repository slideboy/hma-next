package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	sqlite "modernc.org/sqlite"
)

// OpenSQLite opens the Manager database and enables its required constraints.
func OpenSQLite(path string) (*sql.DB, error) {
	if path == "" {
		return nil, errors.New("sqlite database path is required")
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite database: %w", err)
	}
	db.SetMaxOpenConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, pragma := range []string{
		"PRAGMA foreign_keys = ON",
		"PRAGMA busy_timeout = 5000",
		"PRAGMA journal_mode = WAL",
	} {
		if _, err := db.ExecContext(ctx, pragma); err != nil {
			_ = db.Close()
			return nil, sqliteOpenError("configure sqlite database", path, err)
		}
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, sqliteOpenError("ping sqlite database", path, err)
	}
	return db, nil
}

// sqliteOpenError adds an actionable hint only for SQLITE_CANTOPEN (14).
// Keep the original error wrapped for callers that inspect its SQLite code.
func sqliteOpenError(operation, path string, err error) error {
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) && sqliteErr.Code()&0xff == 14 {
		return fmt.Errorf("%s: cannot open SQLite database %q (check its path and directory permissions): %w", operation, path, err)
	}
	return fmt.Errorf("%s: %w", operation, err)
}
