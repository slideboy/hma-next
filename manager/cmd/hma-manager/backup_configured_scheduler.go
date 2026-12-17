package main

import (
	"context"
	"database/sql"
	"log"
	"time"
)

// runConfiguredBackupScheduler relit les préférences SQLite
// à chaque contrôle, sans nécessiter de redémarrage.
func runConfiguredBackupScheduler(
	ctx context.Context,
	db *sql.DB,
	coordinator *backupCoordinator,
) {
	runConfiguredBackupSchedulerWith(
		ctx,
		time.Now,
		func(ctx context.Context) bool {
			return waitForBackupRefresh(ctx, time.Time{})
		},
		func(ctx context.Context, now time.Time) error {
			return runCoordinatedBackupIfDue(
				ctx, db, coordinator, now,
			)
		},
	)
}

// A daily backup reserves the same engine as manual backups.
func runCoordinatedBackupIfDue(
	ctx context.Context,
	db *sql.DB,
	coordinator *backupCoordinator,
	now time.Time,
) error {
	return coordinator.runAutomatic(
		ctx,
		func(
			ctx context.Context,
			create func(context.Context, string) error,
		) error {
			return runConfiguredBackupIfDue(
				ctx,
				db,
				coordinator.dir,
				now,
				create,
			)
		},
	)
}

// Les fonctions injectées permettent de tester la boucle
// sans attendre réellement une minute.
func runConfiguredBackupSchedulerWith(
	ctx context.Context,
	now func() time.Time,
	wait func(context.Context) bool,
	check func(context.Context, time.Time) error,
) {
	for ctx.Err() == nil {
		if err := check(ctx, now()); err != nil {
			log.Printf(
				"automatic backup: configured check failed: %v",
				err,
			)
		}

		if ctx.Err() != nil || !wait(ctx) {
			return
		}
	}
}
