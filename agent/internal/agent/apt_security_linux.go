//go:build linux

package agent

// Read APT's existing provenance metadata for each exact upgrade candidate.
// No repository refresh, installation, or Debian security advisory lookup.
import (
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

var (
	aptDebianCodename    = regexp.MustCompile(`^[a-z][a-z0-9]*$`)
	aptPolicyRepoLine    = regexp.MustCompile(`^\s*-?[0-9]+\s+(.+\s+Packages)$`)
	aptPolicyVersionLine = regexp.MustCompile(`^\s*(?:\*\*\*\s+)?(\S+)\s+-?[0-9]+\s*$`)
	aptPolicyPackageLine = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9+.:_-]*):$`)
)

type aptCandidatePolicy struct {
	installed string
	candidate string
	sources   []string
}

func aptPolicyRelease(line string) map[string]string {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "release ") {
		return nil
	}
	fields := make(map[string]string)
	for _, part := range strings.Split(strings.TrimPrefix(line, "release "), ",") {
		key, value, ok := strings.Cut(part, "=")
		if ok {
			fields[key] = value
		}
	}
	return fields
}

// Map the identical repository lines used by both forms of apt-cache policy.
func parseAPTSecuritySources(output string) map[string]map[string]string {
	sources := make(map[string]map[string]string)
	ambiguous := make(map[string]bool)
	previous := ""
	for _, line := range strings.Split(output, "\n") {
		if m := aptPolicyRepoLine.FindStringSubmatch(line); m != nil {
			previous = m[1]
			continue
		}
		if previous != "" && strings.HasPrefix(strings.TrimSpace(line), "release ") {
			fields := aptPolicyRelease(line)
			if len(fields) != 0 {
				if old, exists := sources[previous]; exists {
					for _, key := range []string{"o", "l", "n"} {
						if old[key] != fields[key] {
							ambiguous[previous] = true
						}
					}
				}
				if ambiguous[previous] {
					sources[previous] = nil
				} else {
					sources[previous] = fields
				}
			}
			previous = ""
			continue
		}
		if line != "" && !strings.HasPrefix(line, " ") {
			previous = ""
		}
	}
	return sources
}

func parseAPTCandidatePolicies(output string) map[string]aptCandidatePolicy {
	policies := make(map[string]aptCandidatePolicy)
	var name, installed, candidate, version string
	var sources []string
	finish := func() {
		if name != "" {
			policies[name] = aptCandidatePolicy{installed, candidate, append([]string(nil), sources...)}
		}
	}
	for _, line := range strings.Split(output, "\n") {
		if m := aptPolicyPackageLine.FindStringSubmatch(line); m != nil {
			finish()
			name, installed, candidate, version, sources = m[1], "", "", "", nil
			continue
		}
		if name == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "  Installed:"):
			installed = strings.TrimSpace(strings.TrimPrefix(line, "  Installed:"))
		case strings.HasPrefix(line, "  Candidate:"):
			candidate = strings.TrimSpace(strings.TrimPrefix(line, "  Candidate:"))
		case aptPolicyVersionLine.MatchString(line):
			version = aptPolicyVersionLine.FindStringSubmatch(line)[1]
		default:
			if m := aptPolicyRepoLine.FindStringSubmatch(line); m != nil && version == candidate {
				sources = append(sources, m[1])
			}
		}
	}
	finish()
	return policies
}

// A known result must use Debian's own Origin, Label and Codename.
// Only a simple Debian release codename is meaningful here. No VERSION_ID table.
func debianAPTSecurityCodename(release []byte) string {
	if !isDebianAPTOS(release) {
		return ""
	}
	codename := aptOSField(release, "VERSION_CODENAME")
	if !aptDebianCodename.MatchString(codename) {
		return ""
	}
	return codename
}

func aptDebianSecuritySource(fields map[string]string, codename string) *bool {
	if fields["o"] != "Debian" {
		return nil
	}
	if fields["l"] == "Debian-Security" && fields["n"] == codename+"-security" {
		result := true
		return &result
	}
	if fields["l"] == "Debian" {
		switch fields["n"] {
		case codename, codename + "-updates", codename + "-backports":
			result := false
			return &result
		}
	}
	return nil
}

// nil count means that at least one candidate or the security repository
// could not be classified. Individual package classifications may still exist.
func classifyDebianAPTSecurity(packages []aptInventoryPackage, codename, globalPolicy, packagePolicies string) *int {
	if !aptDebianCodename.MatchString(codename) {
		for i := range packages {
			packages[i].Security = nil
		}
		return nil
	}
	sources := parseAPTSecuritySources(globalPolicy)
	hasSecurity := false
	for _, fields := range sources {
		if result := aptDebianSecuritySource(fields, codename); result != nil && *result {
			hasSecurity = true
		}
	}
	known := hasSecurity
	policies := parseAPTCandidatePolicies(packagePolicies)
	count := 0
	for i := range packages {
		pkg := &packages[i]
		pkg.Security = nil
		policy, exists := policies[pkg.Name]
		if !exists || policy.installed != pkg.InstalledVersion || policy.candidate != pkg.AvailableVersion || len(policy.sources) == 0 {
			known = false
			continue
		}
		allOfficial := true
		security := false
		for _, source := range policy.sources {
			result := aptDebianSecuritySource(sources[source], codename)
			if result == nil {
				allOfficial = false
			} else if *result {
				security = true
			}
		}
		if security {
			value := true
			pkg.Security = &value
			count++
		} else if allOfficial {
			value := false
			pkg.Security = &value
		} else {
			known = false
		}
	}
	if !known {
		return nil
	}
	return &count
}

type aptPolicyRunner func(context.Context, []string) ([]byte, error)

func readDebianAPTSecurity(ctx context.Context, snapshot *aptInventorySnapshot, codename string, run aptPolicyRunner) {
	global, err := run(ctx, nil)
	if err != nil {
		return // A provenance error must not invalidate the APT inventory.
	}
	var policies []byte
	if len(snapshot.Packages) != 0 {
		names := make([]string, len(snapshot.Packages))
		for i, pkg := range snapshot.Packages {
			names[i] = pkg.Name
		}
		policies, err = run(ctx, names)
		if err != nil {
			return
		}
	}
	snapshot.SecurityUpdates = classifyDebianAPTSecurity(snapshot.Packages, codename, string(global), string(policies))
}

// apt-cache only reads local APT metadata. Disable its binary cache writes.
func runAPTCachePolicy(ctx context.Context, names []string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, aptInventoryTimeout)
	defer cancel()
	args := append([]string{"-o", "Dir::Cache::pkgcache=", "-o", "Dir::Cache::srcpkgcache=", "policy"}, names...)
	cmd := exec.CommandContext(ctx, "/usr/bin/apt-cache", args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANG=C")
	stdout := &aptInventoryBoundedWriter{limit: 16 << 20}
	cmd.Stdout = stdout
	stderr := &aptInventoryBoundedWriter{limit: 64 << 10}
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	if stderr.buffer.Len() != 0 {
		return nil, errors.New("diagnostic APT policy inattendu")
	}
	return stdout.buffer.Bytes(), nil
}
