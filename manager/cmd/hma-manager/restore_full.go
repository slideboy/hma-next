package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// runFullRestore restores an E10-A archive into two existing, empty directories.
// A running Manager must not use these destinations. It never replaces a file.
func runFullRestore(ctx context.Context, archivePath, dataDir, tlsDir string) error {
	if ctx == nil || strings.TrimSpace(archivePath) == "" || strings.TrimSpace(dataDir) == "" || strings.TrimSpace(tlsDir) == "" {
		return errors.New("restore-full: -in, -data-dir and -tls-dir are required")
	}
	dataAbs, err := filepath.Abs(dataDir)
	if err != nil {
		return err
	}
	tlsAbs, err := filepath.Abs(tlsDir)
	if err != nil {
		return err
	}
	if dataAbs == tlsAbs {
		return errors.New("restore-full: data and TLS directories must differ")
	}
	for _, dir := range []string{dataAbs, tlsAbs} {
		info, e := os.Lstat(dir)
		if e != nil {
			return fmt.Errorf("restore-full: inspect destination: %w", e)
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("restore-full: destination must be a real directory: %s", dir)
		}
		f, e := os.Open(dir)
		if e != nil {
			return e
		}
		names, e := f.Readdirnames(1)
		f.Close()
		if e != nil && !errors.Is(e, io.EOF) {
			return e
		}
		if len(names) != 0 {
			return fmt.Errorf("restore-full: destination is not empty: %s", dir)
		}
	}
	info, err := os.Lstat(archivePath)
	if err != nil {
		return fmt.Errorf("restore-full: inspect archive: %w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("restore-full: archive must be a regular file, not a symlink")
	}
	file, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("restore-full: gzip: %w", err)
	}
	defer gz.Close()
	reader := tar.NewReader(restoreReader{ctx, gz})

	// Temporary files stay private and on the same filesystem as their targets.
	stages := map[string]string{}
	targets := map[string]string{
		"hma.db":           filepath.Join(dataAbs, "hma.db"),
		localTLSPublicName: filepath.Join(tlsAbs, localTLSPublicName),
		localTLSBundleName: filepath.Join(tlsAbs, localTLSBundleName),
	}
	defer func() {
		for _, p := range stages {
			_ = os.Remove(p)
		}
	}()
	const maxDB int64 = 20 << 30
	const maxTLS int64 = 1 << 20
	for {
		h, e := reader.Next()
		if errors.Is(e, io.EOF) {
			break
		}
		if e != nil {
			return fmt.Errorf("restore-full: read archive: %w", e)
		}
		target, ok := targets[h.Name]
		if !ok || h.Typeflag != tar.TypeReg || stages[h.Name] != "" {
			return fmt.Errorf("restore-full: unexpected, duplicate or unsafe entry %q", h.Name)
		}
		limit := maxTLS
		if h.Name == "hma.db" {
			limit = maxDB
		}
		if h.Size <= 0 || h.Size > limit {
			return fmt.Errorf("restore-full: invalid size for %q", h.Name)
		}
		tmp, e := os.CreateTemp(filepath.Dir(target), ".hma-restore-stage-*")
		if e != nil {
			return e
		}
		stages[h.Name] = tmp.Name()
		_, copyErr := io.CopyN(tmp, reader, h.Size)
		syncErr := tmp.Sync()
		closeErr := tmp.Close()
		if copyErr != nil {
			return fmt.Errorf("restore-full: extract %s: %w", h.Name, copyErr)
		}
		if syncErr != nil {
			return syncErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	// Drain gzip to validate its checksum even after the tar end marker.
	const maxPadding = 64 << 10
	n, err := io.Copy(io.Discard, io.LimitReader(
		restoreReader{ctx, gz}, maxPadding+1,
	))
	if err != nil {
		return fmt.Errorf("restore-full: damaged gzip stream: %w", err)
	}
	if n > maxPadding {
		return errors.New("restore-full: excessive archive padding")
	}
	if len(stages) != 3 {
		return errors.New("restore-full: archive must contain exactly hma.db and both TLS files")
	}

	// Integrity-check the staged database without touching the live data.
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(stages["hma.db"])+"?mode=ro")
	if err != nil {
		return fmt.Errorf("restore-full: open snapshot: %w", err)
	}
	var integrity string
	checkErr := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity)
	closeErr := db.Close()
	if checkErr != nil {
		return fmt.Errorf("restore-full: SQLite integrity check: %w", checkErr)
	}
	if closeErr != nil {
		return closeErr
	}
	if integrity != "ok" {
		return fmt.Errorf("restore-full: SQLite integrity: %s", integrity)
	}
	cert, err := os.ReadFile(stages[localTLSPublicName])
	if err != nil {
		return err
	}
	bundle, err := os.ReadFile(stages[localTLSBundleName])
	if err != nil {
		return err
	}
	if _, err := tls.X509KeyPair(cert, bundle); err != nil {
		return fmt.Errorf("restore-full: invalid TLS identity: %w", err)
	}

	// Recheck target paths before publishing. Hard links never overwrite.
	for _, name := range []string{"hma.db", localTLSPublicName, localTLSBundleName} {
		target := targets[name]
		if _, e := os.Lstat(target); e == nil {
			return fmt.Errorf("restore-full: destination exists: %s", target)
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
	}
	published := []string{}
	for _, name := range []string{"hma.db", localTLSPublicName, localTLSBundleName} {
		target := targets[name]
		if err := os.Link(stages[name], target); err != nil {
			for _, p := range published {
				_ = os.Remove(p)
			}
			return fmt.Errorf("restore-full: publish %q without overwriting: %w", name, err)
		}
		published = append(published, target)
	}
	return nil
}
