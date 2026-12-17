package manager

import (
	"encoding/json"
	"log"
	"net/http"
	"time"
)

type BackupResult struct {
	Status     string `json:"status"`
	Archive    string `json:"archive"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at"`
}

type BackupResultsResponse struct {
	Automatic  BackupResult `json:"automatic"`
	Manual     BackupResult `json:"manual"`
	MetadataOK bool         `json:"metadata_ok"`
}

type BackupArchiveEntry struct {
	Name       string    `json:"name"`
	Type       string    `json:"type"`
	ModifiedAt time.Time `json:"modified_at"`
	Size       int64     `json:"size"`
}

// backupReadAllowed applies the existing administrator
// security rules to read-only backup endpoints.
func backupReadAllowed(
	w http.ResponseWriter,
	r *http.Request,
	auth *AdminAuthService,
	logger *log.Logger,
	clock func() time.Time,
) bool {
	setAdminSessionResponseHeaders(w)

	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeAPIError(
			w, 405,
			"method_not_allowed",
			"GET required",
		)
		return false
	}

	if clock == nil {
		writeAPIError(
			w, 503,
			"unavailable",
			"backup service unavailable",
		)
		return false
	}

	if _, ok := authorizeAgentAdmin(
		w, r, auth, logger, clock().UTC(), false,
	); !ok {
		return false
	}

	if r.ContentLength != 0 ||
		len(r.TransferEncoding) != 0 ||
		r.URL.RawQuery != "" ||
		r.URL.ForceQuery {
		writeAPIError(
			w, 400,
			"invalid_request",
			"request parameters not allowed",
		)
		return false
	}

	return true
}

func newBackupResultsHandler(
	auth *AdminAuthService,
	logger *log.Logger,
	clock func() time.Time,
	results func() BackupResultsResponse,
) http.Handler {
	return http.HandlerFunc(func(
		w http.ResponseWriter,
		r *http.Request,
	) {
		if !backupReadAllowed(
			w, r, auth, logger, clock,
		) {
			return
		}

		if results == nil {
			writeAPIError(
				w, 503,
				"unavailable",
				"backup results unavailable",
			)
			return
		}

		w.Header().Set(
			"Content-Type", "application/json",
		)

		_ = json.NewEncoder(w).Encode(results())
	})
}

func newBackupArchivesHandler(
	auth *AdminAuthService,
	logger *log.Logger,
	clock func() time.Time,
	inventory func() ([]BackupArchiveEntry, error),
) http.Handler {
	return http.HandlerFunc(func(
		w http.ResponseWriter,
		r *http.Request,
	) {
		if !backupReadAllowed(
			w, r, auth, logger, clock,
		) {
			return
		}

		if inventory == nil {
			writeAPIError(
				w, 503,
				"unavailable",
				"backup inventory unavailable",
			)
			return
		}

		entries, err := inventory()

		if err != nil {
			logger.Print("Backup inventory read failed")

			writeAPIError(
				w, 503,
				"unavailable",
				"backup inventory unavailable",
			)
			return
		}

		if entries == nil {
			entries = []BackupArchiveEntry{}
		}

		w.Header().Set(
			"Content-Type", "application/json",
		)

		_ = json.NewEncoder(w).Encode(entries)
	})
}

// RoutesWithBackupHistory adds read-only backup endpoints
// without changing the existing backup or Agent routes.
func RoutesWithBackupHistory(
	auth *AdminAuthService,
	logger *log.Logger,
	base http.Handler,
	results func() BackupResultsResponse,
	inventory func() ([]BackupArchiveEntry, error),
) http.Handler {
	mux := http.NewServeMux()

	mux.Handle(
		"/api/v1/admin/backup-results",
		newBackupResultsHandler(
			auth, logger, time.Now, results,
		),
	)

	mux.Handle(
		"/api/v1/admin/backup-archives",
		newBackupArchivesHandler(
			auth, logger, time.Now, inventory,
		),
	)

	if base == nil {
		base = http.NotFoundHandler()
	}

	mux.Handle("/", base)

	return mux
}
