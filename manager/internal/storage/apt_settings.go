package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

type APTSettings struct {
	RefreshEnabled    bool `json:"refresh_enabled"`
	RefreshEveryHours int  `json:"refresh_every_hours"`
	ReadEveryHours    int  `json:"read_every_hours"`
}

func DefaultAPTSettings() APTSettings {
	return APTSettings{
		RefreshEnabled:    false,
		RefreshEveryHours: 24,
		ReadEveryHours:    6,
	}
}

func (s APTSettings) Valid() bool {
	switch s.RefreshEveryHours {
	case 6, 12, 24, 48:
	default:
		return false
	}

	switch s.ReadEveryHours {
	case 1, 3, 6:
		return true
	default:
		return false
	}
}

func InitAPTSettingsSchema(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return errors.New("nil database")
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Keep the historical CHECK constraint to avoid rebuilding the table.
	// The runtime policy and API only allow 1, 3 or 6 hours.
	_, err = tx.ExecContext(ctx, `
        CREATE TABLE IF NOT EXISTS apt_settings (
            id INTEGER PRIMARY KEY CHECK(id = 1),
            refresh_enabled INTEGER NOT NULL
                CHECK(refresh_enabled IN (0, 1)),
            refresh_every_hours INTEGER NOT NULL
                CHECK(refresh_every_hours IN (6, 12, 24, 48)),
            read_every_hours INTEGER NOT NULL
                CHECK(read_every_hours IN (1, 3, 6, 12, 24))
        ) STRICT
    `)
	if err != nil {
		return err
	}
	// Normalize legacy settings on every startup, including after restoration.
	if _, err := tx.ExecContext(ctx, `UPDATE apt_settings SET read_every_hours=6 WHERE read_every_hours IN (12, 24)`); err != nil {
		return err
	}
	return tx.Commit()
}

func ReadAPTSettings(ctx context.Context, db *sql.DB) (APTSettings, error) {
	if db == nil {
		return APTSettings{}, errors.New("nil database")
	}

	var settings APTSettings
	var enabled int

	err := db.QueryRowContext(ctx, `
        SELECT refresh_enabled, refresh_every_hours,
               CASE WHEN read_every_hours IN (12, 24) THEN 6 ELSE read_every_hours END
        FROM apt_settings WHERE id = 1
    `).Scan(
		&enabled,
		&settings.RefreshEveryHours,
		&settings.ReadEveryHours,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return DefaultAPTSettings(), nil
	}
	if err != nil {
		return APTSettings{}, fmt.Errorf("read APT settings: %w", err)
	}

	settings.RefreshEnabled = enabled == 1
	return settings, nil
}

func SaveAPTSettings(
	ctx context.Context,
	db *sql.DB,
	settings APTSettings,
) error {
	if db == nil {
		return errors.New("nil database")
	}
	if !settings.Valid() {
		return errors.New("invalid APT settings")
	}

	enabled := 0
	if settings.RefreshEnabled {
		enabled = 1
	}

	_, err := db.ExecContext(ctx, `
        INSERT INTO apt_settings
            (id, refresh_enabled, refresh_every_hours, read_every_hours)
        VALUES (1, ?, ?, ?)
        ON CONFLICT(id) DO UPDATE SET
            refresh_enabled = excluded.refresh_enabled,
            refresh_every_hours = excluded.refresh_every_hours,
            read_every_hours = excluded.read_every_hours
    `, enabled, settings.RefreshEveryHours, settings.ReadEveryHours)

	if err != nil {
		return fmt.Errorf("save APT settings: %w", err)
	}
	return nil
}
