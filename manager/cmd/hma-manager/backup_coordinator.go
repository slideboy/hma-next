package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	errBackupBusy        = errors.New("backup already running")
	errBackupUnavailable = errors.New("backup unavailable")
)

// backupManualState describes the latest manual backup and
// the current availability of the shared backup engine.
type backupManualState struct {
	Busy       bool   `json:"busy"`
	ActiveType string `json:"active_type"`
	Status     string `json:"status"`
	Archive    string `json:"archive"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at"`
}

// backupCoordinator serializes manual and scheduled backups
// within one Manager process.
//
// The mutex protects state transitions and small metadata updates.
// Archive creation and retention run outside the mutex.
type backupCoordinator struct {
	mu              sync.Mutex
	ctx             context.Context
	dir             string
	create          func(context.Context, string) error
	manualCreate    func(context.Context, string) error
	manualDone      chan struct{}
	current         backupManualState
	results         backupResults
	resultsWritable bool
	metadataOK      bool
}

func newBackupCoordinator(
	ctx context.Context,
	dir string,
	create func(context.Context, string) error,
) *backupCoordinator {
	c := &backupCoordinator{
		ctx:          ctx,
		dir:          dir,
		create:       create,
		manualCreate: create,
		current: backupManualState{
			Status: "idle",
		},
		results: defaultBackupResults(),
	}

	if strings.TrimSpace(dir) == "" {
		return c
	}

	results, err := recoverBackupResults(dir)

	if validateBackupResults(results) == nil {
		c.results = results
		c.resultsWritable = true
	}

	if err != nil {
		log.Printf("backup results: recovery failed: %v", err)
	} else {
		c.metadataOK = true
	}

	// Keep the existing manual API contract until the
	// interrupted status is supported by the frontend.
	manual := c.results.Manual

	if manual.Status == "success" || manual.Status == "failed" {
		c.current.Status = manual.Status
		c.current.Archive = manual.Archive
		c.current.StartedAt = manual.StartedAt
		c.current.FinishedAt = manual.FinishedAt
	}

	return c
}

// state returns a consistent copy without waiting for
// the active backup operation to finish.
func (c *backupCoordinator) state() backupManualState {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.current
}

// startManual accepts one manual backup and starts it using
// the Manager lifecycle context, not the HTTP request context.
func (c *backupCoordinator) startManual() (backupManualState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.ctx == nil ||
		c.manualCreate == nil ||
		strings.TrimSpace(c.dir) == "" ||
		c.ctx.Err() != nil {
		return c.current, errBackupUnavailable
	}

	if c.current.Busy {
		return c.current, errBackupBusy
	}

	var suffix [16]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return c.current, fmt.Errorf(
			"generate manual backup name: %w", err,
		)
	}

	now := time.Now().UTC()

	name := fmt.Sprintf(
		"hma-manual-%s-%s.tar.gz",
		now.Format("20060102-150405"),
		hex.EncodeToString(suffix[:]),
	)

	c.current = backupManualState{
		Busy:       true,
		ActiveType: "manual",
		Status:     "running",
		StartedAt:  now.Format(time.RFC3339Nano),
	}

	c.recordBackupResultLocked(
		backupManual,
		backupResult{
			Status:    "running",
			StartedAt: c.current.StartedAt,
		},
	)

	accepted := c.current

	done := make(chan struct{})
	c.manualDone = done

	go func() {
		defer close(done)
		c.runManual(name)
	}()

	return accepted, nil
}

// Call only after cancellation of the Manager lifecycle.
// Taking the mutex also waits for an admission already
// in progress when cancellation was requested.
func (c *backupCoordinator) waitForManual() {
	c.mu.Lock()
	done := c.manualDone
	c.mu.Unlock()

	if done != nil {
		<-done
	}
}

func (c *backupCoordinator) runManual(name string) {
	path := filepath.Join(c.dir, name)
	err := c.manualCreate(c.ctx, path)

	if err == nil {
		retainCompletedBackup(c.dir, backupManual, name)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.current.Busy = false
	c.current.ActiveType = ""
	c.current.FinishedAt = time.Now().UTC().Format(
		time.RFC3339Nano,
	)

	if err != nil {
		c.current.Status = "failed"
		c.current.Archive = ""

		log.Printf("manual backup: failed: %v", err)
	} else {
		c.current.Status = "success"
		c.current.Archive = name
	}

	c.recordBackupResultLocked(
		backupManual,
		backupResult{
			Status:     c.current.Status,
			Archive:    c.current.Archive,
			StartedAt:  c.current.StartedAt,
			FinishedAt: c.current.FinishedAt,
		},
	)
}

// runAutomatic reserves the shared engine only when the
// existing scheduler actually requests archive creation.
//
// The reservation remains active until the scheduler
// finishes the complete operation, including retention.
func (c *backupCoordinator) runAutomatic(
	ctx context.Context,
	check func(
		context.Context,
		func(context.Context, string) error,
	) error,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	if c.create == nil {
		return errBackupUnavailable
	}

	acquired := false
	checkedAt := time.Now().UTC().Format(time.RFC3339Nano)

	defer func() {
		if acquired {
			c.mu.Lock()
			c.current.Busy = false
			c.current.ActiveType = ""
			c.mu.Unlock()
		}
	}()

	err := check(
		ctx,
		func(ctx context.Context, path string) error {
			if err := ctx.Err(); err != nil {
				return err
			}

			c.mu.Lock()

			// Cancellation may occur while waiting
			// to acquire the coordinator mutex.
			if err := ctx.Err(); err != nil {
				c.mu.Unlock()
				return err
			}

			if !acquired {
				if c.current.Busy {
					c.mu.Unlock()
					return errBackupBusy
				}

				c.current.Busy = true
				c.current.ActiveType = "automatic"
				acquired = true
			}

			result := backupResult{
				Status:    "running",
				StartedAt: time.Now().UTC().Format(time.RFC3339Nano),
			}

			c.recordBackupResultLocked(backupAutomatic, result)
			c.mu.Unlock()

			err := c.create(ctx, path)

			result.FinishedAt = time.Now().UTC().Format(time.RFC3339Nano)

			if err != nil {
				result.Status = "failed"
			} else {
				result.Status = "success"
				result.Archive = filepath.Base(path)
			}

			c.mu.Lock()
			c.recordBackupResultLocked(backupAutomatic, result)
			c.mu.Unlock()

			return err
		},
	)

	// A manual backup may be running. This is not a
	// scheduler failure: retry at the next normal check.
	if errors.Is(err, errBackupBusy) {
		return nil
	}

	// Only a confirmed, due backup that failed its storage
	// preflight is recorded here. Ordinary scheduler checks
	// and failures already recorded by create are excluded.
	if !acquired &&
		errors.Is(err, errAutomaticBackupPreflight) &&
		ctx.Err() == nil {

		c.mu.Lock()
		defer c.mu.Unlock()

		if c.current.Busy {
			return nil
		}

		c.recordBackupResultLocked(
			backupAutomatic,
			backupResult{
				Status:    "failed",
				StartedAt: checkedAt,
				FinishedAt: time.Now().UTC().Format(
					time.RFC3339Nano,
				),
			},
		)
	}

	return err
}

// resultsState returns the latest results and persistence health.
func (c *backupCoordinator) resultsState() (backupResults, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.results, c.metadataOK
}

// The caller holds c.mu. Metadata failures do not prevent
// archive creation and do not change its result.
func (c *backupCoordinator) recordBackupResultLocked(
	kind backupKind, result backupResult,
) {
	if err := validateBackupResult(kind, result); err != nil {
		log.Printf("backup results: invalid update: %v", err)
		return
	}

	switch kind {
	case backupAutomatic:
		c.results.Automatic = result
	case backupManual:
		c.results.Manual = result
	}

	// Preserve unreadable or corrupt existing metadata.
	if !c.resultsWritable {
		c.metadataOK = false
		return
	}

	if err := saveBackupResults(c.dir, c.results); err != nil {
		c.metadataOK = false
		log.Printf("backup results: persistence failed: %v", err)
		return
	}

	c.metadataOK = true
}
