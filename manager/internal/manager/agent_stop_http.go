package manager

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"time"

	"hma-next/internal/storage"
)

// An authorized administrator may request an Agent to stop through its next
// authenticated heartbeat. No privileged command is executed by the Manager.
func newAgentStopHandler(auth *AdminAuthService, db *sql.DB, logger *log.Logger, clock func() time.Time) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAdminSessionResponseHeaders(w)
		if db == nil || clock == nil {
			writeAPIError(w, 503, "unavailable", "Agent stop unavailable")
			return
		}
		if _, ok := authorizeAgentAdmin(w, r, auth, logger, clock().UTC(), true); !ok {
			return
		}
		if _, ok := decodeAgentSecret(r.PathValue("id"), 16); !ok {
			writeAPIError(w, 404, "not_found", "machine not found")
			return
		}
		var input struct {
			ConfirmName string `json:"confirmName"`
		}
		if !decodeAgentJSON(w, r, &input, agentRequestMaxBytes) {
			return
		}
		if !agentNamePattern.MatchString(input.ConfirmName) {
			writeAPIError(w, 400, "invalid_body", "invalid machine name")
			return
		}
		err := storage.RequestAgentStop(r.Context(), db, r.PathValue("id"), input.ConfirmName, clock().UTC())
		switch {
		case err == nil:
			w.WriteHeader(http.StatusAccepted)
		case errors.Is(err, storage.ErrAgentNotFound):
			writeAPIError(w, 404, "not_found", "machine not found")
		case errors.Is(err, storage.ErrAgentAPTBusy):
			writeAPIError(w, 409, "operation_pending", "APT installation in progress")
		case errors.Is(err, storage.ErrAgentNameMismatch):
			writeAPIError(w, 409, "name_mismatch", "machine name does not match")
		default:
			logger.Print("Agent stop request persistence failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
		}
	})
}
