package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var ErrRemoteMaintenanceBusy = errors.New("remote maintenance in progress")
var ErrManagerHostMaintenanceBusy = errors.New("Manager host maintenance in progress")

// Keep the activity definition consistent with the existing command lifecycles.
// Pending APT refresh/install have no delivery expiry. Do not equate loss of
// communication with completion. Acknowledged reboots and delivered cleanup
// stay active until the existing observation/result paths resolve them.
const fleetMaintenanceActivity = `
	WITH interruptive(agent_id) AS (
		SELECT agent_id FROM hma_agent_apt_install WHERE status='pending'
		UNION SELECT agent_id FROM hma_agent_reboot
			WHERE status='accepted' OR (status='pending' AND requested_at>?)
		UNION SELECT agent_id FROM hma_agent_apt_autoremove
			WHERE status='sent' OR (status='pending' AND requested_at>?)
		UNION SELECT id FROM hma_agents WHERE apt_autoremove_active=1
		UNION SELECT agent_id FROM hma_agent_upgrade
			WHERE (status='pending' AND updated_at>?)
			   OR (status='accepted' AND updated_at>?)
	),
	maintenance(agent_id) AS (
		SELECT agent_id FROM interruptive
		UNION SELECT agent_id FROM hma_agent_apt_refresh WHERE status='pending'
	)
`

func fleetMaintenanceCutoffs(now time.Time) []any {
	return []any{
		now.Add(-agentRebootTTL).Unix(),
		now.Add(-autoremoveTTL).Unix(),
		now.Add(-upgradePendingTTL).Unix(),
		now.Add(-upgradeAcceptedTTL).Unix(),
	}
}

// checkFleetMaintenanceGuard is called in the same SQLite transaction that
// admits a maintenance command, never merely by its HTTP or UI caller.
// Ordinary machines remain independent. A refresh on the Manager host is
// non-interruptive. Every other admitted Manager-host operation reserves the
// host until its existing operation state resolves.
//
// The persisted reservation survives temporary loss/change of automatic host
// identification (for example during a host reboot). It grants no execution
// authority and is pruned only once the recorded Agent has no interruptive
// operation under the existing lifecycle rules. No undispatched operation
// is created or resumed by this guard.
func checkFleetMaintenanceGuard(ctx context.Context, tx *sql.Tx,
	id string, now time.Time, disruptive bool) error {
	cutoffs := fleetMaintenanceCutoffs(now)
	if _, err := tx.ExecContext(ctx, fleetMaintenanceActivity+`
		DELETE FROM manager_host_maintenance_guard
		WHERE agent_id NOT IN (SELECT agent_id FROM interruptive)
	`, cutoffs...); err != nil {
		return err
	}

	var host bool
	var selectedID string
	var guard FleetMaintenanceGuard
	err := tx.QueryRowContext(ctx, fleetMaintenanceGuardQuery+` WHERE a.id=?`,
		append(cutoffs, id)...).Scan(&selectedID, &host, &guard.Refresh, &guard.Interruptive)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // No command can be queued for a deleted Agent.
	}
	if err != nil {
		return err
	}
	if guard.Refresh == "manager_host_busy" {
		return ErrManagerHostMaintenanceBusy
	}
	if disruptive && guard.Interruptive == "remote_maintenance_busy" {
		return ErrRemoteMaintenanceBusy
	}
	if host && disruptive {
		// If queuing the actual command subsequently fails, its transaction
		// rolls back this reservation as well.
		_, err = tx.ExecContext(ctx, `
			INSERT INTO manager_host_maintenance_guard(id,agent_id) VALUES(1,?)
			ON CONFLICT(id) DO UPDATE SET agent_id=excluded.agent_id
		`, id)
	}
	return err
}

// FleetMaintenanceGuard is advisory UI state from the same SQL predicates used
// at command admission. Empty strings mean no fleet restriction (individual
// Agent checks still apply). No command or reservation is changed by a read.
type FleetMaintenanceGuard struct {
	Refresh      string `json:"refresh"`
	Interruptive string `json:"interruptive"`
}

// Only an active reservation qualifies as an effective Manager host; stale
// reservations are ignored by reads and pruned by admission.
const fleetMaintenanceGuardQuery = fleetMaintenanceActivity + `
	, effective_hosts(agent_id) AS (
		SELECT agent_id FROM manager_host_settings
		UNION SELECT agent_id FROM manager_host_maintenance_guard
			WHERE agent_id IN (SELECT agent_id FROM interruptive)
	), fleet_flags AS (
		SELECT a.id,
			EXISTS(SELECT 1 FROM effective_hosts h WHERE h.agent_id=a.id) AS is_host,
			EXISTS(SELECT 1 FROM maintenance m WHERE m.agent_id<>a.id) AS remote_busy,
			EXISTS(SELECT 1 FROM interruptive i JOIN effective_hosts h
				ON h.agent_id=i.agent_id WHERE i.agent_id<>a.id) AS host_busy
		FROM hma_agents a
	)
	SELECT a.id, a.is_host,
		CASE WHEN a.host_busy THEN 'manager_host_busy' ELSE '' END,
		CASE WHEN a.host_busy THEN 'manager_host_busy'
			WHEN a.is_host AND a.remote_busy THEN 'remote_maintenance_busy' ELSE '' END
	FROM fleet_flags a
`

// ReadFleetMaintenanceGuards supplies all statuses from one SQLite snapshot.
// Re-evaluation at admission remains authoritative in case the state changes.
func ReadFleetMaintenanceGuards(ctx context.Context, db *sql.DB, now time.Time) (map[string]FleetMaintenanceGuard, error) {
	rows, err := db.QueryContext(ctx, fleetMaintenanceGuardQuery, fleetMaintenanceCutoffs(now)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	guards := make(map[string]FleetMaintenanceGuard)
	for rows.Next() {
		var id string
		var host bool
		var guard FleetMaintenanceGuard
		if err := rows.Scan(&id, &host, &guard.Refresh, &guard.Interruptive); err != nil {
			return nil, err
		}
		guards[id] = guard
	}
	return guards, rows.Err()
}
