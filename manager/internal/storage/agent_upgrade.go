package storage

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"time"
)

var ErrAgentUpgradeNotReady = errors.New("Agent upgrade unavailable")
var ErrAgentUpgradeBusy = errors.New("Agent upgrade already in progress")

const upgradePendingTTL = 2 * time.Minute
const upgradeAcceptedTTL = 10 * time.Minute

type AgentUpgradeState struct {
	Capable   bool   `json:"capable"`
	Version   string `json:"version,omitempty"`
	Status    string `json:"status"`
	UpdatedAt int64  `json:"updated_at,omitempty"`
}

func (s AgentUpgradeState) currentStatus(now time.Time) string {
	age := now.Unix() - s.UpdatedAt
	if s.Status == "pending" && age >= int64(upgradePendingTTL.Seconds()) {
		return "expired"
	}
	if s.Status == "accepted" && age >= int64(upgradeAcceptedTTL.Seconds()) {
		return "unknown"
	}
	return s.Status
}

type upgradeQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readAgentUpgrade(ctx context.Context, db upgradeQueryer, id string, now time.Time) (AgentUpgradeState, error) {
	var state AgentUpgradeState
	err := db.QueryRowContext(ctx, `SELECT COALESCE(u.capable,0),
        COALESCE(u.version,''),COALESCE(u.status,'not_requested'),COALESCE(u.updated_at,0)
        FROM hma_agents a LEFT JOIN hma_agent_upgrade u ON u.agent_id=a.id
        WHERE a.id=?`, id).Scan(
		&state.Capable, &state.Version, &state.Status, &state.UpdatedAt)
	state.Status = state.currentStatus(now)
	return state, err
}

func ReadAgentUpgrade(ctx context.Context, db *sql.DB, id string, now time.Time) (AgentUpgradeState, error) {
	return readAgentUpgrade(ctx, db, id, now)
}

func agentUpgradeBusy(ctx context.Context, db upgradeQueryer, id string, now time.Time) (bool, error) {
	state, err := readAgentUpgrade(ctx, db, id, now)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return state.Status == "pending" || state.Status == "accepted", err
}

func ObserveAgentUpgrade(ctx context.Context, db *sql.DB, id, version string, capable bool, now time.Time) error {
	_, err := db.ExecContext(ctx, `INSERT INTO hma_agent_upgrade(agent_id,capable)
        VALUES(?,?) ON CONFLICT(agent_id) DO UPDATE SET capable=excluded.capable`, id, capable)
	if err != nil || !capable || version == "" {
		return err
	}

	_, err = db.ExecContext(ctx, `UPDATE hma_agent_upgrade
        SET status='completed',updated_at=?
        WHERE agent_id=? AND status='accepted' AND version=?`,
		now.Unix(), id, version)
	return err
}

func RequestAgentUpgrade(ctx context.Context, db *sql.DB, id, version string, now time.Time) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var installed string
	var seen int64

	err = tx.QueryRowContext(ctx, `SELECT a.seen_at,COALESCE(s.agent_version,'')
        FROM hma_agents a LEFT JOIN hma_agent_system s ON s.agent_id=a.id
        WHERE a.id=?`, id).Scan(&seen, &installed)

	if errors.Is(err, sql.ErrNoRows) {
		return ErrAgentNotFound
	}
	if err != nil {
		return err
	}

	state, err := readAgentUpgrade(ctx, tx, id, now)
	if err != nil {
		return err
	}

	offlineSeconds, err := ReadAgentOfflineSeconds(ctx, tx)
	if err != nil {
		return err
	}

	if !state.Capable || installed == "" || version == "" ||
		installed == version || seen <= 0 ||
		seen > now.Unix() || now.Unix()-seen >= offlineSeconds {
		return ErrAgentUpgradeNotReady
	}

	if state.Status == "pending" || state.Status == "accepted" {
		return ErrAgentUpgradeBusy
	}

	if busy, err := agentAutoremoveBusy(ctx, tx, id, now); err != nil {
		return err
	} else if busy {
		return ErrAgentUpgradeBusy
	}
	var busy int
	err = tx.QueryRowContext(ctx, `SELECT
        (SELECT COUNT(*) FROM hma_agent_stop_requests WHERE agent_id=?) +
        (SELECT COUNT(*) FROM hma_agent_apt_refresh WHERE agent_id=? AND status='pending') +
        (SELECT COUNT(*) FROM hma_agent_apt_install WHERE agent_id=? AND status='pending') +
        (SELECT COUNT(*) FROM hma_agent_reboot WHERE agent_id=? AND status IN ('pending','accepted'))`,
		id, id, id, id).Scan(&busy)
	if err != nil {
		return err
	}
	if busy != 0 {
		return ErrAgentUpgradeBusy
	}

	if err := checkFleetMaintenanceGuard(ctx, tx, id, now, true); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE hma_agent_upgrade
        SET version=?,status='pending',updated_at=? WHERE agent_id=?`,
		version, now.Unix(), id)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func RecordAgentUpgrade(ctx context.Context, db *sql.DB, id, version, status string, digest []byte, now time.Time) (bool, bool, error) {
	if status != "accepted" && status != "failed" {
		return false, false, errors.New("invalid Agent upgrade result")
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
	if subtle.ConstantTimeCompare(stored, digest) != 1 {
		return false, false, nil
	}

	state, err := readAgentUpgrade(ctx, tx, id, now)
	if err != nil {
		return true, false, err
	}

	if state.Version != version ||
		(status == "accepted" && state.Status != "pending") ||
		(status == "failed" && state.Status != "accepted") {
		return true, false, nil
	}

	_, err = tx.ExecContext(ctx, `UPDATE hma_agent_upgrade
        SET status=?,updated_at=? WHERE agent_id=?`,
		status, now.Unix(), id)
	if err != nil {
		return true, false, err
	}
	if err := tx.Commit(); err != nil {
		return true, false, err
	}
	return true, true, nil
}
