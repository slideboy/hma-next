package storage

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"strings"
	"time"
)

var ErrInvalidAgentPairing = errors.New("invalid or expired Agent pairing")
var ErrAgentNotFound = errors.New("agent not found")
var ErrAgentNameMismatch = errors.New("agent name confirmation mismatch")
var ErrAgentConnected = errors.New("agent recently connected")
var ErrAgentChanged = errors.New("agent changed while removing")
var ErrNoAgentStopRequest = errors.New("no stop request for Agent")

type AgentRecord struct {
	MaintenanceGuard *FleetMaintenanceGuard `json:"maintenance_guard,omitempty"`
	MaintenanceActivity string `json:"maintenance_activity,omitempty"`
	ManagerHost        bool             `json:"manager_host"`
	APTMaintenance     *AgentAPTSummary `json:"apt_maintenance,omitempty"`
	ID                 string           `json:"id"`
	Name               string           `json:"name"`
	IP                 string           `json:"ip"`
	SeenAt             int64            `json:"seen_at"`
	StopRequestedAt    int64            `json:"stop_requested_at,omitempty"`
	StopAcknowledgedAt int64            `json:"stop_acknowledged_at,omitempty"`
	System             *AgentSystem     `json:"system,omitempty"`
	Metrics            *AgentMetrics    `json:"metrics,omitempty"`
}

// AgentAPTSummary contains only the counters needed by the fleet overview.
// Full package lists remain in the authenticated per-machine endpoint.
// A pointer distinguishes a real zero from an unknown or failed collection.
type AgentAPTSummary struct {
	Status          string `json:"status"`
	ErrorCode       string `json:"error_code,omitempty"`
	LastAttemptAt   int64  `json:"last_attempt_at"`
	LastSuccessAt   int64  `json:"last_success_at,omitempty"`
	Updates         *int   `json:"updates,omitempty"`
	SecurityUpdates *int   `json:"security_updates,omitempty"`
}

// AgentSystem is the last authenticated Linux report. All fields except the
// Manager-assigned receipt time are optional; absent measurements stay unknown.
type AgentSystem struct {
	OS              string `json:"os,omitempty"`
	Kernel          string `json:"kernel,omitempty"`
	InstalledKernel string `json:"installed_kernel,omitempty"`
	Arch            string `json:"arch,omitempty"`
	CPUModel        string `json:"cpu_model,omitempty"`
	UptimeSeconds   *int64 `json:"uptime_seconds,omitempty"`
	AgentVersion    string `json:"agent_version,omitempty"`
	BootFingerprint string `json:"boot_fingerprint,omitempty"`
	RebootRequired  *bool  `json:"reboot_required,omitempty"`
	ReportedAt      int64  `json:"reported_at,omitempty"`
}

// AgentMetrics is a separate, last-known resource sample. Nil fields mean
// unavailable; pointers preserve a genuine zero. Only Manager sets ReportedAt.
type AgentMetrics struct {
	CPUPercent    *float64      `json:"cpu_percent,omitempty"`
	MemoryPercent *float64      `json:"memory_percent,omitempty"`
	DiskPercent   *float64      `json:"disk_percent,omitempty"`
	Network       *AgentNetwork `json:"network,omitempty"`
	ReportedAt    int64         `json:"reported_at,omitempty"`
}

type AgentNetwork struct {
	Interface   string `json:"interface"`
	ReceiveBps  *int64 `json:"receive_bps"`
	TransmitBps *int64 `json:"transmit_bps"`
}

// InitAgentSchema adds the independent Agent identity and report tables.
func InitAgentSchema(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return errors.New("nil database")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const rebootTable = `CREATE TABLE IF NOT EXISTS hma_agent_reboot (
            agent_id TEXT PRIMARY KEY NOT NULL REFERENCES hma_agents(id) ON DELETE CASCADE,
            requested_at INTEGER NOT NULL,
            status TEXT NOT NULL CHECK(status IN ('pending','accepted','completed','expired','busy','failed')),
            acknowledged_at INTEGER NOT NULL DEFAULT 0,
            finished_at INTEGER NOT NULL DEFAULT 0
        ) STRICT`
	statements := []string{
		`CREATE TABLE IF NOT EXISTS agent_availability_settings (
            id INTEGER PRIMARY KEY CHECK(id = 1),
            offline_after_seconds INTEGER NOT NULL
                CHECK(offline_after_seconds IN (60, 75, 90))
        ) STRICT`,
		`CREATE TABLE IF NOT EXISTS hma_agent_apt_inventory (
            agent_id TEXT PRIMARY KEY NOT NULL REFERENCES hma_agents(id) ON DELETE CASCADE,
            status TEXT NOT NULL CHECK(status IN ('ok','error')),
            error_code TEXT NOT NULL CHECK(error_code IN ('','no_indexes','query_failed','invalid_result')),
            last_attempt_at INTEGER NOT NULL,
            last_success_at INTEGER NOT NULL DEFAULT 0,
            checked_at TEXT NOT NULL DEFAULT '',
            updates INTEGER CHECK(updates IS NULL OR updates BETWEEN 0 AND 5000),
            packages_json TEXT,
            CHECK((last_success_at=0 AND updates IS NULL AND packages_json IS NULL AND checked_at='')
                OR (last_success_at>0 AND updates IS NOT NULL AND packages_json IS NOT NULL AND checked_at<>'')),
            CHECK((status='ok' AND error_code='') OR (status='error' AND error_code<>''))
        ) STRICT`,
		`CREATE TABLE IF NOT EXISTS hma_agent_apt_simulation (
            agent_id TEXT PRIMARY KEY NOT NULL REFERENCES hma_agents(id) ON DELETE CASCADE,
            status TEXT NOT NULL CHECK(status IN ('ok','error')),
            error_code TEXT NOT NULL CHECK(error_code IN ('','simulation_failed','invalid_result')),
            last_attempt_at INTEGER NOT NULL,
            last_success_at INTEGER NOT NULL DEFAULT 0,
            checked_at TEXT NOT NULL DEFAULT '',
            plan_json TEXT,
            CHECK((last_success_at=0 AND plan_json IS NULL AND checked_at='')
                OR (last_success_at>0 AND plan_json IS NOT NULL AND checked_at<>'')),
            CHECK((status='ok' AND error_code='') OR (status='error' AND error_code<>''))
        ) STRICT`,
		`CREATE TABLE IF NOT EXISTS hma_agent_pairings (
            code_hash BLOB PRIMARY KEY NOT NULL CHECK(length(code_hash)=32),
            issued_by TEXT NOT NULL REFERENCES admin_users(id) ON DELETE CASCADE,
            created_at INTEGER NOT NULL,
            expires_at INTEGER NOT NULL
        ) STRICT`,
		`CREATE TABLE IF NOT EXISTS hma_agents (
            id TEXT PRIMARY KEY NOT NULL,
            name TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 63),
            ip TEXT NOT NULL CHECK(length(ip) BETWEEN 2 AND 45),
            token_hash BLOB NOT NULL CHECK(length(token_hash)=32),
            created_at INTEGER NOT NULL,
            seen_at INTEGER NOT NULL DEFAULT 0
        ) STRICT`,
		`CREATE TABLE IF NOT EXISTS hma_agent_apt_read_requests (
            agent_id TEXT PRIMARY KEY NOT NULL
                REFERENCES hma_agents(id) ON DELETE CASCADE,
            generation INTEGER NOT NULL CHECK(generation > 0)
        ) STRICT`,
		`CREATE TABLE IF NOT EXISTS manager_host_settings (
            id INTEGER PRIMARY KEY CHECK(id = 1),
            agent_id TEXT NOT NULL REFERENCES hma_agents(id) ON DELETE CASCADE
        ) STRICT`,
		`CREATE TABLE IF NOT EXISTS manager_host_maintenance_guard (
            id INTEGER PRIMARY KEY CHECK(id = 1),
            agent_id TEXT NOT NULL REFERENCES hma_agents(id) ON DELETE CASCADE
        ) STRICT`,
		`CREATE TABLE IF NOT EXISTS hma_agent_pairing_receipts (
            code_hash BLOB PRIMARY KEY NOT NULL CHECK(length(code_hash)=32),
            issued_by TEXT NOT NULL,
            agent_id TEXT NOT NULL REFERENCES hma_agents(id) ON DELETE CASCADE,
            expires_at INTEGER NOT NULL
        ) STRICT`,
		`CREATE TABLE IF NOT EXISTS hma_agent_apt_refresh (
            agent_id TEXT PRIMARY KEY NOT NULL REFERENCES hma_agents(id) ON DELETE CASCADE,
            operation_id TEXT NOT NULL UNIQUE CHECK(length(operation_id)=22),
            requested_at INTEGER NOT NULL,
            status TEXT NOT NULL CHECK(status IN ('pending','success','failed','unknown')),
            finished_at INTEGER NOT NULL DEFAULT 0,
            CHECK((status='pending' AND finished_at=0) OR (status<>'pending' AND finished_at>0))
        ) STRICT`,
		`CREATE TABLE IF NOT EXISTS hma_agent_apt_refresh_receipts (
            agent_id TEXT NOT NULL REFERENCES hma_agents(id) ON DELETE CASCADE,
            operation_id TEXT NOT NULL CHECK(length(operation_id)=22),
            status TEXT NOT NULL CHECK(status IN ('success','failed','unknown')),
            finished_at INTEGER NOT NULL,
            PRIMARY KEY(agent_id,operation_id)
        ) STRICT`,
		`CREATE TABLE IF NOT EXISTS hma_agent_apt_install (
            agent_id TEXT PRIMARY KEY NOT NULL REFERENCES hma_agents(id) ON DELETE CASCADE,
            operation_id TEXT NOT NULL UNIQUE CHECK(length(operation_id)=22),
            requested_at INTEGER NOT NULL,
            status TEXT NOT NULL CHECK(status IN ('pending','success','failed','unknown')),
            finished_at INTEGER NOT NULL DEFAULT 0,
            CHECK((status='pending' AND finished_at=0) OR (status<>'pending' AND finished_at>0))
        ) STRICT`,
		`CREATE TABLE IF NOT EXISTS hma_agent_apt_install_receipts (
            agent_id TEXT NOT NULL REFERENCES hma_agents(id) ON DELETE CASCADE,
            operation_id TEXT NOT NULL CHECK(length(operation_id)=22),
            status TEXT NOT NULL CHECK(status IN ('success','failed','unknown')),
            finished_at INTEGER NOT NULL,
            PRIMARY KEY(agent_id,operation_id)
        ) STRICT`,
		rebootTable,

		`CREATE TABLE IF NOT EXISTS hma_agent_apt_autoremove (
            agent_id TEXT PRIMARY KEY NOT NULL
                REFERENCES hma_agents(id) ON DELETE CASCADE,
            operation_id TEXT NOT NULL UNIQUE CHECK(length(operation_id)=22),
            plan_digest TEXT NOT NULL CHECK(length(plan_digest)=64),
            requested_at INTEGER NOT NULL,
            sent_at INTEGER NOT NULL DEFAULT 0,
            status TEXT NOT NULL CHECK(status IN
                ('pending','sent','success','failed','unknown')),
            finished_at INTEGER NOT NULL DEFAULT 0,
            CHECK((status IN ('pending','sent') AND finished_at=0)
                OR (status NOT IN ('pending','sent') AND finished_at>0))
        ) STRICT`,
		`CREATE TABLE IF NOT EXISTS hma_agent_upgrade (
            agent_id TEXT PRIMARY KEY NOT NULL REFERENCES hma_agents(id) ON DELETE CASCADE,
            capable INTEGER NOT NULL DEFAULT 0 CHECK(capable IN (0,1)),
            version TEXT NOT NULL DEFAULT '',
            status TEXT NOT NULL DEFAULT 'not_requested'
                CHECK(status IN ('not_requested','pending','accepted','completed','failed')),
            updated_at INTEGER NOT NULL DEFAULT 0
        ) STRICT`,
		`CREATE TABLE IF NOT EXISTS hma_agent_stop_requests (
            agent_id TEXT PRIMARY KEY NOT NULL REFERENCES hma_agents(id) ON DELETE CASCADE,
            requested_at INTEGER NOT NULL,
            acknowledged_at INTEGER NOT NULL DEFAULT 0
        ) STRICT`,
		`CREATE TABLE IF NOT EXISTS hma_agent_system (
            agent_id TEXT PRIMARY KEY NOT NULL REFERENCES hma_agents(id) ON DELETE CASCADE,
            os TEXT NOT NULL,
            kernel TEXT NOT NULL,
            arch TEXT NOT NULL,
            cpu_model TEXT NOT NULL,
            uptime_seconds INTEGER CHECK(uptime_seconds IS NULL OR uptime_seconds BETWEEN 0 AND 3155760000),
            agent_version TEXT NOT NULL,
            reported_at INTEGER NOT NULL
        ) STRICT`,
		`CREATE TABLE IF NOT EXISTS hma_agent_metrics (
            agent_id TEXT PRIMARY KEY NOT NULL REFERENCES hma_agents(id) ON DELETE CASCADE,
            cpu_percent REAL CHECK(cpu_percent IS NULL OR cpu_percent BETWEEN 0 AND 100),
            memory_percent REAL CHECK(memory_percent IS NULL OR memory_percent BETWEEN 0 AND 100),
            disk_percent REAL CHECK(disk_percent IS NULL OR disk_percent BETWEEN 0 AND 100),
            network_interface TEXT,
            receive_bps INTEGER CHECK(receive_bps IS NULL OR receive_bps BETWEEN 0 AND 1000000000000),
            transmit_bps INTEGER CHECK(transmit_bps IS NULL OR transmit_bps BETWEEN 0 AND 1000000000000),
            reported_at INTEGER NOT NULL,
            CHECK((network_interface IS NULL AND receive_bps IS NULL AND transmit_bps IS NULL)
                OR (network_interface IS NOT NULL AND length(network_interface) BETWEEN 1 AND 32
                    AND receive_bps IS NOT NULL AND transmit_bps IS NOT NULL))
        ) STRICT`,
	}
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	// Extend the reboot states while preserving existing records.
	var rebootSchema string
	if err := tx.QueryRowContext(ctx,
		`SELECT sql FROM sqlite_schema WHERE name='hma_agent_reboot' AND type='table'`,
	).Scan(&rebootSchema); err != nil {
		return err
	}
	if !strings.Contains(rebootSchema, "'busy'") {
		for _, stmt := range []string{
			`ALTER TABLE hma_agent_reboot RENAME TO hma_agent_reboot_old`,
			rebootTable,
			`INSERT INTO hma_agent_reboot
			 (agent_id,requested_at,status,acknowledged_at,finished_at)
			 SELECT agent_id,requested_at,status,acknowledged_at,finished_at
			 FROM hma_agent_reboot_old`,
			`DROP TABLE hma_agent_reboot_old`,
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
	}
	for _, column := range []string{
		"apt_autoremove_capable", "apt_autoremove_active", "apt_refresh_capable", "apt_restored",
	} {
		var count int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM pragma_table_info('hma_agents') WHERE name=?`,
			column).Scan(&count); err != nil {
			return err
		}
		if count == 0 {
			if _, err := tx.ExecContext(ctx,
				`ALTER TABLE hma_agents ADD COLUMN `+column+
					` INTEGER NOT NULL DEFAULT 0 CHECK (`+column+` IN (0,1))`); err != nil {
				return err
			}
		}
	}
	var cleanupAfterColumn int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('hma_agents') WHERE name='apt_autoremove_after'`).Scan(&cleanupAfterColumn); err != nil {
		return err
	}
	if cleanupAfterColumn == 0 {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE hma_agents ADD COLUMN apt_autoremove_after INTEGER NOT NULL DEFAULT 0 CHECK(apt_autoremove_after>=0)`); err != nil {
			return err
		}
	}
	var releaseEpochColumn int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('hma_agents') WHERE name='apt_release_epoch'`).Scan(&releaseEpochColumn); err != nil {
		return err
	}
	if releaseEpochColumn == 0 {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE hma_agents ADD COLUMN apt_release_epoch INTEGER NOT NULL DEFAULT 0 CHECK(apt_release_epoch>=0)`); err != nil {
			return err
		}
	}
	var installDigestColumn int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('hma_agent_apt_install') WHERE name='plan_digest'`).Scan(&installDigestColumn); err != nil {
		return err
	}
	if installDigestColumn == 0 {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE hma_agent_apt_install ADD COLUMN plan_digest TEXT NOT NULL DEFAULT '' CHECK(plan_digest='' OR (length(plan_digest)=64 AND plan_digest NOT GLOB '*[^0-9a-f]*'))`); err != nil {
			return err
		}
	}
	// An old approval contains no fingerprint. Preserve its identity/history,
	// but never send it as a new installation authorization.
	nowInstall := time.Now().UTC().Unix()
	if _, err := tx.ExecContext(ctx, `INSERT INTO hma_agent_apt_install_receipts(agent_id,operation_id,status,finished_at)
 SELECT agent_id,operation_id,'unknown',MAX(requested_at,?) FROM hma_agent_apt_install WHERE status='pending' AND plan_digest=''
 ON CONFLICT(agent_id,operation_id) DO NOTHING`, nowInstall); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE hma_agent_apt_install SET status='unknown',finished_at=MAX(requested_at,?) WHERE status='pending' AND plan_digest=''`, nowInstall); err != nil {
		return err
	}
	// Existing SQLite databases already have the inventory table.
	// Add the nullable column once, leaving historical reports unknown.
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('hma_agent_apt_inventory') WHERE name='security_updates'`).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE hma_agent_apt_inventory ADD COLUMN security_updates INTEGER CHECK (security_updates IS NULL OR security_updates BETWEEN 0 AND 5000)`); err != nil {
			return err
		}
	}
	var autoremoveColumn int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info('hma_agent_apt_inventory')
         WHERE name='autoremove_json'`).Scan(&autoremoveColumn); err != nil {
		return err
	}
	if autoremoveColumn == 0 {
		if _, err := tx.ExecContext(ctx,
			`ALTER TABLE hma_agent_apt_inventory ADD COLUMN autoremove_json TEXT`); err != nil {
			return err
		}
	}
	// Existing Manager databases lack this optional native reboot marker.
	var rebootColumn int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('hma_agent_system') WHERE name='reboot_required'`).Scan(&rebootColumn); err != nil {
		return err
	}
	if rebootColumn == 0 {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE hma_agent_system ADD COLUMN reboot_required INTEGER CHECK (reboot_required IS NULL OR reboot_required IN (0,1))`); err != nil {
			return err
		}
	}
	// Existing databases may lack the optional installed kernel.
	var installedKernelColumn int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('hma_agent_system') WHERE name='installed_kernel'`).Scan(&installedKernelColumn); err != nil {
		return err
	}
	if installedKernelColumn == 0 {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE hma_agent_system ADD COLUMN installed_kernel TEXT`); err != nil {
			return err
		}
	}
	// Existing reports have no boot fingerprint until the next report.
	var bootFingerprintColumn int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('hma_agent_system') WHERE name='boot_fingerprint'`).Scan(&bootFingerprintColumn); err != nil {
		return err
	}
	if bootFingerprintColumn == 0 {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE hma_agent_system ADD COLUMN boot_fingerprint TEXT CHECK(boot_fingerprint IS NULL OR length(boot_fingerprint)=64)`); err != nil {
			return err
		}
	}
	// Older databases have no installation capability column. Absent is false.
	var installColumn int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('hma_agents') WHERE name='apt_install_capable'`).Scan(&installColumn); err != nil {
		return err
	}
	if installColumn == 0 {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE hma_agents ADD COLUMN apt_install_capable INTEGER NOT NULL DEFAULT 0 CHECK(apt_install_capable IN (0,1))`); err != nil {
			return err
		}
	}
	if installDigestColumn == 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE hma_agents SET apt_install_capable=0`); err != nil {
			return err
		}
	}
	var rebootCapable int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('hma_agents') WHERE name='reboot_capable'`).Scan(&rebootCapable); err != nil {
		return err
	}
	if rebootCapable == 0 {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE hma_agents ADD COLUMN reboot_capable INTEGER NOT NULL DEFAULT 0 CHECK(reboot_capable IN (0,1))`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RequestAgentStop records an idempotent administrative instruction for one
// registered identity. It does not affect the host or revoke its credential.
func RequestAgentStop(ctx context.Context, db *sql.DB, id, confirmedName string, now time.Time) error {
	if db == nil || id == "" || confirmedName == "" {
		return errors.New("invalid Agent stop request")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	upgradeBusy, err := agentUpgradeBusy(ctx, tx, id, now)
	if err != nil {
		return err
	}
	if upgradeBusy {
		return ErrAgentAPTBusy
	}
	if busy, err := agentAutoremoveBusy(ctx, tx, id, now); err != nil {
		return err
	} else if busy {
		return ErrAgentAPTBusy
	}
	var pending int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM hma_agent_apt_install WHERE agent_id=? AND status='pending'`, id).Scan(&pending); err != nil {
		return err
	}
	if pending > 0 {
		return ErrAgentAPTBusy
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM hma_agent_reboot WHERE agent_id=? AND status='pending'`, id).Scan(&pending); err != nil {
		return err
	}
	if pending > 0 {
		return ErrAgentAPTBusy
	}
	var name string
	err = tx.QueryRowContext(ctx, `SELECT name FROM hma_agents WHERE id=?`, id).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAgentNotFound
	}
	if err != nil {
		return err
	}
	if name != confirmedName {
		return ErrAgentNameMismatch
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO hma_agent_stop_requests(agent_id,requested_at)
        VALUES(?,?) ON CONFLICT(agent_id) DO NOTHING`, id, now.UTC().Unix())
	if err != nil {
		return err
	}
	return tx.Commit()
}

func CreateAgentPairing(ctx context.Context, db *sql.DB, codeHash []byte, adminID string, now, expires time.Time) error {
	if db == nil || len(codeHash) != 32 || adminID == "" || !expires.After(now) {
		return errors.New("invalid Agent pairing inputs")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM hma_agent_pairings WHERE expires_at<=?`, now.UTC().Unix()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM hma_agent_pairing_receipts WHERE expires_at<=?`, now.UTC().Unix()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO hma_agent_pairings
        (code_hash,issued_by,created_at,expires_at) VALUES(?,?,?,?)`,
		codeHash, adminID, now.UTC().Unix(), expires.UTC().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// AgentPairingValid checks a temporary code without consuming it.
func AgentPairingValid(ctx context.Context, db *sql.DB, codeHash []byte, now time.Time) (bool, error) {
	if db == nil || len(codeHash) != 32 {
		return false, errors.New("invalid Agent pairing inputs")
	}

	var valid bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(
        SELECT 1 FROM hma_agent_pairings
        WHERE code_hash=? AND expires_at>?
    )`, codeHash, now.UTC().Unix()).Scan(&valid)

	return valid, err
}

// EnrollAgent consumes a pairing exactly once and inserts the Agent identity
// in the same transaction. Invalid or expired codes never create a machine.
func EnrollAgent(ctx context.Context, db *sql.DB, codeHash []byte, id, name, ip string, tokenHash []byte, now time.Time) error {
	if db == nil || len(codeHash) != 32 || len(tokenHash) != 32 || id == "" || name == "" || ip == "" {
		return errors.New("invalid Agent enrollment inputs")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var issuedBy string
	var expiresAt int64
	err = tx.QueryRowContext(ctx, `DELETE FROM hma_agent_pairings
        WHERE code_hash=? AND expires_at>?
        RETURNING issued_by,expires_at`,
		codeHash, now.UTC().Unix()).Scan(&issuedBy, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidAgentPairing
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO hma_agents
        (id,name,ip,token_hash,created_at) VALUES(?,?,?,?,?)`,
		id, name, ip, tokenHash, now.UTC().Unix()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO hma_agent_pairing_receipts
        (code_hash,issued_by,agent_id,expires_at) VALUES(?,?,?,?)`,
		codeHash, issuedBy, id, expiresAt); err != nil {
		return err
	}
	return tx.Commit()
}

// SaveAgentHeartbeatWithReports persists both optional reports in the same
// authenticated transaction. Missing metrics never become a fabricated zero.
func SaveAgentHeartbeatWithReports(ctx context.Context, db *sql.DB, id string, digest []byte, now time.Time, acknowledge bool, system *AgentSystem, metrics *AgentMetrics, managerFingerprint string) (valid, stop bool, err error) {
	if db == nil || len(digest) != 32 {
		return false, false, errors.New("invalid Agent heartbeat inputs")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()
	var stored []byte
	err = tx.QueryRowContext(ctx, `SELECT token_hash FROM hma_agents WHERE id=?`, id).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if len(stored) != 32 || subtle.ConstantTimeCompare(stored, digest) != 1 {
		return false, false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE hma_agents SET seen_at=MAX(seen_at,?) WHERE id=?`, now.UTC().Unix(), id); err != nil {
		return false, false, err
	}
	if system != nil && !acknowledge {
		if err := invalidateChangedAPTRelease(ctx, tx, id, system.OS, now); err != nil {
			return false, false, err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO hma_agent_system
            (agent_id,os,kernel,arch,cpu_model,uptime_seconds,agent_version,reboot_required,reported_at,installed_kernel,boot_fingerprint)
            VALUES(?,?,?,?,?,?,?,?,?,NULLIF(?,''),NULLIF(?,'')) ON CONFLICT(agent_id) DO UPDATE SET
            os=excluded.os,kernel=excluded.kernel,arch=excluded.arch,
            cpu_model=excluded.cpu_model,uptime_seconds=excluded.uptime_seconds,
            agent_version=excluded.agent_version,reboot_required=excluded.reboot_required,reported_at=excluded.reported_at,installed_kernel=excluded.installed_kernel,boot_fingerprint=excluded.boot_fingerprint`,
			id, system.OS, system.Kernel, system.Arch, system.CPUModel,
			system.UptimeSeconds, system.AgentVersion, system.RebootRequired, now.UTC().Unix(), system.InstalledKernel, system.BootFingerprint)
		if err != nil {
			return false, false, err
		}
	}
	if metrics != nil && !acknowledge {
		var iface, receive, transmit any
		if metrics.Network != nil {
			iface = metrics.Network.Interface
			receive = metrics.Network.ReceiveBps
			transmit = metrics.Network.TransmitBps
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO hma_agent_metrics
            (agent_id,cpu_percent,memory_percent,disk_percent,network_interface,receive_bps,transmit_bps,reported_at)
            VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(agent_id) DO UPDATE SET
            cpu_percent=excluded.cpu_percent,memory_percent=excluded.memory_percent,
            disk_percent=excluded.disk_percent,network_interface=excluded.network_interface,
            receive_bps=excluded.receive_bps,transmit_bps=excluded.transmit_bps,
            reported_at=excluded.reported_at`,
			id, metrics.CPUPercent, metrics.MemoryPercent, metrics.DiskPercent,
			iface, receive, transmit, now.UTC().Unix())
		if err != nil {
			return false, false, err
		}
	}
	if acknowledge {
		result, err := tx.ExecContext(ctx, `UPDATE hma_agent_stop_requests
            SET acknowledged_at=CASE WHEN acknowledged_at=0 THEN ? ELSE acknowledged_at END
            WHERE agent_id=?`, now.UTC().Unix(), id)
		if err != nil {
			return false, false, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return false, false, err
		}
		if count != 1 {
			return false, false, ErrNoAgentStopRequest
		}
	} else {
		var acknowledged int64
		err := tx.QueryRowContext(ctx, `SELECT acknowledged_at FROM hma_agent_stop_requests WHERE agent_id=?`, id).Scan(&acknowledged)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, false, err
		}
		stop = err == nil && acknowledged == 0
	}
	if !acknowledge {
		if err := reconcileManagerHost(ctx, tx, managerFingerprint); err != nil {
			return false, false, err
		}
	}

	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return true, stop, nil
}

func ListAgents(ctx context.Context, db *sql.DB) ([]AgentRecord, error) {
	rows, err := db.QueryContext(ctx, `SELECT a.id,a.name,a.ip,a.seen_at,
        EXISTS(SELECT 1 FROM manager_host_settings h WHERE h.agent_id=a.id),
        COALESCE(s.requested_at,0),COALESCE(s.acknowledged_at,0),
        x.os,x.kernel,x.arch,x.cpu_model,x.uptime_seconds,x.agent_version,x.reboot_required,x.reported_at,x.installed_kernel,
        m.cpu_percent,m.memory_percent,m.disk_percent,m.network_interface,
        m.receive_bps,m.transmit_bps,m.reported_at,
        apt.status,apt.error_code,apt.last_attempt_at,apt.last_success_at,apt.updates,apt.security_updates
        FROM hma_agents a LEFT JOIN hma_agent_stop_requests s ON s.agent_id=a.id
        LEFT JOIN hma_agent_system x ON x.agent_id=a.id
        LEFT JOIN hma_agent_metrics m ON m.agent_id=a.id
        LEFT JOIN hma_agent_apt_inventory apt ON apt.agent_id=a.id
        ORDER BY a.name,a.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]AgentRecord, 0)
	for rows.Next() {
		var item AgentRecord
		var osName, kernel, arch, cpuModel, version, installedKernel sql.NullString
		var uptime, reboot, reported sql.NullInt64
		var cpuPercent, memoryPercent, diskPercent sql.NullFloat64
		var iface sql.NullString
		var receive, transmit, metricsReported sql.NullInt64
		var aptStatus, aptError sql.NullString
		var aptAttempt, aptSuccess, aptUpdates, aptSecurity sql.NullInt64
		if err := rows.Scan(&item.ID, &item.Name, &item.IP, &item.SeenAt, &item.ManagerHost,
			&item.StopRequestedAt, &item.StopAcknowledgedAt,
			&osName, &kernel, &arch, &cpuModel, &uptime, &version, &reboot, &reported, &installedKernel,
			&cpuPercent, &memoryPercent, &diskPercent, &iface,
			&receive, &transmit, &metricsReported,
			&aptStatus, &aptError, &aptAttempt, &aptSuccess, &aptUpdates, &aptSecurity); err != nil {
			return nil, err
		}
		if reported.Valid {
			item.System = &AgentSystem{
				OS: osName.String, Kernel: kernel.String, Arch: arch.String,
				InstalledKernel: installedKernel.String,
				CPUModel:        cpuModel.String, AgentVersion: version.String,
				ReportedAt: reported.Int64,
			}
			if uptime.Valid {
				value := uptime.Int64
				item.System.UptimeSeconds = &value
			}
			if reboot.Valid {
				value := reboot.Int64 == 1
				item.System.RebootRequired = &value
			}
		}
		if metricsReported.Valid {
			item.Metrics = &AgentMetrics{ReportedAt: metricsReported.Int64}
			if cpuPercent.Valid {
				value := cpuPercent.Float64
				item.Metrics.CPUPercent = &value
			}
			if memoryPercent.Valid {
				value := memoryPercent.Float64
				item.Metrics.MemoryPercent = &value
			}
			if diskPercent.Valid {
				value := diskPercent.Float64
				item.Metrics.DiskPercent = &value
			}
			if iface.Valid && receive.Valid && transmit.Valid {
				rx, tx := receive.Int64, transmit.Int64
				item.Metrics.Network = &AgentNetwork{
					Interface: iface.String, ReceiveBps: &rx, TransmitBps: &tx,
				}
			}
		}
		if aptStatus.Valid {
			item.APTMaintenance = &AgentAPTSummary{
				Status: aptStatus.String, ErrorCode: aptError.String,
				LastAttemptAt: aptAttempt.Int64, LastSuccessAt: aptSuccess.Int64,
			}
			if aptUpdates.Valid {
				updates := int(aptUpdates.Int64)
				item.APTMaintenance.Updates = &updates
			}
			if aptSecurity.Valid {
				count := int(aptSecurity.Int64)
				item.APTMaintenance.SecurityUpdates = &count
			}
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

// Removing an Agent also removes its token hash, immediately revoking access.
// Removal requires an offline Agent or a confirmed stop.
func RemoveAgent(ctx context.Context, db *sql.DB, id, confirmedName string, now time.Time, managerFingerprint string) error {
	if db == nil || id == "" || confirmedName == "" {
		return errors.New("invalid Agent removal inputs")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	upgradeBusy, err := agentUpgradeBusy(ctx, tx, id, now)
	if err != nil {
		return err
	}
	if upgradeBusy {
		return ErrAgentAPTBusy
	}
	var name string
	var seenAt, stopAcknowledgedAt int64
	err = tx.QueryRowContext(ctx, `SELECT a.name,a.seen_at,COALESCE(s.acknowledged_at,0)
        FROM hma_agents a LEFT JOIN hma_agent_stop_requests s ON s.agent_id=a.id
        WHERE a.id=?`, id).Scan(&name, &seenAt, &stopAcknowledgedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAgentNotFound
	}
	if err != nil {
		return err
	}
	if name != confirmedName {
		return ErrAgentNameMismatch
	}
	offlineSeconds, err := ReadAgentOfflineSeconds(ctx, tx)
	if err != nil {
		return err
	}
	stopConfirmed := stopAcknowledgedAt > 0 && stopAcknowledgedAt >= seenAt
	if !stopConfirmed && seenAt > 0 && now.UTC().Unix()-seenAt < offlineSeconds {
		return ErrAgentConnected
	}
	if busy, err := agentAutoremoveBusy(ctx, tx, id, now); err != nil {
		return err
	} else if busy {
		return ErrAgentAPTBusy
	}
	var running int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM hma_agent_apt_install WHERE agent_id=? AND status='pending'`, id).Scan(&running); err != nil {
		return err
	}
	if running > 0 {
		return ErrAgentAPTBusy
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM hma_agent_reboot WHERE agent_id=? AND status='pending'`, id).Scan(&running); err != nil {
		return err
	}
	if running > 0 {
		return ErrAgentAPTBusy
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM hma_agents WHERE id=? AND name=? AND seen_at=?`, id, name, seenAt)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrAgentChanged
	}

	if err := reconcileManagerHost(ctx, tx, managerFingerprint); err != nil {
		return err
	}

	return tx.Commit()
}

// AgentPairingStatus reports only the pairing owned by the requesting admin.
// A receipt is never an enrollment credential.
func AgentPairingStatus(ctx context.Context, db *sql.DB, codeHash []byte, adminID string, now time.Time) (string, error) {
	if db == nil || len(codeHash) != 32 || adminID == "" {
		return "", errors.New("invalid Agent pairing status inputs")
	}

	var status string
	err := db.QueryRowContext(ctx, `
        SELECT CASE WHEN a.seen_at>0 THEN 'associated' ELSE 'pending' END
        FROM hma_agent_pairing_receipts AS r
        JOIN hma_agents AS a ON a.id=r.agent_id
        WHERE r.code_hash=? AND r.issued_by=? AND r.expires_at>?
        UNION ALL
        SELECT 'pending' FROM hma_agent_pairings
        WHERE code_hash=? AND issued_by=? AND expires_at>?
        LIMIT 1`,
		codeHash, adminID, now.UTC().Unix(),
		codeHash, adminID, now.UTC().Unix(),
	).Scan(&status)

	if errors.Is(err, sql.ErrNoRows) {
		return "unavailable", nil
	}
	return status, err
}

// AgentPackageAuthorized validates an existing identity without changing its state.
func AgentPackageAuthorized(ctx context.Context, db *sql.DB, id string, digest []byte) (bool, error) {
	var stored []byte
	err := db.QueryRowContext(ctx, `SELECT token_hash FROM hma_agents WHERE id=?`, id).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(stored, digest) == 1, nil
}
