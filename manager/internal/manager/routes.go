package manager

import (
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"time"
)

// RoutesWithAgentPackage adds private Agent package distribution.
func RoutesWithAgentPackage(auth *AdminAuthService, logger *log.Logger, db *sql.DB, packagePath string, certificateDER []byte, managerFingerprint string) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/api/v1/agent/install-package",
		newAgentInstallPackageHandler(db, logger, time.Now, packagePath))
	mux.Handle("/api/v1/agent/upgrade-package",
		newAgentPackageHandler(db, logger, time.Now, packagePath, true))
	mux.Handle("/api/v1/admin/agent-install-info",
		newAgentInstallInfoHandler(auth, logger, time.Now, certificateDER))

	availableVersion := readUpgradePackageVersion(packagePath)
	upgrade := newAgentUpgradeHandler(auth, db, logger, time.Now,
		availableVersion)
	mux.Handle("GET /api/v1/admin/machines/{id}/upgrade", upgrade)
	mux.Handle("POST /api/v1/admin/machines/{id}/upgrade", upgrade)

	mux.Handle("/", routes(auth, logger, db, availableVersion, managerFingerprint))
	return mux
}

// RoutesWithManualBackup adds the administrator backup API
// without changing the existing router or Agent routes.
func RoutesWithManualBackup(
	auth *AdminAuthService,
	logger *log.Logger,
	base http.Handler,
	state func() ManualBackupState,
	start func() (ManualBackupState, error),
) http.Handler {
	mux := http.NewServeMux()

	mux.Handle(
		"/api/v1/admin/backup-manual",
		newManualBackupHandler(
			auth, logger, time.Now, state, start,
		),
	)

	if base == nil {
		base = http.NotFoundHandler()
	}

	mux.Handle("/", base)

	return mux
}

func routes(auth *AdminAuthService, logger *log.Logger, db *sql.DB, availableVersion string, managerFingerprint string) http.Handler {
	mux := http.NewServeMux()
	now := time.Now
	limiter := newAdminLoginLimiter()

	mux.Handle("POST /api/v1/admin/login", newAdminLoginHandler(logger, auth, limiter, now))
	mux.Handle("GET /api/v1/admin/session", newAdminSessionHandler(logger, auth, now))
	mux.Handle("POST /api/v1/admin/csrf", newAdminCSRFHandler(logger, auth, now))
	mux.Handle("POST /api/v1/admin/logout", newAdminLogoutHandler(logger, auth, now))
	if db != nil {
		backupSettings := newBackupSettingsHandler(auth, db, logger, now)
		mux.Handle("GET /api/v1/admin/backup-settings", backupSettings)
		mux.Handle("PATCH /api/v1/admin/backup-settings", backupSettings)

		availability := newAgentAvailabilityHandler(auth, db, logger, now)
		mux.Handle("GET /api/v1/admin/agent-availability", availability)
		mux.Handle("PATCH /api/v1/admin/agent-availability", availability)

		managerHost := newManagerHostHandler(auth, db, logger, now)
		mux.Handle("GET /api/v1/admin/manager-host", managerHost)

		aptSettings := newAPTSettingsHandler(auth, db, logger, now)
		mux.Handle("GET /api/v1/admin/apt-settings", aptSettings)
		mux.Handle("PATCH /api/v1/admin/apt-settings", aptSettings)
		mux.Handle("POST /api/v1/admin/agent-pairings", newAgentPairingHandler(auth, db, logger, now))
		mux.Handle("POST /api/v1/admin/agent-pairings/status", newAgentPairingStatusHandler(auth, db, logger, now))
		mux.Handle("POST /api/v1/admin/agent-pairings/revoke", newAgentPairingRevokeHandler(auth, db, logger, now))
		mux.Handle("GET /api/v1/admin/machines", newAgentMachinesHandler(auth, db, logger, now, availableVersion))
		mux.Handle("GET /api/v1/admin/machines/{id}/maintenance", newAgentMaintenanceAdminHandler(auth, db, logger, now))
		mux.Handle("POST /api/v1/admin/machines/{id}/stop", newAgentStopHandler(auth, db, logger, now))
		mux.Handle("GET /api/v1/admin/machines/{id}/apt-refresh", newAgentAPTRefreshStatusHandler(auth, db, logger, now))
		mux.Handle("POST /api/v1/admin/machines/{id}/apt-refresh", newAgentAPTRefreshRequestHandler(auth, db, logger, now))
		mux.Handle("GET /api/v1/admin/machines/{id}/apt-install", newAgentAPTInstallStatusHandler(auth, db, logger, now))
		mux.Handle("POST /api/v1/admin/machines/{id}/apt-install", newAgentAPTInstallRequestHandler(auth, db, logger, now))
		mux.Handle("POST /api/v1/agent/apt-install-result", newAgentAPTInstallResultHandler(db, logger, now))
		mux.Handle("GET /api/v1/admin/machines/{id}/apt-autoremove",
			newAgentAPTWriteStatusHandler(auth, db, logger, now, true))
		mux.Handle("POST /api/v1/admin/machines/{id}/apt-autoremove",
			newAgentAPTWriteRequestHandler(auth, db, logger, now, true))
		mux.Handle("POST /api/v1/agent/apt-autoremove-result",
			newAgentAPTWriteResultHandler(db, logger, now, true))
		mux.Handle("GET /api/v1/admin/machines/{id}/reboot", newAgentRebootStatusHandler(auth, db, logger, now))
		mux.Handle("POST /api/v1/admin/machines/{id}/reboot", newAgentRebootRequestHandler(auth, db, logger, now))
		mux.Handle("POST /api/v1/agent/reboot-ack", newAgentRebootAckHandler(db, logger, now))
		mux.Handle("POST /api/v1/agent/upgrade-ack",
			newAgentUpgradeAckHandler(db, logger, now))

		mux.Handle("DELETE /api/v1/admin/machines/{id}", newAgentRemovalHandler(auth, db, logger, now, managerFingerprint))
		mux.Handle("POST /api/v1/agent/enroll", newAgentEnrollmentHandler(db, logger, now))
		mux.Handle("POST /api/v1/agent/heartbeat", newAgentHeartbeatHandler(db, logger, now, managerFingerprint))
		mux.Handle("POST /api/v1/agent/maintenance", newAgentMaintenanceHandler(db, logger, now))
		mux.Handle("POST /api/v1/agent/apt-refresh-result", newAgentAPTRefreshResultHandler(db, logger, now))
	}
	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})

	return mux
}
