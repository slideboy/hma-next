package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"time"
)

// The read-only plan is an observation, never an execution approval. Keep all
// package actions and their versions for a later, separately approved workflow.
type AgentAPTSimulationOperation struct {
	Action         string `json:"action"`
	Name           string `json:"name"`
	CurrentVersion string `json:"currentVersion,omitempty"`
	TargetVersion  string `json:"targetVersion,omitempty"`
}

type AgentAPTSimulationPlan struct {
	Upgrades    []string                      `json:"upgrades"`
	Installs    []string                      `json:"installs"`
	Removals    []string                      `json:"removals"`
	NotUpgraded int                           `json:"notUpgraded"`
	Operations  []AgentAPTSimulationOperation `json:"operations"`
}

// Missing arrays and counts are not valid zero operations. Unlike ordinary Go
// decoding, this explicitly rejects an absent or null part of an APT plan.
func (p *AgentAPTSimulationPlan) UnmarshalJSON(data []byte) error {
	var raw struct {
		Upgrades    *[]string                      `json:"upgrades"`
		Installs    *[]string                      `json:"installs"`
		Removals    *[]string                      `json:"removals"`
		NotUpgraded *int                           `json:"notUpgraded"`
		Operations  *[]AgentAPTSimulationOperation `json:"operations"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("invalid APT simulation JSON")
	}
	if raw.Upgrades == nil || raw.Installs == nil || raw.Removals == nil || raw.NotUpgraded == nil || raw.Operations == nil {
		return errors.New("incomplete APT simulation plan")
	}
	*p = AgentAPTSimulationPlan{Upgrades: *raw.Upgrades, Installs: *raw.Installs,
		Removals: *raw.Removals, NotUpgraded: *raw.NotUpgraded, Operations: *raw.Operations}
	return nil
}

type AgentAPTSimulationReport struct {
	Status    string                  `json:"status"`
	ErrorCode string                  `json:"error_code,omitempty"`
	CheckedAt *time.Time              `json:"checkedAt,omitempty"`
	Plan      *AgentAPTSimulationPlan `json:"plan,omitempty"`
}

// Status indicates the latest attempt. Plan and checkedAt, when present,
// describe the last successful simulation and are historical after an error.
type AgentAPTSimulationState struct {
	Status        string                  `json:"status"`
	ErrorCode     string                  `json:"error_code,omitempty"`
	LastAttemptAt int64                   `json:"last_attempt_at"`
	LastSuccessAt int64                   `json:"last_success_at,omitempty"`
	CheckedAt     *time.Time              `json:"checkedAt,omitempty"`
	Plan          *AgentAPTSimulationPlan `json:"plan,omitempty"`
}

// Called inside the same authenticated transaction as the inventory. A bad
// simulation record must roll back the entire HTTP report atomically.
func saveAgentAPTSimulationTx(ctx context.Context, tx *sql.Tx, id string, report AgentAPTSimulationReport, now int64) error {
	switch report.Status {
	case "ok":
		if report.Plan == nil || report.CheckedAt == nil || report.CheckedAt.IsZero() || report.ErrorCode != "" {
			return errors.New("invalid APT simulation success")
		}
		data, err := json.Marshal(report.Plan)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO hma_agent_apt_simulation
            (agent_id,status,error_code,last_attempt_at,last_success_at,checked_at,plan_json)
            VALUES(?,'ok','',?,?,?,?)
            ON CONFLICT(agent_id) DO UPDATE SET
                status='ok',error_code='',last_attempt_at=excluded.last_attempt_at,
                last_success_at=excluded.last_success_at,checked_at=excluded.checked_at,
                plan_json=excluded.plan_json`,
			id, now, now, report.CheckedAt.UTC().Format(time.RFC3339Nano), string(data))
		return err
	case "error":
		if report.Plan != nil || report.CheckedAt != nil || (report.ErrorCode != "simulation_failed" && report.ErrorCode != "invalid_result") {
			return errors.New("invalid APT simulation failure")
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO hma_agent_apt_simulation
            (agent_id,status,error_code,last_attempt_at)
            VALUES(?,'error',?,?)
            ON CONFLICT(agent_id) DO UPDATE SET
                status='error',error_code=excluded.error_code,last_attempt_at=excluded.last_attempt_at`,
			id, report.ErrorCode, now)
		return err
	default:
		return errors.New("invalid APT simulation status")
	}
}

func ReadAgentAPTSimulation(ctx context.Context, db *sql.DB, id string) (*AgentAPTSimulationState, error) {
	if db == nil || id == "" {
		return nil, errors.New("invalid APT simulation lookup")
	}
	var state AgentAPTSimulationState
	var checkedAt string
	var planJSON sql.NullString
	err := db.QueryRowContext(ctx, `SELECT status,error_code,last_attempt_at,last_success_at,checked_at,plan_json
        FROM hma_agent_apt_simulation WHERE agent_id=?`, id).
		Scan(&state.Status, &state.ErrorCode, &state.LastAttemptAt, &state.LastSuccessAt, &checkedAt, &planJSON)
	if err != nil {
		return nil, err
	}
	if state.LastSuccessAt > 0 {
		if !planJSON.Valid {
			return nil, errors.New("missing persisted APT simulation")
		}
		t, err := time.Parse(time.RFC3339Nano, checkedAt)
		if err != nil {
			return nil, err
		}
		state.CheckedAt = &t
		var plan AgentAPTSimulationPlan
		if err := json.Unmarshal([]byte(planJSON.String), &plan); err != nil {
			return nil, err
		}
		state.Plan = &plan
	}
	return &state, nil
}
