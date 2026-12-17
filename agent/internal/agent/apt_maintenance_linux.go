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
	"strconv"
	"strings"
	"time"
)

// A periodic cache reading is separate from the 20-second presence heartbeat.
// Six hours is the fallback until a valid Manager policy is received.
const aptMaintenanceInterval = 6 * time.Hour
const aptMaintenanceRequestLimit = 4 << 20

func aptMaintenanceErrorCode(err error) string {
	switch {
	case errors.Is(err, errAPTNoIndexes):
		return "no_indexes"
	case errors.Is(err, errAPTInvalidResult):
		return "invalid_result"
	default:
		// Includes timed-out/failed queries. Never transmit raw diagnostics.
		return "query_failed"
	}
}

// postAPTInventoryWithSimulation uses the same authenticated, CA-pinned
// HTTPS client as the heartbeat, with a separate size-bounded request.
func (c *Client) postAPTInventoryWithSimulation(ctx context.Context, snapshot *aptInventorySnapshot, collectErr error, simulation *aptSimulationReport) error {
	return c.postAPTInventoryAtEpoch(ctx, snapshot, collectErr, simulation, c.aptReleaseEpoch.Load())
}

func (c *Client) postAPTInventoryAtEpoch(ctx context.Context, snapshot *aptInventorySnapshot, collectErr error, simulation *aptSimulationReport, epoch int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if errors.Is(collectErr, errAPTUnsupportedOS) {
		return nil // Refuse to report APT maintenance for Ubuntu or another OS.
	}

	report := struct {
		ID         string                `json:"id"`
		Status     string                `json:"status"`
		ErrorCode  string                `json:"error_code,omitempty"`
		Inventory  *aptInventorySnapshot `json:"inventory,omitempty"`
		Simulation *aptSimulationReport  `json:"simulation,omitempty"`
		Autoremove *aptSimulationReport  `json:"autoremove,omitempty"`
	}{ID: c.id}

	if collectErr == nil && snapshot != nil {
		report.Status = "ok"
		report.Inventory = snapshot
		report.Simulation = simulation
		if c.aptAutoremoveSupported.Load() && c.aptAutoremoveCollect != nil {
			report.Autoremove = collectAPTSimulationReport(ctx, c.aptAutoremoveCollect)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !c.aptAutoremoveSupported.Load() {
			report.Autoremove = nil
		}
	} else {
		report.Status = "error"
		if collectErr == nil {
			collectErr = errAPTInvalidResult
		}
		report.ErrorCode = aptMaintenanceErrorCode(collectErr)
	}

	payload, err := json.Marshal(report)
	if err != nil || len(payload) > aptMaintenanceRequestLimit {
		return errors.New("APT maintenance report cannot be encoded within size limit")
	}
	if !strings.HasSuffix(c.endpoint, "/api/v1/agent/heartbeat") {
		return errors.New("invalid Agent heartbeat endpoint")
	}
	endpoint := strings.TrimSuffix(c.endpoint, "/heartbeat") + "/maintenance"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	if epoch > 0 {
		req.Header.Set("X-HMA-APT-Release-Epoch", strconv.FormatInt(epoch, 10))
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("APT maintenance HTTPS request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("APT maintenance rejected: HTTP %d", resp.StatusCode)
	}
	return nil
}

// The Manager uses integer seconds and requires a report collected strictly
// after acknowledgement of the previous operation. A full monotonic second
// after the HTTPS acknowledgement prevents same-second equality on synced clocks.
func waitAPTFreshObservation(ctx context.Context) bool {
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}

// runAPTMaintenance shares one worker for native APT refresh commands and
// inventory collection. The heartbeat is never blocked by either operation.
func (c *Client) runAPTMaintenance(ctx context.Context, logger *log.Logger, commands <-chan string) {
	var lastReadAttempt time.Time
	var completedRestoreRead int64

	restoreReadDue := func() bool {
		request := c.aptReadRequest.Load()
		return request > 0 && request != completedRestoreRead
	}

	retry := time.NewTicker(heartbeatInterval)
	defer retry.Stop()

	state := aptRefreshState{}
	if c.aptRefreshStatePath != "" {
		var err error
		state, err = loadAPTRefreshState(c.aptRefreshStatePath)
		if err != nil {
			// A damaged refresh record must not disable periodic APT inventory.
			logger.Printf("agent APT refresh state unavailable: %v", err)
			c.aptRefreshStatePath = ""
		}
	}
	collect := func() {
		if ctx.Err() != nil {
			return
		}
		// Keep InventoryPending durable until both acknowledgement and a new
		// report succeed. Never publish a post-refresh plan before its result.
		if state.InventoryPending && (!state.Acknowledged || !waitAPTFreshObservation(ctx)) {
			return
		}
		defer func() {
			lastReadAttempt = time.Now()
		}()
		request := c.aptReadRequest.Load()
		epoch := c.aptReleaseEpoch.Load()
		if !c.aptReleaseUnchanged(os.ReadFile) {
			return
		}

		snapshot, err := c.maintenanceCollect(ctx)
		if errors.Is(err, errAPTUnsupportedOS) || ctx.Err() != nil {
			return
		}
		// Simulate only after a valid cache inventory. A simulation failure is
		// independently reported and never converts a valid inventory to zero.
		var simulation *aptSimulationReport
		if err == nil && snapshot != nil && c.aptSimulationCollect != nil {
			simulation = collectAPTSimulationReport(ctx, c.aptSimulationCollect)
		}
		if ctx.Err() != nil {
			return
		}
		if !c.aptReleaseUnchanged(os.ReadFile) || c.aptReleaseEpoch.Load() != epoch {
			return
		}
		if sendErr := c.postAPTInventoryAtEpoch(ctx, snapshot, err, simulation, epoch); sendErr != nil {
			if ctx.Err() == nil {
				logger.Printf("agent APT inventory: %v", sendErr)
			}
			return
		}
		completedRestoreRead = request

		if state.InventoryPending {
			next := state
			next.InventoryPending = false
			if err := saveAPTRefreshState(c.aptRefreshStatePath, next); err != nil {
				logger.Printf("agent APT inventory state: %v", err)
			} else {
				state = next
			}
		}
	}
	report := func() {
		if state.OperationID == "" || state.Status == "running" || state.Acknowledged || ctx.Err() != nil {
			return
		}
		if err := c.postAPTRefreshResult(ctx, state); err != nil {
			if ctx.Err() == nil {
				logger.Printf("agent APT refresh report: %v", err)
			}
			return
		}
		next := state
		next.Acknowledged = true
		if err := saveAPTRefreshState(c.aptRefreshStatePath, next); err != nil {
			logger.Printf("agent APT refresh acknowledgement: %v", err)
		} else {
			state = next
		}
	}

	// Read once on Agent startup, including after a disconnected restart.
	report()
	collect()
	for {
		select {
		case <-ctx.Done():
			return
		case op := <-commands:
			if !validAPTOperationID(op) || c.aptRefreshStatePath == "" || c.aptRefreshExecute == nil {
				continue
			}
			if state.OperationID == op {
				// Same order after a lost response: never run APT a second time.
				report()
				if state.InventoryPending && state.Acknowledged {
					collect()
				}
				continue
			}
			if state.OperationID != "" && (!state.Acknowledged || state.InventoryPending) {
				// Finish communicating the previous result before a new order.
				report()
				continue
			}
			next := aptRefreshState{OperationID: op, Status: "running"}
			if err := saveAPTRefreshState(c.aptRefreshStatePath, next); err != nil {
				logger.Printf("agent APT refresh cannot record start: %v", err)
				continue
			}
			state = next
			var outcome string
			var err error
			if !c.aptReleaseUnchanged(os.ReadFile) {
				outcome, err = "failed", errors.New("APT release changed; restart Agent before maintenance")
			} else {
				outcome, err = c.aptRefreshExecute(ctx)
			}
			if err != nil {
				logger.Printf("agent APT refresh helper: %v", err)
			}
			if outcome != "success" && outcome != "failed" {
				outcome = "unknown"
			}
			next = state
			next.Status = outcome
			next.InventoryPending = outcome == "success"
			if err := saveAPTRefreshState(c.aptRefreshStatePath, next); err != nil {
				logger.Printf("agent APT refresh cannot record result: %v", err)
				// Do not rerun the command, but keep the periodic inventory alive.
				// The durable 'running' state becomes 'unknown' on restart.
				continue
			}
			state = next
			report()
			if state.InventoryPending && state.Acknowledged {
				collect()
			}
		case <-c.aptReadWake:
			if restoreReadDue() {
				collect()
			}
		case <-retry.C:
			report()
			if state.InventoryPending || restoreReadDue() ||
				aptReadDue(lastReadAttempt, time.Now(), c.aptReadInterval()) {
				collect()
			}
		}
	}
}
