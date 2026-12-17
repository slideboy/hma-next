package manager

import (
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"hma-next/internal/storage"
)

func newManagerHostHandler(
	auth *AdminAuthService,
	db *sql.DB,
	logger *log.Logger,
	clock func() time.Time,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAdminSessionResponseHeaders(w)

		if db == nil || logger == nil || clock == nil {
			writeAPIError(w, 503, "unavailable", "Manager host settings unavailable")
			return
		}

		if _, ok := authorizeAgentAdmin(w, r, auth, logger, clock().UTC(), false); !ok {
			return
		}

		id, err := storage.ReadManagerHostID(r.Context(), db)

		if err != nil {
			logger.Print("Manager host settings operation failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"agent_id": id,
		})
	})
}
