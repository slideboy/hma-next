package agent

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

const heartbeatInterval = 20 * time.Second

// Config contains no secret: the enrollment process will store the token separately.
type Config struct {
	ManagerURL string `json:"manager_url"`
	AgentID    string `json:"agent_id"`
	CAFile     string `json:"ca_file"`
	TokenFile  string `json:"token_file"`
}

func LoadConfig(path string) (Config, error) {
	var cfg Config
	f, err := os.Open(path)
	if err != nil {
		return cfg, fmt.Errorf("open agent configuration: %w", err)
	}
	defer f.Close()
	decoder := json.NewDecoder(io.LimitReader(f, 8193))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("invalid agent configuration: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return Config{}, errors.New("agent configuration must contain one JSON object")
	}
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c Config) validate() error {
	if err := validateManagerOrigin(c.ManagerURL); err != nil {
		return err
	}
	id, err := base64.RawURLEncoding.Strict().DecodeString(c.AgentID)
	if err != nil || len(c.AgentID) != 22 || len(id) != 16 {
		return errors.New("agent_id must be a 128-bit base64url identifier")
	}
	if strings.TrimSpace(c.CAFile) == "" || strings.TrimSpace(c.TokenFile) == "" {
		return errors.New("ca_file and token_file are required")
	}
	return nil
}

func validateManagerOrigin(origin string) error {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return errors.New("manager_url must be an HTTPS origin")
	}
	return nil
}

type Client struct {
	endpoint               string
	id                     string
	token                  string
	stopMarker             string
	http                   *http.Client
	metrics                metricsSampler
	aptReadHours           atomic.Int64
	aptReadRequest         atomic.Int64
	aptReleaseEpoch        atomic.Int64
	aptHostSignature       string
	aptReadWake            chan struct{}
	maintenanceCollect     func(context.Context) (*aptInventorySnapshot, error)
	aptSimulationCollect   func(context.Context) (APTSimulationPlan, error)
	aptAutoremoveCollect   func(context.Context) (APTSimulationPlan, error)
	aptAutoremoveSupported atomic.Bool
	aptAutoremoveCapable   atomic.Bool
	aptAutoremoveActive    atomic.Bool
	aptRefreshStatePath    string
	aptRefreshProbe        func(context.Context) (bool, bool)
	aptRefreshExecute      func(context.Context) (string, error)
	aptInstallStatePath    string
	aptInstallExecute      func(context.Context, string) (string, error)
	aptInstallGuardReady   atomic.Bool
	rebootExecute          func(context.Context) error
	upgradeExecute         func(context.Context, string) error
}

func newHTTPSClient(caFile string) (*http.Client, error) {
	caPEM, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("read manager trust certificate: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("invalid manager trust certificate")
	}
	return &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		},
		Timeout: 12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("manager redirects are not allowed")
		},
	}, nil
}

func NewClient(cfg Config) (*Client, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	httpClient, err := newHTTPSClient(cfg.CAFile)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(cfg.TokenFile)
	if err != nil {
		return nil, fmt.Errorf("inspect agent token: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("agent token must be a private regular file")
	}
	value, err := os.ReadFile(cfg.TokenFile)
	if err != nil {
		return nil, fmt.Errorf("read agent token: %w", err)
	}
	token := string(bytes.TrimSpace(value))
	raw, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || len(token) != 43 || len(raw) != 32 {
		return nil, errors.New("invalid agent token")
	}

	client := &Client{
		endpoint:    strings.TrimSuffix(cfg.ManagerURL, "/") + "/api/v1/agent/heartbeat",
		id:          cfg.AgentID,
		token:       token,
		stopMarker:  filepath.Join(filepath.Dir(cfg.TokenFile), "stopped"),
		http:        httpClient,
		aptReadWake: make(chan struct{}, 1),
	}
	// Read the release once: inventory and maintenance share the same identity.
	release, err := readAPTOSRelease(os.ReadFile)
	if err == nil {
		client.configureAPTHost(release, cfg.TokenFile)
	}
	return client, nil
}

// configureAPTHost only initializes existing workers; it performs no operations.
func (client *Client) configureAPTHost(release []byte, tokenFile string) {
	client.aptHostSignature = aptReleaseSignature(release)
	if isDebianAPTOS(release) {
		validatedMaintenance := isDebianMaintenanceOS(release)
		client.maintenanceCollect = collectDebianAPTInventory
		client.aptSimulationCollect = runDebianAPTFullUpgradeSimulation
		if validatedMaintenance {
			client.aptAutoremoveCollect = runDebianAPTAutoremoveSimulation
		}
		client.aptRefreshStatePath = filepath.Join(filepath.Dir(tokenFile), "apt-refresh-state.json")
		// Retain the state paths even when new privileged APT commands are disabled.
		client.aptInstallStatePath = filepath.Join(filepath.Dir(tokenFile), "apt-install-state.json")
		if validatedMaintenance {
			// Probe the real root-owned socket without executing any APT action.
			client.aptRefreshProbe = func(ctx context.Context) (bool, bool) {
				if !readyAPTInstallSocket(aptRefreshSocketPath) {
					return false, ctx.Err() == nil
				}
				return probeAPTCapability(ctx, aptRefreshSocketPath, 'P')
			}
			client.aptRefreshExecute = func(ctx context.Context) (string, error) {
				return callAPTRefreshHelper(ctx, aptRefreshSocketPath)
			}
			client.aptInstallExecute = func(ctx context.Context, digest string) (string, error) {
				return callAPTInstallHelper(ctx, aptInstallSocketPath, digest)
			}
			client.rebootExecute = func(ctx context.Context) error {
				return callAPTRebootHelper(ctx, aptInstallSocketPath)
			}
		}
		// Agent software upgrade is independent of permission to modify APT.
		client.upgradeExecute = func(ctx context.Context, version string) error {
			return callUpgradeHelper(ctx, aptInstallSocketPath, version)
		}
	}
}

func (c *Client) SendHeartbeat(ctx context.Context) error {
	stop, _, err := c.sendHeartbeat(ctx, false, false)
	if err != nil {
		return err
	}
	if stop {
		return errors.New("stop requested: service mode required")
	}
	return nil
}

func (c *Client) sendHeartbeat(ctx context.Context, acknowledgeStop, aptCapable bool) (bool, string, error) {
	stop, refresh, _, err := c.sendHeartbeatWithInstall(ctx, acknowledgeStop, aptCapable, false)
	return stop, refresh, err
}

func (c *Client) sendHeartbeatWithInstall(ctx context.Context, acknowledgeStop, aptCapable, installCapable bool) (bool, string, string, error) {
	stop, refresh, install, _, err := c.sendHeartbeatWithReboot(ctx, acknowledgeStop, aptCapable, installCapable, false)
	return stop, refresh, install, err
}

func (c *Client) sendHeartbeatWithReboot(ctx context.Context, acknowledgeStop, aptCapable, installCapable, rebootCapable bool) (bool, string, string, bool, error) {
	stop, refresh, install, reboot, _, err := c.sendHeartbeatWithUpgrade(
		ctx, acknowledgeStop, aptCapable, installCapable, rebootCapable, false)
	return stop, refresh, install, reboot, err
}

func (c *Client) sendHeartbeatWithUpgrade(ctx context.Context, acknowledgeStop, aptCapable, installCapable, rebootCapable, upgradeCapable bool) (bool, string, string, bool, string, error) {
	// Workers and capabilities belong to the release at startup. Keep
	// monitoring during an external live migration, but no privileged action
	// until the service is restarted (normally as part of the host reboot).
	if !c.aptReleaseUnchanged(os.ReadFile) {
		aptCapable, installCapable, rebootCapable, upgradeCapable = false, false, false, false
	}
	var system *systemReport
	var metrics *metricsReport
	if !acknowledgeStop {
		report := collectLinuxSystem()
		system = &report
		resources := c.metrics.collectLinux()
		metrics = &resources
	}
	payload, err := json.Marshal(struct {
		ID                string         `json:"id"`
		StopAck           bool           `json:"stop_ack,omitempty"`
		System            *systemReport  `json:"system,omitempty"`
		Metrics           *metricsReport `json:"metrics,omitempty"`
		APTRefreshCapable bool           `json:"apt_refresh_capable,omitempty"`
		APTInstallCapable bool           `json:"apt_install_capable,omitempty"`
		RebootCapable     bool           `json:"reboot_capable,omitempty"`
		UpgradeCapable    bool           `json:"upgrade_capable,omitempty"`
	}{ID: c.id, StopAck: acknowledgeStop, System: system, Metrics: metrics,
		APTRefreshCapable: aptCapable && !acknowledgeStop,
		APTInstallCapable: installCapable && !acknowledgeStop,
		RebootCapable:     rebootCapable && !acknowledgeStop,
		UpgradeCapable:    upgradeCapable && !acknowledgeStop})
	if err != nil {
		return false, "", "", false, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return false, "", "", false, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	guardedInstall := !acknowledgeStop && installCapable && c.aptInstallGuardReady.Load()
	if guardedInstall {
		req.Header.Set("X-HMA-APT-Install-Plan", "1")
	}
	cleanupCapable := !acknowledgeStop && installCapable &&
		c.aptAutoremoveCapable.Load()
	if !acknowledgeStop {
		active := "0"
		if c.aptAutoremoveActive.Load() {
			active = "1"
		}
		req.Header.Set("X-HMA-APT-Autoremove-Active", active)
	}
	if cleanupCapable {
		req.Header.Set("X-HMA-APT-Autoremove-Capable", "1")
	}
	if !acknowledgeStop && c.maintenanceCollect != nil {
		req.Header.Set("X-HMA-APT-Policy", "1")
		req.Header.Set("X-HMA-APT-Read-Request", "1")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return false, "", "", false, "", fmt.Errorf("heartbeat HTTPS request failed: %w", err)
	}
	defer resp.Body.Close()
	c.aptAutoremoveSupported.Store(
		!acknowledgeStop &&
			(resp.StatusCode == http.StatusOK ||
				resp.StatusCode == http.StatusNoContent) &&
			resp.Header.Get("X-HMA-APT-Autoremove") == "1")
	switch resp.StatusCode {
	case http.StatusNoContent:
		if !acknowledgeStop && c.maintenanceCollect != nil {
			c.acceptAPTReadPolicy(resp.Header)
		}
		return false, "", "", false, "", nil
	case http.StatusOK:
		if acknowledgeStop || resp.Header.Get("Content-Type") != "application/json" {
			return false, "", "", false, "", errors.New("invalid Manager stop response")
		}
		var command struct {
			Action      string `json:"action"`
			OperationID string `json:"operation_id,omitempty"`
			Version     string `json:"version,omitempty"`
			PlanDigest  string `json:"plan_digest,omitempty"`
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 257))
		if err != nil || len(data) > 256 {
			return false, "", "", false, "", errors.New("invalid Manager stop command size")
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&command); err != nil {
			return false, "", "", false, "", errors.New("invalid Manager command")
		}
		if command.Action != "stop" && !(aptCapable && command.Action == "apt_refresh" && validAPTOperationID(command.OperationID)) &&
			!(guardedInstall && command.Action == "apt_install" && validAPTOperationID(command.OperationID) && aptAutoremoveDigestPattern.MatchString(command.PlanDigest)) &&
			!(cleanupCapable && resp.Header.Get("X-HMA-APT-Autoremove") == "1" &&
				command.Action == "apt_autoremove" &&
				validAPTOperationID(command.OperationID) &&
				aptAutoremoveDigestPattern.MatchString(command.PlanDigest)) &&
			!(rebootCapable && command.Action == "reboot" && command.OperationID == "") &&
			!(upgradeCapable && command.Action == "upgrade" && command.OperationID == "" && validUpgradeVersion(command.Version)) {
			return false, "", "", false, "", errors.New("invalid Manager command")
		}

		if command.Action != "apt_autoremove" && command.Action != "apt_install" && command.PlanDigest != "" {
			return false, "", "", false, "", errors.New("unexpected cleanup digest")
		}
		if command.Action != "upgrade" && command.Version != "" {
			return false, "", "", false, "", errors.New("unexpected upgrade version")
		}
		if command.Action == "stop" && command.OperationID != "" {
			return false, "", "", false, "", errors.New("invalid Manager stop command")
		}
		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			return false, "", "", false, "", errors.New("invalid Manager stop command")
		}
		if command.Action != "stop" && c.maintenanceCollect != nil {
			c.acceptAPTReadPolicy(resp.Header)
		}
		if command.Action == "apt_refresh" {
			return false, command.OperationID, "", false, "", nil
		}
		if command.Action == "apt_autoremove" {
			return false, "", command.OperationID + ":" + command.PlanDigest, false, "", nil
		}
		if command.Action == "apt_install" {
			return false, "", command.OperationID + "." + command.PlanDigest, false, "", nil
		}

		if command.Action == "upgrade" {
			return false, "", "", false, command.Version, nil
		}
		if command.Action == "reboot" {
			return false, "", "", true, "", nil
		}
		return true, "", "", false, "", nil
	default:
		return false, "", "", false, "", fmt.Errorf("heartbeat rejected: HTTP %d", resp.StatusCode)
	}
}

// IsStopped checks the persistent marker owned by the unprivileged service
// account. A normal process exit prevents Restart=on-failure from restarting it.
func (c *Client) IsStopped() (bool, error) {
	info, err := os.Lstat(c.stopMarker)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return false, errors.New("invalid Agent stop marker")
	}
	return true, nil
}

func (c *Client) recordStop() error {
	f, err := os.OpenFile(c.stopMarker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		stopped, checkErr := c.IsStopped()
		if checkErr == nil && stopped {
			return nil
		}
		return errors.New("invalid existing Agent stop marker")
	}
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(c.stopMarker))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// Run reports presence on startup and periodically until the service stops.
// Errors do not stop the service; a temporarily unavailable Manager may recover.
func (c *Client) Run(ctx context.Context, logger *log.Logger) {
	stopped, err := c.IsStopped()
	if err != nil {
		logger.Printf("agent stop state unavailable: %v", err)
		return
	}
	if stopped {
		return
	}
	aptCapable := c.maintenanceCollect != nil && c.aptRefreshStatePath != "" && c.aptRefreshExecute != nil
	if c.aptRefreshStatePath != "" {
		if _, err := recoverAPTRefreshState(c.aptRefreshStatePath); err != nil {
			logger.Printf("agent APT refresh state: %v", err)
			aptCapable = false // Continue ordinary monitoring without accepting an APT command.
		}
	}
	refreshProbePending := aptCapable && c.aptRefreshProbe != nil
	aptCapable = false
	installCapable := c.aptInstallStatePath != "" && c.aptInstallExecute != nil && readyAPTInstallSocket(aptInstallSocketPath)
	upgradeStateOK := true
	if c.aptInstallStatePath != "" {
		if _, err := recoverAPTRefreshState(c.aptInstallStatePath); err != nil {
			logger.Printf("agent APT install state unavailable: %v", err)
			installCapable = false
			upgradeStateOK = false
		}
	}
	// Advertise only explicitly confirmed capabilities.
	// Retry unresolved probes on the existing heartbeat cycle.
	c.aptInstallGuardReady.Store(false)
	installProbePending := installCapable
	rebootCapable, upgradeCapable := false, false
	rebootProbePending := installCapable && c.rebootExecute != nil
	upgradeProbePending := upgradeStateOK && c.upgradeExecute != nil && readyAPTInstallSocket(aptInstallSocketPath)
	installCommands := make(chan string, 1)
	cleanupCommands := make(chan string, 1)
	cleanupStatePath := ""
	cleanupReady, cleanupProbePending := false, false
	c.aptAutoremoveCapable.Store(false)
	c.aptAutoremoveActive.Store(false)
	if c.aptInstallStatePath != "" {
		cleanupStatePath = filepath.Join(
			filepath.Dir(c.aptInstallStatePath), "apt-autoremove-state.json")
		if state, err := recoverAPTRefreshState(cleanupStatePath); err == nil {
			c.aptAutoremoveActive.Store(state.OperationID != "" &&
				(!state.Acknowledged || (state.Status == "unknown" && !state.CleanupResolved)))
			cleanupProbePending = installCapable
		} else {
			c.aptAutoremoveActive.Store(true)
			logger.Printf("APT cleanup state unavailable: %v", err)
		}
	}
	var cleanupDone chan struct{}
	// Coalesce requests for an extra heartbeat after APT installation.
	heartbeatWake := make(chan struct{}, 1)
	var installDone chan struct{}
	aptCommands := make(chan string, 1)
	maintenanceCtx, cancelMaintenance := context.WithCancel(ctx)
	var maintenanceDone chan struct{}
	defer func() {
		cancelMaintenance()
		if maintenanceDone != nil {
			<-maintenanceDone
		}
		if installDone != nil {
			<-installDone
		}
		if cleanupDone != nil {
			<-cleanupDone
		}
		c.aptAutoremoveCapable.Store(false)
	}()

	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()
	for {
		if refreshProbePending {
			aptCapable, refreshProbePending = c.aptRefreshProbe(ctx)
		}
		if installProbePending {
			ready, retry := probeAPTCapability(ctx, aptInstallSocketPath, 'V')
			c.aptInstallGuardReady.Store(ready)
			installProbePending = retry
		}
		if cleanupProbePending {
			cleanupReady, cleanupProbePending =
				probeAPTCapability(ctx, aptInstallSocketPath, 'N')
			c.aptAutoremoveCapable.Store(cleanupReady)
		}
		if rebootProbePending {
			rebootCapable, rebootProbePending = readyAPTRebootHelper(ctx, aptInstallSocketPath)
		}
		if upgradeProbePending {
			upgradeCapable, upgradeProbePending = readyUpgradeHelper(ctx, aptInstallSocketPath)
		}

		stop, aptOperation, installOperation, reboot, upgrade, err := c.sendHeartbeatWithUpgrade(ctx, false, aptCapable, installCapable, rebootCapable, upgradeCapable)
		if err != nil && ctx.Err() == nil {
			logger.Printf("agent heartbeat: %v", err)
		}
		if stop {
			cancelMaintenance()
			if err := c.recordStop(); err != nil {
				logger.Printf("agent stop state could not be saved: %v", err)
			} else {
				if _, _, err := c.sendHeartbeat(ctx, true, false); err != nil && ctx.Err() == nil {
					logger.Printf("agent stop acknowledgement: %v", err)
				}
				return
			}
		}
		if err == nil && upgrade != "" && !stop && !c.aptAutoremoveActive.Load() {
			c.handleUpgrade(ctx, logger, upgrade)
		}
		if err == nil && reboot && !stop && !c.aptAutoremoveActive.Load() {
			// Acknowledge over authenticated HTTPS before invoking root. The
			// Manager clears the pending command first: never reboot in a loop.
			if err := c.sendRebootAck(ctx); err != nil {
				logger.Printf("agent reboot acknowledgement: %v", err)
			} else if err := c.rebootExecute(ctx); err != nil {
				logger.Printf("agent root reboot failed: %v", err)
				status := ""
				switch {
				case errors.Is(err, errRebootBusy):
					status = "busy"
				case errors.Is(err, errRebootRejected):
					status = "failed"
				}
				if status != "" {
					if err := c.sendRebootResult(ctx, status); err != nil {
						logger.Printf("agent reboot result: %v", err)
					}
				}
			} else {
				logger.Print("agent reboot requested; waiting for systemd")
			}
		}
		if err == nil && installOperation != "" && !stop && !reboot {
			if strings.Contains(installOperation, ":") {
				if cleanupReady && c.aptAutoremoveActive.CompareAndSwap(false, true) {
					select {
					case cleanupCommands <- installOperation:
					default:
					}
				}
			} else if !c.aptAutoremoveActive.Load() {
				select {
				case installCommands <- installOperation:
				default:
				}
			}
		}

		if err == nil && !stop && cleanupReady && cleanupDone == nil {
			cleanupDone = make(chan struct{})
			go func() {
				defer close(cleanupDone)
				c.runAPTWrite(maintenanceCtx, logger, cleanupCommands,
					heartbeatWake, cleanupStatePath, true,
					func(ctx context.Context, digest string) (string, error) {
						return callAPTAutoremoveHelper(ctx, aptInstallSocketPath, digest)
					})
			}()
		}
		if err == nil && aptOperation != "" && !stop && !c.aptAutoremoveActive.Load() {
			// The buffered instruction is consumed by the maintenance worker.
			// A repeated heartbeat must not enqueue a second copy.
			select {
			case aptCommands <- aptOperation:
			default:
			}
		}
		if err == nil && !stop && installDone == nil && c.aptInstallStatePath != "" && c.aptInstallExecute != nil {
			installDone = make(chan struct{})
			go func() {
				defer close(installDone)
				c.runAPTInstall(maintenanceCtx, logger, installCommands, heartbeatWake)
			}()
		}
		// Start after a successful heartbeat: a stop request on the first
		// response must not launch a maintenance operation.
		if err == nil && !stop && maintenanceDone == nil && c.maintenanceCollect != nil {
			maintenanceDone = make(chan struct{})
			go func() {
				defer close(maintenanceDone)
				c.runAPTMaintenance(maintenanceCtx, logger, aptCommands)
			}()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-heartbeatWake:
		}
	}
}

// sendRebootAck clears the pending Manager instruction before asking root to
// reboot. A network failure must never become an unacknowledged reboot.
func (c *Client) sendRebootAck(ctx context.Context) error {
	return c.sendRebootResult(ctx, "")
}

func (c *Client) sendRebootResult(ctx context.Context, status string) error {
	endpoint := strings.TrimSuffix(c.endpoint, "/heartbeat") + "/reboot-ack"
	payload, err := json.Marshal(struct {
		ID     string `json:"id"`
		Status string `json:"status,omitempty"`
	}{ID: c.id, Status: status})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	response, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		return fmt.Errorf("reboot acknowledgement rejected: HTTP %d", response.StatusCode)
	}
	return nil
}

func (c *Client) handleUpgrade(ctx context.Context, logger *log.Logger, version string) {
	if err := c.sendUpgradeResult(ctx, version, "accepted"); err != nil {
		logger.Printf("agent upgrade acknowledgement: %v", err)
		return
	}

	if err := c.upgradeExecute(ctx, version); err != nil {
		logger.Printf("agent upgrade launch: %v", err)
		if errors.Is(err, errUpgradeRejected) {
			if err := c.sendUpgradeResult(ctx, version, "failed"); err != nil {
				logger.Printf("agent upgrade result: %v", err)
			}
		}
		return
	}

	logger.Printf("agent upgrade requested: %s", version)
}

func (c *Client) sendUpgradeResult(ctx context.Context, version, status string) error {
	endpoint := strings.TrimSuffix(c.endpoint, "/heartbeat") + "/upgrade-ack"
	payload, err := json.Marshal(struct {
		ID      string `json:"id"`
		Version string `json:"version"`
		Status  string `json:"status"`
	}{ID: c.id, Version: version, Status: status})
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)

	response, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusNoContent {
		return fmt.Errorf("upgrade acknowledgement rejected: HTTP %d", response.StatusCode)
	}
	return nil
}
