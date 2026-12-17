package manager

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"
)

var (
	ErrManualBackupBusy = errors.New(
		"backup already running",
	)
	ErrManualBackupUnavailable = errors.New(
		"backup unavailable",
	)
)

// ManualBackupState is the administrator API representation
// of the latest manual backup and shared engine availability.
type ManualBackupState struct {
	Busy       bool   `json:"busy"`
	ActiveType string `json:"active_type"`
	Status     string `json:"status"`
	Archive    string `json:"archive"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at"`
}

// The callbacks keep the HTTP layer independent from the
// native backup engine and its lifecycle.
func newManualBackupHandler(
	auth *AdminAuthService,
	logger *log.Logger,
	clock func() time.Time,
	state func() ManualBackupState,
	start func() (ManualBackupState, error),
) http.Handler {
	return http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			setAdminSessionResponseHeaders(w)

			if r.Method != http.MethodGet &&
				r.Method != http.MethodPost {
				w.Header().Set("Allow", "GET, POST")

				writeAPIError(
					w, 405,
					"method_not_allowed",
					"method not allowed",
				)
				return
			}

			if auth == nil ||
				logger == nil ||
				clock == nil {
				writeAPIError(
					w, 503,
					"unavailable",
					"manual backup unavailable",
				)
				return
			}

			writing := r.Method == http.MethodPost

			if _, ok := authorizeAgentAdmin(
				w, r, auth, logger,
				clock().UTC(), writing,
			); !ok {
				return
			}

			if r.ContentLength != 0 ||
				len(r.TransferEncoding) != 0 ||
				r.URL.RawQuery != "" {
				writeAPIError(
					w, 400,
					"invalid_body",
					"request parameters not allowed",
				)
				return
			}

			if state == nil || start == nil {
				writeAPIError(
					w, 503,
					"unavailable",
					"manual backup unavailable",
				)
				return
			}

			if !writing {
				w.Header().Set(
					"Content-Type",
					"application/json",
				)

				_ = json.NewEncoder(w).Encode(
					state(),
				)
				return
			}

			result, err := start()

			switch {
			case err == nil:
				w.Header().Set(
					"Content-Type",
					"application/json",
				)

				w.WriteHeader(http.StatusAccepted)

				_ = json.NewEncoder(w).Encode(
					result,
				)

			case errors.Is(
				err, ErrManualBackupBusy,
			):
				writeAPIError(
					w, 409,
					"backup_busy",
					"backup already running",
				)

			case errors.Is(
				err, ErrManualBackupUnavailable,
			):
				writeAPIError(
					w, 503,
					"unavailable",
					"manual backup unavailable",
				)

			default:
				logger.Print(
					"Manual backup request failed",
				)

				writeAPIError(
					w, 500,
					"internal_error",
					"internal server error",
				)
			}
		},
	)
}
