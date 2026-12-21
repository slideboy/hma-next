package storage

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"time"
)

var ErrAgentAPTUnsupported = errors.New("APT maintenance requires Debian")

// Only the already authenticated heartbeat may persist this advertisement.
func SetAgentAPTRefreshCapable(ctx context.Context, db *sql.DB, id string, capable bool) error {
	_, err := db.ExecContext(ctx, `UPDATE hma_agents SET apt_refresh_capable=? WHERE id=?`, capable, id)
	return err
}

// IsDebianAPTDisplay is a secondary scope check on the authenticated display
// identity. The Agent and root helpers check the native OS identity; a display
// label alone never authorizes maintenance.
func IsDebianAPTDisplay(name string) bool {
	return name == "Debian GNU/Linux" || strings.HasPrefix(name, "Debian GNU/Linux ")
}

// RequestAgentAPTRefresh records one pending operation per capable Debian Agent.
// Repeated requests return the same operation ID until the result is recorded.
func RequestAgentAPTRefresh(ctx context.Context, db *sql.DB, id string, now time.Time) (string, error) {
	if db == nil || id == "" {
		return "", errors.New("invalid APT refresh request")
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	nextID := base64.RawURLEncoding.EncodeToString(random[:])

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

	if busy, err := agentAutoremoveBusy(ctx, tx, id, now); err != nil {
		return "", err
	} else if busy {
		return "", ErrAgentAPTBusy
	}
	var installing int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM hma_agent_apt_install WHERE agent_id=? AND status='pending'`, id).Scan(&installing); err != nil {
		return "", err
	}
	if installing > 0 {
		return "", ErrAgentAPTBusy
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM hma_agent_reboot
      WHERE agent_id=? AND status IN ('pending','accepted')`, id).Scan(&installing); err != nil {
		return "", err
	}
	if installing > 0 {
		return "", ErrAgentAPTBusy
	}
	var osName sql.NullString
	var seen int64
	var capable bool
	err = tx.QueryRowContext(ctx, `SELECT s.os,a.seen_at,a.apt_refresh_capable FROM hma_agents a
        LEFT JOIN hma_agent_system s ON s.agent_id=a.id WHERE a.id=?`, id).Scan(&osName, &seen, &capable)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrAgentNotFound
	}
	if err != nil {
		return "", err
	}
	if !osName.Valid || !IsDebianAPTDisplay(osName.String) {
		return "", ErrAgentAPTUnsupported
	}
	if waiting, err := aptReleaseAwaitingRead(ctx, tx, id); err != nil {
		return "", err
	} else if waiting {
		return "", ErrAgentAPTNotReady
	}
	if !capable || seen <= 0 || seen > now.Unix() || now.Unix()-seen > 90 {
		return "", ErrAgentAPTNotReady
	}
	var stopping bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM hma_agent_stop_requests WHERE agent_id=?)`, id).Scan(&stopping); err != nil {
		return "", err
	}
	if stopping {
		return "", ErrAgentAPTBusy
	}
	if err := checkFleetMaintenanceGuard(ctx, tx, id, now, false); err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO hma_agent_apt_refresh
        (agent_id,operation_id,requested_at,status) VALUES(?,?,?,'pending')
        ON CONFLICT(agent_id) DO UPDATE SET
        operation_id=excluded.operation_id,
        requested_at=excluded.requested_at,
        status='pending', finished_at=0
        WHERE hma_agent_apt_refresh.status<>'pending'`, id, nextID, now.UTC().Unix())
	if err != nil {
		return "", err
	}
	var operationID string
	if err := tx.QueryRowContext(ctx, `SELECT operation_id FROM hma_agent_apt_refresh WHERE agent_id=?`, id).Scan(&operationID); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return operationID, nil
}

// PendingAgentAPTRefresh is called only after the Agent heartbeat is authenticated.
func PendingAgentAPTRefresh(ctx context.Context, db *sql.DB, id string) (string, bool, error) {
	if db == nil || id == "" {
		return "", false, errors.New("invalid pending APT refresh lookup")
	}
	var operationID string
	err := db.QueryRowContext(ctx, `SELECT operation_id FROM hma_agent_apt_refresh
        WHERE agent_id=? AND status='pending'`, id).Scan(&operationID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return operationID, true, nil
}

// SaveAgentAPTRefreshResult records the final outcome only for the matching
// authenticated Agent and operation ID. A duplicate identical outcome is OK;
// a changed outcome or an obsolete operation ID is a conflict.
func SaveAgentAPTRefreshResult(ctx context.Context, db *sql.DB, id string, digest []byte, operationID, status string, now time.Time) (valid, conflict bool, err error) {
	if db == nil || len(digest) != 32 || id == "" || len(operationID) != 22 ||
		(status != "success" && status != "failed" && status != "unknown") {
		return false, false, errors.New("invalid APT refresh result")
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
	if len(stored) != 32 || subtle.ConstantTimeCompare(stored, digest) != 1 {
		return false, false, nil
	}

	// First, accept an identical retransmission, even if the administrator
	// has since requested another operation. Receipt history is lightweight
	// and avoids losing an acknowledgement during a disconnected interval.
	var recordedStatus string
	var recordedAt int64
	err = tx.QueryRowContext(ctx, `SELECT status,finished_at FROM hma_agent_apt_refresh_receipts
        WHERE agent_id=? AND operation_id=?`, id, operationID).Scan(&recordedStatus, &recordedAt)
	if err == nil {
		if recordedStatus == "unknown" && status != recordedStatus {
			obsolete, err := obsoleteAPTUnknownReceipt(ctx, tx, id, recordedAt)
			return true, !obsolete, err
		}
		return true, recordedStatus != status, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, false, err
	}

	res, err := tx.ExecContext(ctx, `UPDATE hma_agent_apt_refresh
        SET status=?,finished_at=?
        WHERE agent_id=? AND operation_id=? AND status='pending'`,
		status, now.UTC().Unix(), id, operationID)
	if err != nil {
		return false, false, err
	}
	count, err := res.RowsAffected()
	if err != nil {
		return false, false, err
	}
	if count != 1 {
		obsolete, err := absentAPTResultAfterRestore(ctx, tx, id, "refresh", operationID)
		return true, !obsolete, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO hma_agent_apt_refresh_receipts
        (agent_id,operation_id,status,finished_at) VALUES(?,?,?,?)`,
		id, operationID, status, now.UTC().Unix()); err != nil {
		return false, false, err
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return true, false, nil
}

// AgentAPTRefreshState is the most recent request and its acknowledged outcome.
// A pending request may be queued, executing or awaiting its result.
type AgentAPTRefreshState struct {
	Capable     bool   `json:"capable"`
	Status      string `json:"status"`
	OperationID string `json:"operation_id,omitempty"`
	RequestedAt int64  `json:"requested_at,omitempty"`
	FinishedAt  int64  `json:"finished_at,omitempty"`
}

// ReadAgentAPTRefresh returns not_requested for a registered Agent with no request.
func ReadAgentAPTRefresh(ctx context.Context, db *sql.DB, id string) (AgentAPTRefreshState, error) {
	if db == nil || id == "" {
		return AgentAPTRefreshState{}, errors.New("invalid APT refresh lookup")
	}
	var operationID, status sql.NullString
	var requestedAt, finishedAt sql.NullInt64
	var capable bool
	err := db.QueryRowContext(ctx, `SELECT r.operation_id,r.status,r.requested_at,r.finished_at,a.apt_refresh_capable
        FROM hma_agents a LEFT JOIN hma_agent_apt_refresh r ON r.agent_id=a.id
        WHERE a.id=?`, id).Scan(&operationID, &status, &requestedAt, &finishedAt, &capable)
	if err != nil {
		return AgentAPTRefreshState{}, err
	}
	if !operationID.Valid {
		return AgentAPTRefreshState{Status: "not_requested", Capable: capable}, nil
	}
	return AgentAPTRefreshState{
		Status: status.String, OperationID: operationID.String, Capable: capable,
		RequestedAt: requestedAt.Int64, FinishedAt: finishedAt.Int64,
	}, nil
}
