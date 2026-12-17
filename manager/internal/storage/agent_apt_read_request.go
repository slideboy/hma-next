package storage

import (
	"context"
	"database/sql"
	"errors"
)

// RequestAgentAPTReadsAfterRestore records one pending read
// for every restored Agent, including disconnected Agents.
func RequestAgentAPTReadsAfterRestore(
	ctx context.Context,
	db *sql.DB,
	generation int64,
) error {
	if db == nil || generation <= 0 {
		return errors.New("invalid restored APT read generation")
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := requestAgentAPTReadsTx(ctx, tx, generation); err != nil {
		return err
	}
	return tx.Commit()
}

func requestAgentAPTReadsTx(ctx context.Context, tx *sql.Tx, generation int64) error {
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM hma_agent_apt_read_requests",
	); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO hma_agent_apt_read_requests
		    (agent_id, generation)
		SELECT id, ? FROM hma_agents
	`, generation); err != nil {
		return err
	}

	return nil
}

// ReadAgentAPTReadRequest returns zero when no read is pending.
func ReadAgentAPTReadRequest(
	ctx context.Context,
	db *sql.DB,
	id string,
) (int64, error) {
	var generation int64

	err := db.QueryRowContext(ctx, `
		SELECT generation
		FROM hma_agent_apt_read_requests
		WHERE agent_id = ?
	`, id).Scan(&generation)

	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}

	return generation, err
}
