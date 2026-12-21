package manager

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"hma-next/internal/storage"
)

var upgradeVersionPattern = regexp.MustCompile(
	`^(v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)|dev\.[1-9][0-9]*)$`,
)

// Read the actual embedded Agent version, independently of the Manager version.
func readUpgradePackageVersion(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()

	compressed, err := gzip.NewReader(file)
	if err != nil {
		return ""
	}
	defer compressed.Close()

	archive := tar.NewReader(compressed)
	var version string
	hasUpgrade := false

	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return ""
		}

		switch strings.TrimPrefix(header.Name, "./") {
		case "VERSION":
			data, err := io.ReadAll(io.LimitReader(archive, 128))
			if err != nil {
				return ""
			}
			version = strings.TrimSpace(string(data))

		case "upgrade-agent.sh":
			hasUpgrade = header.Typeflag == tar.TypeReg && header.Size > 0
		}

		if hasUpgrade && version != "" {
			break
		}
	}

	if !hasUpgrade || len(version) > 40 ||
		!upgradeVersionPattern.MatchString(version) {
		return ""
	}
	return version
}

func newAgentUpgradeHandler(auth *AdminAuthService, db *sql.DB, logger *log.Logger, clock func() time.Time, available string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAdminSessionResponseHeaders(w)

		if _, ok := authorizeAgentAdmin(w, r, auth, logger,
			clock().UTC(), r.Method == http.MethodPost); !ok {
			return
		}

		id := r.PathValue("id")
		if _, ok := decodeAgentSecret(id, 16); !ok {
			writeAPIError(w, 404, "not_found", "machine not found")
			return
		}

		if r.Method == http.MethodGet {
			state, err := storage.ReadAgentUpgrade(r.Context(), db, id, clock().UTC())

			switch {
			case errors.Is(err, sql.ErrNoRows):
				writeAPIError(w, 404, "not_found", "machine not found")
			case err != nil:
				writeAPIError(w, 500, "internal_error", "internal server error")
			default:
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(struct {
					storage.AgentUpgradeState
					AvailableVersion string `json:"available_version"`
				}{state, available})
			}
			return
		}

		var input struct {
			Version string `json:"version"`
		}

		if !decodeAgentJSON(w, r, &input, agentRequestMaxBytes) {
			return
		}

		if available == "" || input.Version != available {
			writeAPIError(w, 409, "not_ready", "requested Agent package unavailable")
			return
		}

		err := storage.RequestAgentUpgrade(
			r.Context(), db, id, available, clock().UTC())

		switch {
		case err == nil:
			w.WriteHeader(http.StatusAccepted)
		case errors.Is(err, storage.ErrAgentNotFound):
			writeAPIError(w, 404, "not_found", "machine not found")
		case errors.Is(err, storage.ErrAgentUpgradeNotReady):
			writeAPIError(w, 409, "not_ready", "Agent upgrade unavailable")
		case errors.Is(err, storage.ErrRemoteMaintenanceBusy):
			writeAPIError(w, 409, "remote_maintenance_busy", "remote maintenance in progress")
		case errors.Is(err, storage.ErrManagerHostMaintenanceBusy):
			writeAPIError(w, 409, "manager_host_busy", "Manager host maintenance in progress")
		case errors.Is(err, storage.ErrAgentUpgradeBusy):
			writeAPIError(w, 409, "operation_pending", "another operation is in progress")
		default:
			logger.Print("Agent upgrade request failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
		}
	})
}

func newAgentUpgradeAckHandler(db *sql.DB, logger *log.Logger, clock func() time.Time) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")

		if r.TLS == nil {
			writeAPIError(w, 403, "invalid_transport", "HTTPS required")
			return
		}

		values := r.Header.Values("Authorization")
		if len(values) != 1 || !strings.HasPrefix(values[0], "Bearer ") {
			writeAPIError(w, 401, "unauthorized", "unauthorized")
			return
		}

		token, ok := decodeAgentSecret(strings.TrimPrefix(values[0], "Bearer "), 32)
		if !ok {
			writeAPIError(w, 401, "unauthorized", "unauthorized")
			return
		}

		var input struct {
			ID      string `json:"id"`
			Version string `json:"version"`
			Status  string `json:"status"`
		}

		if !decodeAgentJSON(w, r, &input, agentRequestMaxBytes) {
			return
		}

		if _, ok := decodeAgentSecret(input.ID, 16); !ok {
			writeAPIError(w, 401, "unauthorized", "unauthorized")
			return
		}

		if len(input.Version) > 40 ||
			!upgradeVersionPattern.MatchString(input.Version) ||
			(input.Status != "accepted" && input.Status != "failed") {
			writeAPIError(w, 400, "invalid_body", "invalid upgrade result")
			return
		}

		digest := sha256.Sum256(token)

		valid, changed, err := storage.RecordAgentUpgrade(
			r.Context(), db, input.ID, input.Version, input.Status,
			digest[:], clock().UTC())

		switch {
		case err != nil:
			logger.Print("Agent upgrade acknowledgement failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
		case !valid:
			writeAPIError(w, 401, "unauthorized", "unauthorized")
		case !changed:
			writeAPIError(w, 409, "operation_conflict", "no matching upgrade")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
}
