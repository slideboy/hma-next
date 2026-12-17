package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// RevokeAgentPairing invalidates only an unused code owned by the
// requesting administrator. It never removes an enrolled Agent.
func RevokeAgentPairing(ctx context.Context, db *sql.DB, codeHash []byte, adminID string, now time.Time) (string, error) {
	if db == nil || len(codeHash) != 32 || adminID == "" {
		return "", errors.New("invalid Agent pairing revocation inputs")
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	timestamp := now.UTC().Unix()

	result, err := tx.ExecContext(ctx, `
        DELETE FROM hma_agent_pairings
        WHERE code_hash=? AND issued_by=? AND expires_at>?
    `, codeHash, adminID, timestamp)
	if err != nil {
		return "", err
	}

	count, err := result.RowsAffected()
	if err != nil {
		return "", err
	}

	status := "unavailable"

	if count == 1 {
		status = "revoked"
	} else {
		// Enrollment may have consumed the code before revocation.
		// A receipt exists even before the Agent's first heartbeat.
		var consumed bool

		err = tx.QueryRowContext(ctx, `
            SELECT EXISTS(
                SELECT 1 FROM hma_agent_pairing_receipts
                WHERE code_hash=? AND issued_by=? AND expires_at>?
            )
        `, codeHash, adminID, timestamp).Scan(&consumed)
		if err != nil {
			return "", err
		}

		if consumed {
			status = "consumed"
		}
	}

	if err := tx.Commit(); err != nil {
		return "", err
	}

	return status, nil
}
