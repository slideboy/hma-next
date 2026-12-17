package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/binary"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"hma-next/internal/storage"
)

const (
	restoreSessionMarkerFile  = ".hma-restore-session"
	restoreSessionMarkerMagic = "HMA-RS01"
	restoreSessionMarkerSize  = 88
)

var errRestoreSessionMarker = errors.New(
	"invalid restore session marker",
)

// The marker contains hashes only, never raw credentials.
// It is private runtime metadata, not part of a user backup.
type restoreSessionMarker struct {
	Device      uint64
	Inode       uint64
	ArchiveHash [sha256.Size]byte
	TokenHash   [sha256.Size]byte
}

func restorePrivateFileIdentity(
	info os.FileInfo,
) (uint64, uint64, error) {
	if info == nil || info.Mode() != 0600 {
		return 0, 0, errRestoreSessionMarker
	}

	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) {
		return 0, 0, errRestoreSessionMarker
	}

	if stat.Ino == 0 {
		return 0, 0, errRestoreSessionMarker
	}

	return uint64(stat.Dev), uint64(stat.Ino), nil
}

// O_NOFOLLOW rejects symlinks. O_NONBLOCK avoids blocking
// on a FIFO before the regular-file check.
func openRestorePrivateFile(
	path string,
) (*os.File, os.FileInfo, error) {
	fd, err := unix.Open(
		path,
		unix.O_RDONLY|unix.O_CLOEXEC|
			unix.O_NOFOLLOW|unix.O_NONBLOCK,
		0,
	)
	if err != nil {
		return nil, nil, err
	}

	file := os.NewFile(uintptr(fd), path)

	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, nil, err
	}

	if _, _, err := restorePrivateFileIdentity(info); err != nil {
		file.Close()
		return nil, nil, err
	}

	return file, info, nil
}

func newRestoreSessionMarker(
	info os.FileInfo,
	digest [sha256.Size]byte,
	tokenHash []byte,
) (restoreSessionMarker, error) {
	var marker restoreSessionMarker

	if len(tokenHash) != sha256.Size {
		return marker, errRestoreSessionMarker
	}

	device, inode, err := restorePrivateFileIdentity(info)
	if err != nil {
		return marker, err
	}

	if info.Size() <= 0 || info.Size() > maxRestoreArchive {
		return marker, errRestoreSessionMarker
	}

	marker.Device = device
	marker.Inode = inode
	marker.ArchiveHash = digest
	copy(marker.TokenHash[:], tokenHash)

	return marker, nil
}

func (m restoreSessionMarker) encode() []byte {
	data := make([]byte, restoreSessionMarkerSize)

	copy(data[:8], restoreSessionMarkerMagic)
	binary.BigEndian.PutUint64(data[8:16], m.Device)
	binary.BigEndian.PutUint64(data[16:24], m.Inode)
	copy(data[24:56], m.ArchiveHash[:])
	copy(data[56:88], m.TokenHash[:])

	return data
}

func decodeRestoreSessionMarker(
	data []byte,
) (restoreSessionMarker, error) {
	var marker restoreSessionMarker

	if len(data) != restoreSessionMarkerSize ||
		string(data[:8]) != restoreSessionMarkerMagic {
		return marker, errRestoreSessionMarker
	}

	marker.Device = binary.BigEndian.Uint64(data[8:16])
	marker.Inode = binary.BigEndian.Uint64(data[16:24])

	if marker.Inode == 0 {
		return restoreSessionMarker{}, errRestoreSessionMarker
	}

	copy(marker.ArchiveHash[:], data[24:56])
	copy(marker.TokenHash[:], data[56:88])

	return marker, nil
}

// Always synchronize the directory, even when the marker
// is absent: an earlier removal may not have been durable.
func clearRestoreSessionMarker(dir string) error {
	err := os.Remove(
		filepath.Join(dir, restoreSessionMarkerFile),
	)
	if err != nil && !os.IsNotExist(err) {
		return err
	}

	return syncMigrationBackupDirectory(dir)
}

// Called under the existing restore admission lock,
// before publishing the durable restore request.
// An existing marker must never be overwritten.
func publishRestoreSessionMarker(
	dir string,
	marker restoreSessionMarker,
) error {
	if _, err := decodeRestoreSessionMarker(marker.encode()); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".hma-restore-session-")
	if err != nil {
		return err
	}

	defer os.Remove(tmp.Name())
	defer tmp.Close()

	if err := tmp.Chmod(0600); err != nil {
		return err
	}

	if _, err := tmp.Write(marker.encode()); err != nil {
		return err
	}

	if err := tmp.Sync(); err != nil {
		return err
	}

	if err := tmp.Close(); err != nil {
		return err
	}

	if err := os.Link(
		tmp.Name(),
		filepath.Join(dir, restoreSessionMarkerFile),
	); err != nil {
		return err
	}

	if err := os.Remove(tmp.Name()); err != nil {
		return err
	}

	return syncMigrationBackupDirectory(dir)
}

func readRestoreSessionMarker(
	dir string,
) (restoreSessionMarker, error) {
	file, info, err := openRestorePrivateFile(
		filepath.Join(dir, restoreSessionMarkerFile),
	)
	if err != nil {
		return restoreSessionMarker{}, err
	}
	defer file.Close()

	if info.Size() != restoreSessionMarkerSize {
		return restoreSessionMarker{}, errRestoreSessionMarker
	}

	data, err := io.ReadAll(io.LimitReader(
		file, restoreSessionMarkerSize+1,
	))
	if err != nil {
		return restoreSessionMarker{}, err
	}

	return decodeRestoreSessionMarker(data)
}

func verifyRestoreSessionArchive(
	ctx context.Context,
	path string,
	marker restoreSessionMarker,
) error {
	file, before, err := openRestorePrivateFile(path)
	if err != nil {
		return err
	}
	defer file.Close()

	device, inode, err := restorePrivateFileIdentity(before)
	if err != nil {
		return err
	}

	if device != marker.Device || inode != marker.Inode ||
		before.Size() <= 0 ||
		before.Size() > maxRestoreArchive {
		return errRestoreSessionMarker
	}

	hash := sha256.New()

	n, err := io.Copy(hash, io.LimitReader(
		restoreReader{ctx, file},
		maxRestoreArchive+1,
	))
	if err != nil {
		return err
	}

	if n != before.Size() || n > maxRestoreArchive ||
		!bytes.Equal(hash.Sum(nil), marker.ArchiveHash[:]) {
		return errRestoreSessionMarker
	}

	after, err := file.Stat()
	if err != nil {
		return err
	}

	current, err := os.Lstat(path)
	if err != nil {
		return err
	}

	for _, info := range []os.FileInfo{after, current} {
		dev, ino, err := restorePrivateFileIdentity(info)
		if err != nil ||
			dev != marker.Device ||
			ino != marker.Inode ||
			info.Size() != before.Size() ||
			!info.ModTime().Equal(before.ModTime()) {
			return errRestoreSessionMarker
		}
	}

	return ctx.Err()
}

// Only a newly claimed restore request may consume
// this marker. The caller must enforce that state.
//
// Failure to read, remove, synchronize or verify the
// marker disables session continuity.
func consumeRestoreSessionMarker(
	ctx context.Context,
	dir, archive string,
) *restoreSessionMarker {
	marker, readErr := readRestoreSessionMarker(dir)

	if err := clearRestoreSessionMarker(dir); err != nil {
		return nil
	}

	if readErr != nil {
		return nil
	}

	if err := verifyRestoreSessionArchive(
		ctx, archive, marker,
	); err != nil {
		return nil
	}

	return &marker
}

// Match the existing storage representation exactly.
const restoreSessionTimeFormat = "2006-01-02T15:04:05.000000000Z"

var (
	errRestoreSessionPurge = errors.New(
		"restore session invalidation failed",
	)
	errRestoreSessionContinuity = errors.New(
		"restore session continuity unavailable",
	)
)

// Keep the exact account values for comparison.
// Password hashes must never be logged or serialized.
type restoreSessionAccount struct {
	id           string
	username     string
	passwordHash string
	createdAt    string
	updatedAt    string
}

type restoreSessionContinuity struct {
	session      storage.AdminSession
	account      restoreSessionAccount
	certificates [][]byte
}

type restoreSessionQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readRestoreSessionAccount(
	ctx context.Context,
	db restoreSessionQuerier,
	id string,
) (restoreSessionAccount, error) {
	var account restoreSessionAccount
	var count int

	err := db.QueryRowContext(ctx, `
		SELECT id, username, password_hash,
		       created_at, updated_at,
		       (SELECT count(*) FROM admin_users WHERE id = ?)
		FROM admin_users
		WHERE id = ?
	`, id, id).Scan(
		&account.id,
		&account.username,
		&account.passwordHash,
		&account.createdAt,
		&account.updatedAt,
		&count,
	)

	if err != nil || count != 1 ||
		id == "" || account.id != id ||
		len(account.username) < 3 ||
		len(account.username) > 64 ||
		len(account.passwordHash) < 20 ||
		len(account.passwordHash) > 1024 ||
		!strings.HasPrefix(account.passwordHash, "$argon2id$") {
		return restoreSessionAccount{},
			errRestoreSessionContinuity
	}

	created, err := time.Parse(
		time.RFC3339Nano, account.createdAt,
	)
	if err != nil || created.IsZero() {
		return restoreSessionAccount{},
			errRestoreSessionContinuity
	}

	updated, err := time.Parse(
		time.RFC3339Nano, account.updatedAt,
	)
	if err != nil || updated.IsZero() ||
		updated.Before(created) {
		return restoreSessionAccount{},
			errRestoreSessionContinuity
	}

	return account, nil
}

func validRestoreSessionAt(
	session storage.AdminSession,
	now time.Time,
) bool {
	return !now.IsZero() &&
		len(session.TokenHash) == sha256.Size &&
		len(session.CSRFTokenHash) == sha256.Size &&
		session.AdminUserID != "" &&
		!session.CreatedAt.IsZero() &&
		!session.ExpiresAt.IsZero() &&
		session.ExpiresAt.After(session.CreatedAt) &&
		!now.Before(session.CreatedAt) &&
		now.Before(session.ExpiresAt)
}

// Compare every certificate, in chain order.
func equalRestoreSessionCertificates(
	a, b [][]byte,
) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}

	for i := range a {
		if len(a[i]) == 0 ||
			!bytes.Equal(a[i], b[i]) {
			return false
		}
	}

	return true
}

// Read the native identity without generating,
// rotating or changing any TLS file.
func readRestoreSessionCertificates(
	tlsDir string,
) ([][]byte, error) {
	cert, err := readBackupTLSFile(
		filepath.Join(tlsDir, localTLSPublicName),
		false,
	)
	if err != nil {
		return nil, errRestoreSessionContinuity
	}

	bundle, err := readBackupTLSFile(
		filepath.Join(tlsDir, localTLSBundleName),
		true,
	)
	if err != nil {
		return nil, errRestoreSessionContinuity
	}
	defer clear(bundle)

	publicPair, err := tls.X509KeyPair(cert, bundle)
	if err != nil {
		return nil, errRestoreSessionContinuity
	}

	bundlePair, err := tls.X509KeyPair(bundle, bundle)
	if err != nil {
		return nil, errRestoreSessionContinuity
	}

	if !equalRestoreSessionCertificates(
		publicPair.Certificate,
		bundlePair.Certificate,
	) {
		return nil, errRestoreSessionContinuity
	}

	return bundlePair.Certificate, nil
}

// Capture only from the previous database, after
// the previous Manager has completely stopped.
//
// The marker must already have been consumed durably.
// Any failure disables continuity, not restoration.
func captureRestoreSession(
	ctx context.Context,
	dbPath, tlsDir string,
	marker *restoreSessionMarker,
	clock func() time.Time,
) (state *restoreSessionContinuity) {
	if marker == nil || clock == nil ||
		ctx.Err() != nil {
		return nil
	}

	info, err := os.Lstat(dbPath)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}

	absolute, err := filepath.Abs(dbPath)
	if err != nil {
		return nil
	}

	uri := url.URL{
		Scheme:   "file",
		Path:     filepath.ToSlash(absolute),
		RawQuery: "mode=ro",
	}

	// Do not use openAuthDB or initialize schemas.
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil
	}
	db.SetMaxOpenConns(1)

	defer func() {
		if err := db.Close(); err != nil {
			state = nil
		}
	}()

	now := clock().UTC()

	session, err := storage.NewAdminSessionStore(db).
		FindValid(ctx, marker.TokenHash[:], now)

	if err != nil ||
		!validRestoreSessionAt(session, now) ||
		!bytes.Equal(session.TokenHash, marker.TokenHash[:]) {
		return nil
	}

	account, err := readRestoreSessionAccount(
		ctx, db, session.AdminUserID,
	)
	if err != nil {
		return nil
	}

	certificates, err := readRestoreSessionCertificates(
		tlsDir,
	)
	if err != nil || ctx.Err() != nil {
		return nil
	}

	return &restoreSessionContinuity{
		session:      session,
		account:      account,
		certificates: certificates,
	}
}

func restoreSessionCount(
	ctx context.Context,
	tx *sql.Tx,
	expected int,
) bool {
	var count int

	err := tx.QueryRowContext(
		ctx, "SELECT count(*) FROM admin_sessions",
	).Scan(&count)

	return err == nil && count == expected
}

// Verify the actual stored session before committing.
func verifyInsertedRestoreSession(
	ctx context.Context,
	tx *sql.Tx,
	session storage.AdminSession,
	csrfHash []byte,
) bool {
	var token, csrf []byte
	var id, created, expires string
	var revoked sql.NullString

	if !restoreSessionCount(ctx, tx, 1) {
		return false
	}

	err := tx.QueryRowContext(ctx, `
		SELECT token_hash, admin_user_id,
		       csrf_token_hash, created_at,
		       expires_at, revoked_at
		FROM admin_sessions
	`).Scan(
		&token,
		&id,
		&csrf,
		&created,
		&expires,
		&revoked,
	)

	return err == nil &&
		!revoked.Valid &&
		bytes.Equal(token, session.TokenHash) &&
		id == session.AdminUserID &&
		bytes.Equal(csrf, csrfHash) &&
		created == session.CreatedAt.UTC().
			Format(restoreSessionTimeFormat) &&
		expires == session.ExpiresAt.UTC().
			Format(restoreSessionTimeFormat)
}

// Historical sessions are always deleted first.
//
// A continuity failure rolls back this transaction.
// The caller then retries with deletion only.
func restoreSessionsTransaction(
	ctx context.Context,
	db *sql.DB,
	state *restoreSessionContinuity,
	clock func() time.Time,
) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return errRestoreSessionPurge
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(
		ctx, "DELETE FROM admin_sessions",
	); err != nil {
		return errRestoreSessionPurge
	}

	if !restoreSessionCount(ctx, tx, 0) {
		return errRestoreSessionPurge
	}

	if state != nil {
		session := state.session

		if clock == nil ||
			!validRestoreSessionAt(session, clock().UTC()) {
			return errRestoreSessionContinuity
		}

		account, err := readRestoreSessionAccount(
			ctx, tx, session.AdminUserID,
		)
		if err != nil || account != state.account {
			return errRestoreSessionContinuity
		}

		// Generate an independent hash for an undisclosed
		// random token. Only normal CSRF renewal can
		// subsequently provide a usable CSRF token.
		var random [sha256.Size]byte

		if _, err := rand.Read(random[:]); err != nil {
			return errRestoreSessionContinuity
		}

		csrfHash := sha256.Sum256(random[:])
		clear(random[:])

		if bytes.Equal(
			csrfHash[:], session.CSRFTokenHash,
		) {
			return errRestoreSessionContinuity
		}

		// Recheck expiration immediately before insertion.
		if !validRestoreSessionAt(session, clock().UTC()) {
			return errRestoreSessionContinuity
		}

		result, err := tx.ExecContext(ctx, `
			INSERT INTO admin_sessions (
				token_hash,
				admin_user_id,
				csrf_token_hash,
				created_at,
				expires_at,
				revoked_at
			) VALUES (?, ?, ?, ?, ?, NULL)
		`,
			session.TokenHash,
			session.AdminUserID,
			csrfHash[:],
			session.CreatedAt.UTC().
				Format(restoreSessionTimeFormat),
			session.ExpiresAt.UTC().
				Format(restoreSessionTimeFormat),
		)
		if err != nil {
			return errRestoreSessionContinuity
		}

		affected, err := result.RowsAffected()
		if err != nil || affected != 1 {
			return errRestoreSessionContinuity
		}

		if !verifyInsertedRestoreSession(
			ctx, tx, session, csrfHash[:],
		) {
			return errRestoreSessionContinuity
		}

		// Verify that insertion did not change the
		// restored administrator identity.
		account, err = readRestoreSessionAccount(
			ctx, tx, session.AdminUserID,
		)
		if err != nil || account != state.account {
			return errRestoreSessionContinuity
		}

		if !validRestoreSessionAt(session, clock().UTC()) {
			return errRestoreSessionContinuity
		}
	}

	if err := tx.Commit(); err != nil {
		return errRestoreSessionPurge
	}

	return nil
}

// Called before accepting any HTTPS requests.
//
// Return true only if the initiating session was kept.
// Any optional continuity failure falls back to a
// fresh transaction containing deletion only.
//
// An error means historical session invalidation
// could not be guaranteed: restoration must not finish.
func applyRestoreSessions(
	ctx context.Context,
	db *sql.DB,
	state *restoreSessionContinuity,
	certificates [][]byte,
	clock func() time.Time,
) (bool, error) {
	if db == nil {
		return false, errRestoreSessionPurge
	}

	if state != nil &&
		clock != nil &&
		equalRestoreSessionCertificates(
			state.certificates,
			certificates,
		) {
		if err := restoreSessionsTransaction(
			ctx, db, state, clock,
		); err == nil {
			return true, nil
		}
	}

	if err := restoreSessionsTransaction(
		ctx, db, nil, nil,
	); err != nil {
		return false, errRestoreSessionPurge
	}

	return false, nil
}
