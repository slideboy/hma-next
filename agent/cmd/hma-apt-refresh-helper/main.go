// hma-apt-refresh-helper exposes only a fixed Debian APT index refresh.
// The unprivileged Agent connects to a root-owned systemd socket.
package main

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"time"

	"hma-next-agent/internal/hostpolicy"
)

type response struct {
	Status     string `json:"status"`
	StartedAt  string `json:"startedAt,omitempty"`
	FinishedAt string `json:"finishedAt,omitempty"`
}

// The socket protocol has two single-byte requests:
// P: check that the helper is ready; U: run apt-get update.
func serve(input io.Reader, output io.Writer, refresh func() error, now func() time.Time) error {
	var request [1]byte
	if _, err := io.ReadFull(input, request[:]); err != nil {
		return err
	}

	result := response{}
	switch request[0] {
	case 'P':
		result.Status = "ready"
	case 'U':
		result.StartedAt = now().UTC().Format(time.RFC3339)
		if err := refresh(); err != nil {
			result.Status = "failed"
		} else {
			result.Status = "success"
		}
		result.FinishedAt = now().UTC().Format(time.RFC3339)
	default:
		result.Status = "invalid_request"
	}
	return json.NewEncoder(output).Encode(result)
}

// Require a usable native Debian release identity for privileged refresh.
// Inventory remains a separate read path.
func serveForHost(release []byte, input io.Reader, output io.Writer, refresh func() error, now func() time.Time) error {
	if hostpolicy.IsDebianMaintenanceOS(release) {
		return serve(input, output, refresh, now)
	}
	var opcode [1]byte
	if _, err := io.ReadFull(input, opcode[:]); err != nil {
		return err
	}
	result := response{Status: "invalid_request"}
	if opcode[0] == 'U' {
		result.Status = "failed"
		result.StartedAt = now().UTC().Format(time.RFC3339)
		result.FinishedAt = now().UTC().Format(time.RFC3339)
	}
	return json.NewEncoder(output).Encode(result)
}

func refreshAPT() error {
	cmd := exec.Command("/usr/bin/apt-get", "-o", "APT::Update::Error-Mode=any", "update")
	// Repository URLs and credentials must not leak into the Agent response.
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Run()
}

func main() {
	release, err := hostpolicy.ReadAPTOSRelease(os.ReadFile)
	if err != nil {
		release = nil
	}
	if err := serveForHost(release, os.Stdin, os.Stdout, refreshAPT, time.Now); err != nil {
		os.Exit(1)
	}
}
