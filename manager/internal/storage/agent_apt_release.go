package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var ErrAgentAPTReleaseChanged = errors.New("APT observation belongs to another release generation")

// The saved OS is the existing authenticated display identity. An absent
// initial report is not a migration. Any later change of a nonempty identity
// invalidates the old observations and orders atomically with the heartbeat.
func invalidateChangedAPTRelease(ctx context.Context, tx *sql.Tx, id, next string, now time.Time) error {
	var previous string
	var oldEpoch int64
	err := tx.QueryRowContext(ctx, `SELECT s.os,a.apt_release_epoch FROM hma_agent_system s JOIN hma_agents a ON a.id=s.agent_id WHERE s.agent_id=?`, id).Scan(&previous, &oldEpoch)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if previous == next || (previous == "" && oldEpoch == 0) {
		return nil
	}
	// An empty OS is not evidence that the old release is still current.
	// Persist the watermark even after the requested read is acknowledged.
	if _, err := tx.ExecContext(ctx, `UPDATE hma_agents SET apt_release_epoch=MAX(apt_release_epoch+1,?),
     apt_autoremove_after=MAX(apt_autoremove_after,?), apt_install_capable=0,
     apt_autoremove_capable=0, reboot_capable=0, apt_refresh_capable=0 WHERE id=?`, now.UnixNano(), now.Unix(), id); err != nil {
		return err
	}
	for _, stmt := range []string{
		`DELETE FROM hma_agent_apt_inventory WHERE agent_id=?`,
		`DELETE FROM hma_agent_apt_simulation WHERE agent_id=?`,
	} {
		if _, err := tx.ExecContext(ctx, stmt, id); err != nil {
			return err
		}
	}
	// Record canceled orders as unknown. Late results can be acknowledged but
	// cannot turn these canceled requests into a new success or authorize reboot.
	for _, kind := range []string{"refresh", "install"} {
		// Table names are fixed program constants, never supplied by a caller.
		table := "hma_agent_apt_" + kind
		if _, err := tx.ExecContext(ctx, `INSERT INTO `+table+`_receipts(agent_id,operation_id,status,finished_at)
     SELECT agent_id,operation_id,'unknown',? FROM `+table+` WHERE agent_id=? AND status='pending'
     ON CONFLICT(agent_id,operation_id) DO NOTHING`, now.Unix(), id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET status='unknown',finished_at=MAX(requested_at,?) WHERE agent_id=?`, now.Unix(), id); err != nil {
			return err
		}
	}
	// Never cancel an already delivered cleanup or clear its active indicator.
	// The existing A04 reconciliation path still owns that operation.
	if _, err := tx.ExecContext(ctx, `UPDATE hma_agent_apt_autoremove SET status='unknown',finished_at=?
      WHERE agent_id=? AND status='pending'`, now.Unix(), id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE hma_agent_reboot SET status='expired',finished_at=?
      WHERE agent_id=? AND status IN ('pending','accepted')`, now.Unix(), id); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO hma_agent_apt_read_requests(agent_id,generation)
      SELECT id,apt_release_epoch FROM hma_agents WHERE id=?
      ON CONFLICT(agent_id) DO UPDATE SET generation=excluded.generation`, id)
	return err
}

func ReadAgentAPTReleaseEpoch(ctx context.Context, db *sql.DB, id string) (int64, error) {
	var epoch int64
	err := db.QueryRowContext(ctx, `SELECT apt_release_epoch FROM hma_agents WHERE id=?`, id).Scan(&epoch)
	return epoch, err
}

// Missing inventory after migration means the read has not yet been accepted.
// A fresh error is still a valid observation; native refresh can recover it.
func aptReleaseAwaitingRead(ctx context.Context, tx *sql.Tx, id string) (bool, error) {
	var waiting bool
	err := tx.QueryRowContext(ctx, `SELECT a.apt_release_epoch>0 AND NOT EXISTS(
     SELECT 1 FROM hma_agent_apt_inventory i WHERE i.agent_id=a.id)
     FROM hma_agents a WHERE a.id=?`, id).Scan(&waiting)
	return waiting, err
}

// Cancellation uses a durable unknown receipt. A late conflicting result for
// a pre-migration unknown receipt is acknowledged without modifying any row.
// Ordinary conflicts (including those after migration) retain their semantics.
func obsoleteAPTUnknownReceipt(ctx context.Context, tx *sql.Tx, id string, finished int64) (bool, error) {
	var epoch int64
	err := tx.QueryRowContext(ctx, `SELECT apt_release_epoch FROM hma_agents WHERE id=?`, id).Scan(&epoch)
	return epoch > 0 && finished > 0 && finished <= epoch/int64(time.Second), err
}
