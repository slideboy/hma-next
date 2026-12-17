//go:build linux

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"regexp"
	"syscall"
	"time"
)

const aptInstallSocketPath = "/run/hma-next-apt-install.sock"

// A root-owned, group-restricted systemd socket is the only APT write path.
func readyAPTInstallSocket(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm()&0007 != 0 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == 0
}

func callAPTInstallHelper(ctx context.Context, path, digest string) (string, error) {
	if !aptAutoremoveDigestPattern.MatchString(digest) {
		return "failed", errors.New("invalid installation plan digest")
	}
	return callAPTHelper(ctx, path, []byte("J"+digest+"\n"))
}

var errRebootBusy = errors.New("maintenance already running")
var errRebootRejected = errors.New("root reboot request rejected")

func callAPTRebootHelper(ctx context.Context, path string) error {
	status, err := callAPTFixedHelper(ctx, path, 'R')
	if err != nil {
		return err
	}
	switch status {
	case "success":
		return nil
	case "busy":
		return errRebootBusy
	case "failed":
		return errRebootRejected
	default:
		return errors.New("unexpected reboot result")
	}
}

// A temporary socket failure must not permanently hide a capability.
// Only the non-mutating readiness probes may be retried.
func probeAPTCapability(ctx context.Context, path string, opcode byte) (ready, retry bool) {
	for attempt := 0; attempt < 3; attempt++ {
		if ctx.Err() != nil {
			return false, false
		}

		probeCtx, cancel := context.WithTimeout(ctx, time.Second)
		status, err := callAPTFixedHelper(probeCtx, path, opcode)
		cancel()

		if err == nil {
			return status == "ready", false
		}

		if attempt < 2 {
			select {
			case <-ctx.Done():
				return false, false
			case <-time.After(100 * time.Millisecond):
			}
		}
	}

	return false, ctx.Err() == nil
}

func readyAPTRebootHelper(ctx context.Context, path string) (bool, bool) {
	return probeAPTCapability(ctx, path, 'P')
}

func callAPTFixedHelper(ctx context.Context, path string, opcode byte) (string, error) {
	return callAPTHelper(ctx, path, []byte{opcode})
}

func callAPTHelper(ctx context.Context, path string, request []byte) (string, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return "failed", err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if _, err := conn.Write(request); err != nil {
		return "unknown", err
	}
	var result struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(conn, 1024)).Decode(&result); err != nil {
		return "unknown", err
	}
	// An older helper explicitly rejects an unsupported probe.
	// Keep the existing result handling for all mutating commands.
	if result.Status == "invalid_request" &&
		(request[0] == 'P' || request[0] == 'Q' || request[0] == 'N' || request[0] == 'V') {
		return result.Status, nil
	}
	if result.Status == "busy" && request[0] == 'R' {
		return result.Status, nil
	}
	if result.Status != "success" && result.Status != "failed" && result.Status != "ready" {
		return "unknown", errors.New("invalid APT install result")
	}
	return result.Status, nil
}

var aptAutoremoveDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func callAPTAutoremoveHelper(ctx context.Context, path, digest string) (string, error) {
	if !aptAutoremoveDigestPattern.MatchString(digest) {
		return "failed", errors.New("invalid cleanup digest")
	}
	return callAPTHelper(ctx, path, []byte("C"+digest+"\n"))
}

var agentUpgradeVersionPattern = regexp.MustCompile(
	`^(v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)|dev\.[1-9][0-9]*)$`,
)

var errUpgradeRejected = errors.New("root upgrade request rejected")

func validUpgradeVersion(version string) bool {
	return len(version) <= 40 && agentUpgradeVersionPattern.MatchString(version)
}

func readyUpgradeHelper(ctx context.Context, path string) (bool, bool) {
	return probeAPTCapability(ctx, path, 'Q')
}

func callUpgradeHelper(ctx context.Context, path, version string) error {
	if !validUpgradeVersion(version) {
		return errors.New("invalid Agent upgrade version")
	}

	status, err := callAPTHelper(ctx, path, []byte("U"+version+"\n"))
	if err != nil {
		return err
	}
	if status != "success" {
		return errUpgradeRejected
	}
	return nil
}
