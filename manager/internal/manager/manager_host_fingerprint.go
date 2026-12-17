package manager

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"regexp"
	"strings"
)

const managerBootIDPath = "/proc/sys/kernel/random/boot_id"

const bootFingerprintPrefix = "hma-next:boot-id:v1:"

var bootIDPattern = regexp.MustCompile(
	`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`,
)

// fingerprintBootID derives an application-specific fingerprint.
// Missing or invalid Linux boot identifiers remain unknown.
func fingerprintBootID(raw []byte) string {
	id := strings.TrimSpace(string(raw))

	if !bootIDPattern.MatchString(id) ||
		id == "00000000-0000-0000-0000-000000000000" {
		return ""
	}

	digest := sha256.Sum256([]byte(bootFingerprintPrefix + id))
	return hex.EncodeToString(digest[:])
}

// ReadManagerBootFingerprint reads the current Linux boot identity.
func ReadManagerBootFingerprint() string {
	return readBootFingerprint(managerBootIDPath)
}

func readBootFingerprint(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}

	return fingerprintBootID(raw)
}
