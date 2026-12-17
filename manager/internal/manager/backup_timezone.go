package manager

import (
	"fmt"
	"os"
	"time"
	_ "time/tzdata"
)

// BackupLocation is the shared source of truth for the scheduler and API.
// TZ is fixed by the container configuration; an absent or empty TZ retains
// the historical schedule. Local is not a stable named time zone.
func BackupLocation() (*time.Location, error) {
	name := os.Getenv("TZ")
	if name == "" {
		name = "Europe/Paris"
	}
	if name == "Local" {
		return nil, fmt.Errorf("invalid TZ %q: use a named time zone", name)
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("invalid TZ %q: %w", name, err)
	}
	return loc, nil
}
