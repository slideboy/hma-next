package manager

import (
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"hma-next/internal/storage"
)

func newAgentAvailabilityHandler(
	auth *AdminAuthService,
	db *sql.DB,
	logger *log.Logger,
	clock func() time.Time,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAdminSessionResponseHeaders(w)

		if db == nil || logger == nil || clock == nil {
			writeAPIError(w, 503, "unavailable", "Agent availability settings unavailable")
			return
		}

		writing := r.Method == http.MethodPatch
		if _, ok := authorizeAgentAdmin(w, r, auth, logger, clock().UTC(), writing); !ok {
			return
		}

		var seconds int64
		var err error

		switch r.Method {
		case http.MethodGet:
			seconds, err = storage.ReadAgentOfflineSeconds(r.Context(), db)

		case http.MethodPatch:
			var input struct {
				OfflineAfterSeconds *int64 `json:"offline_after_seconds"`
			}

			if !decodeAgentJSON(w, r, &input, 512) {
				return
			}

			if input.OfflineAfterSeconds == nil ||
				!storage.ValidAgentOfflineSeconds(*input.OfflineAfterSeconds) {
				writeAPIError(w, 400, "invalid_body", "invalid Agent offline delay")
				return
			}

			seconds = *input.OfflineAfterSeconds
			err = storage.SaveAgentOfflineSeconds(r.Context(), db, seconds)

		default:
			w.Header().Set("Allow", "GET, PATCH")
			writeAPIError(w, 405, "method_not_allowed", "method not allowed")
			return
		}

		if err != nil {
			logger.Print("Agent availability settings operation failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]int64{
			"offline_after_seconds": seconds,
		})
	})
}
