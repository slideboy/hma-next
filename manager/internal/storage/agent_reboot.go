package storage

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"time"
)

var ErrAgentRebootNotReady = errors.New("agent reboot unavailable")
var ErrAgentRebootBusy = errors.New("agent reboot already requested")

// A reboot request expires promptly if the Agent doesn't receive it. Acknowledgment
// precedes the root action so a restart never replays the same request.
const agentRebootTTL = 2 * time.Minute

func SetAgentRebootCapable(ctx context.Context, db *sql.DB, id string, capable bool) error {
	_, err := db.ExecContext(ctx, `UPDATE hma_agents SET reboot_capable=? WHERE id=?`, capable, id)
	return err
}

type AgentRebootState struct {
	Status         string `json:"status"`
	Capable        bool   `json:"capable"`
	RequestedAt    int64  `json:"requested_at,omitempty"`
	AcknowledgedAt int64  `json:"acknowledged_at,omitempty"`
	FinishedAt     int64  `json:"finished_at,omitempty"`
}

func ReadAgentReboot(ctx context.Context, db *sql.DB, id string, now time.Time) (AgentRebootState, error) {
	var status sql.NullString
	var requested, acknowledged, finished sql.NullInt64
	var capable bool
	err := db.QueryRowContext(ctx, `SELECT a.reboot_capable,r.status,r.requested_at,r.acknowledged_at,r.finished_at
      FROM hma_agents a LEFT JOIN hma_agent_reboot r ON r.agent_id=a.id WHERE a.id=?`, id).
		Scan(&capable, &status, &requested, &acknowledged, &finished)
	if err != nil {
		return AgentRebootState{}, err
	}
	if !status.Valid {
		return AgentRebootState{Status: "not_requested", Capable: capable}, nil
	}
	current := status.String
	if current == "pending" && requested.Int64 <= now.UTC().Unix()-int64(agentRebootTTL.Seconds()) {
		current = "expired"
	}
	return AgentRebootState{Status: current, Capable: capable, RequestedAt: requested.Int64, AcknowledgedAt: acknowledged.Int64, FinishedAt: finished.Int64}, nil
}

func RequestAgentReboot(ctx context.Context, db *sql.DB, id, name string, now time.Time, confirmManagerHost bool) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	upgradeBusy, err := agentUpgradeBusy(ctx, tx, id, now)
	if err != nil {
		return err
	}
	if upgradeBusy {
		return ErrAgentRebootBusy
	}
	if busy, err := agentAutoremoveBusy(ctx, tx, id, now); err != nil {
		return err
	} else if busy {
		return ErrAgentRebootBusy
	}
	var registered, osName string
	var seen, reported int64
	var capable bool
	var kernel, installedKernel string
	var rebootRequired sql.NullBool
	err = tx.QueryRowContext(ctx, `SELECT a.name,COALESCE(s.os,''),a.seen_at,a.reboot_capable,
      COALESCE(s.kernel,''),COALESCE(s.installed_kernel,''),s.reboot_required,COALESCE(s.reported_at,0)
      FROM hma_agents a LEFT JOIN hma_agent_system s ON s.agent_id=a.id WHERE a.id=?`, id).
		Scan(&registered, &osName, &seen, &capable,
			&kernel, &installedKernel, &rebootRequired, &reported)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAgentNotFound
	}
	if err != nil {
		return err
	}
	if name != registered {
		return ErrAgentNameMismatch
	}
	if err := checkManagerHostConfirmation(ctx, tx, id, confirmManagerHost); err != nil {
		return err
	}
	if !IsDebianAPTDisplay(osName) {
		return ErrAgentRebootNotReady
	}
	nowUnix := now.UTC().Unix()
	offlineSeconds, err := ReadAgentOfflineSeconds(ctx, tx)
	if err != nil {
		return err
	}
	if !capable || seen <= 0 || seen > nowUnix || nowUnix-seen >= offlineSeconds {
		return ErrAgentRebootNotReady
	}
	// Reboot remains restricted to successful Manager-triggered APT installs.
	var installStatus string
	var installFinished int64
	if err := tx.QueryRowContext(ctx, `SELECT status,finished_at FROM hma_agent_apt_install WHERE agent_id=?`, id).Scan(&installStatus, &installFinished); err != nil || installStatus != "success" {
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return ErrAgentRebootNotReady
	}
	var busy int
	err = tx.QueryRowContext(ctx, `SELECT
      (SELECT COUNT(*) FROM hma_agent_stop_requests WHERE agent_id=?) +
      (SELECT COUNT(*) FROM hma_agent_apt_refresh WHERE agent_id=? AND status='pending')`, id, id).Scan(&busy)
	if err != nil {
		return err
	}
	if busy != 0 {
		return ErrAgentRebootBusy
	}
	var previous string
	var requested int64
	err = tx.QueryRowContext(ctx, `SELECT status,requested_at FROM hma_agent_reboot WHERE agent_id=?`, id).Scan(&previous, &requested)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if previous == "completed" && installFinished > 0 && requested >= installFinished {
		return ErrAgentRebootNotReady
	}
	if previous == "accepted" || (previous == "pending" && requested > now.UTC().Unix()-int64(agentRebootTTL.Seconds())) {
		return ErrAgentRebootBusy
	}
	// Require a fresh system report received after the successful installation.
	// An APT plan or successful installation alone cannot justify a reboot.
	if installFinished <= 0 || reported <= installFinished ||
		reported > nowUnix || nowUnix-reported > 90 {
		return ErrAgentRebootNotReady
	}
	kernelChanged := kernel != "" && kernel != "—" &&
		installedKernel != "" && installedKernel != "—" &&
		kernel != installedKernel
	if !(rebootRequired.Valid && rebootRequired.Bool) && !kernelChanged {
		return ErrAgentRebootNotReady
	}
	if err := checkFleetMaintenanceGuard(ctx, tx, id, now, true); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO hma_agent_reboot(agent_id,requested_at,status) VALUES(?,?,'pending')
      ON CONFLICT(agent_id) DO UPDATE SET requested_at=excluded.requested_at,status='pending',acknowledged_at=0,finished_at=0`, id, now.UTC().Unix())
	if err != nil {
		return err
	}
	return tx.Commit()
}

func PendingAgentReboot(ctx context.Context, db *sql.DB, id string, now time.Time) (bool, error) {
	var pending int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM hma_agent_reboot WHERE agent_id=? AND status='pending'
      AND requested_at>?`, id, now.UTC().Unix()-int64(agentRebootTTL.Seconds())).Scan(&pending)
	return pending != 0, err
}

// Agent's authenticated ack must succeed before it asks systemd to reboot.
func AcknowledgeAgentReboot(ctx context.Context, db *sql.DB, id string, tokenDigest []byte, now time.Time) (bool, bool, error) {
	return recordAgentReboot(ctx, db, id, tokenDigest, now, "")
}

func RecordAgentRebootRefusal(ctx context.Context, db *sql.DB, id string, tokenDigest []byte, now time.Time, status string) (bool, bool, error) {
	if status != "busy" && status != "failed" {
		return false, false, errors.New("invalid reboot refusal")
	}
	return recordAgentReboot(ctx, db, id, tokenDigest, now, status)
}

func recordAgentReboot(ctx context.Context, db *sql.DB, id string, tokenDigest []byte, now time.Time, status string) (bool, bool, error) {
	if len(tokenDigest) != 32 {
		return false, false, nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()
	var stored []byte
	err = tx.QueryRowContext(ctx, `SELECT token_hash FROM hma_agents WHERE id=?`, id).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if subtle.ConstantTimeCompare(stored, tokenDigest) != 1 {
		return false, false, nil
	}
	var result sql.Result
	if status == "" {
		result, err = tx.ExecContext(ctx, `UPDATE hma_agent_reboot SET status='accepted',acknowledged_at=?
      WHERE agent_id=? AND status='pending' AND requested_at>?`, now.UTC().Unix(), id,
			now.UTC().Unix()-int64(agentRebootTTL.Seconds()))
	} else {
		result, err = tx.ExecContext(ctx, `UPDATE hma_agent_reboot SET status=?,finished_at=?
      WHERE agent_id=? AND status='accepted'`, status, now.UTC().Unix(), id)
	}
	if err != nil {
		return true, false, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return true, false, err
	}
	if count != 1 {
		return true, false, nil
	}
	if err := tx.Commit(); err != nil {
		return true, false, err
	}
	return true, true, nil
}

// Completion is evidence of a NEW boot after acknowledgment, not proof merely
// that systemctl accepted the request. The Agent reports real host uptime.
func ObserveAgentReboot(ctx context.Context, db *sql.DB, id string, now time.Time, uptime int64) error {
	if uptime < 0 || uptime > 3155760000 {
		return nil
	}
	bootAt := now.UTC().Unix() - uptime

	// A later boot makes a previous refusal obsolete.
	if _, err := db.ExecContext(ctx, `DELETE FROM hma_agent_reboot
      WHERE agent_id=? AND status IN ('busy','failed')
        AND finished_at>0 AND finished_at<?`, id, bootAt); err != nil {
		return err
	}

	_, err := db.ExecContext(ctx, `UPDATE hma_agent_reboot SET status='completed',finished_at=?
      WHERE agent_id=? AND status='accepted' AND acknowledged_at>0 AND acknowledged_at<?`,
		now.UTC().Unix(), id, bootAt)
	return err
}
