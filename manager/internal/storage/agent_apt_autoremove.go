package storage

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
)

const autoremoveTTL = 60 * time.Second

var cleanupDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var cleanupNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]*(:[a-z0-9][a-z0-9-]*)?$`)
var cleanupVersionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+:~_-]*$`)

func autoremovePlanDigest(report *AgentAPTSimulationReport) string {
	if report == nil || report.Status != "ok" ||
		report.Plan == nil || report.CheckedAt == nil ||
		report.ErrorCode != "" {
		return ""
	}

	p := report.Plan
	if len(p.Operations) == 0 || len(p.Operations) > 5000 ||
		len(p.Upgrades) != 0 || len(p.Installs) != 0 ||
		len(p.Removals) != len(p.Operations) {
		return ""
	}

	seen := make(map[string]bool)
	entries := make([]string, 0, len(p.Operations))

	for _, op := range p.Operations {
		if op.Action != "remove" || op.TargetVersion != "" ||
			seen[op.Name] ||
			!cleanupNamePattern.MatchString(op.Name) ||
			!cleanupVersionPattern.MatchString(op.CurrentVersion) {
			return ""
		}
		seen[op.Name] = true
		entries = append(entries, op.Name+"\t"+op.CurrentVersion)
	}

	for _, name := range p.Removals {
		if !seen[name] {
			return ""
		}
		delete(seen, name)
	}

	sort.Strings(entries)
	digest := sha256.Sum256([]byte(strings.Join(entries, "\n") + "\n"))
	return hex.EncodeToString(digest[:])
}

func agentAutoremoveBusy(ctx context.Context, tx *sql.Tx,
	id string, now time.Time) (bool, error) {
	var busy bool
	err := tx.QueryRowContext(ctx, `SELECT
        EXISTS(SELECT 1 FROM hma_agents
            WHERE id=? AND apt_autoremove_active=1)
        OR EXISTS(SELECT 1 FROM hma_agent_apt_autoremove
            WHERE agent_id=? AND
            (status='sent' OR (status='pending' AND requested_at>?)))`,
		id, id, now.Unix()-int64(autoremoveTTL.Seconds())).Scan(&busy)
	return busy, err
}

func RequestAgentAPTAutoremove(ctx context.Context, db *sql.DB,
	id, name, digest string, now time.Time, confirmManagerHost bool) (string, error) {
	if !cleanupDigestPattern.MatchString(digest) {
		return "", ErrAgentAPTNotReady
	}
	return requestAgentAPTWrite(ctx, db, id, name, now, confirmManagerHost, digest, "")
}

func queueAgentAutoremoveTx(ctx context.Context, tx *sql.Tx,
	id, operation, digest string, now time.Time) error {

	var capable bool
	var seen, observed int64
	var raw sql.NullString

	err := tx.QueryRowContext(ctx, `SELECT a.apt_autoremove_capable,
        a.seen_at,i.last_attempt_at,i.autoremove_json
        FROM hma_agents a JOIN hma_agent_apt_inventory i ON i.agent_id=a.id
        WHERE a.id=? AND i.status='ok'`, id).
		Scan(&capable, &seen, &observed, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAgentAPTNotReady
	}
	if err != nil {
		return err
	}

	offline, err := ReadAgentOfflineSeconds(ctx, tx)
	if err != nil {
		return err
	}

	if !capable || !raw.Valid || seen <= 0 ||
		seen > now.Unix() || now.Unix()-seen >= offline ||
		observed <= 0 || observed > now.Unix() ||
		now.Unix()-observed > 6*3600 {
		return ErrAgentAPTNotReady
	}

	if err := validateAutoremoveObservation(ctx, tx, id, digest, observed, raw, now); err != nil {
		return err
	}

	var installing bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
        SELECT 1 FROM hma_agent_apt_install
        WHERE agent_id=? AND status='pending')`, id).Scan(&installing); err != nil {
		return err
	}
	if installing {
		return ErrAgentAPTBusy
	}

	_, err = tx.ExecContext(ctx, `INSERT INTO hma_agent_apt_autoremove
        (agent_id,operation_id,plan_digest,requested_at,status)
        VALUES(?,?,?,?,'pending')
        ON CONFLICT(agent_id) DO UPDATE SET
            operation_id=excluded.operation_id,
            plan_digest=excluded.plan_digest,
            requested_at=excluded.requested_at,
            status='pending',sent_at=0,finished_at=0`,
		id, operation, digest, now.Unix())
	return err
}

// Check collection time as well as reception time: a late report must
// not reopen a plan observed before a previous maintenance operation.
func validateAutoremoveObservation(ctx context.Context, tx *sql.Tx, id, digest string,
	observed int64, raw sql.NullString, now time.Time) error {
	var report AgentAPTSimulationReport
	if !raw.Valid || observed <= 0 || observed > now.Unix() || now.Unix()-observed > 6*3600 ||
		json.Unmarshal([]byte(raw.String), &report) != nil || autoremovePlanDigest(&report) != digest ||
		report.CheckedAt == nil || report.CheckedAt.Unix() > now.Unix() ||
		now.Unix()-report.CheckedAt.Unix() > 6*3600 {
		return ErrAgentAPTNotReady
	}
	var previous int64
	if err := tx.QueryRowContext(ctx, `SELECT MAX(a.apt_autoremove_after,
        COALESCE((SELECT finished_at FROM hma_agent_apt_autoremove WHERE agent_id=?),0),
        COALESCE((SELECT finished_at FROM hma_agent_apt_install WHERE agent_id=?),0),
        COALESCE((SELECT finished_at FROM hma_agent_apt_refresh WHERE agent_id=?),0))
        FROM hma_agents a WHERE a.id=?`,
		id, id, id, id).Scan(&previous); err != nil {
		return err
	}
	if observed <= previous || report.CheckedAt.Unix() <= previous {
		return ErrAgentAPTNotReady
	}
	return nil
}

// Consume the authorization atomically, before returning it to an Agent.
func TakeAgentAPTAutoremove(ctx context.Context, db *sql.DB,
	id string, now time.Time) (operation, digest string, err error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()
	var observed int64
	var raw sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT c.operation_id,c.plan_digest,
        COALESCE(i.last_attempt_at,0),i.autoremove_json
        FROM hma_agent_apt_autoremove c JOIN hma_agents a ON a.id=c.agent_id
        LEFT JOIN hma_agent_apt_inventory i ON i.agent_id=a.id AND i.status='ok'
        WHERE c.agent_id=? AND c.status='pending' AND c.requested_at>? AND c.requested_at<=?
        AND a.apt_autoremove_capable=1 AND a.apt_autoremove_active=0`,
		id, now.Add(-autoremoveTTL).Unix(), now.Unix()).Scan(&operation, &digest, &observed, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	if err := validateAutoremoveObservation(ctx, tx, id, digest, observed, raw, now); err != nil {
		if !errors.Is(err, ErrAgentAPTNotReady) {
			return "", "", err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE hma_agent_apt_autoremove
            SET status='unknown',finished_at=? WHERE agent_id=? AND status='pending'`, now.Unix(), id); err != nil {
			return "", "", err
		}
		return "", "", tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `UPDATE hma_agent_apt_autoremove
        SET status='sent',sent_at=? WHERE agent_id=? AND status='pending'`, now.Unix(), id); err != nil {
		return "", "", err
	}
	if err := tx.Commit(); err != nil {
		return "", "", err
	}
	return operation, digest, nil
}

// Run before opening HTTPS on startup, including after restoration.
// Already delivered orders can never return to pending.
func InvalidateAgentAPTAutoremove(ctx context.Context, db *sql.DB,
	now time.Time) error {

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `UPDATE hma_agent_apt_autoremove
        SET status='unknown',finished_at=?
        WHERE status='pending'`, now.Unix()); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE hma_agents SET apt_autoremove_capable=0, apt_refresh_capable=0`); err != nil {
		return err
	}
	// A restart invalidates historical observations, even if a report
	// collected before startup is received later.
	if _, err := tx.ExecContext(ctx, `UPDATE hma_agents SET apt_autoremove_after=?`, now.Unix()); err != nil {
		return err
	}
	// Request a new read only where cleanup observations or orders existed.
	if _, err := tx.ExecContext(ctx, `INSERT INTO hma_agent_apt_read_requests(agent_id,generation)
        SELECT a.id,? FROM hma_agents a WHERE EXISTS(SELECT 1 FROM hma_agent_apt_inventory i WHERE i.agent_id=a.id AND i.autoremove_json IS NOT NULL)
        OR EXISTS(SELECT 1 FROM hma_agent_apt_autoremove c WHERE c.agent_id=a.id)
        ON CONFLICT(agent_id) DO UPDATE SET generation=excluded.generation`, now.UnixNano()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE hma_agent_apt_inventory SET autoremove_json=NULL`); err != nil {
		return err
	}
	return tx.Commit()
}

func ObserveAgentAPTAutoremove(ctx context.Context, db *sql.DB,
	id string, capable bool, active string, now time.Time) (bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE hma_agents
        SET apt_autoremove_capable=?, apt_autoremove_active=CASE
        WHEN ?='1' THEN 1 WHEN ?='0' THEN 0 ELSE apt_autoremove_active END
        WHERE id=?`, capable, active, active, id); err != nil {
		return false, err
	}
	cutoff := now.Add(-autoremoveTTL).Unix()
	if _, err := tx.ExecContext(ctx, `UPDATE hma_agent_apt_autoremove
        SET status='unknown',finished_at=?
        WHERE agent_id=? AND status='pending' AND requested_at<=?`,
		now.Unix(), id, cutoff); err != nil {
		return false, err
	}
	// An unanswered delivery is never resent. Only an explicit idle report
	// from a compatible Agent can release it after the delivery timeout.
	if capable && active == "0" {
		res, err := tx.ExecContext(ctx, `UPDATE hma_agent_apt_autoremove
            SET status='unknown',finished_at=?
            WHERE agent_id=? AND status='sent' AND sent_at<=?`, now.Unix(), id, cutoff)
		if err != nil {
			return false, err
		}
		count, err := res.RowsAffected()
		if err != nil {
			return false, err
		}
		if count > 0 {
			if err := invalidateAPTAfterCleanup(ctx, tx, id, now); err != nil {
				return false, err
			}
		}
	}
	busy, err := agentAutoremoveBusy(ctx, tx, id, now)
	if err != nil {
		return false, err
	}
	return busy, tx.Commit()
}

func ReadAgentAPTAutoremove(ctx context.Context, db *sql.DB,
	id string, now time.Time) (AgentAPTInstallState, error) {
	var state AgentAPTInstallState
	var active bool
	err := db.QueryRowContext(ctx, `SELECT COALESCE(c.operation_id,''),
        COALESCE(c.status,'not_requested'), COALESCE(c.requested_at,0),
        COALESCE(c.finished_at,0),a.apt_autoremove_capable,a.apt_autoremove_active
        FROM hma_agents a LEFT JOIN hma_agent_apt_autoremove c
        ON c.agent_id=a.id WHERE a.id=?`, id).Scan(&state.OperationID, &state.Status,
		&state.RequestedAt, &state.FinishedAt, &state.Capable, &active)
	if active {
		state.Capable = false
		if state.Status != "pending" && state.Status != "sent" {
			state.Status = "unknown"
		}
	}
	if state.Status == "pending" && state.RequestedAt <= now.Add(-autoremoveTTL).Unix() {
		state.Status = "unknown"
	}
	return state, err
}

func invalidateAPTAfterCleanup(ctx context.Context, tx *sql.Tx, id string, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `UPDATE hma_agents SET apt_autoremove_after=MAX(apt_autoremove_after,?) WHERE id=?`, now.Unix(), id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE hma_agent_apt_inventory
        SET autoremove_json=NULL WHERE agent_id=?`, id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM hma_agent_apt_simulation WHERE agent_id=?`, id)
	return err
}

func SaveAgentAPTAutoremoveResult(ctx context.Context, db *sql.DB,
	id string, digest []byte, op, status string, now time.Time) (bool, bool, error) {
	if db == nil || id == "" || len(digest) != 32 || len(op) != 22 ||
		(status != "success" && status != "failed" && status != "unknown") {
		return false, false, errors.New("invalid cleanup result")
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
	var previous string
	err = tx.QueryRowContext(ctx, `SELECT status FROM hma_agent_apt_autoremove
        WHERE agent_id=? AND operation_id=?`, id, op).Scan(&previous)
	// Obsolete receipts after a restore never recreate an authorization.
	if errors.Is(err, sql.ErrNoRows) {
		if err := invalidateAPTAfterCleanup(ctx, tx, id, now); err != nil {
			return false, false, err
		}
		return true, false, tx.Commit()
	}
	if err != nil {
		return false, false, err
	}
	if previous != "sent" {
		if previous == "unknown" && status != "unknown" {
			if err := invalidateAPTAfterCleanup(ctx, tx, id, now); err != nil {
				return false, false, err
			}
			return true, false, tx.Commit()
		}
		return true, previous != status && previous != "unknown", nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE hma_agent_apt_autoremove
        SET status=?,finished_at=? WHERE agent_id=? AND operation_id=? AND status='sent'`,
		status, now.Unix(), id, op); err != nil {
		return false, false, err
	}
	if err := invalidateAPTAfterCleanup(ctx, tx, id, now); err != nil {
		return false, false, err
	}
	return true, false, tx.Commit()
}
