//go:build linux

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"hma-next-agent/internal/hostpolicy"
)

// J + digest + LF: only a complete confirmed fingerprint can invoke installation.
// V is a read-only readiness probe; old I can never execute APT in production.
func serveGuardedInstallForHost(release []byte, input io.Reader, output io.Writer,
	execute func(string) error, reboot func() error, upgrade func(string) error, now func() time.Time, cleanup func(string) error) error {
	var opcode [1]byte
	if _, err := io.ReadFull(input, opcode[:]); err != nil {
		return err
	}
	supported := hostpolicy.IsDebianMaintenanceOS(release) && installCodenamePattern.MatchString(hostpolicy.APTOSField(release, "VERSION_CODENAME"))
	switch opcode[0] {
	case 'I':
		return json.NewEncoder(output).Encode(response{Status: "failed", StartedAt: now().UTC().Format(time.RFC3339), FinishedAt: now().UTC().Format(time.RFC3339)})
	case 'V':
		status := "invalid_request"
		if supported && execute != nil {
			status = "ready"
		}
		return json.NewEncoder(output).Encode(response{Status: status})
	case 'J':
		if !supported || execute == nil {
			return json.NewEncoder(output).Encode(response{Status: "failed"})
		}
		var raw [65]byte
		if _, err := io.ReadFull(input, raw[:]); err != nil || raw[64] != '\n' || !autoremoveDigestPattern.MatchString(string(raw[:64])) {
			return json.NewEncoder(output).Encode(response{Status: "failed"})
		}
		// Existing fixed-action result formatting and host policy, after validation.
		return serveForHost(release, strings.NewReader("I"), output, func() error { return execute(string(raw[:64])) }, reboot, upgrade, now, cleanup)
	default:
		return serveForHost(release, io.MultiReader(bytes.NewReader(opcode[:]), input), output, nil, reboot, upgrade, now, cleanup)
	}
}

func installTransactionDigest(archives []installArchive) string {
	if len(archives) == 0 || len(archives) > 5000 {
		return ""
	}
	entries := make([]string, 0, len(archives))
	seen := map[string]bool{}
	for _, a := range archives {
		if seen[a.name] || !autoremoveNamePattern.MatchString(a.name) || !autoremoveArchPattern.MatchString(a.arch) || !autoremoveVersionPattern.MatchString(a.version) || a.current == a.version {
			return ""
		}
		seen[a.name] = true
		action := "install"
		if a.current != "" {
			if !autoremoveVersionPattern.MatchString(a.current) {
				return ""
			}
			action = "upgrade"
		}
		name := a.name
		if a.arch != "amd64" && a.arch != "all" {
			name += ":" + a.arch
		}
		entries = append(entries, action+"\t"+name+"\t"+a.current+"\t"+a.version)
	}
	sort.Strings(entries)
	sum := sha256.Sum256([]byte(strings.Join(entries, "\n") + "\n"))
	return hex.EncodeToString(sum[:])
}

var installMarkerPattern = regexp.MustCompile(`^/run/hma-next-install-[0-9]+/checked$`)

func validInstallMarker(marker string) bool {
	if !installMarkerPattern.MatchString(marker) {
		return false
	}
	info, err := os.Lstat(filepath.Dir(marker))
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return false
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	return ok && owner.Uid == 0
}
