package storage

import (
	"context"
	"database/sql"
	"time"
)

// Read-only display state based on the exact activity definition already
// used by the E3 maintenance guard. A pending action is not necessarily
// executing on the Agent. No commands are created, resumed, or changed.
const fleetMaintenanceKindQuery = fleetMaintenanceActivity + `
    SELECT m.agent_id, CASE
      WHEN EXISTS (
        SELECT 1 FROM hma_agent_apt_install i
        WHERE i.agent_id=m.agent_id AND i.status='pending'
      ) THEN 'apt_install'
      WHEN EXISTS (
        SELECT 1 FROM hma_agent_reboot r
        WHERE r.agent_id=m.agent_id AND
          (r.status='accepted' OR (r.status='pending' AND r.requested_at>?))
      ) THEN 'reboot'
      WHEN EXISTS (
        SELECT 1 FROM hma_agents a
        WHERE a.id=m.agent_id AND a.apt_autoremove_active=1
      ) OR EXISTS (
        SELECT 1 FROM hma_agent_apt_autoremove c
        WHERE c.agent_id=m.agent_id AND
          (c.status='sent' OR (c.status='pending' AND c.requested_at>?))
      ) THEN 'apt_cleanup'
      WHEN EXISTS (
        SELECT 1 FROM hma_agent_upgrade u
        WHERE u.agent_id=m.agent_id AND
          ((u.status='pending' AND u.updated_at>?)
           OR (u.status='accepted' AND u.updated_at>?))
      ) THEN 'agent_upgrade'
      WHEN EXISTS (
        SELECT 1 FROM hma_agent_apt_refresh f
        WHERE f.agent_id=m.agent_id AND f.status='pending'
      ) THEN 'apt_refresh'
      ELSE ''
    END
    FROM maintenance m
`

// ReadFleetMaintenanceActivities performs a single SQLite read for the fleet.
// Returning an empty map means no active maintenance indicators are needed.
func ReadFleetMaintenanceActivities(ctx context.Context, db *sql.DB, now time.Time) (map[string]string, error) {
	cutoffs := fleetMaintenanceCutoffs(now)
	// Four parameters for the existing CTE; four for the classification.
	args := append(append([]any{}, cutoffs...), cutoffs...)
	rows, err := db.QueryContext(ctx, fleetMaintenanceKindQuery, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	activities := make(map[string]string)
	for rows.Next() {
		var id, kind string
		if err := rows.Scan(&id, &kind); err != nil {
			return nil, err
		}
		if kind != "" {
			activities[id] = kind
		}
	}
	return activities, rows.Err()
}
