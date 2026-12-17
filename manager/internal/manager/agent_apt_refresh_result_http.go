package manager

import (
	"crypto/sha256"
	"database/sql"
	"log"
	"net/http"
	"strings"
	"time"

	"hma-next/internal/storage"
)

// The Agent reports the final APT refresh outcome using its existing HTTPS
// bearer identity. This endpoint cannot initiate or repeat an APT operation.
func newAgentAPTRefreshResultHandler(db *sql.DB, logger *log.Logger, clock func() time.Time) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if db == nil || logger == nil || clock == nil {
			writeAPIError(w, 503, "unavailable", "APT refresh results unavailable")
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
			ID          string `json:"id"`
			OperationID string `json:"operation_id"`
			Status      string `json:"status"`
		}
		if !decodeAgentJSON(w, r, &input, agentRequestMaxBytes) {
			return
		}
		if _, ok := decodeAgentSecret(input.ID, 16); !ok {
			writeAPIError(w, 401, "unauthorized", "unauthorized")
			return
		}
		if _, ok := decodeAgentSecret(input.OperationID, 16); !ok ||
			(input.Status != "success" && input.Status != "failed" && input.Status != "unknown") {
			writeAPIError(w, 400, "invalid_body", "invalid APT refresh result")
			return
		}
		digest := sha256.Sum256(tokenRaw)
		valid, conflict, err := storage.SaveAgentAPTRefreshResult(
			r.Context(), db, input.ID, digest[:], input.OperationID, input.Status, clock().UTC())
		switch {
		case err != nil:
			logger.Print("Agent APT refresh result persistence failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
		case !valid:
			writeAPIError(w, 401, "unauthorized", "unauthorized")
		case conflict:
			writeAPIError(w, 409, "operation_conflict", "APT refresh operation mismatch")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
}
