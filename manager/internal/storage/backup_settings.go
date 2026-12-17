package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

type BackupSettings struct {
	Enabled bool `json:"enabled"`
	Hour    int  `json:"hour"`
	Minute  int  `json:"minute"`
}

func DefaultBackupSettings() BackupSettings {
	return BackupSettings{
		Enabled: true,
		Hour:    3,
		Minute:  0,
	}
}

func InitBackupSettingsSchema(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return errors.New("nil database")
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, err = tx.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS backup_settings (
			id INTEGER PRIMARY KEY CHECK(id = 1),
			enabled INTEGER NOT NULL CHECK(enabled IN (0, 1)),
			hour INTEGER NOT NULL CHECK(hour BETWEEN 0 AND 23),
			minute INTEGER NOT NULL CHECK(minute BETWEEN 0 AND 59)
		) STRICT
	`)
	if err != nil {
		return err
	}

	var obsolete int

	err = tx.QueryRowContext(ctx, `
        SELECT COUNT(*)
        FROM pragma_table_info('backup_settings')
        WHERE name = 'retention_days'
    `).Scan(&obsolete)

	if err != nil {
		return err
	}

	if obsolete != 0 {
		if _, err := tx.ExecContext(ctx, `
            ALTER TABLE backup_settings
            DROP COLUMN retention_days
        `); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func ReadBackupSettings(ctx context.Context, db *sql.DB) (BackupSettings, error) {
	if db == nil {
		return BackupSettings{}, errors.New("nil database")
	}

	var settings BackupSettings
	var enabled int

	err := db.QueryRowContext(ctx, `
		SELECT enabled, hour, minute
		FROM backup_settings WHERE id = 1
	`).Scan(
		&enabled,
		&settings.Hour,
		&settings.Minute,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return DefaultBackupSettings(), nil
	}
	if err != nil {
		return BackupSettings{}, fmt.Errorf("read backup settings: %w", err)
	}

	settings.Enabled = enabled == 1
	return settings, nil
}

// SaveBackupSettings validates and persists the Manager backup preferences.
func SaveBackupSettings(
	ctx context.Context,
	db *sql.DB,
	settings BackupSettings,
) error {
	if db == nil {
		return errors.New("nil database")
	}
	if settings.Hour < 0 || settings.Hour > 23 ||
		settings.Minute < 0 || settings.Minute > 59 {
		return errors.New("invalid backup settings")
	}

	enabled := 0
	if settings.Enabled {
		enabled = 1
	}

	_, err := db.ExecContext(ctx, `
		INSERT INTO backup_settings
			(id, enabled, hour, minute)
		VALUES (1, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			enabled = excluded.enabled,
			hour = excluded.hour,
			minute = excluded.minute
	`, enabled, settings.Hour, settings.Minute)
	if err != nil {
		return fmt.Errorf("save backup settings: %w", err)
	}
	return nil
}
