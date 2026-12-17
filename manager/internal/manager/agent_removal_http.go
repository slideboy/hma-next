package manager

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"time"

	"hma-next/internal/storage"
)

// Administrative removal only revokes a disconnected Agent. It never uninstalls
// software or alters the Linux machine itself.
func newAgentRemovalHandler(auth *AdminAuthService, db *sql.DB, logger *log.Logger, clock func() time.Time, managerFingerprint string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAdminSessionResponseHeaders(w)
		if db == nil || clock == nil {
			writeAPIError(w, 503, "unavailable", "machine removal unavailable")
			return
		}
		if _, ok := authorizeAgentAdmin(w, r, auth, logger, clock().UTC(), true); !ok {
			return
		}
		if _, valid := decodeAgentSecret(r.PathValue("id"), 16); !valid {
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
		err := storage.RemoveAgent(r.Context(), db, r.PathValue("id"), input.ConfirmName, clock().UTC(), managerFingerprint)
		switch {
		case err == nil:
			w.WriteHeader(http.StatusNoContent)
		case errors.Is(err, storage.ErrAgentNotFound):
			writeAPIError(w, 404, "not_found", "machine not found")
		case errors.Is(err, storage.ErrAgentNameMismatch):
			writeAPIError(w, 409, "name_mismatch", "machine name does not match")
		case errors.Is(err, storage.ErrAgentAPTBusy):
			writeAPIError(w, 409, "operation_pending", "APT installation in progress")
		case errors.Is(err, storage.ErrAgentConnected), errors.Is(err, storage.ErrAgentChanged):
			writeAPIError(w, 409, "machine_connected", "machine must be offline before removal")
		default:
			logger.Print("Agent removal database failure")
			writeAPIError(w, 500, "internal_error", "internal server error")
		}
	})
}
