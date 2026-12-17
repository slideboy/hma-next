package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"hma-next/internal/manager"
	"hma-next/internal/storage"
)

const maxInitAdminPasswordBytes = 256

var initAdminUsernamePattern = regexp.MustCompile(
	`^[a-zA-Z0-9_.-]{3,64}$`,
)

// initAdminPasswordReader is injectable so all CLI
// tests can use fictional passwords and temporary DBs.
type initAdminPasswordReader func(string) ([]byte, error)

// runInitAdminCommand creates only the initial admin.
//
// It refuses missing databases, existing administrators
// and invalid/mismatched passwords.
//
// The CLI invokes this function for the first administrator.
func runInitAdminCommand(
	ctx context.Context,
	output io.Writer,
	databasePath string,
	username string,
	readPassword initAdminPasswordReader,
) error {
	if ctx == nil || output == nil || readPassword == nil {
		return errors.New(
			"initialize administrator: missing dependency",
		)
	}

	if !initAdminUsernamePattern.MatchString(username) {
		return errors.New(
			"initialize administrator: invalid username",
		)
	}

	// Never silently create a new database because of
	// a misspelled or incorrectly configured path.
	info, err := os.Lstat(databasePath)
	if err != nil {
		return fmt.Errorf(
			"initialize administrator: inspect database: %w",
			err,
		)
	}

	// Reject symbolic links and non-regular files.
	if !info.Mode().IsRegular() {
		return errors.New(
			"initialize administrator: database must be a regular file",
		)
	}

	db, err := storage.OpenSQLite(databasePath)
	if err != nil {
		return fmt.Errorf(
			"initialize administrator: open database: %w",
			err,
		)
	}
	defer db.Close()

	// Do not run migrations from this command.
	// An existing migrated database is required.
	var alreadyInitialized bool

	err = db.QueryRowContext(
		ctx,
		"SELECT EXISTS(SELECT 1 FROM admin_users)",
	).Scan(&alreadyInitialized)

	if err != nil {
		return fmt.Errorf(
			"initialize administrator: verify database schema: %w",
			err,
		)
	}

	if alreadyInitialized {
		return storage.ErrAdminBootstrapAlreadyInitialized
	}

	first, err := readPassword(
		"New administrator password: ",
	)
	if err != nil {
		return fmt.Errorf(
			"initialize administrator: password input failed: %w",
			err,
		)
	}
	defer clearInitAdminBytes(first)

	second, err := readPassword(
		"Confirm administrator password: ",
	)
	if err != nil {
		return fmt.Errorf(
			"initialize administrator: confirmation input failed: %w",
			err,
		)
	}
	defer clearInitAdminBytes(second)

	if subtle.ConstantTimeCompare(first, second) != 1 {
		return errors.New(
			"initialize administrator: passwords do not match",
		)
	}

	passwordHash, err := manager.HashAdminPassword(
		string(first),
	)
	if err != nil {
		return fmt.Errorf(
			"initialize administrator: %w",
			err,
		)
	}

	var randomID [16]byte
	if _, err := rand.Read(randomID[:]); err != nil {
		return fmt.Errorf(
			"initialize administrator: generate ID: %w",
			err,
		)
	}

	now := time.Now().UTC()

	user := storage.AdminUser{
		ID:           hex.EncodeToString(randomID[:]),
		Username:     username,
		PasswordHash: passwordHash,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	// Atomic insertion rejects an administrator added
	// by another process while the password was entered.
	if err := storage.NewAdminUserStore(db).
		CreateInitialAdministrator(ctx, user); err != nil {
		return fmt.Errorf(
			"initialize administrator: %w",
			err,
		)
	}

	_, err = io.WriteString(
		output,
		"Initial administrator created successfully.\n",
	)
	return err
}

func clearInitAdminBytes(value []byte) {
	for i := range value {
		value[i] = 0
	}
}

// readInitAdminPasswordLine limits input before it is
// converted to a string or passed to Argon2id.
func readInitAdminPasswordLine(
	reader *bufio.Reader,
) ([]byte, error) {
	if reader == nil {
		return nil, errors.New(
			"administrator password input unavailable",
		)
	}

	value := make([]byte, 0, maxInitAdminPasswordBytes)

	for {
		b, err := reader.ReadByte()
		if err != nil {
			clearInitAdminBytes(value)
			return nil, errors.New(
				"administrator password input interrupted",
			)
		}

		// In noncanonical mode these control keys
		// arrive as ordinary bytes rather than signals.
		// Reject them immediately and clear the buffer.
		if b == 3 || b == 4 || b == 26 || b == 28 {
			clearInitAdminBytes(value)
			return nil, errors.New(
				"administrator password input interrupted",
			)
		}

		// Support Backspace and Delete while echo is off.
		// Remove a complete UTF-8 rune when available.
		if b == 8 || b == 127 {
			if len(value) > 0 {
				_, size := utf8.DecodeLastRune(value)
				if size < 1 {
					size = 1
				}

				start := len(value) - size
				for i := start; i < len(value); i++ {
					value[i] = 0
				}
				value = value[:start]
			}
			continue
		}

		if b == '\n' {
			if len(value) > 0 && value[len(value)-1] == '\r' {
				value = value[:len(value)-1]
			}
			return value, nil
		}

		if len(value) >= maxInitAdminPasswordBytes {
			clearInitAdminBytes(value)
			return nil, errors.New(
				"administrator password input too long",
			)
		}

		value = append(value, b)
	}
}

// initAdminTTY reads directly from /dev/tty, not from
// command-line arguments, environment variables or stdin.
type initAdminTTY struct {
	file   *os.File
	reader *bufio.Reader
}

func openInitAdminTTY() (*initAdminTTY, error) {
	file, err := os.OpenFile(
		"/dev/tty",
		os.O_RDWR,
		0,
	)
	if err != nil {
		return nil, fmt.Errorf(
			"open interactive terminal: %w",
			err,
		)
	}

	return &initAdminTTY{
		file:   file,
		reader: bufio.NewReader(file),
	}, nil
}

func (p *initAdminTTY) Close() error {
	if p == nil || p.file == nil {
		return nil
	}

	return p.file.Close()
}

// ReadPassword disables terminal echo and restores
// the original terminal settings before returning.
func (p *initAdminTTY) ReadPassword(
	prompt string,
) (result []byte, returnErr error) {
	if p == nil || p.file == nil || p.reader == nil {
		return nil, errors.New(
			"interactive terminal unavailable",
		)
	}

	fd := int(p.file.Fd())

	original, err := unix.IoctlGetTermios(
		fd,
		unix.TCGETS,
	)
	if err != nil {
		return nil, fmt.Errorf(
			"read terminal settings: %w",
			err,
		)
	}

	hidden := *original
	// Hide input and temporarily disable canonical
	// processing and terminal-generated signals.
	// Ctrl+C is handled in readInitAdminPasswordLine,
	// allowing deferred terminal restoration.
	hidden.Lflag &^= unix.ECHO |
		unix.ECHONL |
		unix.ICANON |
		unix.ISIG

	// Read one or more bytes without requiring Enter.
	hidden.Cc[unix.VMIN] = 1
	hidden.Cc[unix.VTIME] = 0

	if err := unix.IoctlSetTermios(
		fd,
		unix.TCSETS,
		&hidden,
	); err != nil {
		return nil, fmt.Errorf(
			"disable terminal echo: %w",
			err,
		)
	}

	defer func() {
		restoreErr := unix.IoctlSetTermios(
			fd,
			unix.TCSETS,
			original,
		)

		if restoreErr != nil {
			clearInitAdminBytes(result)
			result = nil
			returnErr = fmt.Errorf(
				"restore terminal settings: %w",
				restoreErr,
			)
		}
	}()

	if _, err := io.WriteString(
		p.file,
		prompt,
	); err != nil {
		return nil, fmt.Errorf(
			"display password prompt: %w",
			err,
		)
	}

	result, returnErr = readInitAdminPasswordLine(
		p.reader,
	)

	// Only an empty line break is printed; never the
	// input, its hash or any part of the password.
	if _, err := io.WriteString(
		p.file,
		"\n",
	); err != nil && returnErr == nil {
		clearInitAdminBytes(result)
		result = nil
		returnErr = fmt.Errorf(
			"write terminal newline: %w",
			err,
		)
	}

	return result, returnErr
}
