package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"hma-next/internal/storage"
)

// runFullBackup makes a private, non-overwriting archive with a consistent
// SQLite snapshot and the persistent local TLS identity. It never writes to
// the active TLS directory or changes the live database schema.
func runFullBackup(ctx context.Context, dbPath, tlsDir, outputPath string) error {
	if ctx == nil || strings.TrimSpace(dbPath) == "" || strings.TrimSpace(tlsDir) == "" || strings.TrimSpace(outputPath) == "" {
		return errors.New("backup-full: -db, -tls-dir and -out are required")
	}
	if info, err := os.Lstat(outputPath); err == nil {
		_ = info
		return errors.New("backup-full: output already exists; refusing to overwrite")
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("backup-full: inspect output: %w", err)
	}

	// Read and validate the TLS files once, so the archived bytes are the ones
	// that were checked. No symlinks, missing files or exposed private keys.
	certPath := filepath.Join(tlsDir, localTLSPublicName)
	keyPath := filepath.Join(tlsDir, localTLSBundleName)
	cert, err := readBackupTLSFile(certPath, false)
	if err != nil {
		return err
	}
	bundle, err := readBackupTLSFile(keyPath, true)
	if err != nil {
		return err
	}
	if _, err := tls.X509KeyPair(cert, bundle); err != nil {
		return fmt.Errorf("backup-full: certificate and private key do not match: %w", err)
	}

	// All staging is private and deliberately outside the live data volume.
	// The destination parent directory must already exist and be writable.
	outDir := filepath.Dir(outputPath)
	stageDir, err := os.MkdirTemp(outDir, ".hma-full-stage-*")
	if err != nil {
		return fmt.Errorf("backup-full: create temporary directory: %w", err)
	}
	defer os.RemoveAll(stageDir)
	if err := os.Chmod(stageDir, 0700); err != nil {
		return fmt.Errorf("backup-full: restrict temporary directory: %w", err)
	}
	snapshotPath := filepath.Join(stageDir, "hma.db")
	if err := storage.BackupSQLite(ctx, dbPath, snapshotPath); err != nil {
		return fmt.Errorf("backup-full: %w", err)
	}

	archive, err := os.CreateTemp(outDir, ".hma-full-*.tar.gz")
	if err != nil {
		return fmt.Errorf("backup-full: create private archive: %w", err)
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	if err := archive.Chmod(0600); err != nil {
		return fmt.Errorf("backup-full: restrict archive: %w", err)
	}
	compressed := gzip.NewWriter(archive)
	writer := tar.NewWriter(compressed)
	if err := addBackupFile(writer, "hma.db", snapshotPath); err != nil {
		return err
	}
	if err := addBackupBytes(writer, localTLSPublicName, cert, 0644); err != nil {
		return err
	}
	if err := addBackupBytes(writer, localTLSBundleName, bundle, 0600); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("backup-full: finish archive: %w", err)
	}
	if err := compressed.Close(); err != nil {
		return fmt.Errorf("backup-full: finish compression: %w", err)
	}
	if err := archive.Sync(); err != nil {
		return fmt.Errorf("backup-full: sync archive: %w", err)
	}
	if err := archive.Close(); err != nil {
		return fmt.Errorf("backup-full: close archive: %w", err)
	}
	directory, err := os.Open(outDir)
	if err != nil {
		return fmt.Errorf("backup-full: open archive directory: %w", err)
	}
	defer directory.Close()

	return publishFullBackupArchive(
		archive.Name(), outputPath, directory.Sync,
	)
}

// Publish only a completed archive, without overwriting an
// existing destination. Success requires directory durability.
func publishFullBackupArchive(
	temporaryPath, outputPath string,
	syncDirectory func() error,
) error {
	// An atomic hard link refuses even a destination created concurrently.
	if err := os.Link(temporaryPath, outputPath); err != nil {
		return fmt.Errorf("backup-full: publish archive (destination must not exist): %w", err)
	}

	if err := syncDirectory(); err != nil {
		failure := fmt.Errorf(
			"backup-full: sync archive directory: %w", err,
		)

		// Roll back only the link created by this operation.
		// Do not report success or permit retention.
		if removeErr := os.Remove(outputPath); removeErr != nil {
			return errors.Join(
				failure,
				fmt.Errorf(
					"backup-full: rollback publication: %w",
					removeErr,
				),
			)
		}

		// Make the rollback durable as well.
		if syncErr := syncDirectory(); syncErr != nil {
			return errors.Join(
				failure,
				fmt.Errorf(
					"backup-full: sync publication rollback: %w",
					syncErr,
				),
			)
		}

		return failure
	}

	return nil
}

func readBackupTLSFile(path string, private bool) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("backup-full: inspect TLS file %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("backup-full: TLS file must be regular (no symlinks): %q", path)
	}
	if private && info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("backup-full: private TLS file %q must not be group/world accessible", path)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("backup-full: read TLS file %q: %w", path, err)
	}
	return content, nil
}

func addBackupFile(w *tar.Writer, name, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("backup-full: open snapshot: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("backup-full: stat snapshot: %w", err)
	}
	if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: info.Size(), Typeflag: tar.TypeReg}); err != nil {
		return fmt.Errorf("backup-full: write database header: %w", err)
	}
	if _, err := io.Copy(w, file); err != nil {
		return fmt.Errorf("backup-full: write database: %w", err)
	}
	return nil
}

func addBackupBytes(w *tar.Writer, name string, value []byte, mode int64) error {
	if err := w.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(value)), Typeflag: tar.TypeReg}); err != nil {
		return fmt.Errorf("backup-full: write TLS header: %w", err)
	}
	if _, err := io.Copy(w, bytes.NewReader(value)); err != nil {
		return fmt.Errorf("backup-full: write TLS file: %w", err)
	}
	return nil
}
