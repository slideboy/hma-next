//go:build linux

package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

// The release build sets this with -ldflags "-X hma-next-agent/internal/agent.agentVersion=0.30-D".
// The fallback clearly identifies an unstamped development binary.
var agentVersion = "dev"

// Version returns the version of the running Agent binary.
func Version() string {
	return agentVersion
}

// The Manager assigns reported_at on authenticated receipt. Missing Linux
// information remains omitted; the Agent must not fabricate measurements.
type systemReport struct {
	OS              string `json:"os,omitempty"`
	Kernel          string `json:"kernel,omitempty"`
	InstalledKernel string `json:"installed_kernel,omitempty"`
	Arch            string `json:"arch,omitempty"`
	CPUModel        string `json:"cpu_model,omitempty"`
	UptimeSeconds   *int64 `json:"uptime_seconds,omitempty"`
	AgentVersion    string `json:"agent_version"`
	BootFingerprint string `json:"boot_fingerprint,omitempty"`
	RebootRequired  *bool  `json:"reboot_required,omitempty"`
}

const bootIDPath = "/proc/sys/kernel/random/boot_id"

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

func boundedSystemText(value string, maxBytes int) string {
	value = strings.TrimSpace(value)
	if len(value) > maxBytes || !utf8.ValidString(value) {
		return ""
	}
	for _, char := range value {
		if unicode.IsControl(char) {
			return ""
		}
	}
	return value
}

func parsePrettyName(content []byte) string {
	scanner := bufio.NewScanner(bytes.NewReader(content))
	for scanner.Scan() {
		key, raw, ok := strings.Cut(strings.TrimSpace(scanner.Text()), "=")
		if !ok || key != "PRETTY_NAME" {
			continue
		}
		raw = strings.TrimSpace(raw)
		if strings.HasPrefix(raw, `"`) {
			value, err := strconv.Unquote(raw)
			if err != nil {
				return ""
			}
			raw = value
		}
		return boundedSystemText(raw, 160)
	}
	return ""
}

func parseCPUModel(content []byte) string {
	scanner := bufio.NewScanner(bytes.NewReader(content))
	for scanner.Scan() {
		key, value, ok := strings.Cut(scanner.Text(), ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "model name", "Hardware", "Model":
			return boundedSystemText(value, 160)
		}
	}
	return ""
}

func parseUptimeSeconds(content []byte) *int64 {
	fields := bytes.Fields(content)
	if len(fields) == 0 {
		return nil
	}
	whole, _, _ := strings.Cut(string(fields[0]), ".")
	seconds, err := strconv.ParseUint(whole, 10, 64)
	if err != nil || seconds > 3155760000 {
		return nil
	}
	result := int64(seconds)
	return &result
}

func unameText[T ~byte | ~int8](field []T) string {
	result := make([]byte, 0, len(field))
	for _, value := range field {
		if value == 0 {
			break
		}
		result = append(result, byte(value))
	}
	return string(result)
}

// Read only a bounded prefix. A large /proc/cpuinfo on a multi-core host
// must not cause unbounded allocation every 20 seconds.
func readSystemFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 64*1024))
}

func collectLinuxSystem() systemReport {
	report := collectLinuxSystemWithSources(readSystemFile, syscall.Uname)

	if release, err := readAPTOSRelease(readSystemFile); err == nil && isDebianAPTOS(release) {
		report.InstalledKernel = boundedSystemText(
			collectLatestInstalledDebianKernel(
				context.Background(), report.Kernel,
			), 120,
		)
	}

	return report
}

func collectLinuxSystemWithSources(read func(string) ([]byte, error), uname func(*syscall.Utsname) error) systemReport {
	report := systemReport{AgentVersion: agentVersion}

	if content, err := read(bootIDPath); err == nil {
		report.BootFingerprint = fingerprintBootID(content)
	}

	// Debian packages may set this runtime marker. Its absence means "not
	// signalled", never proof that no restart will be useful.
	if _, err := read("/run/reboot-required"); err == nil {
		yes := true
		report.RebootRequired = &yes
	} else if errors.Is(err, os.ErrNotExist) {
		no := false
		report.RebootRequired = &no
	}
	if content, err := read("/etc/os-release"); err == nil {
		report.OS = parsePrettyName(content)
	}
	if report.OS == "" {
		if content, err := read("/usr/lib/os-release"); err == nil {
			report.OS = parsePrettyName(content)
		}
	}
	var uts syscall.Utsname
	if uname(&uts) == nil {
		report.Kernel = boundedSystemText(unameText(uts.Release[:]), 120)
		report.Arch = boundedSystemText(unameText(uts.Machine[:]), 32)
	}
	if content, err := read("/proc/cpuinfo"); err == nil {
		report.CPUModel = parseCPUModel(content)
	}
	if content, err := read("/proc/uptime"); err == nil {
		report.UptimeSeconds = parseUptimeSeconds(content)
	}
	return report
}
