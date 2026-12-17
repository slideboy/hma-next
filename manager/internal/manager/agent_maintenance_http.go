package manager

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"hma-next/internal/storage"
)

const agentMaintenanceMaxBytes = 4 << 20 // List of packages is NOT a heartbeat.
const agentMaintenanceMaxPackages = 5000

var aptMaintenanceNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+.-]*(:[A-Za-z0-9_-]+)?$`)

func validAPTVersion(value string) bool {
	if len(value) == 0 || len(value) > 192 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') || strings.ContainsRune(".+:~-", rune(c))) {
			return false
		}
	}
	return true
}

func validAPTMaintenanceReport(report storage.AgentAPTMaintenanceReport, now time.Time) bool {
	switch report.Status {
	case "error":
		if report.Inventory != nil || report.Autoremove != nil {
			return false
		}
		return report.ErrorCode == "no_indexes" || report.ErrorCode == "query_failed" || report.ErrorCode == "invalid_result"
	case "ok":
		if report.ErrorCode != "" || report.Inventory == nil {
			return false
		}
	default:
		return false
	}

	inventory := report.Inventory
	if inventory.Source != "apt-local-cache" || inventory.CheckedAt.IsZero() ||
		inventory.CheckedAt.After(now.Add(5*time.Minute)) ||
		inventory.Updates < 0 || inventory.Updates > agentMaintenanceMaxPackages ||
		inventory.Updates != len(inventory.Packages) || inventory.Packages == nil {
		return false
	}
	seen := make(map[string]struct{}, len(inventory.Packages))
	securityCount := 0
	securityComplete := true
	for _, pkg := range inventory.Packages {
		if len(pkg.Name) > 128 || !aptMaintenanceNamePattern.MatchString(pkg.Name) ||
			!validAPTVersion(pkg.InstalledVersion) || !validAPTVersion(pkg.AvailableVersion) ||
			pkg.InstalledVersion == pkg.AvailableVersion {
			return false
		}
		if _, exists := seen[pkg.Name]; exists {
			return false
		}
		seen[pkg.Name] = struct{}{}
		if pkg.Security == nil {
			securityComplete = false
		} else if *pkg.Security {
			securityCount++
		}
	}
	if inventory.SecurityUpdates != nil &&
		(!securityComplete || *inventory.SecurityUpdates != securityCount) {
		return false
	}
	if report.Autoremove != nil {
		if !validAPTSimulationReport(*report.Autoremove, now) {
			return false
		}
		if report.Autoremove.Plan != nil {
			for _, op := range report.Autoremove.Plan.Operations {
				if op.Action != "remove" {
					return false
				}
			}
		}
	}
	if report.Simulation != nil && !validAPTSimulationReport(*report.Simulation, now) {
		return false
	}
	return true
}

// The Agent is authenticated with its existing bearer token, independently of
// the administrator's cookie/CSRF model. This endpoint cannot trigger APT.
func newAgentMaintenanceHandler(db *sql.DB, logger *log.Logger, clock func() time.Time) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if db == nil || logger == nil || clock == nil {
			writeAPIError(w, 503, "unavailable", "Agent maintenance unavailable")
			return
		}
		if r.TLS == nil {
			writeAPIError(w, 403, "invalid_transport", "HTTPS required")
			return
		}
		values := r.Header.Values("Authorization")
		if len(values) != 1 || !strings.HasPrefix(values[0], "Bearer ") {
			writeAPIError(w, 401, "unauthorized", "unauthorized")
			return
		}
		tokenRaw, ok := decodeAgentSecret(strings.TrimPrefix(values[0], "Bearer "), 32)
		if !ok {
			writeAPIError(w, 401, "unauthorized", "unauthorized")
			return
		}
		var input struct {
			ID string `json:"id"`
			storage.AgentAPTMaintenanceReport
		}
		// The Agent sends a flat {id,status,inventory|error_code} object.
		// Strict JSON decoding rejects any additional fields.
		if !decodeAgentJSON(w, r, &input, agentMaintenanceMaxBytes) {
			return
		}
		if _, ok := decodeAgentSecret(input.ID, 16); !ok {
			writeAPIError(w, 401, "unauthorized", "unauthorized")
			return
		}
		now := clock().UTC()
		if !validAPTMaintenanceReport(input.AgentAPTMaintenanceReport, now) {
			writeAPIError(w, 400, "invalid_body", "invalid Agent maintenance report")
			return
		}
		if values := r.Header.Values("X-HMA-APT-Release-Epoch"); len(values) != 0 {
			if len(values) != 1 {
				writeAPIError(w, 400, "invalid_body", "invalid APT release epoch")
				return
			}
			epoch, err := strconv.ParseInt(values[0], 10, 64)
			if err != nil || epoch <= 0 || strconv.FormatInt(epoch, 10) != values[0] {
				writeAPIError(w, 400, "invalid_body", "invalid APT release epoch")
				return
			}
			input.ReleaseEpoch = epoch
		}
		digest := sha256.Sum256(tokenRaw)
		valid, err := storage.SaveAgentAPTMaintenance(r.Context(), db, input.ID, digest[:], input.AgentAPTMaintenanceReport, now)
		if errors.Is(err, storage.ErrAgentAPTReleaseChanged) {
			writeAPIError(w, 409, "release_changed", "APT observation must be renewed")
			return
		}
		if err != nil {
			logger.Print("Agent maintenance persistence failed")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}
		if !valid {
			writeAPIError(w, 401, "unauthorized", "unauthorized")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
