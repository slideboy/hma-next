package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var linuxNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]{0,62}$`)

type EnrollmentOptions struct {
	ManagerURL string
	CAFile     string
	Code       string
	Name       string
	IP         string
	ConfigFile string
	TokenFile  string
}

func validSecret(value string, size int) bool {
	if len(value) != base64.RawURLEncoding.EncodedLen(size) {
		return false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(value)
	return err == nil && len(raw) == size
}

func ensureNotExists(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("agent credential paths must be absolute")
	}
	_, err := os.Lstat(path)
	if err == nil {
		return fmt.Errorf("agent credential file already exists: %s", path)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect Agent credential path: %w", err)
	}
	return nil
}

// Enroll uses a one-time code, never a Linux user password. It refuses to
// replace an existing Agent identity, including files reached by symlinks.
func Enroll(ctx context.Context, options EnrollmentOptions) error {
	if err := validateManagerOrigin(options.ManagerURL); err != nil {
		return err
	}
	if !validSecret(options.Code, 32) {
		return errors.New("invalid pairing code")
	}
	if !linuxNamePattern.MatchString(options.Name) || net.ParseIP(options.IP) == nil {
		return errors.New("invalid machine name or IP")
	}
	if options.ConfigFile == options.TokenFile || options.ConfigFile == options.CAFile || options.TokenFile == options.CAFile {
		return errors.New("agent credential and CA paths must be distinct")
	}
	for _, path := range []string{options.ConfigFile, options.TokenFile} {
		if err := ensureNotExists(path); err != nil {
			return err
		}
	}
	httpClient, err := newHTTPSClient(options.CAFile)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(struct {
		Code string `json:"code"`
		Name string `json:"name"`
		IP   string `json:"ip"`
	}{options.Code, options.Name, options.IP})
	if err != nil {
		return err
	}
	endpoint := strings.TrimSuffix(options.ManagerURL, "/") + "/api/v1/agent/enroll"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("agent enrollment HTTPS request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("agent enrollment rejected: HTTP %d", resp.StatusCode)
	}
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 2049))
	decoder.DisallowUnknownFields()
	var credentials struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	if err := decoder.Decode(&credentials); err != nil {
		return errors.New("invalid enrollment response")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF || !validSecret(credentials.ID, 16) || !validSecret(credentials.Token, 32) {
		return errors.New("invalid enrollment credentials")
	}
	config := Config{
		ManagerURL: options.ManagerURL,
		AgentID:    credentials.ID,
		CAFile:     options.CAFile,
		TokenFile:  options.TokenFile,
	}
	configJSON, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	if err := createPrivateFile(options.TokenFile, []byte(credentials.Token+"\n")); err != nil {
		return err
	}
	if err := createPrivateFile(options.ConfigFile, append(configJSON, '\n')); err != nil {
		_ = os.Remove(options.TokenFile) // only the file just created above
		return err
	}
	return nil
}

func createPrivateFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("create private Agent file: %w", err)
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(path)
		return errors.New("write private Agent file failed")
	}
	return nil
}
