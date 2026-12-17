//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"hma-next-agent/internal/hostpolicy"
)

var errInstallPolicy = errors.New("APT installation provenance not confirmed")
var installCodenamePattern = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

// Read the actual host, never infer a codename from a display name or stable.
func installHostCodename() (string, error) {
	release, err := hostpolicy.ReadAPTOSRelease(os.ReadFile)
	if err != nil || !hostpolicy.IsDebianMaintenanceOS(release) {
		return "", errInstallPolicy
	}
	codename := hostpolicy.APTOSField(release, "VERSION_CODENAME")
	if !installCodenamePattern.MatchString(codename) {
		return "", errInstallPolicy
	}
	return codename, nil
}

// Match native Release metadata, not the changing suite alias or the URL.
func compatibleInstallRelease(line, codename string) bool {
	fields := map[string]string{}
	for _, field := range strings.Split(line, ",") {
		key, value, ok := strings.Cut(field, "=")
		if !ok || key == "" || value == "" || fields[key] != "" {
			return false
		}
		fields[key] = value
	}
	switch fields["n"] {
	case codename, codename + "-updates":
		return fields["o"] == "Debian" && fields["l"] == "Debian"
	case codename + "-security":
		return fields["o"] == "Debian" && fields["l"] == "Debian-Security"
	case codename + "-backports":
		return (fields["o"] == "Debian Backports" && fields["l"] == "Debian Backports") ||
			(fields["o"] == "Debian" && fields["l"] == "Debian")
	default:
		return false
	}
}

func prioritySource(line string) (string, bool) {
	f := strings.Fields(line)
	if len(f) < 2 {
		return "", false
	}
	if _, err := strconv.Atoi(f[0]); err != nil {
		return "", false
	}
	return strings.Join(f[1:], " "), true
}

// The exact source descriptions in package policy must match global policy.
// A duplicate description is never allowed to hide an incompatible origin.
func installSources(raw, codename, statusPath string) (map[string]bool, error) {
	if !installCodenamePattern.MatchString(codename) {
		return nil, errInstallPolicy
	}
	lines := strings.Split(raw, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "Package files:" {
		return nil, errInstallPolicy
	}
	sources := map[string]bool{}
	key := ""
	seenRelease := false
	flush := func() {
		if key != "" && !seenRelease {
			sources[key] = false
		}
	}
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		if line == "Pinned packages:" {
			flush()
			return sources, nil
		}
		if line == "" {
			continue
		}
		if source, ok := prioritySource(line); ok {
			flush()
			key, seenRelease = source, false
			continue
		}
		if key == "" {
			return nil, errInstallPolicy
		}
		if release, ok := strings.CutPrefix(line, "release "); ok {
			if seenRelease {
				return nil, errInstallPolicy
			}
			allowed := key != statusPath && strings.HasSuffix(key, " Packages") && compatibleInstallRelease(release, codename)
			if previous, exists := sources[key]; exists {
				allowed = allowed && previous
			}
			sources[key], seenRelease = allowed, true
			continue
		}
		if strings.HasPrefix(line, "origin ") && seenRelease {
			continue
		}
		return nil, errInstallPolicy
	}
	return nil, errInstallPolicy
}

// All repositories advertising the exact selected version must be compatible.
// A foreign repository that does not supply that version is irrelevant.
func compatibleInstallVersion(raw, name, arch, version, statusPath string, sources map[string]bool) bool {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	if len(lines) < 4 || (lines[0] != name+":" && lines[0] != name+":"+arch+":") ||
		!strings.HasPrefix(strings.TrimSpace(lines[1]), "Installed: ") ||
		strings.TrimSpace(lines[2]) != "Candidate: "+version || strings.TrimSpace(lines[3]) != "Version table:" {
		return false
	}
	current := ""
	found := false
	for _, line := range lines[4:] {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if f[0] == "***" {
			f = f[1:]
		}
		if len(f) == 2 && autoremoveVersionPattern.MatchString(f[0]) {
			if _, err := strconv.Atoi(f[1]); err == nil {
				current = f[0]
				continue
			}
		}
		source, ok := prioritySource(line)
		if !ok || current == "" {
			return false
		}
		if current != version || source == statusPath {
			continue
		}
		if !sources[source] {
			return false
		}
		found = true
	}
	return found
}

// Verify the actual archive against exact-version native package metadata.
func installArchiveMatches(raw, name, arch, version, digest string) bool {
	if !autoremoveDigestPattern.MatchString(digest) {
		return false
	}
	for _, stanza := range strings.Split(strings.TrimSpace(raw), "\n\n") {
		fields := map[string]string{}
		for _, line := range strings.Split(stanza, "\n") {
			if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
				continue
			}
			key, value, ok := strings.Cut(line, ": ")
			if !ok {
				continue
			}
			switch key {
			case "Package", "Architecture", "Version", "SHA256":
				if _, exists := fields[key]; exists {
					return false
				}
				fields[key] = value
			}
		}
		if fields["Package"] == name && fields["Architecture"] == arch && fields["Version"] == version && fields["SHA256"] == digest {
			return true
		}
	}
	return false
}

type installArchive struct{ name, arch, version, path, current string }

// Native protocol 3 reports all unpack/configure operations, including new
// dependencies. A removal, downgrade, unknown action or malformed plan fails.
func installArchives(input io.Reader) ([]installArchive, error) {
	raw, err := io.ReadAll(io.LimitReader(input, (4<<20)+1))
	if err != nil || len(raw) > 4<<20 {
		return nil, errInstallPolicy
	}
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 4096), 1<<20)
	if !scanner.Scan() || scanner.Text() != "VERSION 3" {
		return nil, errInstallPolicy
	}
	separator := false
	for scanner.Scan() {
		if scanner.Text() == "" {
			separator = true
			break
		}
	}
	if !separator {
		return nil, errInstallPolicy
	}
	var result []installArchive
	unpacked, configured, packages := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for scanner.Scan() {
		f := strings.Fields(scanner.Text())
		if len(f) != 9 || !autoremoveNamePattern.MatchString(f[0]) ||
			!autoremoveArchPattern.MatchString(f[6]) || !autoremoveVersionPattern.MatchString(f[5]) ||
			(f[4] != "<" && f[4] != "=") {
			return nil, errInstallPolicy
		}
		key := f[0] + ":" + f[6] + "=" + f[5]
		if f[8] == "**CONFIGURE**" {
			if configured[key] {
				return nil, errInstallPolicy
			}
			configured[key] = true
			continue
		}
		current := f[1]
		if f[4] != "<" {
			return nil, errInstallPolicy
		}
		if current == "-" {
			if f[2] != "-" {
				return nil, errInstallPolicy
			}
			current = ""
		} else if !autoremoveVersionPattern.MatchString(current) || current == f[5] || !autoremoveArchPattern.MatchString(f[2]) || (f[2] != f[6] && f[2] != "all" && f[6] != "all") {
			return nil, errInstallPolicy
		}
		if !filepath.IsAbs(f[8]) || !strings.HasSuffix(f[8], ".deb") || packages[f[0]] || len(result) >= 5000 {
			return nil, errInstallPolicy
		}
		// Multiple architectures of the same name are deliberately refused,
		// as in the read-only simulation parser: ambiguous policy headings.
		packages[f[0]] = true
		unpacked[key] = true
		result = append(result, installArchive{f[0], f[6], f[5], f[8], current})
	}
	if scanner.Err() != nil || len(result) == 0 {
		return nil, errInstallPolicy
	}
	for key := range configured {
		if !unpacked[key] {
			return nil, errInstallPolicy
		}
	}
	return result, nil
}

type installCacheQuery func(...string) (string, error)

func checkInstallPlan(input io.Reader, codename, statusPath string, query installCacheQuery, digest func(string) (string, error)) error {
	archives, err := installArchives(input)
	if err != nil {
		return err
	}
	global, err := query("policy")
	if err != nil {
		return errInstallPolicy
	}
	sources, err := installSources(global, codename, statusPath)
	if err != nil {
		return err
	}
	policyArgs, showArgs := []string{"policy"}, []string{"show"}
	for _, a := range archives {
		pkg := a.name
		if a.arch != "all" {
			pkg += ":" + a.arch
		}
		policyArgs = append(policyArgs, pkg)
		showArgs = append(showArgs, pkg+"="+a.version)
	}
	policy, err := query(policyArgs...)
	if err != nil {
		return errInstallPolicy
	}
	policies, err := splitInstallPolicies(policy)
	if err != nil {
		return err
	}
	metadata, err := query(showArgs...)
	if err != nil {
		return errInstallPolicy
	}
	for _, a := range archives {
		p := policies[a.name]
		if specific := policies[a.name+":"+a.arch]; specific != "" {
			if p != "" {
				return errInstallPolicy
			}
			p = specific
		}
		if !compatibleInstallVersion(p, a.name, a.arch, a.version, statusPath, sources) {
			return errInstallPolicy
		}
		hash, err := digest(a.path)
		if err != nil || !installArchiveMatches(metadata, a.name, a.arch, a.version, hash) {
			return errInstallPolicy
		}
	}
	return nil
}

// APT returns one unindented heading per queried package. No duplicate
// heading can hide another result. Architecture-qualified names are kept.
func splitInstallPolicies(raw string) (map[string]string, error) {
	out := map[string]string{}
	name := ""
	for _, line := range strings.Split(raw, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			if !strings.HasSuffix(line, ":") {
				return nil, errInstallPolicy
			}
			name = strings.TrimSuffix(line, ":")
			if name == "" || out[name] != "" {
				return nil, errInstallPolicy
			}
		}
		if name == "" {
			return nil, errInstallPolicy
		}
		out[name] += line + "\n"
	}
	return out, nil
}

// Bound native command output and reject diagnostics, without leaking data.
type installOutput struct {
	buf   bytes.Buffer
	limit int
}

func (b *installOutput) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buf.Len() {
		return 0, errInstallPolicy
	}
	return b.buf.Write(p)
}
func installPolicyQuery(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/apt-cache", append([]string{"-o", "Dir::Cache::pkgcache=", "-o", "Dir::Cache::srcpkgcache="}, args...)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "LC_ALL=C"}
	cmd.Dir = "/"
	stdout, stderr := &installOutput{limit: 8 << 20}, &installOutput{limit: 64 << 10}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil || stderr.buf.Len() != 0 {
		return "", errInstallPolicy
	}
	return stdout.buf.String(), nil
}
func installArchiveDigest(path string) (string, error) {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return "", errInstallPolicy
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

func checkInstallLive(input io.Reader, expected, marker string) error {
	if os.Geteuid() != 0 || !autoremoveDigestPattern.MatchString(expected) || !validInstallMarker(marker) {
		return errInstallPolicy
	}
	codename, err := installHostCodename()
	if err != nil {
		return err
	}
	if err := cleanDPKG(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	// Use the ordinary APT lists lock while reading policy and archive
	// metadata. Do not wait, alter the configuration, or create a new lock.
	config := exec.CommandContext(ctx, "/usr/bin/apt-config", "shell", "LISTS", "Dir::State::lists/d", "STATUS", "Dir::State::status/f")
	config.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "LC_ALL=C"}
	raw, err := config.CombinedOutput()
	if err != nil || string(raw) != "LISTS='/var/lib/apt/lists/'\nSTATUS='/var/lib/dpkg/status'\n" {
		return errInstallPolicy
	}
	lock, err := os.OpenFile("/var/lib/apt/lists/lock", os.O_RDWR|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return errInstallPolicy
	}
	defer lock.Close()
	st, err := lock.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return errInstallPolicy
	}
	if err := syscall.FcntlFlock(lock.Fd(), syscall.F_SETLK, &syscall.Flock_t{Type: syscall.F_WRLCK, Whence: io.SeekStart}); err != nil {
		return errInstallPolicy
	}
	rawPlan, err := io.ReadAll(io.LimitReader(input, (4<<20)+1))
	if err != nil || len(rawPlan) > 4<<20 {
		return errInstallPolicy
	}
	archives, err := installArchives(bytes.NewReader(rawPlan))
	if err != nil || installTransactionDigest(archives) != expected {
		return errInstallPolicy
	}
	if err := checkInstallPlan(bytes.NewReader(rawPlan), codename, "/var/lib/dpkg/status", func(args ...string) (string, error) { return installPolicyQuery(ctx, args...) }, installArchiveDigest); err != nil {
		return err
	}
	return os.WriteFile(marker, []byte(expected), 0600)
}
