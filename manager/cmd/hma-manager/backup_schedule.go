package main

import (
	"errors"
	"time"

	"hma-next/internal/manager"
)

// backupCalendarDate encodes a local calendar date in UTC for date arithmetic,
// including zones where a daylight-saving transition occurs at midnight.
func backupCalendarDate(now time.Time, loc *time.Location) time.Time {
	local := now.In(loc)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
}

// firstDailyBackupInstant selects the first real minute at or after the
// requested wall-clock time on this local date. A missing date or a gap at
// the end of a date has no eligible instant. The UTC search bounds cover
// the IANA offsets on either side of the calendar day.
func firstDailyBackupInstant(date time.Time, loc *time.Location, hour, minute int) (time.Time, bool) {
	for candidate := date.Add(-24 * time.Hour); candidate.Before(date.Add(48 * time.Hour)); candidate = candidate.Add(time.Minute) {
		at := candidate.In(loc)
		if at.Year() == date.Year() && at.Month() == date.Month() && at.Day() == date.Day() && at.Hour()*60+at.Minute() >= hour*60+minute {
			return candidate.In(loc), true
		}
	}
	return time.Time{}, false
}

// nextDailyBackupAtTime uses the configured Manager time zone. During a
// repeated hour, only the first occurrence is eligible; during a gap, the
// first available minute is eligible. A skipped calendar date is skipped.
func nextDailyBackupAtTime(now time.Time, hour, minute int) (time.Time, error) {
	if hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return time.Time{}, errors.New("invalid backup schedule")
	}
	loc, err := manager.BackupLocation()
	if err != nil {
		return time.Time{}, err
	}
	date := backupCalendarDate(now, loc)
	for day := 0; day < 3; day++ {
		if at, ok := firstDailyBackupInstant(date.AddDate(0, 0, day), loc, hour, minute); ok && at.After(now) {
			return at, nil
		}
	}
	return time.Time{}, errors.New("cannot calculate next backup")
}
