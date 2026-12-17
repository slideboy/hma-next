//go:build linux

package agent

import (
	"context"
	"time"
)

// aptSimulationReport is an observation only; it grants no permission to
// install anything. Raw APT diagnostics never leave the machine.
type aptSimulationReport struct {
	Status    string             `json:"status"`
	ErrorCode string             `json:"error_code,omitempty"`
	CheckedAt *time.Time         `json:"checkedAt,omitempty"`
	Plan      *APTSimulationPlan `json:"plan,omitempty"`
}

func collectAPTSimulationReport(ctx context.Context, collect func(context.Context) (APTSimulationPlan, error)) *aptSimulationReport {
	plan, err := collect(ctx)
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return &aptSimulationReport{Status: "error", ErrorCode: "simulation_failed"}
	}
	now := time.Now().UTC()
	return &aptSimulationReport{Status: "ok", CheckedAt: &now, Plan: &plan}
}
