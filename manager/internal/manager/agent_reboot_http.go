package manager

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"hma-next/internal/storage"
)

func newAgentRebootStatusHandler(auth *AdminAuthService, db *sql.DB, logger *log.Logger, clock func() time.Time) http.Handler {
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
		state, err := storage.ReadAgentReboot(r.Context(), db, id, clock().UTC())
		if errors.Is(err, sql.ErrNoRows) {
			writeAPIError(w, 404, "not_found", "machine not found")
			return
		}
		if err != nil {
			logger.Print("Reboot state unavailable")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(state)
	})
}
func newAgentRebootRequestHandler(auth *AdminAuthService, db *sql.DB, logger *log.Logger, clock func() time.Time) http.Handler {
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
			ConfirmName        string `json:"confirmName"`
			ConfirmManagerHost bool   `json:"confirmManagerHost,omitempty"`
		}
		if !decodeAgentJSON(w, r, &input, agentRequestMaxBytes) {
			return
		}
		if !agentNamePattern.MatchString(input.ConfirmName) {
			writeAPIError(w, 400, "invalid_body", "invalid machine name")
			return
		}
		err := storage.RequestAgentReboot(r.Context(), db, id, input.ConfirmName, clock().UTC(), input.ConfirmManagerHost)
		switch {
		case err == nil:
			w.WriteHeader(http.StatusAccepted)
		case errors.Is(err, storage.ErrAgentNotFound):
			writeAPIError(w, 404, "not_found", "machine not found")
		case errors.Is(err, storage.ErrManagerHostConfirmation):
			writeAPIError(w, 409, "manager_host_confirmation", "Manager host confirmation required or changed")
		case errors.Is(err, storage.ErrAgentNameMismatch):
			writeAPIError(w, 409, "name_mismatch", "machine name mismatch")
		case errors.Is(err, storage.ErrAgentRebootNotReady):
			writeAPIError(w, 409, "not_ready", "reboot unavailable")
		case errors.Is(err, storage.ErrRemoteMaintenanceBusy):
			writeAPIError(w, 409, "remote_maintenance_busy", "remote maintenance in progress")
		case errors.Is(err, storage.ErrManagerHostMaintenanceBusy):
			writeAPIError(w, 409, "manager_host_busy", "Manager host maintenance in progress")
		case errors.Is(err, storage.ErrAgentRebootBusy):
			writeAPIError(w, 409, "operation_pending", "another operation is in progress")
		default:
			logger.Print("Reboot request failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
		}
	})
}
func newAgentRebootAckHandler(db *sql.DB, logger *log.Logger, clock func() time.Time) http.Handler {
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
		var input struct {
			ID     string `json:"id"`
			Status string `json:"status,omitempty"`
		}
		if !decodeAgentJSON(w, r, &input, agentRequestMaxBytes) {
			return
		}
		if _, ok := decodeAgentSecret(input.ID, 16); !ok {
			writeAPIError(w, 401, "unauthorized", "unauthorized")
			return
		}
		digest := sha256.Sum256(token)
		if input.Status != "" && input.Status != "busy" && input.Status != "failed" {
			writeAPIError(w, 400, "invalid_body", "invalid reboot result")
			return
		}
		var valid, pending bool
		var err error
		if input.Status == "" {
			valid, pending, err = storage.AcknowledgeAgentReboot(
				r.Context(), db, input.ID, digest[:], clock().UTC())
		} else {
			valid, pending, err = storage.RecordAgentRebootRefusal(
				r.Context(), db, input.ID, digest[:], clock().UTC(), input.Status)
		}
		switch {
		case err != nil:
			logger.Print("Reboot acknowledgement failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
		case !valid:
			writeAPIError(w, 401, "unauthorized", "unauthorized")
		case !pending:
			writeAPIError(w, 409, "operation_conflict", "no pending reboot")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
}
