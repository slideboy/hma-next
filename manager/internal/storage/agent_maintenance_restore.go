package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ReconcileAgentMaintenanceAfterRestore runs only for an active restoration,
// before serving HTTPS. A snapshot can recover data, not execution authority.
// Keep completed history and the existing reconciliation of delivered cleanup,
// acknowledged reboot/upgrade and acknowledged administrative stops.
func ReconcileAgentMaintenanceAfterRestore(ctx context.Context, db *sql.DB, now time.Time) error {
	if db == nil || now.Unix() <= 0 || now.UnixNano() <= 0 {
		return errors.New("invalid restored maintenance generation")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var previous int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(apt_release_epoch),0) FROM hma_agents`).Scan(&previous); err != nil {
		return err
	}
	generation := now.UnixNano()
	if previous >= generation {
		if previous == int64(1<<63-1) {
			return errors.New("APT generation exhausted")
		}
		generation = previous + 1
	}
	// Use the existing P7 observation-generation protocol. The separate flag
	// distinguishes restore-related missing receipts from ordinary conflicts.
	if _, err := tx.ExecContext(ctx, `UPDATE hma_agents SET apt_restored=1,
		apt_release_epoch=?, apt_autoremove_after=MAX(apt_autoremove_after,?),
		apt_install_capable=0, apt_refresh_capable=0, apt_autoremove_capable=0, reboot_capable=0`, generation, now.Unix()); err != nil {
		return err
	}
	for _, kind := range []string{"refresh", "install"} {
		table := "hma_agent_apt_" + kind
		// As in P7, a late result for a canceled order is acknowledged without
		// changing unknown into success. Preserve previously completed results.
		if _, err := tx.ExecContext(ctx, `INSERT INTO `+table+`_receipts(agent_id,operation_id,status,finished_at)
			SELECT agent_id,operation_id,'unknown',? FROM `+table+` WHERE status='pending'
			ON CONFLICT(agent_id,operation_id) DO NOTHING`, now.Unix()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET status='unknown',finished_at=MAX(requested_at,?) WHERE status='pending'`, now.Unix()); err != nil {
			return err
		}
	}
	for _, stmt := range []string{
		`DELETE FROM hma_agent_apt_inventory`,
		`DELETE FROM hma_agent_apt_simulation`,
		`DELETE FROM hma_agent_stop_requests WHERE acknowledged_at=0`,
		`UPDATE hma_agent_upgrade SET capable=0`,
		`UPDATE hma_agent_upgrade SET status='not_requested',version='',updated_at=0 WHERE status='pending'`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE hma_agent_apt_autoremove SET status='unknown',finished_at=MAX(requested_at,?) WHERE status='pending'`, now.Unix()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE hma_agent_reboot SET status='expired',finished_at=MAX(requested_at,?) WHERE status='pending'`, now.Unix()); err != nil {
		return err
	}
	if err := requestAgentAPTReadsTx(ctx, tx, generation); err != nil {
		return err
	}
	return tx.Commit()
}

// The Agent keeps its last result until HTTP 204. A restored database may
// predate that operation entirely. Its random ID carries no timestamp, so an
// authenticated restored Agent may receive a no-op acknowledgement for an ID
// absent from this operation family. Never create a result, alter a current
// order, or accept a known conflicting result here. Ordinary Agents retain 409.
// Call only after authenticating the Agent, checking its receipt and attempting
// the exact pending-operation update, inside the same transaction.
func absentAPTResultAfterRestore(ctx context.Context, tx *sql.Tx, id, kind, op string) (bool, error) {
	if kind != "refresh" && kind != "install" {
		return false, errors.New("invalid restored APT result kind")
	}
	table := "hma_agent_apt_" + kind
	var obsolete bool
	err := tx.QueryRowContext(ctx, `SELECT apt_restored=1
		AND NOT EXISTS(SELECT 1 FROM `+table+` WHERE operation_id=?)
		AND NOT EXISTS(SELECT 1 FROM `+table+`_receipts WHERE operation_id=?)
		FROM hma_agents WHERE id=?`, op, op, id).Scan(&obsolete)
	return obsolete, err
}
