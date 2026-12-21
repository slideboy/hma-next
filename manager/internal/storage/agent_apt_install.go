package storage

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"
)

var ErrAgentAPTBusy = errors.New("APT operation already pending")
var ErrAgentAPTNotReady = errors.New("APT installation not ready")

// Only the already authenticated heartbeat can set this capability.
func SetAgentAPTInstallCapable(ctx context.Context, db *sql.DB, id string, capable bool) error {
	_, err := db.ExecContext(ctx, `UPDATE hma_agents SET apt_install_capable=? WHERE id=?`, capable, id)
	return err
}

// The Manager queues one command, tied to the exact registered machine.
// APT/dpkg remains responsible for resolving and performing upgrades locally.
func RequestAgentAPTInstall(ctx context.Context, db *sql.DB, id, confirmedName string, now time.Time, confirmManagerHost bool, confirmedDigest string) (string, error) {
	if !cleanupDigestPattern.MatchString(confirmedDigest) {
		return "", ErrAgentAPTNotReady
	}
	return requestAgentAPTWrite(ctx, db, id, confirmedName, now, confirmManagerHost, "", confirmedDigest)
}

func requestAgentAPTWrite(ctx context.Context, db *sql.DB, id, confirmedName string, now time.Time, confirmManagerHost bool, cleanupDigest, confirmedDigest string) (string, error) {
	if db == nil || id == "" || confirmedName == "" {
		return "", errors.New("invalid install request")
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	operation := base64.RawURLEncoding.EncodeToString(random[:])
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	upgradeBusy, err := agentUpgradeBusy(ctx, tx, id, now)
	if err != nil {
		return "", err
	}
	if upgradeBusy {
		return "", ErrAgentAPTBusy
	}
	var name, osName string
	var seen, capable int64
	err = tx.QueryRowContext(ctx, `SELECT a.name, COALESCE(s.os,''), a.seen_at, a.apt_install_capable
        FROM hma_agents a LEFT JOIN hma_agent_system s ON s.agent_id=a.id WHERE a.id=?`, id).Scan(&name, &osName, &seen, &capable)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrAgentNotFound
	}
	if err != nil {
		return "", err
	}
	if name != confirmedName {
		return "", ErrAgentNameMismatch
	}
	if err := checkManagerHostConfirmation(ctx, tx, id, confirmManagerHost); err != nil {
		return "", err
	}
	if !IsDebianAPTDisplay(osName) {
		return "", ErrAgentAPTUnsupported
	}
	if seen <= 0 || seen > now.UTC().Unix() || seen < now.UTC().Unix()-90 || (cleanupDigest == "" && capable != 1) {
		return "", ErrAgentAPTNotReady
	}
	var rebootPending int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM hma_agent_reboot WHERE agent_id=? AND status IN ('pending','accepted')`, id).Scan(&rebootPending); err != nil {
		return "", err
	}
	if rebootPending > 0 {
		return "", ErrAgentAPTBusy
	}
	var stop, refresh int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM hma_agent_stop_requests WHERE agent_id=?`, id).Scan(&stop); err != nil {
		return "", err
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM hma_agent_apt_refresh WHERE agent_id=? AND status='pending'`, id).Scan(&refresh); err != nil {
		return "", err
	}
	if stop > 0 || refresh > 0 {
		return "", ErrAgentAPTBusy
	}
	busy, err := agentAutoremoveBusy(ctx, tx, id, now)
	if err != nil {
		return "", err
	}
	if busy {
		return "", ErrAgentAPTBusy
	}

	if err := checkFleetMaintenanceGuard(ctx, tx, id, now, true); err != nil {
		return "", err
	}

	if cleanupDigest != "" {
		if err := queueAgentAutoremoveTx(ctx, tx, id, operation,
			cleanupDigest, now); err != nil {
			return "", err
		}
		return operation, tx.Commit()
	}

	var simulation string
	var simAt, invAt int64
	err = tx.QueryRowContext(ctx, `SELECT s.plan_json, s.last_attempt_at, i.last_attempt_at
        FROM hma_agent_apt_simulation s JOIN hma_agent_apt_inventory i ON i.agent_id=s.agent_id
        WHERE s.agent_id=? AND s.status='ok' AND i.status='ok'`, id).Scan(&simulation, &simAt, &invAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrAgentAPTNotReady
	}
	if err != nil {
		return "", err
	}
	// The preview shown by the UI and inventory must be from the same observation.
	if simAt != invAt || simAt == 0 || simAt > now.UTC().Unix()+60 || now.UTC().Unix()-simAt > 6*3600 {
		return "", ErrAgentAPTNotReady
	}
	var plan AgentAPTSimulationPlan
	var previousFinished int64
	_ = tx.QueryRowContext(ctx, `SELECT finished_at FROM hma_agent_apt_install WHERE agent_id=?`, id).Scan(&previousFinished)
	if previousFinished > 0 && simAt <= previousFinished {
		return "", ErrAgentAPTNotReady
	}
	if json.Unmarshal([]byte(simulation), &plan) != nil || installPlanDigest(&plan) != confirmedDigest || !cleanupDigestPattern.MatchString(confirmedDigest) {
		return "", ErrAgentAPTNotReady
	}
	// Repeated clicks while pending always return the same operation ID.
	if _, err := tx.ExecContext(ctx, `INSERT INTO hma_agent_apt_install
        (agent_id,operation_id,requested_at,status,plan_digest) VALUES(?,?,?,'pending',?)
        ON CONFLICT(agent_id) DO UPDATE SET
        operation_id=excluded.operation_id,requested_at=excluded.requested_at,status='pending',finished_at=0,plan_digest=excluded.plan_digest
        WHERE hma_agent_apt_install.status<>'pending'`, id, operation, now.UTC().Unix(), confirmedDigest); err != nil {
		return "", err
	}
	var queuedDigest string
	if err := tx.QueryRowContext(ctx, `SELECT operation_id,plan_digest FROM hma_agent_apt_install WHERE agent_id=?`, id).Scan(&operation, &queuedDigest); err != nil {
		return "", err
	}
	if queuedDigest != confirmedDigest {
		return "", ErrAgentAPTBusy
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return operation, nil
}

func PendingAgentAPTInstall(ctx context.Context, db *sql.DB, id string) (string, bool, error) {
	var op string
	err := db.QueryRowContext(ctx, `SELECT operation_id FROM hma_agent_apt_install WHERE agent_id=? AND status='pending'`, id).Scan(&op)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return op, err == nil, err
}

// Deliver only orders with the saved exact approval, never a freshly computed digest.
func PendingAgentAPTInstallPlan(ctx context.Context, db *sql.DB, id string) (string, string, bool, error) {
	var op, digest string
	err := db.QueryRowContext(ctx, `SELECT operation_id,plan_digest FROM hma_agent_apt_install WHERE agent_id=? AND status='pending'`, id).Scan(&op, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	if !cleanupDigestPattern.MatchString(digest) {
		return "", "", false, nil
	}
	return op, digest, true, nil
}

type AgentAPTInstallState struct {
	Status      string `json:"status"`
	OperationID string `json:"operation_id,omitempty"`
	RequestedAt int64  `json:"requested_at,omitempty"`
	FinishedAt  int64  `json:"finished_at,omitempty"`
	Capable     bool   `json:"capable"`
}

func ReadAgentAPTInstall(ctx context.Context, db *sql.DB, id string) (AgentAPTInstallState, error) {
	var op, status sql.NullString
	var requested, finished sql.NullInt64
	var capable bool
	err := db.QueryRowContext(ctx, `SELECT x.operation_id,x.status,x.requested_at,x.finished_at,a.apt_install_capable
      FROM hma_agents a LEFT JOIN hma_agent_apt_install x ON x.agent_id=a.id WHERE a.id=?`, id).Scan(&op, &status, &requested, &finished, &capable)
	if err != nil {
		return AgentAPTInstallState{}, err
	}
	if !op.Valid {
		return AgentAPTInstallState{Status: "not_requested", Capable: capable}, nil
	}
	return AgentAPTInstallState{Status: status.String, OperationID: op.String, RequestedAt: requested.Int64, FinishedAt: finished.Int64, Capable: capable}, nil
}

// Authenticated results are idempotent and a conflicting result is rejected.
func SaveAgentAPTInstallResult(ctx context.Context, db *sql.DB, id string, digest []byte, op, status string, now time.Time) (valid, conflict bool, err error) {
	if db == nil || len(digest) != 32 || id == "" || len(op) != 22 ||
		(status != "success" && status != "failed" && status != "unknown") {
		return false, false, errors.New("invalid install result")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()
	var stored []byte
	if err := tx.QueryRowContext(ctx, `SELECT token_hash FROM hma_agents WHERE id=?`, id).Scan(&stored); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, false, nil
		}
		return false, false, err
	}
	if subtle.ConstantTimeCompare(stored, digest) != 1 {
		return false, false, nil
	}
	var prior string
	var priorAt int64
	err = tx.QueryRowContext(ctx, `SELECT status,finished_at FROM hma_agent_apt_install_receipts WHERE agent_id=? AND operation_id=?`, id, op).Scan(&prior, &priorAt)
	if err == nil {
		if prior == "unknown" && status != prior {
			var legacy bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM hma_agent_apt_install WHERE agent_id=? AND operation_id=? AND plan_digest='' AND status='unknown')`, id, op).Scan(&legacy); err != nil {
				return true, false, err
			}
			if legacy {
				return true, false, nil
			}
			obsolete, err := obsoleteAPTUnknownReceipt(ctx, tx, id, priorAt)
			return true, !obsolete, err
		}
		return true, prior != status, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, false, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE hma_agent_apt_install SET status=?,finished_at=?
        WHERE agent_id=? AND operation_id=? AND status='pending'`, status, now.UTC().Unix(), id, op)
	if err != nil {
		return false, false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, false, err
	}
	if n != 1 {
		obsolete, err := absentAPTResultAfterRestore(ctx, tx, id, "install", op)
		return true, !obsolete, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO hma_agent_apt_install_receipts
        (agent_id,operation_id,status,finished_at) VALUES(?,?,?,?)`, id, op, status, now.UTC().Unix()); err != nil {
		return false, false, err
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return true, false, nil
}
