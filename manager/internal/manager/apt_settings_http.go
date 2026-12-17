package manager

import (
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"hma-next/internal/storage"
)

func newAPTSettingsHandler(
	auth *AdminAuthService,
	db *sql.DB,
	logger *log.Logger,
	clock func() time.Time,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAdminSessionResponseHeaders(w)

		if db == nil || logger == nil || clock == nil {
			writeAPIError(w, 503, "unavailable", "APT settings unavailable")
			return
		}

		writing := r.Method == http.MethodPatch
		if _, ok := authorizeAgentAdmin(
			w, r, auth, logger, clock().UTC(), writing,
		); !ok {
			return
		}

		switch r.Method {
		case http.MethodGet:
			settings, err := storage.ReadAPTSettings(r.Context(), db)
			if err != nil {
				logger.Print("APT settings read failed")
				writeAPIError(w, 500, "internal_error", "internal server error")
				return
			}

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(settings)

		case http.MethodPatch:
			var input struct {
				RefreshEnabled    *bool `json:"refresh_enabled"`
				RefreshEveryHours *int  `json:"refresh_every_hours"`
				ReadEveryHours    *int  `json:"read_every_hours"`
			}

			if !decodeAgentJSON(w, r, &input, 512) {
				return
			}

			if input.RefreshEnabled == nil ||
				input.RefreshEveryHours == nil ||
				input.ReadEveryHours == nil {
				writeAPIError(w, 400, "invalid_body", "all APT settings are required")
				return
			}

			settings := storage.APTSettings{
				RefreshEnabled:    *input.RefreshEnabled,
				RefreshEveryHours: *input.RefreshEveryHours,
				ReadEveryHours:    *input.ReadEveryHours,
			}

			if !settings.Valid() {
				writeAPIError(w, 400, "invalid_body", "invalid APT settings")
				return
			}

			if err := storage.SaveAPTSettings(
				r.Context(), db, settings,
			); err != nil {
				logger.Print("APT settings save failed")
				writeAPIError(w, 500, "internal_error", "internal server error")
				return
			}

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(settings)

		default:
			w.Header().Set("Allow", "GET, PATCH")
			writeAPIError(w, 405, "method_not_allowed", "method not allowed")
		}
	})
}
