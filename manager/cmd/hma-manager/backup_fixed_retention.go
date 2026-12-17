package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

type backupKind string

const (
	backupAutomatic backupKind = "automatic"
	backupManual    backupKind = "manual"
	backupMigration backupKind = "migration"

	automaticBackupLimit = 7
	manualBackupLimit    = 7
	migrationBackupLimit = 2
)

var (
	automaticBackupName = regexp.MustCompile(
		`^hma-auto-[0-9]{8}-[0-9]{6}\.tar\.gz$`,
	)
	manualBackupName = regexp.MustCompile(
		`^hma-manual-[0-9]{8}-[0-9]{6}-[0-9a-f]{32}\.tar\.gz$`,
	)
	migrationBackupName = regexp.MustCompile(
		`^hma-before-migration-[0-9]{8}-[0-9]{6}-[0-9a-f]{32}\.tar\.gz$`,
	)
)

func classifyBackup(name string) backupKind {
	switch {
	case automaticBackupName.MatchString(name):
		return backupAutomatic
	case manualBackupName.MatchString(name):
		return backupManual
	case migrationBackupName.MatchString(name):
		return backupMigration
	default:
		return ""
	}
}

func backupLimit(kind backupKind) int {
	switch kind {
	case backupAutomatic:
		return automaticBackupLimit
	case backupManual:
		return manualBackupLimit
	case backupMigration:
		return migrationBackupLimit
	default:
		return 0
	}
}

type backupArchive struct {
	name     string
	modified time.Time
	size     int64
}

// Only completed private regular archives are managed.
// Unknown files, temporary files and symlinks are ignored.
func listBackupArchives(
	dir string, kind backupKind,
) ([]backupArchive, error) {
	if backupLimit(kind) == 0 {
		return nil, fmt.Errorf("invalid backup category")
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	return collectBackupArchives(entries, kind)
}

func collectBackupArchives(
	entries []os.DirEntry, kind backupKind,
) ([]backupArchive, error) {
	archives := make([]backupArchive, 0)

	for _, entry := range entries {
		if classifyBackup(entry.Name()) != kind {
			continue
		}

		info, err := entry.Info()

		// Retention may have removed this archive
		// since the directory was read.
		if errors.Is(err, os.ErrNotExist) {
			continue
		}

		if err != nil {
			return nil, err
		}

		if !info.Mode().IsRegular() ||
			info.Mode().Perm() != 0600 ||
			info.Size() == 0 {
			continue
		}

		archives = append(archives, backupArchive{
			name:     entry.Name(),
			modified: info.ModTime(),
			size:     info.Size(),
		})
	}

	sort.Slice(archives, func(i, j int) bool {
		if archives[i].modified.Equal(archives[j].modified) {
			return archives[i].name > archives[j].name
		}

		return archives[i].modified.After(
			archives[j].modified,
		)
	})

	return archives, nil
}

// Apply retention only after successful archive creation.
// The newly created archive must always be preserved,
// even if the system clock has moved backwards.
func applyFixedBackupRetention(
	dir string, kind backupKind, protected string,
) error {
	limit := backupLimit(kind)

	if limit == 0 || classifyBackup(protected) != kind {
		return fmt.Errorf("invalid backup retention request")
	}

	archives, err := listBackupArchives(dir, kind)
	if err != nil {
		return err
	}

	found := false

	for _, archive := range archives {
		if archive.name == protected {
			found = true
			break
		}
	}

	if !found {
		return fmt.Errorf("protected backup not available")
	}

	if len(archives) <= limit {
		return nil
	}

	directory, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer directory.Close()

	// Ensure the new archive directory entry is durable
	// before deleting any previous archive.
	if err := directory.Sync(); err != nil {
		return err
	}

	remaining := limit - 1

	for _, archive := range archives {
		if archive.name == protected {
			continue
		}

		if remaining > 0 {
			remaining--
			continue
		}

		path := filepath.Join(dir, archive.name)

		if err := os.Remove(path); err != nil {
			return fmt.Errorf("remove old backup: %w", err)
		}
	}

	return directory.Sync()
}

// Retention failure is separate from successful backup creation.
// The next successful backup can retry cleanup.
func retainCompletedBackup(
	dir string, kind backupKind, name string,
) {
	if err := applyFixedBackupRetention(dir, kind, name); err != nil {
		log.Printf("%s backup: retention failed: %v", kind, err)
	}
}
