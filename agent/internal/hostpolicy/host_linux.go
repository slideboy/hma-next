//go:build linux

package hostpolicy

import (
	"regexp"
	"strings"
)

// A single source of OS identity for the APT worker. /etc takes precedence
// over /usr/lib; do not combine the two files or execute their contents.
func ReadAPTOSRelease(readFile func(string) ([]byte, error)) ([]byte, error) {
	content, err := readFile("/etc/os-release")
	if err == nil {
		return content, nil
	}
	return readFile("/usr/lib/os-release")
}

// os-release fields used here are simple identifiers. Preserve the existing
// interpretation of ID and VERSION_ID; ID_LIKE is not an authorization.
func APTOSField(content []byte, name string) string {
	for _, line := range strings.Split(string(content), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && key == name {
			return strings.Trim(strings.TrimSpace(value), `"'`)
		}
	}
	return ""
}

func IsDebianAPTOS(content []byte) bool {
	return APTOSField(content, "ID") == "debian"
}

var maintenanceCodename = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

// IsDebianMaintenanceOS checks eligibility, not the success of an APT action.
// Native helper readiness and all transaction guards remain independently required.
// VERSION_ID identifies the release; its numeric value is never an allowlist.
func IsDebianMaintenanceOS(content []byte) bool {
	return IsDebianAPTOS(content) && APTOSField(content, "VERSION_ID") != "" &&
		maintenanceCodename.MatchString(APTOSField(content, "VERSION_CODENAME"))
}
