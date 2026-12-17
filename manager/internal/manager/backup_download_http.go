package manager

import (
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"strconv"
	"time"
)

var ErrBackupArchiveNotFound = errors.New(
	"backup archive not found",
)

const backupDownloadTimeout = 5 * time.Minute

// The native backup engine validates the requested name
// and opens the archive without following symbolic links.
func newBackupDownloadHandler(
	auth *AdminAuthService,
	logger *log.Logger,
	clock func() time.Time,
	open func(string) (*os.File, int64, error),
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

		if open == nil {
			writeAPIError(
				w, 503,
				"unavailable",
				"backup download unavailable",
			)
			return
		}

		name := r.PathValue("name")

		file, size, err := open(name)

		if file != nil {
			defer file.Close()
		}

		if errors.Is(err, ErrBackupArchiveNotFound) {
			writeAPIError(
				w, 404,
				"archive_not_found",
				"backup archive not found",
			)
			return
		}

		if err != nil || file == nil || size <= 0 {
			logger.Print("Backup archive unavailable")

			writeAPIError(
				w, 503,
				"unavailable",
				"backup download unavailable",
			)
			return
		}

		// Extend only this response's write deadline.
		// Keep the normal server timeout for other endpoints.
		controller := http.NewResponseController(w)

		err = controller.SetWriteDeadline(
			time.Now().Add(backupDownloadTimeout),
		)

		if err != nil &&
			!errors.Is(err, http.ErrNotSupported) {
			logger.Print("Backup download deadline unavailable")

			writeAPIError(
				w, 503,
				"unavailable",
				"backup download unavailable",
			)
			return
		}

		disposition := mime.FormatMediaType(
			"attachment",
			map[string]string{"filename": name},
		)

		w.Header().Set(
			"Content-Type", "application/gzip",
		)

		w.Header().Set(
			"Content-Disposition", disposition,
		)

		w.Header().Set(
			"Content-Length",
			strconv.FormatInt(size, 10),
		)

		w.WriteHeader(http.StatusOK)

		// Stream exactly the size obtained from the opened file.
		// The descriptor remains usable if retention unlinks it.
		if _, err := io.CopyN(w, file, size); err != nil {
			logger.Print("Backup archive transfer interrupted")
		}
	})
}

// RoutesWithBackupDownload adds the individual archive download
// without exposing the backup directory through a file server.
func RoutesWithBackupDownload(
	auth *AdminAuthService,
	logger *log.Logger,
	base http.Handler,
	open func(string) (*os.File, int64, error),
) http.Handler {
	mux := http.NewServeMux()

	mux.Handle(
		"/api/v1/admin/backup-archives/{name}",
		newBackupDownloadHandler(
			auth, logger, time.Now, open,
		),
	)

	if base == nil {
		base = http.NotFoundHandler()
	}

	mux.Handle("/", base)

	return mux
}
