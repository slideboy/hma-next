//go:build linux

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"syscall"
	"time"

	"hma-next-agent/internal/hostpolicy"
)

type response struct {
	Status     string `json:"status"`
	StartedAt  string `json:"startedAt,omitempty"`
	FinishedAt string `json:"finishedAt,omitempty"`
}

// P is a non-mutating readiness probe. R is a fixed root reboot action;
// neither accepts a command line or arguments from the Agent.
func serveWithUpgrade(input io.Reader, output io.Writer, execute, reboot func() error, upgrade func(string) error, now func() time.Time,
	cleanup ...func(string) error) error {
	var opcode [1]byte
	if _, err := io.ReadFull(input, opcode[:]); err != nil {
		return err
	}

	var cleanupAction func() error

	if len(cleanup) == 1 && cleanup[0] != nil {
		if opcode[0] == 'N' {
			return json.NewEncoder(output).Encode(response{Status: "ready"})
		}
		if opcode[0] == 'C' {
			var request [65]byte
			_, err := io.ReadFull(input, request[:])
			digest := string(request[:64])
			if err != nil || request[64] != '\n' ||
				!autoremoveDigestPattern.MatchString(digest) {
				return json.NewEncoder(output).Encode(response{Status: "invalid_request"})
			}
			cleanupAction = func() error { return cleanup[0](digest) }
		}
	}

	if opcode[0] == 'Q' && upgrade != nil {
		return json.NewEncoder(output).Encode(response{Status: "ready"})
	}

	if opcode[0] == 'U' && upgrade != nil {
		line, err := bufio.NewReaderSize(input, 64).ReadSlice('\n')
		if err != nil {
			return json.NewEncoder(output).Encode(response{Status: "invalid_request"})
		}

		version := string(line[:len(line)-1])
		if !validUpgradeVersion(version) {
			return json.NewEncoder(output).Encode(response{Status: "invalid_request"})
		}

		status := "success"
		if err := upgrade(version); err != nil {
			status = "failed"
		}

		return json.NewEncoder(output).Encode(response{Status: status})
	}

	if opcode[0] == 'P' && reboot != nil {
		return json.NewEncoder(output).Encode(response{Status: "ready"})
	}
	if opcode[0] != 'I' && (opcode[0] != 'R' || reboot == nil) &&
		cleanupAction == nil {
		return json.NewEncoder(output).Encode(response{Status: "invalid_request"})
	}
	result := response{StartedAt: now().UTC().Format(time.RFC3339)}
	action := execute
	if cleanupAction != nil {
		action = cleanupAction
	}
	if opcode[0] == 'R' {
		action = reboot
	}
	if err := action(); err != nil {
		result.Status = "failed"
		if opcode[0] == 'R' && errors.Is(err, errMaintenanceBusy) {
			result.Status = "busy"
		}
	} else {
		result.Status = "success"
	}
	result.FinishedAt = now().UTC().Format(time.RFC3339)
	return json.NewEncoder(output).Encode(result)
}

// Only Agent upgrade (Q/U) is permitted on Debian without a usable release identity.
// Re-evaluate the host on every connection; the transaction guards remain mandatory.
func serveForHost(release []byte, input io.Reader, output io.Writer,
	execute, reboot func() error, upgrade func(string) error, now func() time.Time,
	cleanup func(string) error) error {
	var opcode [1]byte
	if _, err := io.ReadFull(input, opcode[:]); err != nil {
		return err
	}
	allowed := hostpolicy.IsDebianMaintenanceOS(release) ||
		(hostpolicy.IsDebianAPTOS(release) && (opcode[0] == 'Q' || opcode[0] == 'U'))
	if !allowed {
		result := response{Status: "invalid_request"}
		switch opcode[0] {
		case 'I', 'R', 'C':
			result.Status = "failed"
			result.StartedAt = now().UTC().Format(time.RFC3339)
			result.FinishedAt = now().UTC().Format(time.RFC3339)
		case 'U':
			result.Status = "failed"
		}
		return json.NewEncoder(output).Encode(result)
	}
	return serveWithUpgrade(io.MultiReader(bytes.NewReader(opcode[:]), input),
		output, execute, reboot, upgrade, now, cleanup)
}

func installAPTCommand(expected, marker string) *exec.Cmd {
	// Fixed root-owned helper, existing native APT protocol. No user arguments.
	hook := autoremoveHelperPath + " --check-install-live " + expected + " " + marker
	cmd := exec.Command("/usr/bin/apt-get", "-y", "--no-remove",
		"-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold",
		"-o", "DPkg::Pre-Install-Pkgs::="+hook,
		"-o", "DPkg::Tools::options::"+autoremoveHelperPath+"::Version=3",
		"-o", "DPkg::Tools::options::"+autoremoveHelperPath+"::InfoFD=0",
		"full-upgrade")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "LC_ALL=C", "DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_MODE=a"}
	cmd.Dir = "/"
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd
}

func installAPT(expected string) error {
	if !autoremoveDigestPattern.MatchString(expected) {
		return errInstallPolicy
	}
	if _, err := installHostCodename(); err != nil {
		return err
	}
	if err := cleanDPKG(); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("/run", "hma-next-install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	marker := dir + "/checked"
	if err := installAPTCommand(expected, marker).Run(); err != nil {
		fmt.Fprintln(os.Stderr, "HMA P7-G: APT installation refused or failed")
		return err
	}
	checked, err := os.ReadFile(marker)
	if err != nil || string(checked) != expected {
		return errInstallPolicy
	}
	return nil
}

var errMaintenanceBusy = errors.New("maintenance already running")

// Query native POSIX locks without acquiring or modifying them.
func checkAPTLock(path string) error {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()

	lock := syscall.Flock_t{
		Type:   syscall.F_WRLCK,
		Whence: io.SeekStart,
	}
	if err := syscall.FcntlFlock(file.Fd(), syscall.F_GETLK, &lock); err != nil {
		return err
	}
	if lock.Type != syscall.F_UNLCK {
		return errMaintenanceBusy
	}
	return nil
}

func rebootCommand(paths ...string) (*exec.Cmd, error) {
	for _, path := range paths {
		if err := checkAPTLock(path); err != nil {
			return nil, fmt.Errorf("reboot refused: %w", err)
		}
	}

	cmd := exec.Command("/usr/bin/systemctl",
		"--no-block", "reboot")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	return cmd, nil
}

func rebootHost() error {
	cmd, err := rebootCommand(
		"/var/lib/dpkg/lock-frontend",
		"/var/lib/dpkg/lock",
		"/var/lib/apt/lists/lock",
		"/var/cache/apt/archives/lock",
	)
	if err != nil {
		return err
	}
	return cmd.Run()
}

var upgradeVersionPattern = regexp.MustCompile(
	`^(v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)|dev\.[1-9][0-9]*)$`,
)

func validUpgradeVersion(version string) bool {
	return len(version) <= 40 && upgradeVersionPattern.MatchString(version)
}

func upgradeCommand(version string) (*exec.Cmd, error) {
	if !validUpgradeVersion(version) {
		return nil, errors.New("invalid Agent version")
	}

	cmd := exec.Command("/usr/bin/systemd-run",
		"--unit=hma-next-agent-upgrade",
		"--on-active=2s",
		"--timer-property=AccuracySec=1s",
		"--collect",
		"/bin/bash",
		"/usr/local/libexec/hma-next/upgrade-agent.sh",
		"--upgrade-from-manager", version)

	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
	cmd.Stderr = os.Stderr

	return cmd, nil
}

func launchUpgrade(version string) error {
	cmd, err := upgradeCommand(version)
	if err != nil {
		return err
	}
	return cmd.Run()
}

func main() {
	if len(os.Args) == 4 && os.Args[1] == "--check-install-live" {
		if os.Getenv(autoremoveGuardDirEnv) != "" || os.Getenv(autoremoveGuardDigestEnv) != "" || checkInstallLive(os.Stdin, os.Args[2], os.Args[3]) != nil {
			fmt.Fprintln(os.Stderr, "HMA P7-G: APT installation provenance refused")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 5 && os.Args[1] == "--check-autoremove-live" {
		if err := checkAutoremoveLive(os.Stdin, os.Args[2], os.Args[3], os.Args[4]); err != nil {
			// Fixed diagnostic, never forward APT configuration or protocol.
			fmt.Fprintln(os.Stderr, "HMA A04:", err)
			os.Exit(1)
		}
		return
	}
	// The root APT process alone supplies these private dispatch variables.
	// Handle the protocol-3 hook above first, as APT passes its environment.
	if os.Getenv(autoremoveGuardDirEnv) != "" || os.Getenv(autoremoveGuardDigestEnv) != "" {
		if err := runInstalledAutoremoveGuard(os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, "HMA A04: installed dpkg guard dispatch failed")
			os.Exit(100)
		}
		return
	}
	if len(os.Args) > 1 {
		if len(os.Args) != 5 || os.Args[1] != "--check-autoremove" ||
			checkAutoremovePlan(os.Stdin, os.Args[2], os.Args[3]) != nil ||
			os.WriteFile(os.Args[4], []byte(os.Args[2]), 0600) != nil {
			os.Exit(1)
		}
		return
	}

	release, err := hostpolicy.ReadAPTOSRelease(os.ReadFile)
	if err != nil {
		release = nil
	}
	if err := serveGuardedInstallForHost(release, os.Stdin, os.Stdout, installAPT,
		rebootHost, launchUpgrade, time.Now, autoremoveAPT); err != nil {
		os.Exit(1)
	}
}
