package main

import (
	"context"
	"time"
)

const backupRefreshInterval = time.Minute

// waitForBackupRefresh attend au maximum une minute.
// Elle permet de relire les préférences SQLite régulièrement.
// Retourne false uniquement si le Manager s'arrête.
func waitForBackupRefresh(
	ctx context.Context,
	next time.Time,
) bool {
	delay := backupRefreshInterval

	if !next.IsZero() {
		until := time.Until(next)
		if until < delay {
			delay = until
		}
	}
	if delay < 0 {
		delay = 0
	}

	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}
