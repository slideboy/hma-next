package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hma-next/internal/manager"
)

// A due automatic backup can fail before archive creation.
var errAutomaticBackupPreflight = errors.New(
	"automatic backup preflight failed",
)

func validateDailyBackupArchive(info os.FileInfo) error {
	if !info.Mode().IsRegular() ||
		info.Mode().Perm() != 0600 ||
		info.Size() <= 0 {
		return fmt.Errorf(
			"%w: existing daily archive is not usable",
			errAutomaticBackupPreflight,
		)
	}

	return nil
}

// runDailyBackupWithSettings applique les préférences choisies.
// Une seule archive automatique est autorisée par jour.
func runDailyBackupWithSettings(
	ctx context.Context,
	dir string,
	now time.Time,
	hour, minute int,
	create func(context.Context, string) error,
) error {
	if hour < 0 || hour > 23 ||
		minute < 0 || minute > 59 {
		return errors.New("invalid automatic backup settings")
	}

	loc, err := manager.BackupLocation()
	if err != nil {
		return err
	}

	day := now.In(loc).Format("20060102")
	prefix := "hma-auto-" + day + "-"

	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf(
			"%w: inspect automatic backups: %w",
			errAutomaticBackupPreflight, err,
		)
	}

	// Reconnaître également les archives produites avant
	// un changement d'horaire.
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) &&
			automaticBackupName.MatchString(entry.Name()) {
			info, err := entry.Info()

			if errors.Is(err, os.ErrNotExist) {
				continue
			}

			if err != nil {
				return fmt.Errorf(
					"%w: inspect daily archive: %w",
					errAutomaticBackupPreflight, err,
				)
			}

			return validateDailyBackupArchive(info)
		}
	}

	// A TZ change can give an existing backup a different local date from
	// its name. Preserve the one-backup-per-day policy using the actual
	// file modification time as a conservative additional guard.
	for _, entry := range entries {
		if !automaticBackupName.MatchString(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("%w: inspect automatic backup: %w", errAutomaticBackupPreflight, err)
		}
		if !info.ModTime().After(now) && info.ModTime().In(loc).Format("20060102") == day && validateDailyBackupArchive(info) == nil {
			return nil
		}
	}

	name := fmt.Sprintf(
		"%s%02d%02d00.tar.gz", prefix, hour, minute,
	)
	path := filepath.Join(dir, name)

	// Ne jamais remplacer une archive existante.
	if info, err := os.Lstat(path); err == nil {
		return validateDailyBackupArchive(info)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf(
			"%w: inspect automatic backup: %w",
			errAutomaticBackupPreflight, err,
		)
	}

	if err := create(ctx, path); err != nil {
		return fmt.Errorf("create automatic backup: %w", err)
	}

	retainCompletedBackup(dir, backupAutomatic, name)
	return nil
}
