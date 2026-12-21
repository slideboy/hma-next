package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"time"
)

// QueueDueAgentAPTRefresh is called only after an authenticated heartbeat
// from an Agent advertising the required APT capabilities.
//
// Policy, eligibility, deadline and operation creation are checked
// atomically, together with the Manager-host interlock.
func QueueDueAgentAPTRefresh(
	ctx context.Context,
	db *sql.DB,
	id string,
	now time.Time,
) (bool, error) {
	if db == nil || id == "" || now.Unix() <= 0 {
		return false, errors.New("invalid automatic APT refresh request")
	}

	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return false, err
	}

	operationID := base64.RawURLEncoding.EncodeToString(random[:])
	timestamp := now.UTC().Unix()

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if err := checkFleetMaintenanceGuard(ctx, tx, id, now, false); err != nil {
		if errors.Is(err, ErrManagerHostMaintenanceBusy) || errors.Is(err, ErrRemoteMaintenanceBusy) {
			return false, nil // A due automatic refresh is deferred, not failed.
		}
		return false, err
	}
	result, err := tx.ExecContext(ctx, `
        INSERT INTO hma_agent_apt_refresh
            (agent_id, operation_id, requested_at, status)
        SELECT a.id, ?, ?, 'pending'
        FROM hma_agents a
        JOIN hma_agent_system s ON s.agent_id = a.id
        JOIN apt_settings p ON p.id = 1
        LEFT JOIN hma_agent_apt_refresh r ON r.agent_id = a.id

        WHERE a.id = ?
          AND (a.apt_release_epoch=0 OR EXISTS(
              SELECT 1 FROM hma_agent_apt_inventory i WHERE i.agent_id=a.id))
          AND p.refresh_enabled = 1
          AND a.apt_autoremove_active = 0
          AND NOT EXISTS (
              SELECT 1 FROM hma_agent_apt_autoremove c
              WHERE c.agent_id = a.id
                AND c.status IN ('pending','sent')
          )
          AND p.refresh_every_hours IN (6, 12, 24, 48)
          AND a.seen_at > 0
          AND a.seen_at BETWEEN ? AND ?
          AND a.apt_refresh_capable=1
          AND (s.os = 'Debian GNU/Linux' OR s.os GLOB 'Debian GNU/Linux *')
          AND NOT EXISTS (
              SELECT 1 FROM hma_agent_stop_requests x
              WHERE x.agent_id = a.id
          )
          AND NOT EXISTS (
              SELECT 1 FROM hma_agent_apt_install x
              WHERE x.agent_id = a.id
                AND x.status = 'pending'
          )
          AND NOT EXISTS (
              SELECT 1 FROM hma_agent_reboot x
              WHERE x.agent_id = a.id
                AND x.status IN ('pending', 'accepted')
          )

          AND NOT EXISTS (
              SELECT 1 FROM hma_agent_upgrade x
              WHERE x.agent_id = a.id
                AND ((x.status='pending' AND x.updated_at>?)
                  OR (x.status='accepted' AND x.updated_at>?))
          )
          AND (
              r.operation_id IS NULL
              OR (
                  r.status IN ('success', 'failed', 'unknown')
                  AND r.finished_at > 0
                  AND r.finished_at >= r.requested_at
                  AND r.finished_at <= ? - p.refresh_every_hours * 3600
              )
          )
        ON CONFLICT(agent_id) DO UPDATE SET
            operation_id = excluded.operation_id,
            requested_at = excluded.requested_at,
            status = 'pending',
            finished_at = 0
        WHERE hma_agent_apt_refresh.status <> 'pending'
    `, operationID, timestamp, id, timestamp-90, timestamp, timestamp-int64(upgradePendingTTL.Seconds()), timestamp-int64(upgradeAcceptedTTL.Seconds()), timestamp)

	if err != nil {
		return false, err
	}

	count, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return count == 1, nil
}
