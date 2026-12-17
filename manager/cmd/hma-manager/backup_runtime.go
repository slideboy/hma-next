package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"

	"hma-next/internal/manager"
)

// Both backup modes reuse the same native backup engine.
// Manual backups additionally require a restorable TLS identity.
func newRuntimeBackupCoordinator(
	ctx context.Context,
	dbPath, certPath, keyPath, backupDir string,
) *backupCoordinator {
	tlsDir := filepath.Dir(certPath)

	c := newBackupCoordinator(
		ctx,
		backupDir,
		func(ctx context.Context, path string) error {
			return runFullBackup(
				ctx, dbPath, tlsDir, path,
			)
		},
	)

	c.manualCreate = func(
		ctx context.Context,
		path string,
	) error {
		if err := ctx.Err(); err != nil {
			return err
		}

		if err := verifyMigrationTLS(
			certPath, keyPath,
		); err != nil {
			return fmt.Errorf(
				"manual backup TLS: %w", err,
			)
		}

		return c.create(ctx, path)
	}

	return c
}

// Keep the HTTP package independent from the native engine.
func routesWithRuntimeBackup(
	auth *manager.AdminAuthService,
	logger *log.Logger,
	base http.Handler,
	c *backupCoordinator,
) http.Handler {
	manual := manager.RoutesWithManualBackup(
		auth,
		logger,
		base,
		func() manager.ManualBackupState {
			return manager.ManualBackupState(
				c.state(),
			)
		},
		func() (manager.ManualBackupState, error) {
			state, err := c.startManual()

			switch {
			case errors.Is(err, errBackupBusy):
				err = manager.ErrManualBackupBusy

			case errors.Is(err, errBackupUnavailable):
				err = manager.ErrManualBackupUnavailable
			}

			return manager.ManualBackupState(
				state,
			), err
		},
	)

	history := manager.RoutesWithBackupHistory(
		auth,
		logger,
		manual,
		func() manager.BackupResultsResponse {
			results, healthy := c.resultsState()

			return manager.BackupResultsResponse{
				Automatic: manager.BackupResult(
					results.Automatic,
				),
				Manual: manager.BackupResult(
					results.Manual,
				),
				MetadataOK: healthy,
			}
		},
		func() ([]manager.BackupArchiveEntry, error) {
			archives, err := listUserBackupArchives(c.dir)

			if err != nil {
				return nil, err
			}

			entries := make(
				[]manager.BackupArchiveEntry,
				0, len(archives),
			)

			for _, archive := range archives {
				entries = append(
					entries,
					manager.BackupArchiveEntry{
						Name:       archive.Name,
						Type:       string(archive.Type),
						ModifiedAt: archive.ModifiedAt,
						Size:       archive.Size,
					},
				)
			}

			return entries, nil
		},
	)

	return manager.RoutesWithBackupDownload(
		auth,
		logger,
		history,
		func(name string) (*os.File, int64, error) {
			file, size, err := openUserBackupArchive(
				c.dir, name,
			)

			if errors.Is(err, errBackupArchiveNotFound) {
				return nil, 0, manager.ErrBackupArchiveNotFound
			}

			return file, size, err
		},
	)
}
