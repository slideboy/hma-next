package storage

import (
	"bytes"
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"time"
)

// AgentAPTPackage is an upgrade candidate from the Agent's EXISTING local cache.
// Neither this record nor its receipt authorizes an APT operation.
type AgentAPTPackage struct {
	Name             string `json:"name"`
	InstalledVersion string `json:"installedVersion"`
	AvailableVersion string `json:"availableVersion"`
	Security         *bool  `json:"security,omitempty"`
}

// AgentAPTInventory matches the read-only Debian collector's A1 snapshot.
// CheckedAt is supplied by the Agent; the Manager's timestamps are separate.
type AgentAPTInventory struct {
	Updates         int               `json:"updates"`
	SecurityUpdates *int              `json:"securityUpdates,omitempty"`
	Packages        []AgentAPTPackage `json:"packages"`
	CheckedAt       time.Time         `json:"checkedAt"`
	Source          string            `json:"source"`
}

// Reject a missing count or a null package list: neither is evidence for zero
// updates. This is intentionally stricter than Go's default zero-value decode.
func (i *AgentAPTInventory) UnmarshalJSON(data []byte) error {
	var raw struct {
		Updates         *int               `json:"updates"`
		SecurityUpdates *int               `json:"securityUpdates"`
		Packages        *[]AgentAPTPackage `json:"packages"`
		CheckedAt       time.Time          `json:"checkedAt"`
		Source          string             `json:"source"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("invalid APT inventory JSON")
	}
	if raw.Updates == nil || raw.Packages == nil {
		return errors.New("APT update count and package list are required")
	}
	*i = AgentAPTInventory{
		Updates: *raw.Updates, SecurityUpdates: raw.SecurityUpdates, Packages: *raw.Packages,
		CheckedAt: raw.CheckedAt, Source: raw.Source,
	}
	return nil
}

// AgentAPTMaintenanceReport communicates either a successful observation or a
// bounded error code. It never contains a shell command or raw APT diagnostic.
type AgentAPTMaintenanceReport struct {
	ReleaseEpoch int64                     `json:"-"` // authenticated optional HTTP header, not a JSON field
	Status       string                    `json:"status"`
	ErrorCode    string                    `json:"error_code,omitempty"`
	Inventory    *AgentAPTInventory        `json:"inventory,omitempty"`
	Simulation   *AgentAPTSimulationReport `json:"simulation,omitempty"`
	Autoremove   *AgentAPTSimulationReport `json:"autoremove,omitempty"`
}

// AgentAPTInventoryState preserves the last successful observation when a
// subsequent collection fails. Missing row means no report was ever received.
type AgentAPTInventoryState struct {
	InstallDigest    string                    `json:"install_digest,omitempty"`
	AutoremoveDigest string                    `json:"autoremove_digest,omitempty"`
	Status           string                    `json:"status"`
	ErrorCode        string                    `json:"error_code,omitempty"`
	LastAttemptAt    int64                     `json:"last_attempt_at"`
	LastSuccessAt    int64                     `json:"last_success_at,omitempty"`
	Inventory        *AgentAPTInventory        `json:"inventory,omitempty"`
	Simulation       *AgentAPTSimulationState  `json:"simulation,omitempty"`
	Autoremove       *AgentAPTSimulationReport `json:"autoremove,omitempty"`
}

// SaveAgentAPTMaintenance authenticates the existing Agent identity and updates
// only its maintenance data. It does NOT update seen_at (heartbeat presence).
// Returning false means an unknown identity or invalid credential.
func SaveAgentAPTMaintenance(ctx context.Context, db *sql.DB, id string, tokenHash []byte, report AgentAPTMaintenanceReport, receivedAt time.Time) (bool, error) {
	if db == nil || id == "" || len(tokenHash) != 32 || (receivedAt.IsZero() || receivedAt.UTC().Unix() <= 0) ||
		(report.Status != "ok" && report.Status != "error") {
		return false, errors.New("invalid Agent APT maintenance persistence input")
	}
	if report.Status == "ok" && (report.Inventory == nil || report.ErrorCode != "") {
		return false, errors.New("invalid successful APT maintenance report")
	}
	if report.Status == "error" && (report.Inventory != nil || report.ErrorCode == "" || report.Simulation != nil || report.Autoremove != nil) {
		return false, errors.New("invalid failed APT maintenance report")
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var storedHash []byte
	err = tx.QueryRowContext(ctx, `SELECT token_hash FROM hma_agents WHERE id=?`, id).Scan(&storedHash)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if subtle.ConstantTimeCompare(storedHash, tokenHash) != 1 {
		return false, nil
	}

	var epoch int64
	if err := tx.QueryRowContext(ctx, `SELECT apt_release_epoch FROM hma_agents WHERE id=?`, id).Scan(&epoch); err != nil {
		return false, err
	}
	if report.ReleaseEpoch != epoch {
		return true, ErrAgentAPTReleaseChanged
	}
	now := receivedAt.UTC().Unix()
	if report.Status == "ok" {
		data, err := json.Marshal(report.Inventory.Packages)
		if err != nil {
			return false, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO hma_agent_apt_inventory
            (agent_id,status,error_code,last_attempt_at,last_success_at,checked_at,updates,packages_json,security_updates)
            VALUES(?,'ok','',?,?,?,?,?,?)
            ON CONFLICT(agent_id) DO UPDATE SET
                status='ok',error_code='',last_attempt_at=excluded.last_attempt_at,
                last_success_at=excluded.last_success_at,checked_at=excluded.checked_at,
                updates=excluded.updates,packages_json=excluded.packages_json,
                security_updates=excluded.security_updates`,
			id, now, now, report.Inventory.CheckedAt.UTC().Format(time.RFC3339Nano), report.Inventory.Updates, string(data), report.Inventory.SecurityUpdates)
		if err != nil {
			return false, err
		}
	} else {
		_, err = tx.ExecContext(ctx, `INSERT INTO hma_agent_apt_inventory
            (agent_id,status,error_code,last_attempt_at)
            VALUES(?,'error',?,?)
            ON CONFLICT(agent_id) DO UPDATE SET
                status='error',error_code=excluded.error_code,
                last_attempt_at=excluded.last_attempt_at`, id, report.ErrorCode, now)
		if err != nil {
			return false, err
		}
	}
	var autoremove any
	if report.Autoremove != nil {
		data, err := json.Marshal(report.Autoremove)
		if err != nil {
			return false, err
		}
		autoremove = string(data)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE hma_agent_apt_inventory SET autoremove_json=? WHERE agent_id=?`,
		autoremove, id); err != nil {
		return false, err
	}
	if report.Simulation != nil {
		if err := saveAgentAPTSimulationTx(ctx, tx, id, *report.Simulation, now); err != nil {
			return false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM hma_agent_apt_read_requests
		WHERE agent_id = ?
	`, id); err != nil {
		return false, err
	}

	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// ReadAgentAPTInventory is intended for a future authenticated administrator
// read endpoint; it never exposes any Agent credential.
func ReadAgentAPTInventory(ctx context.Context, db *sql.DB, id string) (*AgentAPTInventoryState, error) {
	if db == nil || id == "" {
		return nil, errors.New("invalid APT inventory lookup")
	}
	var state AgentAPTInventoryState
	var checkedAt string
	var updates sql.NullInt64
	var packagesJSON, autoremoveJSON sql.NullString
	var securityUpdates sql.NullInt64
	err := db.QueryRowContext(ctx, `SELECT status,error_code,last_attempt_at,last_success_at,
        checked_at,updates,packages_json,security_updates,autoremove_json FROM hma_agent_apt_inventory WHERE agent_id=?`, id).
		Scan(&state.Status, &state.ErrorCode, &state.LastAttemptAt, &state.LastSuccessAt,
			&checkedAt, &updates, &packagesJSON, &securityUpdates, &autoremoveJSON)
	if err != nil {
		return nil, err
	}
	if state.LastSuccessAt > 0 {
		t, err := time.Parse(time.RFC3339Nano, checkedAt)
		if err != nil || !updates.Valid || !packagesJSON.Valid {
			return nil, errors.New("invalid persisted APT inventory")
		}
		inventory := &AgentAPTInventory{Updates: int(updates.Int64), CheckedAt: t, Source: "apt-local-cache"}
		if securityUpdates.Valid {
			value := int(securityUpdates.Int64)
			inventory.SecurityUpdates = &value
		}
		if err := json.Unmarshal([]byte(packagesJSON.String), &inventory.Packages); err != nil {
			return nil, err
		}
		state.Inventory = inventory
	}
	simulation, err := ReadAgentAPTSimulation(ctx, db, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if autoremoveJSON.Valid {
		var report AgentAPTSimulationReport
		if err := json.Unmarshal([]byte(autoremoveJSON.String), &report); err != nil {
			return nil, err
		}
		state.Autoremove = &report
		state.AutoremoveDigest = autoremovePlanDigest(&report)
	}
	state.Simulation = simulation
	if state.Status == "ok" && simulation != nil && simulation.Status == "ok" && simulation.LastAttemptAt == state.LastAttemptAt {
		state.InstallDigest = installPlanDigest(simulation.Plan)
	}
	return &state, nil
}
