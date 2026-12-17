package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"hma-next/internal/manager"
	"hma-next/internal/storage"
)

const (
	restoreRequestFile     = ".hma-restore-request.tar.gz"
	restoreAttemptFile     = ".hma-restore-attempt.tar.gz"
	restoreResultFile      = ".hma-restore-result"
	restoreFinalSuccessDir = ".hma-restore-final-success"
	restoreFinalFailedDir  = ".hma-restore-final-failed"
	maxRestoreArchive      = (20 << 30) + (32 << 20)
)

var errRestoreStartup = errors.New("restored Manager startup failed")

type restoreReader struct {
	ctx context.Context
	r   io.Reader
}

func (r restoreReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// Compare versions within their existing release channel.
func restoreVersionCompatible(saved, current string) bool {
	if saved == "" || saved == current {
		return true
	}

	prefix, count := "v", 3
	if strings.HasPrefix(current, "dev.") {
		prefix, count = "dev.", 1
	}

	parse := func(version string) ([]uint64, bool) {
		value, ok := strings.CutPrefix(version, prefix)
		if !ok {
			return nil, false
		}
		parts := strings.Split(value, ".")
		if len(parts) != count {
			return nil, false
		}
		numbers := make([]uint64, count)
		for i, part := range parts {
			n, err := strconv.ParseUint(part, 10, 64)
			if err != nil || strconv.FormatUint(n, 10) != part {
				return nil, false
			}
			numbers[i] = n
		}
		return numbers, true
	}

	a, ok := parse(saved)
	b, valid := parse(current)
	if !ok || !valid {
		return false
	}

	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}

	return true
}

func validateRestoreCandidate(
	ctx context.Context, work, tlsHost, version string,
) error {
	dbPath := filepath.Join(work, "data", "hma.db")
	exists, state, err := storage.ReadManagerVersionState(ctx, dbPath)

	if err != nil {
		return err
	}
	if !exists || state.PendingVersion != "" ||
		!restoreVersionCompatible(state.InitializedVersion, version) {
		return errors.New("incompatible restore database version")
	}

	// Do not accept an unrelated or unconfigured SQLite database.
	uri := url.URL{
		Scheme: "file", Path: filepath.ToSlash(dbPath),
		RawQuery: "mode=ro",
	}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}

	var count int
	checkErr := db.QueryRowContext(ctx, `
		SELECT count(*) FROM admin_users
		WHERE length(id) > 0
		  AND length(username) >= 3
		  AND password_hash LIKE '$argon2id$%'
	`).Scan(&count)

	closeErr := db.Close()
	if checkErr != nil || closeErr != nil {
		return errors.Join(checkErr, closeErr)
	}
	if count == 0 {
		return errors.New("restore database has no administrator")
	}

	// Reuse existing TLS validation on isolated files.
	dir := filepath.Join(work, "tls")

	_, _, err = prepareServeTLS(
		filepath.Join(dir, "hma-manager.crt"),
		filepath.Join(dir, "hma-manager.key"),
		tlsHost,
	)
	return err
}

func restorePathExists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	return err == nil, err
}

func restoreFinalizedPath(dir, status string) (string, error) {
	switch status {
	case "success":
		return filepath.Join(dir, restoreFinalSuccessDir), nil
	case "failed":
		return filepath.Join(dir, restoreFinalFailedDir), nil
	default:
		return "", errors.New("invalid restore finalization status")
	}
}

func finalizedRestoreStatus(dir string) (string, error) {
	result := ""

	for _, status := range []string{"success", "failed"} {
		path, err := restoreFinalizedPath(dir, status)
		if err != nil {
			return "", err
		}

		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}

		if !info.IsDir() || result != "" {
			return "", errors.New("invalid restore finalization state")
		}

		result = status
	}

	return result, nil
}

func restoreRequestOutstanding(dir string) (bool, error) {
	for _, name := range []string{
		restoreRequestFile,
		restoreAttemptFile,
		restorePendingDir,
		restoreFinalSuccessDir,
		restoreFinalFailedDir,
	} {
		exists, err := restorePathExists(filepath.Join(dir, name))
		if err != nil || exists {
			return exists, err
		}
	}
	return false, nil
}

// Persist the result before deleting the finalization marker.
// Safe to repeat after an interruption.
func completeFinalizedRestore(dir, status string) error {
	path, err := restoreFinalizedPath(dir, status)
	if err != nil {
		return err
	}

	if err := syncMigrationBackupDirectory(dir); err != nil {
		return err
	}

	if err := completeRestoreAttempt(dir, status); err != nil {
		return err
	}

	if err := os.RemoveAll(path); err != nil {
		return err
	}

	return syncMigrationBackupDirectory(dir)
}

func restoreStatus(dir string) string {
	finalized, err := finalizedRestoreStatus(dir)
	if err != nil {
		return "unknown"
	}
	if finalized != "" {
		return finalized
	}

	for _, item := range []struct {
		name, status string
	}{
		{restoreRequestFile, "queued"},
		{restoreAttemptFile, "interrupted"},
		{restorePendingDir, "interrupted"},
	} {
		exists, err := restorePathExists(filepath.Join(dir, item.name))
		if err != nil {
			return "unknown"
		}
		if exists {
			return item.status
		}
	}

	value, err := os.ReadFile(filepath.Join(dir, restoreResultFile))
	if os.IsNotExist(err) {
		return "idle"
	}
	if err != nil {
		return "unknown"
	}

	switch string(value) {
	case "success", "failed", "interrupted":
		return string(value)
	default:
		return "unknown"
	}
}

func completeRestoreAttempt(dir, status string) error {
	tmp, err := os.CreateTemp(dir, ".hma-restore-result-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	if _, err := tmp.WriteString(status); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, restoreResultFile)); err != nil {
		return err
	}
	if err := syncMigrationBackupDirectory(dir); err != nil {
		return err
	}

	err = os.Remove(filepath.Join(dir, restoreAttemptFile))
	if err != nil && !os.IsNotExist(err) {
		return err
	}

	return syncMigrationBackupDirectory(dir)
}

// Obsolete markers must never enable session continuity.
// Cleanup failure does not prevent recovery or normal startup.
// The next restore admission will require durable cleanup.
func discardRestoreSessionMarker(dir string) {
	if err := clearRestoreSessionMarker(dir); err != nil &&
		!os.IsNotExist(err) {
		log.Print("HMA Next: obsolete restore session marker cleanup failed")
	}
}

// Called before opening the normal Manager database.
func prepareRestoreStartup(
	ctx context.Context,
	dbPath, certPath, keyPath, backupDir, tlsHost, version string,
) (bool, *restoreSessionContinuity, error) {
	tlsDir := filepath.Dir(certPath)
	request := filepath.Join(backupDir, restoreRequestFile)
	attempt := filepath.Join(backupDir, restoreAttemptFile)

	queued, err := restorePathExists(request)
	if err != nil {
		discardRestoreSessionMarker(backupDir)
		return false, nil, err
	}
	running, err := restorePathExists(attempt)
	if err != nil {
		discardRestoreSessionMarker(backupDir)
		return false, nil, err
	}
	pending, err := restorePathExists(filepath.Join(backupDir, restorePendingDir))
	if err != nil {
		discardRestoreSessionMarker(backupDir)
		return false, nil, err
	}

	finalized, err := finalizedRestoreStatus(backupDir)
	if err != nil {
		discardRestoreSessionMarker(backupDir)
		return false, nil, err
	}

	// Only a fresh, unclaimed request may use a marker.
	if !queued || running || pending || finalized != "" {
		discardRestoreSessionMarker(backupDir)
	}

	if finalized != "" {
		if queued || pending {
			return false, nil, errors.New("conflicting restore finalization state")
		}

		log.Printf("HMA Next: completing restore finalization: %s", finalized)
		return false, nil, completeFinalizedRestore(backupDir, finalized)
	}

	if queued && (running || pending) {
		return false, nil, errors.New("conflicting restore requests")
	}

	if pending {
		log.Print("HMA Next: recovering previous Manager data")
		if err := recoverActiveRestore(ctx, dbPath, tlsDir, backupDir); err != nil {
			return false, nil, err
		}
		return false, nil, nil
	}

	if running {
		return false, nil, completeRestoreAttempt(backupDir, "interrupted")
	}

	if !queued {
		return false, nil, nil
	}

	if err := os.Rename(request, attempt); err != nil {
		discardRestoreSessionMarker(backupDir)
		return false, nil, err
	}
	if err := syncMigrationBackupDirectory(backupDir); err != nil {
		discardRestoreSessionMarker(backupDir)
		return false, nil, err
	}

	// The request has now been durably claimed.
	// Consume the optional marker before replacing any data.
	marker := consumeRestoreSessionMarker(
		ctx, backupDir, attempt,
	)

	var continuity *restoreSessionContinuity

	err = verifyMigrationTLS(certPath, keyPath)
	if err == nil {
		// The previous Manager is stopped and SQLite is closed.
		continuity = captureRestoreSession(
			ctx, dbPath, tlsDir, marker, time.Now,
		)

		err = beginActiveRestore(
			ctx, attempt, dbPath, tlsDir, backupDir,
			func(work string) error {
				return validateRestoreCandidate(ctx, work, tlsHost, version)
			},
		)
	}

	if err != nil {
		log.Printf("HMA Next: restore failed: %v", err)

		finalized, finalErr := finalizedRestoreStatus(backupDir)
		if finalErr != nil {
			return false, nil, errors.Join(err, finalErr)
		}
		if finalized != "" {
			return false, nil, completeFinalizedRestore(backupDir, finalized)
		}

		if recoveryErr := recoverActiveRestore(
			context.Background(), dbPath, tlsDir, backupDir,
		); recoveryErr != nil {
			return false, nil, errors.Join(err, recoveryErr)
		}

		return false, nil, completeRestoreAttempt(backupDir, "failed")
	}

	return true, continuity, nil
}

func queueRestore(
	ctx context.Context,
	c *backupCoordinator,
	stop context.CancelFunc,
	name string,
	body io.Reader,
	session storage.AdminSession,
	certPath, keyPath, tlsHost, version string,
) (int, error) {
	if err := verifyMigrationTLS(certPath, keyPath); err != nil {
		return http.StatusConflict, err
	}

	if name != "" {
		file, _, err := openUserBackupArchive(c.dir, name)
		if err != nil {
			if errors.Is(err, errBackupArchiveNotFound) {
				return http.StatusNotFound, err
			}
			return http.StatusInternalServerError, err
		}
		defer file.Close()
		body = file
	}

	tmp, err := os.CreateTemp(c.dir, ".hma-restore-upload-")
	if err != nil {
		return http.StatusInternalServerError, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	archiveHash := sha256.New()

	n, err := io.Copy(
		io.MultiWriter(tmp, archiveHash),
		io.LimitReader(
			restoreReader{ctx, body}, maxRestoreArchive+1,
		),
	)
	if err != nil {
		return http.StatusBadRequest, err
	}
	if n > maxRestoreArchive {
		return http.StatusRequestEntityTooLarge, errors.New("restore archive too large")
	}
	if err := tmp.Sync(); err != nil {
		return http.StatusInternalServerError, err
	}

	// Capture the identity of the actual uploaded file.
	// A stat failure disables optional session continuity.
	archiveInfo, markerErr := tmp.Stat()

	if err := tmp.Close(); err != nil {
		return http.StatusInternalServerError, err
	}

	work, err := os.MkdirTemp(c.dir, ".hma-restore-check-")
	if err != nil {
		return http.StatusInternalServerError, err
	}
	defer os.RemoveAll(work)

	if err := stageActiveRestore(ctx, tmp.Name(), work); err != nil {
		return http.StatusUnprocessableEntity, err
	}
	if err := validateRestoreCandidate(ctx, work, tlsHost, version); err != nil {
		return http.StatusUnprocessableEntity, err
	}

	// Reuse the existing backup admission lock.
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.ctx.Err() != nil || c.current.Busy {
		return http.StatusConflict, errBackupBusy
	}
	if err := ctx.Err(); err != nil {
		return http.StatusBadRequest, err
	}

	outstanding, err := restoreRequestOutstanding(c.dir)
	if err != nil {
		return http.StatusInternalServerError, err
	}
	if outstanding {
		return http.StatusConflict, errors.New("previous restore not finalized")
	}

	// We hold the existing admission lock and have verified
	// that no previous restoration remains outstanding.
	// Never associate a new request with an obsolete marker.
	if err := clearRestoreSessionMarker(c.dir); err != nil {
		return http.StatusInternalServerError,
			errors.New("cannot clear previous restore session marker")
	}

	if markerErr == nil {
		var digest [sha256.Size]byte
		copy(digest[:], archiveHash.Sum(nil))

		var marker restoreSessionMarker
		marker, markerErr = newRestoreSessionMarker(
			archiveInfo, digest, session.TokenHash,
		)

		if markerErr == nil {
			markerErr = publishRestoreSessionMarker(
				c.dir, marker,
			)
		}
	}

	if markerErr != nil {
		// A publication error may have left a visible marker.
		// Continue without continuity only after durable cleanup.
		if err := clearRestoreSessionMarker(c.dir); err != nil {
			return http.StatusInternalServerError,
				errors.New("cannot neutralize restore session marker")
		}

		log.Print("HMA Next: restore session continuity unavailable")
	}

	request := filepath.Join(c.dir, restoreRequestFile)

	if err := os.Link(tmp.Name(), request); err != nil {
		return http.StatusConflict, errors.Join(
			err, clearRestoreSessionMarker(c.dir),
		)
	}
	if err := syncMigrationBackupDirectory(c.dir); err != nil {
		return http.StatusInternalServerError, errors.Join(
			err, os.Remove(request),
			clearRestoreSessionMarker(c.dir),
			syncMigrationBackupDirectory(c.dir),
		)
	}

	// Existing graceful shutdown prevents new backups
	// and waits for active HTTP requests.
	stop()

	return http.StatusAccepted, nil
}

func routesWithRuntimeRestore(
	auth *manager.AdminAuthService,
	logger *log.Logger,
	base http.Handler,
	c *backupCoordinator,
	stop context.CancelFunc,
	certPath, keyPath, tlsHost, version string,
) http.Handler {
	var operation sync.Mutex

	return manager.RoutesWithRestore(
		auth, logger, base,
		func() string {
			return restoreStatus(c.dir)
		},
		func(
			ctx context.Context,
			name string,
			body io.Reader,
			session storage.AdminSession,
		) (int, error) {
			if !operation.TryLock() {
				return http.StatusConflict, errBackupBusy
			}
			defer operation.Unlock()

			return queueRestore(
				ctx, c, stop, name, body, session,
				certPath, keyPath, tlsHost, version,
			)
		},
	)
}
