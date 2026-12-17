//go:build linux

package agent

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// aptRefreshState belongs to the Agent's private state directory. Keeping the
// operation ID after acknowledgement prevents re-execution on duplicate orders.
type aptRefreshState struct {
	OperationID      string `json:"operation_id"`
	Status           string `json:"status"` // running, success, failed, unknown
	Acknowledged     bool   `json:"acknowledged"`
	InventoryPending bool   `json:"inventory_pending"`
	CleanupResolved  bool   `json:"cleanup_resolved,omitempty"`
}

func (s aptRefreshState) valid() bool {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(s.OperationID)
	if err != nil || len(raw) != 16 || len(s.OperationID) != 22 {
		return false
	}
	if s.CleanupResolved && s.Status != "unknown" {
		return false
	}
	switch s.Status {
	case "running":
		return !s.Acknowledged && !s.InventoryPending
	case "success":
		return true
	case "failed", "unknown":
		return !s.InventoryPending
	default:
		return false
	}
}

func loadAPTRefreshState(path string) (aptRefreshState, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return aptRefreshState{}, nil
	}
	if err != nil {
		return aptRefreshState{}, err
	}
	if len(raw) > 1024 {
		return aptRefreshState{}, errors.New("APT refresh state is too large")
	}
	var state aptRefreshState
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&state); err != nil {
		return aptRefreshState{}, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF || !state.valid() {
		return aptRefreshState{}, errors.New("invalid APT refresh state")
	}
	return state, nil
}

// A rename plus sync makes the operation record durable before requesting APT.
func saveAPTRefreshState(path string, state aptRefreshState) error {
	if !state.valid() {
		return errors.New("invalid APT refresh state")
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".apt-refresh-*")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer os.Remove(temp)
	if err := file.Chmod(0600); err != nil {
		file.Close()
		return err
	}
	if _, err = file.Write(raw); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(temp, path); err != nil {
		return err
	}
	dirFile, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("sync APT refresh state directory: %w", err)
	}
	defer dirFile.Close()
	return dirFile.Sync()
}

// A restarted Agent never reruns an operation whose outcome is uncertain.
func recoverAPTRefreshState(path string) (aptRefreshState, error) {
	state, err := loadAPTRefreshState(path)
	if err != nil || state.OperationID == "" || state.Status != "running" {
		return state, err
	}
	state.Status = "unknown"
	if err := saveAPTRefreshState(path, state); err != nil {
		return aptRefreshState{}, err
	}
	return state, nil
}
