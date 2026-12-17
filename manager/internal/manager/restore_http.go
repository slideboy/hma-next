package manager

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"time"

	"hma-next/internal/storage"
)

func RoutesWithRestore(
	auth *AdminAuthService,
	logger *log.Logger,
	base http.Handler,
	status func() string,
	start func(context.Context, string, io.Reader, storage.AdminSession) (int, error),
) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/v1/admin/restore", func(w http.ResponseWriter, r *http.Request) {
		setAdminSessionResponseHeaders(w)

		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			w.Header().Set("Allow", "GET, POST")
			writeAPIError(w, 405, "method_not_allowed", "method not allowed")
			return
		}

		session, ok := authorizeAgentAdmin(
			w, r, auth, logger, time.Now().UTC(),
			r.Method == http.MethodPost,
		)
		if !ok {
			return
		}

		if r.Method == http.MethodGet {
			if r.URL.RawQuery != "" || r.ContentLength != 0 ||
				len(r.TransferEncoding) != 0 {
				writeAPIError(w, 400, "invalid_request", "unexpected parameters")
				return
			}

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"status": status(),
			})
			return
		}

		if r.Header.Get("X-HMA-Restore") != "confirm" {
			writeAPIError(w, 400, "confirmation_required", "restore confirmation required")
			return
		}

		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			writeAPIError(w, 400, "invalid_request", "invalid restore parameters")
			return
		}

		name := ""

		if len(query) != 0 {
			names := query["archive"]
			if len(query) != 1 || len(names) != 1 || names[0] == "" ||
				r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
				writeAPIError(w, 400, "invalid_request", "invalid restore parameters")
				return
			}
			name = names[0]
		} else {
			media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || (media != "application/gzip" &&
				media != "application/octet-stream") {
				writeAPIError(w, 415, "invalid_archive_type", "gzip archive required")
				return
			}
		}

		// Only this operation receives longer transfer deadlines.
		controller := http.NewResponseController(w)
		deadline := time.Now().Add(5 * time.Minute)
		_ = controller.SetReadDeadline(deadline)
		_ = controller.SetWriteDeadline(deadline)

		code, err := start(r.Context(), name, r.Body, session)

		if err != nil {
			logger.Printf("Restore request failed: %v", err)
			writeAPIError(w, code, "restore_failed", "restore request failed")
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"status": "queued",
		})
	})

	mux.Handle("/", base)
	return mux
}
