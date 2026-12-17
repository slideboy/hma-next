package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"hma-next/internal/storage"
)

// validateManagerDatabasePath ensures that read-only inspection and the
// existing writable SQLite opener refer to the same filesystem database.
func validateManagerDatabasePath(path string) error {
	if strings.TrimSpace(path) == "" ||
		path == ":memory:" ||
		strings.Contains(path, "?") ||
		strings.HasPrefix(path, "file:") {
		return errors.New("unsupported SQLite database path")
	}

	return nil
}

// prepareManagerMigration runs before any application schema migration.
// An existing database must be backed up before initializing a different
// Manager version. A pending migration retains its original backup.
func prepareManagerMigration(
	ctx context.Context,
	dbPath, certPath, keyPath, backupDir, version string,
) error {
	if ctx == nil || version == "" ||
		strings.TrimSpace(version) != version {
		return errors.New("invalid Manager migration context or version")
	}

	if err := validateManagerDatabasePath(dbPath); err != nil {
		return fmt.Errorf("Manager migration: %w", err)
	}

	exists, state, err := storage.ReadManagerVersionState(ctx, dbPath)
	if err != nil {
		return fmt.Errorf("Manager migration: %w", err)
	}

	if !exists {
		return nil
	}

	if state.PendingVersion != "" &&
		state.PendingVersion != version {
		return fmt.Errorf(
			"Manager migration: unfinished migration to %q; cannot initialize %q",
			state.PendingVersion,
			version,
		)
	}

	if state.PendingVersion == "" &&
		state.InitializedVersion == version {
		return nil
	}

	if strings.TrimSpace(backupDir) == "" {
		return errors.New("Manager migration: backup directory is required")
	}

	tlsDir := filepath.Dir(certPath)

	if err := verifyMigrationTLS(certPath, keyPath); err != nil {
		return fmt.Errorf("Manager migration: %w", err)
	}

	if state.PendingVersion != "" {
		archive := filepath.Join(backupDir, state.MigrationBackup)

		if err := verifyMigrationBackup(
			ctx,
			archive,
			tlsDir,
			state.InitializedVersion,
		); err != nil {
			return fmt.Errorf(
				"Manager migration: original backup validation failed: %w",
				err,
			)
		}

		// The original pre-migration archive remains authoritative.
		return nil
	}

	var suffix [16]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return fmt.Errorf("Manager migration: generate backup name: %w", err)
	}

	name := fmt.Sprintf(
		"hma-before-migration-%s-%s.tar.gz",
		time.Now().UTC().Format("20060102-150405"),
		hex.EncodeToString(suffix[:]),
	)

	archive := filepath.Join(backupDir, name)

	if err := runFullBackup(ctx, dbPath, tlsDir, archive); err != nil {
		return fmt.Errorf(
			"Manager migration: required backup failed: %w",
			err,
		)
	}

	// runFullBackup synchronizes the archive itself. Synchronize its
	// directory before recording the archive reference in SQLite.
	if err := syncMigrationBackupDirectory(backupDir); err != nil {
		return fmt.Errorf("Manager migration: sync backup directory: %w", err)
	}

	db, err := storage.OpenSQLite(dbPath)
	if err != nil {
		return fmt.Errorf("Manager migration: open metadata database: %w", err)
	}
	defer db.Close()

	state.PendingVersion = version
	state.MigrationBackup = name

	if err := storage.SaveManagerVersionState(ctx, db, state); err != nil {
		return fmt.Errorf("Manager migration: record pending state: %w", err)
	}

	return nil
}

func syncMigrationBackupDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()

	return dir.Sync()
}

// verifyMigrationTLS checks that the active identity can be preserved
// by the existing native full-backup format. It never generates TLS files.
func verifyMigrationTLS(certPath, keyPath string) error {
	if strings.TrimSpace(certPath) == "" ||
		strings.TrimSpace(keyPath) == "" {
		return errors.New("migration TLS paths are required")
	}

	certPresent, err := regularFilePresent(certPath)
	if err != nil {
		return err
	}

	keyPresent, err := regularFilePresent(keyPath)
	if err != nil {
		return err
	}

	if certPresent != keyPresent {
		return errors.New("incomplete TLS identity; migration refused")
	}

	tlsDir := filepath.Dir(certPath)

	// A native restore publishes only the local public certificate
	// and the local certificate/private-key bundle.
	// Existing external PEM paths cannot be restored by that format,
	// even when their certificates match the native identity.
	if certPresent {
		certName := filepath.Base(certPath)
		keyName := filepath.Base(keyPath)

		if filepath.Dir(keyPath) != tlsDir ||
			(certName != localTLSPublicName &&
				certName != localTLSBundleName) ||
			keyName != localTLSBundleName {
			return errors.New(
				"externally supplied TLS paths cannot be preserved by native backup",
			)
		}
	}

	cert, err := readBackupTLSFile(
		filepath.Join(tlsDir, localTLSPublicName),
		false,
	)
	if err != nil {
		return err
	}

	bundle, err := readBackupTLSFile(
		filepath.Join(tlsDir, localTLSBundleName),
		true,
	)
	if err != nil {
		return err
	}

	native, err := tls.X509KeyPair(cert, bundle)
	if err != nil {
		return err
	}

	var active tls.Certificate

	if certPresent {
		active, err = tls.LoadX509KeyPair(certPath, keyPath)
	} else {
		if filepath.Dir(keyPath) != tlsDir {
			return errors.New("native TLS paths must share a directory")
		}
		active, err = tls.X509KeyPair(bundle, bundle)
	}

	if err != nil {
		return err
	}

	if !reflect.DeepEqual(native.Certificate, active.Certificate) {
		return errors.New(
			"active TLS identity cannot be preserved by native backup",
		)
	}

	return nil
}

// verifyMigrationBackup reuses the full restore validator in isolated
// temporary directories. The live database and TLS files are untouched.
func verifyMigrationBackup(
	ctx context.Context,
	archive, liveTLSDir, expectedVersion string,
) error {
	info, err := os.Lstat(archive)
	if err != nil {
		return err
	}

	if !info.Mode().IsRegular() ||
		info.Mode().Perm() != 0600 {
		return errors.New("migration backup must be a private regular file")
	}

	root, err := os.MkdirTemp(
		filepath.Dir(archive),
		".hma-migration-check-",
	)
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)

	dataDir := filepath.Join(root, "data")
	tlsDir := filepath.Join(root, "tls")

	for _, dir := range []string{dataDir, tlsDir} {
		if err := os.Mkdir(dir, 0700); err != nil {
			return err
		}
	}

	if err := runFullRestore(
		ctx,
		archive,
		dataDir,
		tlsDir,
	); err != nil {
		return err
	}

	exists, state, err := storage.ReadManagerVersionState(
		ctx,
		filepath.Join(dataDir, "hma.db"),
	)
	if err != nil {
		return err
	}

	if !exists ||
		state.InitializedVersion != expectedVersion ||
		state.PendingVersion != "" {
		return errors.New("migration backup has unexpected version state")
	}

	// The archive must preserve the same persistent local TLS identity.
	for _, name := range []string{
		localTLSPublicName,
		localTLSBundleName,
	} {
		saved, err := os.ReadFile(filepath.Join(tlsDir, name))
		if err != nil {
			return err
		}

		current, err := os.ReadFile(filepath.Join(liveTLSDir, name))
		if err != nil {
			return err
		}

		if !reflect.DeepEqual(saved, current) {
			return errors.New("migration backup TLS identity differs from live identity")
		}
	}

	return nil
}
