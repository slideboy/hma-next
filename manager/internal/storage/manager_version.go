package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// ManagerVersionState records the last successfully initialized Manager
// version and, when applicable, an interrupted migration.
type ManagerVersionState struct {
	InitializedVersion string
	PendingVersion     string
	MigrationBackup    string
}

func validateManagerVersionState(state ManagerVersionState) error {
	if strings.TrimSpace(state.InitializedVersion) != state.InitializedVersion ||
		strings.TrimSpace(state.PendingVersion) != state.PendingVersion {
		return errors.New("invalid Manager version whitespace")
	}

	if (state.PendingVersion == "") != (state.MigrationBackup == "") {
		return errors.New("incomplete Manager migration state")
	}

	if state.PendingVersion != "" {
		if state.PendingVersion == state.InitializedVersion {
			return errors.New("pending Manager version is already initialized")
		}

		name := state.MigrationBackup

		if filepath.Base(name) != name ||
			strings.ContainsAny(name, "/\\") ||
			!strings.HasPrefix(name, "hma-before-migration-") ||
			!strings.HasSuffix(name, ".tar.gz") {
			return errors.New("invalid Manager migration backup name")
		}
	}

	return nil
}

// ReadManagerVersionState inspects an existing SQLite database without
// creating it or initializing its schema.
//
// The boolean indicates whether the database exists.
// An existing legacy database without version metadata returns an empty state.
func ReadManagerVersionState(
	ctx context.Context,
	path string,
) (bool, ManagerVersionState, error) {
	var state ManagerVersionState

	if ctx == nil || strings.TrimSpace(path) == "" {
		return false, state, errors.New("Manager version: database path and context are required")
	}

	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, state, nil
	}
	if err != nil {
		return false, state, fmt.Errorf("Manager version: inspect database: %w", err)
	}

	if !info.Mode().IsRegular() {
		return true, state, errors.New("Manager version: database must be a regular file")
	}

	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return true, state, fmt.Errorf("Manager version: resolve database path: %w", err)
	}

	uri := url.URL{
		Scheme:   "file",
		Path:     filepath.ToSlash(absolutePath),
		RawQuery: "mode=ro",
	}

	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return true, state, fmt.Errorf("Manager version: open database read-only: %w", err)
	}
	defer db.Close()

	db.SetMaxOpenConns(1)

	var objectType string
	err = db.QueryRowContext(ctx, `
		SELECT type
		FROM sqlite_schema
		WHERE name = 'manager_version_state'
	`).Scan(&objectType)

	if errors.Is(err, sql.ErrNoRows) {
		return true, state, nil
	}
	if err != nil {
		return true, state, fmt.Errorf("Manager version: inspect version metadata: %w", err)
	}
	if objectType != "table" {
		return true, state, errors.New("Manager version: invalid metadata object")
	}

	err = db.QueryRowContext(ctx, `
		SELECT initialized_version, pending_version, migration_backup
		FROM manager_version_state
		WHERE id = 1
	`).Scan(
		&state.InitializedVersion,
		&state.PendingVersion,
		&state.MigrationBackup,
	)

	if err != nil {
		return true, ManagerVersionState{}, fmt.Errorf("Manager version: read metadata: %w", err)
	}

	if err := validateManagerVersionState(state); err != nil {
		return true, ManagerVersionState{}, err
	}

	if state.InitializedVersion == "" && state.PendingVersion == "" {
		return true, ManagerVersionState{}, errors.New("Manager version: empty persisted state")
	}

	return true, state, nil
}

// SaveManagerVersionState atomically creates and updates the single
// version metadata row. The caller must complete any required backup
// before recording a pending migration.
func SaveManagerVersionState(
	ctx context.Context,
	db *sql.DB,
	state ManagerVersionState,
) error {
	if ctx == nil || db == nil {
		return errors.New("Manager version: database and context are required")
	}

	if err := validateManagerVersionState(state); err != nil {
		return err
	}

	if state.InitializedVersion == "" && state.PendingVersion == "" {
		return errors.New("Manager version: refusing to persist an empty state")
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("Manager version: begin transaction: %w", err)
	}
	defer tx.Rollback()

	_, err = tx.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS manager_version_state (
			id INTEGER PRIMARY KEY CHECK(id = 1),
			initialized_version TEXT NOT NULL,
			pending_version TEXT NOT NULL,
			migration_backup TEXT NOT NULL,
			CHECK(
				(pending_version = '' AND migration_backup = '')
				OR
				(pending_version <> '' AND migration_backup <> '')
			),
			CHECK(
				pending_version = ''
				OR pending_version <> initialized_version
			),
			CHECK(
				initialized_version <> ''
				OR pending_version <> ''
			)
		) STRICT
	`)
	if err != nil {
		return fmt.Errorf("Manager version: initialize metadata: %w", err)
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO manager_version_state (
			id,
			initialized_version,
			pending_version,
			migration_backup
		)
		VALUES (1, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			initialized_version = excluded.initialized_version,
			pending_version = excluded.pending_version,
			migration_backup = excluded.migration_backup
	`,
		state.InitializedVersion,
		state.PendingVersion,
		state.MigrationBackup,
	)
	if err != nil {
		return fmt.Errorf("Manager version: save metadata: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("Manager version: commit metadata: %w", err)
	}

	return nil
}
