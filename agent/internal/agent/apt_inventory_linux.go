//go:build linux

package agent

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	aptInventoryLimit   = 2 << 20
	aptInventoryMaxPkgs = 5000
	aptInventoryTimeout = 20 * time.Second
)

var (
	errAPTUnsupportedOS = errors.New("inventaire APT reserve a Debian")
	errAPTNoIndexes     = errors.New("index APT locaux absents ou inaccessibles")
	errAPTInvalidResult = errors.New("resultat APT invalide ou ambigu")

	aptInventoryEntry = regexp.MustCompile(`^([^/\s]+)/\S+\s+(\S+)\s+(\S+)\s+\[upgradable from: (\S+)\]$`)
	aptInventoryName  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+.-]*(:[A-Za-z0-9_-]+)?$`)
)

// aptInventoryPackage describes a candidate from locally cached APT indexes.
// Security is optional provenance metadata, not permission to upgrade.
type aptInventoryPackage struct {
	Name             string `json:"name"`
	InstalledVersion string `json:"installedVersion"`
	AvailableVersion string `json:"availableVersion"`
	Security         *bool  `json:"security,omitempty"`
}

type aptInventorySnapshot struct {
	Updates         int                   `json:"updates"`
	SecurityUpdates *int                  `json:"securityUpdates,omitempty"`
	Packages        []aptInventoryPackage `json:"packages"`
	CheckedAt       time.Time             `json:"checkedAt"`
	Source          string                `json:"source"`
}

// An InRelease file alone cannot establish that package lists are usable.
func hasAPTInventoryIndexes(entries []os.DirEntry) bool {
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.Contains(entry.Name(), "_Packages") {
			return true
		}
	}
	return false
}

// parseAPTUpgradable strictly parses 'apt list --upgradable' in locale C.
// Unrecognized output is an error, never an implicit zero.
func parseAPTUpgradable(output []byte) ([]aptInventoryPackage, error) {
	if len(output) > aptInventoryLimit || len(bytes.TrimSpace(output)) == 0 || bytes.IndexByte(output, 0) >= 0 {
		return nil, errAPTInvalidResult
	}

	seen := make(map[string]bool)
	packages := make([]aptInventoryPackage, 0)
	scanner := bufio.NewScanner(bytes.NewReader(output))
	scanner.Buffer(make([]byte, 4096), aptInventoryLimit)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || line == "Listing... Done" || line == "Listing..." {
			continue
		}
		match := aptInventoryEntry.FindStringSubmatch(line)
		if match == nil || !aptInventoryName.MatchString(match[1]) ||
			seen[match[1]] || len(packages) >= aptInventoryMaxPkgs ||
			match[2] == match[4] {
			return nil, errAPTInvalidResult
		}
		seen[match[1]] = true
		packages = append(packages, aptInventoryPackage{
			Name: match[1], AvailableVersion: match[2], InstalledVersion: match[4],
		})
	}
	if scanner.Err() != nil {
		return nil, errAPTInvalidResult
	}
	sort.Slice(packages, func(i, j int) bool { return packages[i].Name < packages[j].Name })
	return packages, nil
}

func buildAPTInventorySnapshot(output []byte, checkedAt time.Time) (*aptInventorySnapshot, error) {
	if checkedAt.IsZero() {
		return nil, errAPTInvalidResult
	}
	packages, err := parseAPTUpgradable(output)
	if err != nil {
		return nil, err
	}
	return &aptInventorySnapshot{
		Updates: len(packages), Packages: packages,
		CheckedAt: checkedAt.UTC(), Source: "apt-local-cache",
	}, nil
}

type aptInventoryBoundedWriter struct {
	buffer bytes.Buffer
	limit  int
}

func (w *aptInventoryBoundedWriter) Write(p []byte) (int, error) {
	if len(p) > w.limit-w.buffer.Len() {
		return 0, errAPTInvalidResult
	}
	return w.buffer.Write(p)
}

// apt list only reads the local package state. Disable binary cache creation
// explicitly; no apt update/upgrade, download, or dpkg operation is requested.
func newAPTInventoryCommand(ctx context.Context) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "/usr/bin/apt",
		"-o", "Dir::Cache::pkgcache=",
		"-o", "Dir::Cache::srcpkgcache=",
		"list", "--upgradable")
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANG=C")
	return cmd
}

func validAPTInventoryStderr(output []byte) bool {
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && line != "WARNING: apt does not have a stable CLI interface. Use with caution in scripts." {
			return false
		}
	}
	return true
}

func runAPTInventoryList(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, aptInventoryTimeout)
	defer cancel()

	cmd := newAPTInventoryCommand(ctx)
	stdout := &aptInventoryBoundedWriter{limit: aptInventoryLimit}
	stderr := &aptInventoryBoundedWriter{limit: 64 << 10}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("lecture APT annulee ou expiree")
		}
		return nil, errors.New("lecture APT echouee")
	}
	if !validAPTInventoryStderr(stderr.buffer.Bytes()) {
		return nil, errors.New("diagnostic APT inattendu")
	}
	return stdout.buffer.Bytes(), nil
}

// collectDebianAPTInventory reads Debian's existing APT lists and provenance.
// It does not update repositories or install packages.
func collectDebianAPTInventory(ctx context.Context) (*aptInventorySnapshot, error) {
	return collectDebianAPTInventoryWithPolicySources(ctx, os.ReadFile, os.ReadDir, runAPTInventoryList, time.Now, runAPTCachePolicy)
}

// Passing nil keeps existing APT inventory fixtures independent of the host cache.
func collectDebianAPTInventoryWithPolicySources(
	ctx context.Context,
	readFile func(string) ([]byte, error),
	readDir func(string) ([]os.DirEntry, error),
	run func(context.Context) ([]byte, error),
	now func() time.Time,
	runPolicy aptPolicyRunner,
) (*aptInventorySnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	osRelease, err := readAPTOSRelease(readFile)
	if err != nil || !isDebianAPTOS(osRelease) {
		return nil, errAPTUnsupportedOS
	}
	entries, err := readDir("/var/lib/apt/lists")
	if err != nil || !hasAPTInventoryIndexes(entries) {
		return nil, errAPTNoIndexes
	}
	output, err := run(ctx)
	if err != nil {
		return nil, err
	}
	snapshot, err := buildAPTInventorySnapshot(output, now())
	if err != nil {
		return nil, err
	}
	if codename := debianAPTSecurityCodename(osRelease); runPolicy != nil && codename != "" {
		readDebianAPTSecurity(ctx, snapshot, codename, runPolicy)
	}
	return snapshot, nil
}
