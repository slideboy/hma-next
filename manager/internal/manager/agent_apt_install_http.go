package manager

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"hma-next/internal/storage"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var installApprovalPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func newAgentAPTInstallRequestHandler(auth *AdminAuthService, db *sql.DB, logger *log.Logger, clock func() time.Time) http.Handler {
	return newAgentAPTWriteRequestHandler(auth, db, logger, clock, false)
}

func newAgentAPTWriteRequestHandler(auth *AdminAuthService, db *sql.DB, logger *log.Logger, clock func() time.Time, cleanup bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAdminSessionResponseHeaders(w)
		if _, ok := authorizeAgentAdmin(w, r, auth, logger, clock().UTC(), true); !ok {
			return
		}
		id := r.PathValue("id")
		if _, ok := decodeAgentSecret(id, 16); !ok {
			writeAPIError(w, 404, "not_found", "machine not found")
			return
		}
		var input struct {
			ConfirmName        string          `json:"confirmName"`
			ConfirmManagerHost bool            `json:"confirmManagerHost,omitempty"`
			PlanDigest         json.RawMessage `json:"planDigest,omitempty"`
		}
		if !decodeAgentJSON(w, r, &input, agentRequestMaxBytes) {
			return
		}
		if !agentNamePattern.MatchString(input.ConfirmName) {
			writeAPIError(w, 400, "invalid_body", "invalid machine name")
			return
		}
		var op string
		var err error
		if cleanup {
			var digest string
			if len(input.PlanDigest) == 0 || json.Unmarshal(input.PlanDigest, &digest) != nil || digest == "" {
				writeAPIError(w, 400, "invalid_body", "cleanup plan required")
				return
			}
			op, err = storage.RequestAgentAPTAutoremove(r.Context(), db, id,
				input.ConfirmName, digest, clock().UTC(), input.ConfirmManagerHost)
		} else {
			var digest string
			if len(input.PlanDigest) == 0 || json.Unmarshal(input.PlanDigest, &digest) != nil || !installApprovalPattern.MatchString(digest) {
				writeAPIError(w, 400, "invalid_body", "installation plan required")
				return
			}
			op, err = storage.RequestAgentAPTInstall(r.Context(), db, id, input.ConfirmName, clock().UTC(), input.ConfirmManagerHost, digest)
		}
		switch {
		case err == nil:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(struct {
				Status      string `json:"status"`
				OperationID string `json:"operation_id"`
			}{"pending", op})
		case errors.Is(err, storage.ErrAgentNotFound):
			writeAPIError(w, 404, "not_found", "machine not found")
		case errors.Is(err, storage.ErrManagerHostConfirmation):
			writeAPIError(w, 409, "manager_host_confirmation", "Manager host confirmation required or changed")
		case errors.Is(err, storage.ErrAgentNameMismatch):
			writeAPIError(w, 409, "name_mismatch", "machine name mismatch")
		case errors.Is(err, storage.ErrAgentAPTUnsupported):
			writeAPIError(w, 409, "unsupported_os", "Debian required")
		case errors.Is(err, storage.ErrRemoteMaintenanceBusy):
			writeAPIError(w, 409, "remote_maintenance_busy", "remote maintenance in progress")
		case errors.Is(err, storage.ErrManagerHostMaintenanceBusy):
			writeAPIError(w, 409, "manager_host_busy", "Manager host maintenance in progress")
		case errors.Is(err, storage.ErrAgentAPTBusy):
			writeAPIError(w, 409, "operation_pending", "APT operation pending")
		case errors.Is(err, storage.ErrAgentAPTNotReady):
			writeAPIError(w, 409, "not_ready", "APT plan unavailable or Agent offline")
		default:
			logger.Print("APT installation request failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
		}
	})
}

func newAgentAPTInstallStatusHandler(auth *AdminAuthService, db *sql.DB, logger *log.Logger, clock func() time.Time) http.Handler {
	return newAgentAPTWriteStatusHandler(auth, db, logger, clock, false)
}

func newAgentAPTWriteStatusHandler(auth *AdminAuthService, db *sql.DB, logger *log.Logger, clock func() time.Time, cleanup bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAdminSessionResponseHeaders(w)
		if _, ok := authorizeAgentAdmin(w, r, auth, logger, clock().UTC(), false); !ok {
			return
		}
		id := r.PathValue("id")
		if _, ok := decodeAgentSecret(id, 16); !ok {
			writeAPIError(w, 404, "not_found", "machine not found")
			return
		}
		var state storage.AgentAPTInstallState
		var err error
		if cleanup {
			state, err = storage.ReadAgentAPTAutoremove(r.Context(), db, id, clock().UTC())
		} else {
			state, err = storage.ReadAgentAPTInstall(r.Context(), db, id)
		}
		if errors.Is(err, sql.ErrNoRows) {
			writeAPIError(w, 404, "not_found", "machine not found")
			return
		}
		if err != nil {
			logger.Print("APT installation status failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(state)
	})
}

func newAgentAPTInstallResultHandler(db *sql.DB, logger *log.Logger, clock func() time.Time) http.Handler {
	return newAgentAPTWriteResultHandler(db, logger, clock, false)
}

func newAgentAPTWriteResultHandler(db *sql.DB, logger *log.Logger, clock func() time.Time, cleanup bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.TLS == nil {
			writeAPIError(w, 403, "invalid_transport", "HTTPS required")
			return
		}
		values := r.Header.Values("Authorization")
		if len(values) != 1 || !strings.HasPrefix(values[0], "Bearer ") {
			writeAPIError(w, 401, "unauthorized", "unauthorized")
			return
		}
		token, ok := decodeAgentSecret(strings.TrimPrefix(values[0], "Bearer "), 32)
		if !ok {
			writeAPIError(w, 401, "unauthorized", "unauthorized")
			return
		}
		var in struct {
			ID          string `json:"id"`
			OperationID string `json:"operation_id"`
			Status      string `json:"status"`
		}
		if !decodeAgentJSON(w, r, &in, agentRequestMaxBytes) {
			return
		}
		if _, ok := decodeAgentSecret(in.ID, 16); !ok {
			writeAPIError(w, 401, "unauthorized", "unauthorized")
			return
		}
		if _, ok := decodeAgentSecret(in.OperationID, 16); !ok || (in.Status != "success" && in.Status != "failed" && in.Status != "unknown") {
			writeAPIError(w, 400, "invalid_body", "invalid APT installation result")
			return
		}
		hash := sha256.Sum256(token)
		save := storage.SaveAgentAPTInstallResult
		if cleanup {
			save = storage.SaveAgentAPTAutoremoveResult
		}
		valid, conflict, err := save(r.Context(), db, in.ID, hash[:],
			in.OperationID, in.Status, clock().UTC())
		switch {
		case err != nil:
			logger.Print("APT installation result failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
		case !valid:
			writeAPIError(w, 401, "unauthorized", "unauthorized")
		case conflict:
			writeAPIError(w, 409, "operation_conflict", "APT installation result conflict")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
}
