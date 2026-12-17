package manager

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"log"
	"net/http"
	"time"
)

// Expose only the public certificate, never the TLS private key.
func newAgentInstallInfoHandler(
	auth *AdminAuthService,
	logger *log.Logger,
	clock func() time.Time,
	certificateDER []byte,
) http.Handler {
	cert, certErr := x509.ParseCertificate(certificateDER)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAdminSessionResponseHeaders(w)

		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			writeAPIError(w, 405, "method_not_allowed", "GET required")
			return
		}

		if clock == nil {
			writeAPIError(w, 503, "unavailable", "Agent installation unavailable")
			return
		}

		now := clock().UTC()

		if _, ok := authorizeAgentAdmin(
			w, r, auth, logger, now, false); !ok {
			return
		}

		// P2 supports the autonomous, self-signed TLS identity from P1.
		if certErr != nil ||
			!bytes.Equal(cert.RawIssuer, cert.RawSubject) ||
			cert.CheckSignature(cert.SignatureAlgorithm,
				cert.RawTBSCertificate, cert.Signature) != nil ||
			now.Before(cert.NotBefore) ||
			!now.Before(cert.NotAfter) {

			writeAPIError(w, 503, "unavailable",
				"Supported public TLS certificate unavailable")
			return
		}

		publicPEM := pem.EncodeToMemory(&pem.Block{
			Type:  "CERTIFICATE",
			Bytes: cert.Raw,
		})

		digest := sha256.Sum256(cert.Raw)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			CertificatePEM    string `json:"certificate_pem"`
			CertificateSHA256 string `json:"certificate_sha256"`
		}{
			CertificatePEM:    string(publicPEM),
			CertificateSHA256: hex.EncodeToString(digest[:]),
		})
	})
}
