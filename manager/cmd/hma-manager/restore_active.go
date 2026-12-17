package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const restorePendingDir = ".hma-restore-pending"

// beginActiveRestore requires exclusive access to the data
// and TLS files. The Manager database must be closed.
func beginActiveRestore(
	ctx context.Context,
	archive, dbPath, tlsDir, backupDir string,
	validate ...func(string) error,
) error {
	pending := filepath.Join(backupDir, restorePendingDir)

	if _, err := os.Lstat(pending); err == nil {
		return errors.New("restore recovery already pending")
	} else if !os.IsNotExist(err) {
		return err
	}

	work, err := os.MkdirTemp(backupDir, ".hma-restore-work-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	// Validate the selected archive before changing live files.
	if err := stageActiveRestore(ctx, archive, work); err != nil {
		return err
	}

	for _, check := range validate {
		if err := check(work); err != nil {
			return err
		}
	}

	// Reuse the native backup engine for one recovery archive.
	if err := runFullBackup(
		ctx, dbPath, tlsDir,
		filepath.Join(work, "previous.tar.gz"),
	); err != nil {
		return err
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	// Publish the recovery point before replacing any file.
	if err := os.Rename(work, pending); err != nil {
		return err
	}

	if err := syncMigrationBackupDirectory(backupDir); err != nil {
		return err
	}

	if err := installActiveRestore(pending, dbPath, tlsDir); err != nil {
		return errors.Join(
			err,
			recoverActiveRestore(
				context.Background(), dbPath, tlsDir, backupDir,
			),
		)
	}

	return nil
}

func stageActiveRestore(
	ctx context.Context, archive, work string,
) error {
	data := filepath.Join(work, "data")
	tls := filepath.Join(work, "tls")

	for _, dir := range []string{data, tls} {
		if err := os.Mkdir(dir, 0700); err != nil {
			return err
		}
	}

	return runFullRestore(ctx, archive, data, tls)
}

// installActiveRestore must never run with SQLite open.
func installActiveRestore(work, dbPath, tlsDir string) error {
	// Old SQLite journals must not be applied to restored data.
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		path := dbPath + suffix
		info, err := os.Lstat(path)

		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsafe SQLite journal: %s", path)
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}

	files := [][2]string{
		{filepath.Join(work, "data", "hma.db"), dbPath},
		{
			filepath.Join(work, "tls", localTLSPublicName),
			filepath.Join(tlsDir, localTLSPublicName),
		},
		{
			filepath.Join(work, "tls", localTLSBundleName),
			filepath.Join(tlsDir, localTLSBundleName),
		},
	}

	for _, file := range files {
		if err := replaceRestoreFile(file[0], file[1]); err != nil {
			return err
		}
	}

	return nil
}

func replaceRestoreFile(source, target string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()

	dir := filepath.Dir(target)

	// Stage on the destination filesystem for atomic replacement.
	tmp, err := os.CreateTemp(dir, ".hma-restore-file-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	if _, err := io.Copy(tmp, input); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), target); err != nil {
		return err
	}

	return syncMigrationBackupDirectory(dir)
}

// recoverActiveRestore restores the previous state if an
// unfinished restoration is detected. SQLite must be closed.
func recoverActiveRestore(
	ctx context.Context, dbPath, tlsDir, backupDir string,
) error {
	pending := filepath.Join(backupDir, restorePendingDir)

	if _, err := os.Lstat(pending); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}

	work, err := os.MkdirTemp(backupDir, ".hma-recover-work-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	if err := stageActiveRestore(
		ctx, filepath.Join(pending, "previous.tar.gz"), work,
	); err != nil {
		return err
	}

	if err := installActiveRestore(work, dbPath, tlsDir); err != nil {
		return err
	}

	return finalizeActiveRestore(backupDir, "failed")
}

// Call only after successful restoration or successful recovery.
func finishActiveRestore(backupDir string) error {
	return finalizeActiveRestore(backupDir, "success")
}

// Renaming the recovery directory records the final decision.
// Keep it until the result has been persisted.
func finalizeActiveRestore(backupDir, status string) error {
	existing, err := finalizedRestoreStatus(backupDir)
	if err != nil {
		return err
	}
	if existing != "" {
		return errors.New("restore finalization already pending")
	}

	finished, err := restoreFinalizedPath(backupDir, status)
	if err != nil {
		return err
	}

	pending := filepath.Join(backupDir, restorePendingDir)

	if err := os.Rename(pending, finished); err != nil {
		return err
	}

	return completeFinalizedRestore(backupDir, status)
}
