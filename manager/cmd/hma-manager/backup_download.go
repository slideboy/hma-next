package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

var errBackupArchiveNotFound = errors.New(
	"backup archive not found",
)

// openUserBackupArchive opens only completed private user archives.
// The descriptor remains valid if retention unlinks the archive
// during an active download.
func openUserBackupArchive(
	dir, name string,
) (*os.File, int64, error) {
	kind := classifyBackup(name)

	if kind != backupAutomatic && kind != backupManual {
		return nil, 0, errBackupArchiveNotFound
	}

	if strings.TrimSpace(dir) == "" {
		return nil, 0, errors.New(
			"backup directory unavailable",
		)
	}

	directory, err := os.OpenFile(
		dir,
		os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW,
		0,
	)

	if err != nil {
		return nil, 0, fmt.Errorf(
			"open backup directory: %w", err,
		)
	}
	defer directory.Close()

	// Open relative to the directory descriptor.
	// Never follow symbolic links and never block on a FIFO.
	fd, err := unix.Openat(
		int(directory.Fd()),
		name,
		unix.O_RDONLY|
			unix.O_NOFOLLOW|
			unix.O_NONBLOCK|
			unix.O_CLOEXEC,
		0,
	)

	if err != nil {
		if errors.Is(err, unix.ENOENT) ||
			errors.Is(err, unix.ELOOP) {
			return nil, 0, errBackupArchiveNotFound
		}

		return nil, 0, fmt.Errorf(
			"open backup archive: %w", err,
		)
	}

	file := os.NewFile(uintptr(fd), name)

	// Validate the opened descriptor rather than checking
	// a path before opening it.
	info, err := file.Stat()

	if err != nil {
		file.Close()
		return nil, 0, err
	}

	if !info.Mode().IsRegular() ||
		info.Mode().Perm() != 0600 ||
		info.Size() <= 0 {
		file.Close()
		return nil, 0, errBackupArchiveNotFound
	}

	return file, info.Size(), nil
}
