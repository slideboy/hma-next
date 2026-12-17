//go:build linux

package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

func validAPTOperationID(id string) bool {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(id)
	return err == nil && len(id) == 22 && len(raw) == 16
}

// A result is acknowledged only on a 204 response from the authenticated Manager.
// The same result can be resent after a lost HTTPS response without repeating APT.
func (c *Client) postAPTRefreshResult(ctx context.Context, state aptRefreshState) error {
	if !state.valid() || state.Status == "running" {
		return errors.New("invalid APT refresh result state")
	}
	payload, err := json.Marshal(struct {
		ID          string `json:"id"`
		OperationID string `json:"operation_id"`
		Status      string `json:"status"`
	}{ID: c.id, OperationID: state.OperationID, Status: state.Status})
	if err != nil {
		return err
	}
	endpoint := strings.TrimSuffix(c.endpoint, "/heartbeat") + "/apt-refresh-result"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("APT refresh HTTPS result: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("APT refresh result rejected: HTTP %d", resp.StatusCode)
	}
	return nil
}
