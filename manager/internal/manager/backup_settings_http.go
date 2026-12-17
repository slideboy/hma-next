package manager

import (
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"hma-next/internal/storage"
)

func newBackupSettingsHandler(
	auth *AdminAuthService,
	db *sql.DB,
	logger *log.Logger,
	clock func() time.Time,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAdminSessionResponseHeaders(w)

		if db == nil || logger == nil || clock == nil {
			writeAPIError(w, 503, "unavailable", "backup settings unavailable")
			return
		}

		writing := r.Method == http.MethodPatch
		if _, ok := authorizeAgentAdmin(
			w, r, auth, logger, clock().UTC(), writing,
		); !ok {
			return
		}

		loc, err := BackupLocation()
		if err != nil {
			logger.Print("Backup time zone unavailable")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}
		respond := func(settings storage.BackupSettings) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(struct {
				storage.BackupSettings
				Timezone string `json:"timezone"`
			}{BackupSettings: settings, Timezone: loc.String()})
		}

		switch r.Method {
		case http.MethodGet:
			settings, err := storage.ReadBackupSettings(r.Context(), db)
			if err != nil {
				logger.Print("Backup settings read failed")
				writeAPIError(w, 500, "internal_error", "internal server error")
				return
			}

			respond(settings)

		case http.MethodPatch:
			var input struct {
				Enabled *bool `json:"enabled"`
				Hour    *int  `json:"hour"`
				Minute  *int  `json:"minute"`
			}

			if !decodeAgentJSON(w, r, &input, 512) {
				return
			}

			if input.Enabled == nil ||
				input.Hour == nil ||
				input.Minute == nil {
				writeAPIError(w, 400, "invalid_body", "all backup settings are required")
				return
			}

			settings := storage.BackupSettings{
				Enabled: *input.Enabled,
				Hour:    *input.Hour,
				Minute:  *input.Minute,
			}

			if settings.Hour < 0 || settings.Hour > 23 ||
				settings.Minute < 0 || settings.Minute > 59 {
				writeAPIError(w, 400, "invalid_body", "invalid backup settings")
				return
			}

			if err := storage.SaveBackupSettings(
				r.Context(), db, settings,
			); err != nil {
				logger.Print("Backup settings save failed")
				writeAPIError(w, 500, "internal_error", "internal server error")
				return
			}

			respond(settings)

		default:
			w.Header().Set("Allow", "GET, PATCH")
			writeAPIError(w, 405, "method_not_allowed", "method not allowed")
		}
	})
}
