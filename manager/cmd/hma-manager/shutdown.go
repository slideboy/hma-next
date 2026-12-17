package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// Keep the normal shutdown within Docker's default
// Linux stop timeout, leaving a small safety margin.
const managerShutdownTimeout = 8 * time.Second

func runManagerWithSignals(
	run func(context.Context, context.CancelFunc) error,
) error {
	ctx, stopSignals := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stopSignals()

	return runManagerLifecycle(
		ctx, managerShutdownTimeout, run,
	)
}

// The deadline covers the entire shutdown, including
// HTTP requests, background jobs and deferred SQLite close.
//
// If cleanup exceeds the deadline, main must exit with
// a nonzero status. Never report an unfinished shutdown
// as successful or close SQLite from a competing goroutine.
func runManagerLifecycle(
	parent context.Context,
	timeout time.Duration,
	run func(context.Context, context.CancelFunc) error,
) error {
	ctx, stop := context.WithCancel(parent)
	defer stop()

	done := make(chan error, 1)

	go func() {
		done <- run(ctx, stop)
	}()

	finish := func(err error) error {
		if err != nil {
			return fmt.Errorf(
				"HMA Next Manager: shutdown failed: %w",
				err,
			)
		}

		log.Print("HMA Next Manager: shutdown completed")
		return nil
	}

	select {
	case err := <-done:
		if ctx.Err() == nil {
			return err
		}

		log.Print("HMA Next Manager: shutdown requested")
		return finish(err)

	case <-ctx.Done():
		log.Print("HMA Next Manager: shutdown requested")
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case err := <-done:
		return finish(err)

	case <-timer.C:
		return fmt.Errorf(
			"HMA Next Manager: shutdown failed: "+
				"cleanup deadline exceeded (%s): %w",
			timeout,
			context.DeadlineExceeded,
		)
	}
}

// A canceled lifecycle prevents new backups.
// Existing HTTP requests retain their own contexts.
//
// Shutdown and background cleanup must finish before
// returning to the caller that owns the SQLite connection.
func serveManagerHTTPS(
	ctx context.Context,
	stop context.CancelFunc,
	server *http.Server,
	serve func() error,
	waitBackground func(),
) error {
	done := make(chan error, 1)

	go func() {
		done <- serve()
	}()

	var serveErr error
	serverFinished := false

	select {
	case <-ctx.Done():

	case serveErr = <-done:
		serverFinished = true

		// An unexpected listener failure must also stop
		// the scheduler and the backup coordinator.
		stop()

		if serveErr == nil {
			serveErr = errors.New(
				"HTTPS server exited unexpectedly",
			)
		}
	}

	// Do not pass the canceled lifecycle context here.
	// The outer lifecycle enforces the global deadline.
	shutdownErr := server.Shutdown(context.Background())

	if !serverFinished {
		serveErr = <-done

		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
	}

	// This includes the automatic scheduler, manual
	// backups, retention and persistent result updates.
	waitBackground()

	if serveErr != nil {
		serveErr = fmt.Errorf("serve HTTPS: %w", serveErr)
	}

	if shutdownErr != nil {
		shutdownErr = fmt.Errorf(
			"shutdown HTTPS: %w", shutdownErr,
		)
	}

	return errors.Join(serveErr, shutdownErr)
}
