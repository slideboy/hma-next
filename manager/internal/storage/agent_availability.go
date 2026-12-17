package storage

import (
	"context"
	"database/sql"
	"errors"
)

const DefaultAgentOfflineSeconds int64 = 60

func ValidAgentOfflineSeconds(seconds int64) bool {
	return seconds == 60 || seconds == 75 || seconds == 90
}

type agentAvailabilityReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func ReadAgentOfflineSeconds(ctx context.Context, db agentAvailabilityReader) (int64, error) {
	var seconds int64
	err := db.QueryRowContext(ctx, `
        SELECT offline_after_seconds
        FROM agent_availability_settings WHERE id = 1
    `).Scan(&seconds)

	if errors.Is(err, sql.ErrNoRows) {
		return DefaultAgentOfflineSeconds, nil
	}
	return seconds, err
}

func SaveAgentOfflineSeconds(ctx context.Context, db *sql.DB, seconds int64) error {
	if !ValidAgentOfflineSeconds(seconds) {
		return errors.New("invalid Agent offline delay")
	}

	_, err := db.ExecContext(ctx, `
        INSERT INTO agent_availability_settings
            (id, offline_after_seconds)
        VALUES (1, ?)
        ON CONFLICT(id) DO UPDATE SET
            offline_after_seconds = excluded.offline_after_seconds
    `, seconds)
	return err
}
