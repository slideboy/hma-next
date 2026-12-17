package manager

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"hma-next/internal/storage"
)

func newAgentPairingRevokeHandler(auth *AdminAuthService, db *sql.DB, logger *log.Logger, clock func() time.Time) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAdminSessionResponseHeaders(w)

		if db == nil || clock == nil {
			writeAPIError(w, 503, "unavailable", "Agent pairing revocation unavailable")
			return
		}

		now := clock().UTC()
		session, ok := authorizeAgentAdmin(w, r, auth, logger, now, true)
		if !ok {
			return
		}

		if r.URL.RawQuery != "" {
			writeAPIError(w, 400, "invalid_request", "query not allowed")
			return
		}

		var input struct {
			TrackingID string `json:"tracking_id"`
		}

		if !decodeAgentJSON(w, r, &input, agentRequestMaxBytes) {
			return
		}

		hash, err := hex.DecodeString(input.TrackingID)
		if err != nil || len(hash) != 32 || hex.EncodeToString(hash) != input.TrackingID {
			writeAPIError(w, 400, "invalid_body", "invalid tracking identifier")
			return
		}

		status, err := storage.RevokeAgentPairing(
			r.Context(), db, hash, session.AdminUserID, now)
		if err != nil {
			logger.Print("Agent pairing revocation unavailable")
			writeAPIError(w, 500, "internal_error", "internal server error")
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": status})
	})
}
