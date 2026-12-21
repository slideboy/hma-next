package manager

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"mime"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"hma-next/internal/storage"
)

const agentPairingTTL = 10 * time.Minute
const agentRequestMaxBytes = 512
const agentHeartbeatMaxBytes = 1536

var agentNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]{0,62}$`)
var agentInterfacePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,31}$`)

func decodeAgentSecret(value string, size int) ([]byte, bool) {
	if len(value) != base64.RawURLEncoding.EncodedLen(size) {
		return nil, false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(value)
	return raw, err == nil && len(raw) == size
}

// Only the administrator endpoints use sessions, origin checks and CSRF.
// Agent endpoints use independent, proof-of-possession credentials.
func authorizeAgentAdmin(w http.ResponseWriter, r *http.Request, auth *AdminAuthService, logger *log.Logger, now time.Time, writing bool) (storage.AdminSession, bool) {
	if auth == nil || logger == nil {
		writeAPIError(w, 503, "authentication_unavailable", "administrator authentication unavailable")
		return storage.AdminSession{}, false
	}
	if r.TLS == nil || r.Host == "" {
		writeAPIError(w, 403, "invalid_transport", "HTTPS required")
		return storage.AdminSession{}, false
	}
	if writing && !adminRequestSameOrigin(r) {
		writeAPIError(w, 403, "invalid_origin", "request origin not allowed")
		return storage.AdminSession{}, false
	}
	sessionToken, err := readAdminSessionCookie(r)
	if err != nil {
		writeAPIError(w, 401, "unauthorized", "unauthorized")
		return storage.AdminSession{}, false
	}
	var session storage.AdminSession
	if writing {
		values := r.Header.Values(adminCSRFHeaderName)
		if len(values) != 1 || values[0] == "" {
			writeAPIError(w, 403, "invalid_csrf", "invalid CSRF token")
			return storage.AdminSession{}, false
		}
		session, err = auth.AuthenticateWithCSRF(r.Context(), sessionToken, values[0], now)
	} else {
		session, err = auth.Authenticate(r.Context(), sessionToken, now)
	}
	switch {
	case errors.Is(err, ErrAdminInvalidSession):
		writeAPIError(w, 401, "unauthorized", "unauthorized")
		return storage.AdminSession{}, false
	case errors.Is(err, ErrAdminInvalidCSRF):
		writeAPIError(w, 403, "invalid_csrf", "invalid CSRF token")
		return storage.AdminSession{}, false
	case err != nil:
		logger.Print("Agent administrator authorization unavailable")
		writeAPIError(w, 500, "internal_error", "internal server error")
		return storage.AdminSession{}, false
	}
	return session, true
}

// The one-time pairing code is delivered only to an authenticated browser.
func newAgentPairingHandler(auth *AdminAuthService, db *sql.DB, logger *log.Logger, clock func() time.Time) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAdminSessionResponseHeaders(w)
		if db == nil || clock == nil {
			writeAPIError(w, 503, "unavailable", "Agent enrollment unavailable")
			return
		}
		now := clock().UTC()
		session, ok := authorizeAgentAdmin(w, r, auth, logger, now, true)
		if !ok {
			return
		}
		if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			writeAPIError(w, 400, "invalid_body", "request body not allowed")
			return
		}
		// Reuse the existing 256-bit random-token generator; never store raw codes.
		code, hash, err := newAdminToken()
		if err != nil {
			logger.Print("Agent pairing code generation failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}
		expires := now.Add(agentPairingTTL)
		if err := storage.CreateAgentPairing(r.Context(), db, hash, session.AdminUserID, now, expires); err != nil {
			logger.Print("Agent pairing persistence failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(struct {
			Code       string    `json:"code"`
			ExpiresAt  time.Time `json:"expires_at"`
			TrackingID string    `json:"tracking_id"`
		}{code, expires, hex.EncodeToString(hash)})
	})
}
func decodeAgentJSON(w http.ResponseWriter, r *http.Request, target any, maxBytes int64) bool {
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" || !validAdminJSONParameters(params) {
		writeAPIError(w, 415, "unsupported_media_type", "application/json required")
		return false
	}
	if r.ContentLength < 0 || r.ContentLength > maxBytes || len(r.TransferEncoding) != 0 {
		writeAPIError(w, 400, "invalid_body", "invalid request size")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	defer r.Body.Close()
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeAPIError(w, 400, "invalid_body", "invalid request")
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		writeAPIError(w, 400, "invalid_body", "invalid request")
		return false
	}
	return true
}

func validAgentSystemLabel(value string, maxBytes int) bool {
	if len(value) > maxBytes || !utf8.ValidString(value) ||
		(value != "" && strings.TrimSpace(value) == "") {
		return false
	}
	for _, char := range value {
		if unicode.IsControl(char) {
			return false
		}
	}
	return true
}

var bootFingerprintPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func validAgentSystem(system *storage.AgentSystem) bool {
	if system == nil {
		return true
	}
	if system.ReportedAt != 0 ||
		(system.BootFingerprint != "" && !bootFingerprintPattern.MatchString(system.BootFingerprint)) ||
		!validAgentSystemLabel(system.OS, 160) ||
		!validAgentSystemLabel(system.Kernel, 120) ||
		!validAgentSystemLabel(system.InstalledKernel, 120) ||
		(system.InstalledKernel != "" && system.Kernel == "") ||
		!validAgentSystemLabel(system.Arch, 32) ||
		!validAgentSystemLabel(system.CPUModel, 160) ||
		!validAgentSystemLabel(system.AgentVersion, 40) ||
		(system.UptimeSeconds != nil && (*system.UptimeSeconds < 0 || *system.UptimeSeconds > 3155760000)) {
		return false
	}
	return system.OS != "" || system.Kernel != "" || system.Arch != "" ||
		system.CPUModel != "" || system.AgentVersion != "" || system.UptimeSeconds != nil
}

func validAgentMetrics(metrics *storage.AgentMetrics) bool {
	if metrics == nil {
		return true
	}
	if metrics.ReportedAt != 0 {
		return false
	}
	for _, percent := range []*float64{metrics.CPUPercent, metrics.MemoryPercent, metrics.DiskPercent} {
		if percent != nil && (math.IsNaN(*percent) || math.IsInf(*percent, 0) || *percent < 0 || *percent > 100) {
			return false
		}
	}
	if metrics.Network != nil {
		n := metrics.Network
		if !agentInterfacePattern.MatchString(n.Interface) || n.ReceiveBps == nil || n.TransmitBps == nil ||
			*n.ReceiveBps < 0 || *n.ReceiveBps > 1000000000000 ||
			*n.TransmitBps < 0 || *n.TransmitBps > 1000000000000 {
			return false
		}
	}
	return true
}

func newAgentEnrollmentHandler(db *sql.DB, logger *log.Logger, clock func() time.Time) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if db == nil || logger == nil || clock == nil {
			writeAPIError(w, 503, "unavailable", "Agent enrollment unavailable")
			return
		}
		if r.TLS == nil {
			writeAPIError(w, 403, "invalid_transport", "HTTPS required")
			return
		}
		var input struct {
			Code string `json:"code"`
			Name string `json:"name"`
			IP   string `json:"ip"`
		}
		if !decodeAgentJSON(w, r, &input, agentRequestMaxBytes) {
			return
		}
		codeRaw, ok := decodeAgentSecret(input.Code, 32)
		if !ok {
			writeAPIError(w, 401, "unauthorized", "invalid pairing code")
			return
		}
		if !agentNamePattern.MatchString(input.Name) || net.ParseIP(input.IP) == nil {
			writeAPIError(w, 400, "invalid_body", "invalid machine name or IP")
			return
		}
		idRaw := make([]byte, 16)
		if _, err := rand.Read(idRaw); err != nil {
			logger.Print("Agent identity generation failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}
		id := base64.RawURLEncoding.EncodeToString(idRaw)
		token, tokenHash, err := newAdminToken()
		if err != nil {
			logger.Print("Agent credential generation failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}
		codeHash := sha256.Sum256(codeRaw)
		err = storage.EnrollAgent(r.Context(), db, codeHash[:], id, input.Name, input.IP, tokenHash, clock().UTC())
		if errors.Is(err, storage.ErrInvalidAgentPairing) {
			writeAPIError(w, 401, "unauthorized", "invalid pairing code")
			return
		}
		if err != nil {
			logger.Print("Agent enrollment persistence failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(struct {
			ID    string `json:"id"`
			Token string `json:"token"`
		}{id, token})
	})
}

func newAgentHeartbeatHandler(db *sql.DB, logger *log.Logger, clock func() time.Time, managerFingerprint string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if db == nil || logger == nil || clock == nil {
			writeAPIError(w, 503, "unavailable", "Agent heartbeat unavailable")
			return
		}
		if r.TLS == nil {
			writeAPIError(w, 403, "invalid_transport", "HTTPS required")
			return
		}
		values := r.Header.Values("Authorization")
		if len(values) != 1 || !strings.HasPrefix(values[0], "Bearer ") {
			writeAPIError(w, 401, "unauthorized", "unauthorized")
			return
		}
		tokenRaw, ok := decodeAgentSecret(strings.TrimPrefix(values[0], "Bearer "), 32)
		if !ok {
			writeAPIError(w, 401, "unauthorized", "unauthorized")
			return
		}
		var input struct {
			ID                string                `json:"id"`
			StopAck           bool                  `json:"stop_ack,omitempty"`
			System            *storage.AgentSystem  `json:"system,omitempty"`
			Metrics           *storage.AgentMetrics `json:"metrics,omitempty"`
			APTRefreshCapable bool                  `json:"apt_refresh_capable,omitempty"`
			APTInstallCapable bool                  `json:"apt_install_capable,omitempty"`
			RebootCapable     bool                  `json:"reboot_capable,omitempty"`
			UpgradeCapable    bool                  `json:"upgrade_capable,omitempty"`
		}
		if !decodeAgentJSON(w, r, &input, agentHeartbeatMaxBytes) {
			return
		}
		if _, ok := decodeAgentSecret(input.ID, 16); !ok {
			writeAPIError(w, 401, "unauthorized", "unauthorized")
			return
		}
		if !validAgentSystem(input.System) || !validAgentMetrics(input.Metrics) ||
			(input.StopAck && (input.System != nil || input.Metrics != nil)) {
			writeAPIError(w, 400, "invalid_body", "invalid Agent report")
			return
		}
		digest := sha256.Sum256(tokenRaw)
		valid, stop, err := storage.SaveAgentHeartbeatWithReports(r.Context(), db, input.ID, digest[:], clock().UTC(), input.StopAck, input.System, input.Metrics, managerFingerprint)
		if errors.Is(err, storage.ErrNoAgentStopRequest) {
			writeAPIError(w, 409, "no_stop_request", "no stop request to acknowledge")
			return
		}
		if err != nil {
			logger.Print("Agent heartbeat persistence failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}
		if !valid {
			writeAPIError(w, 401, "unauthorized", "unauthorized")
			return
		}
		if err := storage.SetAgentAPTRefreshCapable(r.Context(), db, input.ID, input.APTRefreshCapable && !input.StopAck && !stop); err != nil {
			logger.Print("Agent APT refresh capability persistence failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}
		installHeaders := r.Header.Values("X-HMA-APT-Install-Plan")
		guardedInstall := input.APTInstallCapable && len(installHeaders) == 1 && installHeaders[0] == "1" && !input.StopAck && !stop
		if err := storage.SetAgentAPTInstallCapable(r.Context(), db, input.ID, guardedInstall); err != nil {
			logger.Print("Agent APT installation capability persistence failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}
		active := ""
		if values := r.Header.Values("X-HMA-APT-Autoremove-Active"); len(values) == 1 {
			active = values[0]
		}
		cleanupHeaders := r.Header.Values("X-HMA-APT-Autoremove-Capable")
		cleanupCapable := input.APTInstallCapable && !input.StopAck && !stop &&
			(active == "0" || active == "1") &&
			len(cleanupHeaders) == 1 && cleanupHeaders[0] == "1"
		cleanupBusy, err := storage.ObserveAgentAPTAutoremove(
			r.Context(), db, input.ID, cleanupCapable, active, clock().UTC())
		if err != nil {
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}
		if err := storage.SetAgentRebootCapable(r.Context(), db, input.ID, input.RebootCapable && !input.StopAck && !stop); err != nil {
			logger.Print("Agent reboot capability persistence failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}
		if input.System != nil && input.System.UptimeSeconds != nil {
			if err := storage.ObserveAgentReboot(r.Context(), db, input.ID, clock().UTC(), *input.System.UptimeSeconds); err != nil {
				logger.Print("Agent reboot completion update failed")
				writeAPIError(w, 500, "internal_error", "internal server error")
				return
			}
		}

		version := ""
		if input.System != nil {
			version = input.System.AgentVersion
		}
		upgradeCapable := input.UpgradeCapable && !input.StopAck && !stop

		if err := storage.ObserveAgentUpgrade(
			r.Context(), db, input.ID, version, upgradeCapable, clock().UTC(),
		); err != nil {
			logger.Print("Agent upgrade observation failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}

		if stop && cleanupBusy {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if stop {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(struct {
				Action string `json:"action"`
			}{Action: "stop"})
			return
		}
		// Persisted independently of the pending read request so a late report
		// remains invalid even after a new observation has been accepted.
		if !input.StopAck {
			epoch, err := storage.ReadAgentAPTReleaseEpoch(r.Context(), db, input.ID)
			if err != nil {
				writeAPIError(w, 500, "internal_error", "internal server error")
				return
			}
			if epoch > 0 {
				w.Header().Set("X-HMA-APT-Release-Epoch", strconv.FormatInt(epoch, 10))
			}
		}
		// Optional policy extension: preserve the existing command protocol.
		if !input.StopAck {
			policyHeaders := r.Header.Values("X-HMA-APT-Policy")
			if len(policyHeaders) == 1 && policyHeaders[0] == "1" {
				w.Header().Set("X-HMA-APT-Autoremove", "1")
				settings, err := storage.ReadAPTSettings(r.Context(), db)
				if err != nil {
					logger.Print("Agent APT policy read failed")
				} else if settings.Valid() {
					w.Header().Set("X-HMA-APT-Read-Hours",
						strconv.Itoa(settings.ReadEveryHours))
				}

				readHeaders := r.Header.Values("X-HMA-APT-Read-Request")
				if len(readHeaders) == 1 && readHeaders[0] == "1" {
					generation, err := storage.ReadAgentAPTReadRequest(
						r.Context(), db, input.ID,
					)
					if err != nil {
						logger.Print("Agent APT read request lookup failed")
					} else if generation > 0 {
						w.Header().Set("X-HMA-APT-Read-Request",
							strconv.FormatInt(generation, 10))
					}
				}
			}
		}

		if cleanupBusy {
			if cleanupCapable && active == "0" {
				op, digest, err := storage.TakeAgentAPTAutoremove(
					r.Context(), db, input.ID, clock().UTC())
				if err != nil {
					writeAPIError(w, 500, "internal_error", "internal server error")
					return
				}
				if op != "" {
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("X-HMA-APT-Autoremove", "1")
					_ = json.NewEncoder(w).Encode(struct {
						Action      string `json:"action"`
						OperationID string `json:"operation_id"`
						PlanDigest  string `json:"plan_digest"`
					}{"apt_autoremove", op, digest})
					return
				}
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}

		upgrade, err := storage.ReadAgentUpgrade(r.Context(), db, input.ID, clock().UTC())
		if err != nil {
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}

		if upgrade.Status == "pending" || upgrade.Status == "accepted" {
			if upgrade.Status == "pending" && upgradeCapable {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(struct {
					Action  string `json:"action"`
					Version string `json:"version"`
				}{"upgrade", upgrade.Version})
			} else {
				w.WriteHeader(http.StatusNoContent)
			}
			return
		}

		// An installation is delivered only to an Agent advertising its local root helper.
		if guardedInstall {
			op, digest, pending, err := storage.PendingAgentAPTInstallPlan(r.Context(), db, input.ID)
			if err != nil {
				logger.Print("APT installation pending lookup failed")
				writeAPIError(w, 500, "internal_error", "internal server error")
				return
			}
			if pending {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(struct {
					Action      string `json:"action"`
					OperationID string `json:"operation_id"`
					PlanDigest  string `json:"plan_digest"`
				}{"apt_install", op, digest})
				return
			}
		}
		if input.RebootCapable {
			pending, err := storage.PendingAgentReboot(r.Context(), db, input.ID, clock().UTC())
			if err != nil {
				logger.Print("Reboot pending lookup failed")
				writeAPIError(w, 500, "internal_error", "internal server error")
				return
			}
			if pending {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(struct {
					Action string `json:"action"`
				}{"reboot"})
				return
			}
		}
		// Older Agents never advertise this capability, so they still receive 204.
		if input.APTRefreshCapable {
			policyHeaders := r.Header.Values("X-HMA-APT-Policy")

			if !input.StopAck && input.System != nil &&
				len(policyHeaders) == 1 && policyHeaders[0] == "1" &&
				storage.IsDebianAPTDisplay(input.System.OS) {

				// Queue only if the saved policy and current SQLite
				// operation state permit a new automatic refresh.
				if _, err := storage.QueueDueAgentAPTRefresh(
					r.Context(), db, input.ID, clock().UTC(),
				); err != nil {
					// Automatic scheduling must not interrupt monitoring
					// or prevent delivery of an existing manual command.
					logger.Print("Automatic APT refresh scheduling failed")
				}
			}

			operationID, pending, err := storage.PendingAgentAPTRefresh(r.Context(), db, input.ID)
			if err != nil {
				logger.Print("APT refresh pending command lookup failed")
				writeAPIError(w, 500, "internal_error", "internal server error")
				return
			}
			if pending {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(struct {
					Action      string `json:"action"`
					OperationID string `json:"operation_id"`
				}{Action: "apt_refresh", OperationID: operationID})
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func newAgentMachinesHandler(auth *AdminAuthService, db *sql.DB, logger *log.Logger, clock func() time.Time, availableVersion string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAdminSessionResponseHeaders(w)
		if db == nil || clock == nil {
			writeAPIError(w, 503, "unavailable", "machine inventory unavailable")
			return
		}
		if _, ok := authorizeAgentAdmin(w, r, auth, logger, clock().UTC(), false); !ok {
			return
		}
		machines, err := storage.ListAgents(r.Context(), db)
		if err != nil {
			logger.Print("Agent inventory database failure")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		offlineSeconds, err := storage.ReadAgentOfflineSeconds(r.Context(), db)
		if err != nil {
			logger.Print("Agent availability settings read failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}
		guards, err := storage.ReadFleetMaintenanceGuards(r.Context(), db, clock().UTC())
		if err != nil {
			logger.Print("Agent maintenance guard read failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}
		activities, err := storage.ReadFleetMaintenanceActivities(r.Context(), db, clock().UTC())
		if err != nil {
			logger.Print("Agent maintenance activity read failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}
		for i := range machines {
			if guard, ok := guards[machines[i].ID]; ok {
				machines[i].MaintenanceGuard = &guard
			}
			machines[i].MaintenanceActivity = activities[machines[i].ID]
		}
		_ = json.NewEncoder(w).Encode(struct {
			Machines              []storage.AgentRecord `json:"machines"`
			OfflineAfterSeconds   int64                 `json:"offline_after_seconds"`
			AvailableAgentVersion string                `json:"available_agent_version"`
		}{
			Machines:              machines,
			OfflineAfterSeconds:   offlineSeconds,
			AvailableAgentVersion: availableVersion,
		})
	})
}

// POST keeps the tracking identifier out of URLs.
// Authentication, origin and CSRF checks are required.
func newAgentPairingStatusHandler(auth *AdminAuthService, db *sql.DB, logger *log.Logger, clock func() time.Time) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAdminSessionResponseHeaders(w)

		if db == nil || clock == nil {
			writeAPIError(w, 503, "unavailable", "Agent pairing status unavailable")
			return
		}

		now := clock().UTC()
		session, ok := authorizeAgentAdmin(w, r, auth, logger, now, true)
		if !ok {
			return
		}

		if r.URL.RawQuery != "" {
			writeAPIError(w, 400, "invalid_request", "query not allowed")
			return
		}

		var input struct {
			TrackingID string `json:"tracking_id"`
		}

		if !decodeAgentJSON(w, r, &input, agentRequestMaxBytes) {
			return
		}

		hash, err := hex.DecodeString(input.TrackingID)
		if err != nil || len(hash) != 32 || hex.EncodeToString(hash) != input.TrackingID {
			writeAPIError(w, 400, "invalid_body", "invalid tracking identifier")
			return
		}

		status, err := storage.AgentPairingStatus(
			r.Context(), db, hash, session.AdminUserID, now)
		if err != nil {
			logger.Print("Agent pairing status unavailable")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": status})
	})
}
