package agent

import (
	"net/http"
	"strconv"
	"time"
)

// A missing or invalid policy never replaces the last valid value.
func (c *Client) acceptAPTReadPolicy(header http.Header) {
	// Process the epoch before waking the maintenance worker. An old Manager
	// sends no epoch; after restoration to a pre-migration snapshot, zero is
	// also the correct compatibility value.
	valuesEpoch := header.Values("X-HMA-APT-Release-Epoch")
	if len(valuesEpoch) == 0 {
		c.aptReleaseEpoch.Store(0)
	} else if len(valuesEpoch) == 1 {
		if epoch, err := strconv.ParseInt(valuesEpoch[0], 10, 64); err == nil && epoch > 0 && strconv.FormatInt(epoch, 10) == valuesEpoch[0] {
			c.aptReleaseEpoch.Store(epoch)
		}
	}
	c.acceptAPTRestoreReadRequest(header)

	values := header.Values("X-HMA-APT-Read-Hours")
	if len(values) != 1 {
		return
	}

	var hours int64

	switch values[0] {
	case "1":
		hours = 1
	case "3":
		hours = 3
	case "6", "12", "24":
		// Older Managers may still advertise 12 or 24 hours.
		hours = 6
	default:
		return
	}

	c.aptReadHours.Store(hours)
}

// A repeated request must not launch another collection.
func (c *Client) acceptAPTRestoreReadRequest(header http.Header) {
	values := header.Values("X-HMA-APT-Read-Request")
	if len(values) != 1 {
		return
	}

	generation, err := strconv.ParseInt(values[0], 10, 64)
	if err != nil || generation <= 0 ||
		strconv.FormatInt(generation, 10) != values[0] {
		return
	}

	if c.aptReadRequest.Swap(generation) == generation {
		return
	}

	select {
	case c.aptReadWake <- struct{}{}:
	default:
	}
}

func (c *Client) aptReadInterval() time.Duration {
	hours := c.aptReadHours.Load()

	switch hours {
	case 1, 3, 6:
		return time.Duration(hours) * time.Hour
	default:
		return aptMaintenanceInterval
	}
}

// Recalculate from the last attempt, not from every heartbeat.
// Failed attempts also advance the schedule to avoid tight retry loops.
func aptReadDue(last, now time.Time, interval time.Duration) bool {
	return interval > 0 &&
		(last.IsZero() || now.Sub(last) >= interval)
}
