package manager

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"hma-next/internal/storage"
)

// Request a Debian APT index refresh without executing APT on the Manager.
func newAgentAPTRefreshRequestHandler(auth *AdminAuthService, db *sql.DB, logger *log.Logger, clock func() time.Time) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAdminSessionResponseHeaders(w)
		if db == nil || clock == nil {
			writeAPIError(w, 503, "unavailable", "APT refresh unavailable")
			return
		}
		if _, ok := authorizeAgentAdmin(w, r, auth, logger, clock().UTC(), true); !ok {
			return
		}
		if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			writeAPIError(w, 400, "invalid_body", "request body not allowed")
			return
		}
		id := r.PathValue("id")
		if _, ok := decodeAgentSecret(id, 16); !ok {
			writeAPIError(w, 404, "not_found", "machine not found")
			return
		}
		operationID, err := storage.RequestAgentAPTRefresh(r.Context(), db, id, clock().UTC())
		switch {
		case err == nil:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(struct {
				OperationID string `json:"operation_id"`
				Status      string `json:"status"`
			}{OperationID: operationID, Status: "pending"})
		case errors.Is(err, storage.ErrAgentNotFound):
			writeAPIError(w, 404, "not_found", "machine not found")
		case errors.Is(err, storage.ErrRemoteMaintenanceBusy):
			writeAPIError(w, 409, "remote_maintenance_busy", "remote maintenance in progress")
		case errors.Is(err, storage.ErrManagerHostMaintenanceBusy):
			writeAPIError(w, 409, "manager_host_busy", "Manager host maintenance in progress")
		case errors.Is(err, storage.ErrAgentAPTBusy):
			writeAPIError(w, 409, "operation_pending", "APT installation already pending")
		case errors.Is(err, storage.ErrAgentAPTNotReady):
			writeAPIError(w, 409, "not_ready", "APT capability or observation must be renewed")
		case errors.Is(err, storage.ErrAgentAPTUnsupported):
			writeAPIError(w, 409, "unsupported_os", "APT refresh requires Debian")
		default:
			logger.Print("APT refresh request persistence failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
		}
	})
}

// Read-only status for the existing Maintenance page. Never triggers APT.
func newAgentAPTRefreshStatusHandler(auth *AdminAuthService, db *sql.DB, logger *log.Logger, clock func() time.Time) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAdminSessionResponseHeaders(w)
		if db == nil || clock == nil {
			writeAPIError(w, 503, "unavailable", "APT refresh status unavailable")
			return
		}
		if _, ok := authorizeAgentAdmin(w, r, auth, logger, clock().UTC(), false); !ok {
			return
		}
		id := r.PathValue("id")
		if _, ok := decodeAgentSecret(id, 16); !ok {
			writeAPIError(w, 404, "not_found", "machine not found")
			return
		}
		state, err := storage.ReadAgentAPTRefresh(r.Context(), db, id)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			writeAPIError(w, 404, "not_found", "machine not found")
		case err != nil:
			logger.Print("APT refresh status lookup failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(state)
		}
	})
}
