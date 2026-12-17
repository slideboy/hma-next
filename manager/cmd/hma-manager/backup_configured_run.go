package main

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// runConfiguredBackupIfDue applique les préférences SQLite.
// La retention est fixe et independante des preferences.
func runConfiguredBackupIfDue(
	ctx context.Context,
	db *sql.DB,
	dir string,
	now time.Time,
	create func(context.Context, string) error,
) error {
	settings, due, err := configuredBackupDue(ctx, db, now)
	if err != nil {
		return err
	}
	if !due {
		return nil
	}

	// Ne pas sauvegarder une installation encore dépourvue
	// de son premier administrateur.
	var adminExists bool
	err = db.QueryRowContext(
		ctx,
		"SELECT EXISTS(SELECT 1 FROM admin_users)",
	).Scan(&adminExists)
	if err != nil {
		return fmt.Errorf("check administrator before backup: %w", err)
	}
	if !adminExists {
		return nil
	}

	return runDailyBackupWithSettings(
		ctx,
		dir,
		now,
		settings.Hour,
		settings.Minute,
		create,
	)
}
