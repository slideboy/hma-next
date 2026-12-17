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

// newAgentMaintenanceAdminHandler exposes the last Debian APT inventory to an
// authenticated administrator. A machine with no report is distinct from an
// unknown machine, and an error preserves the last successful inventory.
// This read-only route never triggers a collection or any APT command.
func newAgentMaintenanceAdminHandler(auth *AdminAuthService, db *sql.DB, logger *log.Logger, clock func() time.Time) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAdminSessionResponseHeaders(w)
		if db == nil || logger == nil || clock == nil {
			writeAPIError(w, http.StatusServiceUnavailable, "unavailable", "machine maintenance unavailable")
			return
		}
		if _, ok := authorizeAgentAdmin(w, r, auth, logger, clock().UTC(), false); !ok {
			return
		}

		id := r.PathValue("id")
		if _, ok := decodeAgentSecret(id, 16); !ok {
			writeAPIError(w, http.StatusNotFound, "not_found", "machine not found")
			return
		}

		state, err := storage.ReadAgentAPTInventory(r.Context(), db, id)
		if errors.Is(err, sql.ErrNoRows) {
			// An existing machine can have no maintenance report yet. Do not
			// mistake that state for a zero-updates inventory or an unknown ID.
			var exists int
			err = db.QueryRowContext(r.Context(), `SELECT 1 FROM hma_agents WHERE id=?`, id).Scan(&exists)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				writeAPIError(w, http.StatusNotFound, "not_found", "machine not found")
				return
			case err != nil:
				logger.Print("Agent maintenance lookup failed")
				writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(struct {
				Status string `json:"status"`
			}{Status: "not_collected"})
			return
		}
		if err != nil {
			logger.Print("Agent maintenance read failed")
			writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(state)
	})
}
