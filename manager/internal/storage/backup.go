package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// BackupSQLite creates an integrity-checked SQLite snapshot without replacing
// an existing backup. It does not back up the TLS identity; that is separate.
func BackupSQLite(ctx context.Context, sourcePath, outputPath string) error {
	if ctx == nil || strings.TrimSpace(sourcePath) == "" || strings.TrimSpace(outputPath) == "" {
		return errors.New("backup SQLite: source and output paths are required")
	}
	info, err := os.Lstat(sourcePath)
	if err != nil {
		return fmt.Errorf("backup SQLite: inspect source: %w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("backup SQLite: source must be an existing regular file")
	}
	if _, err := os.Lstat(outputPath); err == nil {
		return errors.New("backup SQLite: output already exists; refusing to overwrite")
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("backup SQLite: inspect output: %w", err)
	}
	srcAbs, err := filepath.Abs(sourcePath)
	if err != nil {
		return fmt.Errorf("backup SQLite: resolve source: %w", err)
	}
	dstAbs, err := filepath.Abs(outputPath)
	if err != nil {
		return fmt.Errorf("backup SQLite: resolve destination: %w", err)
	}
	if srcAbs == dstAbs {
		return errors.New("backup SQLite: source and output must differ")
	}
	// The destination directory is deliberate and must exist; never create
	// backup directories implicitly inside an active Docker data volume.
	outputDir := filepath.Dir(outputPath)
	temp, err := os.CreateTemp(outputDir, ".hma-backup-*.db")
	if err != nil {
		return fmt.Errorf("backup SQLite: create private temporary file: %w", err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Close(); err != nil {
		return fmt.Errorf("backup SQLite: close temporary file: %w", err)
	}

	db, err := OpenSQLite(sourcePath)
	if err != nil {
		return fmt.Errorf("backup SQLite: open source: %w", err)
	}
	// VACUUM INTO produces a transactionally consistent snapshot, including
	// committed WAL transactions, without needing the sqlite3 CLI.
	_, copyErr := db.ExecContext(ctx, "VACUUM main INTO ?", tempPath)
	closeErr := db.Close()
	if copyErr != nil {
		return fmt.Errorf("backup SQLite: copy database: %w", copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("backup SQLite: close source: %w", closeErr)
	}

	// Verify the output before publishing it under its final filename.
	checkDB, err := sql.Open("sqlite", tempPath)
	if err != nil {
		return fmt.Errorf("backup SQLite: open snapshot for verification: %w", err)
	}
	var result string
	checkErr := checkDB.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result)
	closeErr = checkDB.Close()
	if checkErr != nil {
		return fmt.Errorf("backup SQLite: verify snapshot: %w", checkErr)
	}
	if closeErr != nil {
		return fmt.Errorf("backup SQLite: close snapshot: %w", closeErr)
	}
	if result != "ok" {
		return fmt.Errorf("backup SQLite: integrity check failed: %s", result)
	}
	if err := os.Chmod(tempPath, 0600); err != nil {
		return fmt.Errorf("backup SQLite: restrict snapshot permissions: %w", err)
	}
	file, err := os.Open(tempPath)
	if err != nil {
		return fmt.Errorf("backup SQLite: reopen snapshot: %w", err)
	}
	syncErr := file.Sync()
	closeErr = file.Close()
	if syncErr != nil {
		return fmt.Errorf("backup SQLite: sync snapshot: %w", syncErr)
	}
	if closeErr != nil {
		return fmt.Errorf("backup SQLite: close snapshot file: %w", closeErr)
	}
	// A hard link publishes atomically without overwriting an existing file.
	// Both names are in the same directory/file system.
	if err := os.Link(tempPath, outputPath); err != nil {
		return fmt.Errorf("backup SQLite: publish snapshot (destination must not exist): %w", err)
	}
	return nil
}
