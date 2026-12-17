//go:build linux

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

// Uses the already tested durable APT refresh state format on a SEPARATE file.
// A restart converts 'running' to unknown and never executes it again.
func (c *Client) postAPTInstallResult(ctx context.Context, state aptRefreshState) error {
	return c.postAPTWriteResult(ctx, state, false)
}

func (c *Client) postAPTWriteResult(ctx context.Context, state aptRefreshState, cleanup bool) error {
	if !state.valid() || state.Status == "running" {
		return errors.New("invalid install result")
	}
	payload, err := json.Marshal(struct {
		ID          string `json:"id"`
		OperationID string `json:"operation_id"`
		Status      string `json:"status"`
	}{c.id, state.OperationID, state.Status})
	if err != nil {
		return err
	}
	endpoint := strings.TrimSuffix(c.endpoint, "/heartbeat") + "/apt-install-result"
	if cleanup {
		endpoint = strings.TrimSuffix(c.endpoint, "/heartbeat") + "/apt-autoremove-result"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("APT install result delivery: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return fmt.Errorf("APT install result rejected: HTTP %d", res.StatusCode)
	}
	return nil
}

func (c *Client) runAPTInstall(ctx context.Context, logger *log.Logger, commands <-chan string, heartbeatWake chan<- struct{}) {
	var execute func(context.Context, string) (string, error)
	if c.aptInstallExecute != nil {
		execute = c.aptInstallExecute
	}
	c.runAPTWrite(ctx, logger, commands, heartbeatWake,
		c.aptInstallStatePath, false, execute)
}

func (c *Client) runAPTWrite(ctx context.Context, logger *log.Logger,
	commands <-chan string, heartbeatWake chan<- struct{},
	statePath string, cleanup bool,
	execute func(context.Context, string) (string, error)) {

	state, err := loadAPTRefreshState(statePath)
	if err != nil {
		logger.Printf("APT install state unavailable: %v", err)
		return
	}
	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()
	report := func() {
		if state.OperationID == "" || state.Status == "running" || state.Acknowledged || ctx.Err() != nil {
			return
		}
		if err := c.postAPTWriteResult(ctx, state, cleanup); err != nil {
			logger.Printf("APT install result: %v", err)
			return
		}
		next := state
		next.Acknowledged = true
		if err := saveAPTRefreshState(statePath, next); err != nil {
			logger.Printf("APT install acknowledgement: %v", err)
		} else {
			state = next
			if cleanup && (state.Status != "unknown" || state.CleanupResolved) {
				c.aptAutoremoveActive.Store(false)
			}
		}
	}
	collect := func() bool {
		if ctx.Err() != nil || c.maintenanceCollect == nil || !waitAPTFreshObservation(ctx) {
			return c.maintenanceCollect == nil
		}
		epoch := c.aptReleaseEpoch.Load()
		if !c.aptReleaseUnchanged(os.ReadFile) {
			return false
		}
		inventory, err := c.maintenanceCollect(ctx)
		var simulation *aptSimulationReport
		if err == nil && inventory != nil && c.aptSimulationCollect != nil {
			simulation = collectAPTSimulationReport(ctx, c.aptSimulationCollect)
		}
		if ctx.Err() == nil && c.aptReleaseUnchanged(os.ReadFile) && c.aptReleaseEpoch.Load() == epoch {
			if postErr := c.postAPTInventoryAtEpoch(ctx, inventory, err, simulation, epoch); postErr != nil {
				logger.Printf("APT inventory after installation: %v", postErr)
				return false
			}
			return true
		}
		return false
	}
	inventoryDue := state.OperationID != "" && !state.Acknowledged && state.Status != "running" && (state.Status == "success" || cleanup)
	finishReports := func() {
		report()
		if inventoryDue && state.Acknowledged && collect() {
			inventoryDue = false
			if ctx.Err() == nil {
				select {
				case heartbeatWake <- struct{}{}:
				default:
				}
			}
		}
	}
	finishReports()
	for {
		select {
		case <-ctx.Done():
			return
		case command := <-commands:
			separator := "."
			if cleanup {
				separator = ":"
			}
			op, digest, hasDigest := strings.Cut(command, separator)
			if !validAPTOperationID(op) || execute == nil || !hasDigest || !aptAutoremoveDigestPattern.MatchString(digest) {
				continue
			}
			if state.OperationID == op {
				if cleanup && state.Acknowledged && (state.Status != "unknown" || state.CleanupResolved) {
					c.aptAutoremoveActive.Store(false)
				}
				finishReports()
				continue
			}
			if state.OperationID != "" && (!state.Acknowledged ||
				(cleanup && state.Status == "unknown" && !state.CleanupResolved)) {
				finishReports()
				continue
			}
			next := aptRefreshState{OperationID: op, Status: "running"}
			if err := saveAPTRefreshState(statePath, next); err != nil {
				logger.Printf("APT install start: %v", err)
				continue
			}
			state = next
			if ctx.Err() != nil {
				return
			}
			var outcome string
			var err error
			if !c.aptReleaseUnchanged(os.ReadFile) {
				outcome, err = "failed", errors.New("APT release changed; restart Agent before maintenance")
			} else {
				outcome, err = execute(ctx, digest)
			}
			if err != nil {
				logger.Printf("APT install helper: %v", err)
			}
			if outcome != "success" && outcome != "failed" {
				outcome = "unknown"
			}
			next = state
			next.Status = outcome
			if err := saveAPTRefreshState(statePath, next); err != nil {
				logger.Printf("APT install persist: %v", err)
				continue
			}
			state = next
			inventoryDue = outcome == "success" || cleanup
			finishReports()
		case <-ticker.C:
			finishReports()
		}
	}
}
