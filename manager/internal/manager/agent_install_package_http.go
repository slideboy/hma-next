package manager

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"hma-next/internal/storage"
)

// Distribution is authorized by an unused, unexpired pairing code.
// The code is consumed only by the existing enrollment endpoint.
func newAgentInstallPackageHandler(db *sql.DB, logger *log.Logger, clock func() time.Time, packagePath string) http.Handler {
	return newAgentPackageHandler(db, logger, clock, packagePath, false)
}

func newAgentPackageHandler(db *sql.DB, logger *log.Logger, clock func() time.Time, packagePath string, registered bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")

		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeAPIError(w, 405, "method_not_allowed", "POST required")
			return
		}

		if r.TLS == nil {
			writeAPIError(w, 403, "invalid_transport", "HTTPS required")
			return
		}

		if r.URL.RawQuery != "" {
			writeAPIError(w, 400, "invalid_request", "query parameters not allowed")
			return
		}

		if db == nil || logger == nil || clock == nil {
			writeAPIError(w, 503, "unavailable", "Agent package unavailable")
			return
		}

		var valid bool
		var err error

		if registered {
			var input struct {
				ID string `json:"id"`
			}

			values := r.Header.Values("Authorization")
			if len(values) != 1 || !strings.HasPrefix(values[0], "Bearer ") {
				writeAPIError(w, 401, "unauthorized", "unauthorized")
				return
			}

			raw, ok := decodeAgentSecret(strings.TrimPrefix(values[0], "Bearer "), 32)
			if !ok {
				writeAPIError(w, 401, "unauthorized", "unauthorized")
				return
			}

			if !decodeAgentJSON(w, r, &input, agentRequestMaxBytes) {
				return
			}

			if _, ok := decodeAgentSecret(input.ID, 16); !ok {
				writeAPIError(w, 401, "unauthorized", "unauthorized")
				return
			}

			digest := sha256.Sum256(raw)
			valid, err = storage.AgentPackageAuthorized(r.Context(), db, input.ID, digest[:])
		} else {
			var input struct {
				Code string `json:"code"`
			}

			if !decodeAgentJSON(w, r, &input, agentRequestMaxBytes) {
				return
			}

			raw, ok := decodeAgentSecret(input.Code, 32)
			if !ok {
				writeAPIError(w, 401, "unauthorized", "invalid pairing code")
				return
			}

			digest := sha256.Sum256(raw)
			valid, err = storage.AgentPairingValid(
				r.Context(), db, digest[:], clock().UTC())

		}

		if err != nil {
			logger.Print("Agent package authorization unavailable")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}

		if !valid {
			writeAPIError(w, 401, "unauthorized", "unauthorized")
			return
		}

		file, err := os.Open(packagePath)
		if err != nil {
			writeAPIError(w, 503, "unavailable", "Agent package unavailable")
			return
		}
		defer file.Close()

		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
			writeAPIError(w, 503, "unavailable", "Agent package unavailable")
			return
		}

		hash := sha256.New()
		size, err := io.Copy(hash, file)
		if err != nil || size != info.Size() {
			writeAPIError(w, 503, "unavailable", "Agent package unavailable")
			return
		}

		if _, err := file.Seek(0, io.SeekStart); err != nil {
			writeAPIError(w, 503, "unavailable", "Agent package unavailable")
			return
		}

		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition",
			"attachment; filename=hma-next-agent-linux-amd64.tar.gz")
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.Header().Set("X-HMA-Package-SHA256",
			hex.EncodeToString(hash.Sum(nil)))

		w.WriteHeader(http.StatusOK)

		if _, err := io.Copy(w, file); err != nil {
			logger.Print("Agent package transfer interrupted")
		}
	})
}
