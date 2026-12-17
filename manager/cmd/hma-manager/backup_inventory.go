package main

import (
	"fmt"
	"sort"
	"time"
)

// backupInventoryEntry describes an available user archive.
// Its modification time reflects the filesystem timestamp,
// not the scheduled backup time encoded in its filename.
type backupInventoryEntry struct {
	Name       string     `json:"name"`
	Type       backupKind `json:"type"`
	ModifiedAt time.Time  `json:"modified_at"`
	Size       int64      `json:"size"`
}

// listUserBackupArchives reuses the retention inventory.
// Internal migration archives are never exposed.
// This operation is strictly read-only.
func listUserBackupArchives(
	dir string,
) ([]backupInventoryEntry, error) {
	entries := make([]backupInventoryEntry, 0)

	for _, kind := range []backupKind{
		backupAutomatic,
		backupManual,
	} {
		archives, err := listBackupArchives(dir, kind)
		if err != nil {
			return nil, fmt.Errorf(
				"list %s backups: %w", kind, err,
			)
		}

		for _, archive := range archives {
			entries = append(entries, backupInventoryEntry{
				Name:       archive.name,
				Type:       kind,
				ModifiedAt: archive.modified.UTC(),
				Size:       archive.size,
			})
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].ModifiedAt.Equal(entries[j].ModifiedAt) {
			return entries[i].Name > entries[j].Name
		}

		return entries[i].ModifiedAt.After(
			entries[j].ModifiedAt,
		)
	})

	return entries, nil
}
