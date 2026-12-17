package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"hma-next/internal/manager"
	"hma-next/internal/storage"
)

// runResetAdminCommand only operates on an existing, regular SQLite file.
// Passwords are read from a terminal, never from arguments or environment.
func runResetAdminCommand(ctx context.Context, output io.Writer, databasePath, username string, readPassword initAdminPasswordReader) error {
	if ctx == nil || output == nil || readPassword == nil {
		return errors.New("reset administrator: missing dependency")
	}
	if !initAdminUsernamePattern.MatchString(username) {
		return errors.New("reset administrator: invalid username")
	}
	info, err := os.Lstat(databasePath)
	if err != nil {
		return fmt.Errorf("reset administrator: inspect database: %w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("reset administrator: database must be a regular file")
	}
	db, err := storage.OpenSQLite(databasePath)
	if err != nil {
		return fmt.Errorf("reset administrator: open database: %w", err)
	}
	defer db.Close()
	// Fail before requesting a new password if the account does not exist.
	if _, err := storage.NewAdminUserStore(db).FindByUsername(ctx, username); err != nil {
		return fmt.Errorf("reset administrator: find existing account: %w", err)
	}
	first, err := readPassword("New administrator password: ")
	if err != nil {
		return fmt.Errorf("reset administrator: password input failed: %w", err)
	}
	defer clearInitAdminBytes(first)
	second, err := readPassword("Confirm administrator password: ")
	if err != nil {
		return fmt.Errorf("reset administrator: confirmation failed: %w", err)
	}
	defer clearInitAdminBytes(second)
	if subtle.ConstantTimeCompare(first, second) != 1 {
		return errors.New("reset administrator: passwords do not match")
	}
	hash, err := manager.HashAdminPassword(string(first))
	if err != nil {
		return fmt.Errorf("reset administrator: %w", err)
	}
	if err := storage.ResetAdministratorPassword(ctx, db, username, hash, time.Now().UTC()); err != nil {
		return err
	}
	_, err = io.WriteString(output, "Administrator password updated; existing sessions revoked.\n")
	return err
}
