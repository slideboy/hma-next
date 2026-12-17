package main

import (
	"context"
	"database/sql"
	"time"

	"hma-next/internal/manager"
	"hma-next/internal/storage"
)

// configuredBackupDue indique si l'heure prévue aujourd'hui
// est atteinte. Les préférences sont relues depuis SQLite.
func configuredBackupDue(
	ctx context.Context,
	db *sql.DB,
	now time.Time,
) (storage.BackupSettings, bool, error) {
	settings, err := storage.ReadBackupSettings(ctx, db)
	if err != nil {
		return storage.BackupSettings{}, false, err
	}
	if !settings.Enabled {
		return settings, false, nil
	}

	loc, err := manager.BackupLocation()
	if err != nil {
		return settings, false, err
	}

	date := backupCalendarDate(now, loc)
	dueAt, ok := firstDailyBackupInstant(date, loc, settings.Hour, settings.Minute)
	return settings, ok && !now.Before(dueAt), nil
}
