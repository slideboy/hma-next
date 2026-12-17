package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

const backupResultsFilename = ".hma-backup-results.json"

const backupResultsMaxSize = 4096

type backupResult struct {
	Status     string `json:"status"`
	Archive    string `json:"archive"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at"`
}

type backupResults struct {
	Automatic backupResult `json:"automatic"`
	Manual    backupResult `json:"manual"`
}

func defaultBackupResults() backupResults {
	return backupResults{
		Automatic: backupResult{Status: "idle"},
		Manual:    backupResult{Status: "idle"},
	}
}

func validateBackupResult(
	kind backupKind, result backupResult,
) error {
	if kind != backupAutomatic && kind != backupManual {
		return errors.New("invalid backup result category")
	}

	if result.Status == "idle" {
		if result == (backupResult{Status: "idle"}) {
			return nil
		}
		return errors.New("invalid idle backup result")
	}

	if _, err := time.Parse(
		time.RFC3339Nano, result.StartedAt,
	); err != nil {
		return errors.New("invalid backup start time")
	}

	switch result.Status {
	case "running", "interrupted":
		if result.Archive != "" || result.FinishedAt != "" {
			return errors.New("invalid unfinished backup result")
		}

	case "success", "failed":
		if _, err := time.Parse(
			time.RFC3339Nano, result.FinishedAt,
		); err != nil {
			return errors.New("invalid backup finish time")
		}

		if result.Status == "success" {
			if classifyBackup(result.Archive) != kind {
				return errors.New("invalid backup archive name")
			}
		} else if result.Archive != "" {
			return errors.New("failed backup references an archive")
		}

	default:
		return errors.New("invalid backup result status")
	}

	return nil
}

func validateBackupResults(results backupResults) error {
	if err := validateBackupResult(
		backupAutomatic, results.Automatic,
	); err != nil {
		return fmt.Errorf("automatic result: %w", err)
	}

	if err := validateBackupResult(
		backupManual, results.Manual,
	); err != nil {
		return fmt.Errorf("manual result: %w", err)
	}

	return nil
}

func readBackupResults(dir string) (backupResults, error) {
	path := filepath.Join(dir, backupResultsFilename)

	file, err := os.OpenFile(
		path,
		os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK,
		0,
	)

	if errors.Is(err, os.ErrNotExist) {
		return defaultBackupResults(), nil
	}
	if err != nil {
		return backupResults{}, err
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return backupResults{}, err
	}

	if !info.Mode().IsRegular() ||
		info.Mode().Perm() != 0600 ||
		info.Size() > backupResultsMaxSize {
		return backupResults{}, errors.New(
			"invalid backup results file",
		)
	}

	data, err := io.ReadAll(
		io.LimitReader(file, backupResultsMaxSize+1),
	)
	if err != nil {
		return backupResults{}, err
	}

	if len(data) > backupResultsMaxSize {
		return backupResults{}, errors.New(
			"backup results file too large",
		)
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	var results backupResults

	if err := decoder.Decode(&results); err != nil {
		return backupResults{}, err
	}

	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return backupResults{}, errors.New(
			"unexpected backup results content",
		)
	}

	if err := validateBackupResults(results); err != nil {
		return backupResults{}, err
	}

	return results, nil
}

// The caller serializes updates to both categories.
func saveBackupResults(
	dir string, results backupResults,
) error {
	if err := validateBackupResults(results); err != nil {
		return err
	}

	path := filepath.Join(dir, backupResultsFilename)

	info, err := os.Lstat(path)

	switch {
	case err == nil:
		if !info.Mode().IsRegular() ||
			info.Mode().Perm() != 0600 {
			return errors.New("unsafe backup results destination")
		}

	case !errors.Is(err, os.ErrNotExist):
		return err
	}

	directory, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer directory.Close()

	file, err := os.CreateTemp(
		dir, ".hma-backup-results-*",
	)
	if err != nil {
		return err
	}

	defer os.Remove(file.Name())
	defer file.Close()

	if err := file.Chmod(0600); err != nil {
		return err
	}

	if err := json.NewEncoder(file).Encode(results); err != nil {
		return err
	}

	if err := file.Sync(); err != nil {
		return err
	}

	if err := file.Close(); err != nil {
		return err
	}

	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}

	return directory.Sync()
}

// A running operation left by an earlier process has no
// confirmed final result. Do not invent a completion time.
func recoverBackupResults(
	dir string,
) (backupResults, error) {
	results, err := readBackupResults(dir)
	if err != nil {
		return backupResults{}, err
	}

	changed := false

	for _, result := range []*backupResult{
		&results.Automatic,
		&results.Manual,
	} {
		if result.Status == "running" {
			result.Status = "interrupted"
			changed = true
		}
	}

	if changed {
		return results, saveBackupResults(dir, results)
	}

	return results, nil
}
