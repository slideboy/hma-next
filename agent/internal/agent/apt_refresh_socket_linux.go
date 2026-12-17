//go:build linux

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
)

const aptRefreshSocketPath = "/run/hma-next-apt-refresh.sock"

// The root-owned systemd helper accepts only a fixed one-byte APT update
// instruction; it never accepts an executable name or arbitrary arguments.
func callAPTRefreshHelper(ctx context.Context, socketPath string) (string, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socketPath)
	if err != nil {
		return "failed", err // No helper was reached; no command was launched.
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if _, err := conn.Write([]byte{'U'}); err != nil {
		return "unknown", err
	}
	var response struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(conn, 1024)).Decode(&response); err != nil {
		return "unknown", err
	}
	if response.Status != "success" && response.Status != "failed" {
		return "unknown", errors.New("invalid APT helper response")
	}
	return response.Status, nil
}
