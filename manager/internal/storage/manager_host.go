package storage

import (
	"context"
	"database/sql"
	"errors"
)

// An empty ID means that no Manager host has been designated.
func ReadManagerHostID(ctx context.Context, db *sql.DB) (string, error) {
	var id string
	err := db.QueryRowContext(ctx, `
        SELECT agent_id FROM manager_host_settings WHERE id = 1
    `).Scan(&id)

	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

var ErrManagerHostConfirmation = errors.New("Manager host confirmation required or changed")

// Check the confirmed role in the same transaction that queues maintenance.
func checkManagerHostConfirmation(ctx context.Context, tx *sql.Tx, id string, confirmed bool) error {
	var isHost bool
	err := tx.QueryRowContext(ctx, `
        SELECT EXISTS(
            SELECT 1 FROM manager_host_settings
            WHERE agent_id = ?
        )
    `, id).Scan(&isHost)

	if err != nil {
		return err
	}
	if isHost != confirmed {
		return ErrManagerHostConfirmation
	}
	return nil
}

// FindManagerHostByBootFingerprint returns the unique Agent reporting
// the current Manager boot fingerprint. Missing or ambiguous matches
// remain unidentified.
func FindManagerHostByBootFingerprint(
	ctx context.Context,
	db interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	},
	fingerprint string,
) (string, error) {
	if fingerprint == "" {
		return "", nil
	}

	var id string
	err := db.QueryRowContext(ctx, `
		SELECT CASE
			WHEN COUNT(*)=1 THEN MIN(agent_id)
			ELSE ''
		END
		FROM hma_agent_system
		WHERE boot_fingerprint=?
	`, fingerprint).Scan(&id)

	return id, err
}

// ReconcileManagerHost synchronizes the stored host designation with
// the unique Agent matching the current Manager boot fingerprint.
func ReconcileManagerHost(
	ctx context.Context,
	db *sql.DB,
	fingerprint string,
) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := reconcileManagerHost(ctx, tx, fingerprint); err != nil {
		return err
	}

	return tx.Commit()
}

// Keep detection and designation in the same transaction.
func reconcileManagerHost(
	ctx context.Context,
	tx *sql.Tx,
	fingerprint string,
) error {
	id, err := FindManagerHostByBootFingerprint(
		ctx, tx, fingerprint,
	)
	if err != nil {
		return err
	}

	if id == "" {
		_, err := tx.ExecContext(ctx, `
			DELETE FROM manager_host_settings
			WHERE id=1
		`)
		return err
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO manager_host_settings (id,agent_id)
		VALUES(1,?)
		ON CONFLICT(id) DO UPDATE SET
			agent_id=excluded.agent_id
		WHERE manager_host_settings.agent_id<>excluded.agent_id
	`, id)

	return err
}
