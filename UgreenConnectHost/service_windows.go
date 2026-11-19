//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

func handleServiceCommand(cfg config) (bool, error) {
	switch cfg.serviceCommand {
	case "":
		return false, nil
	case "install":
		return true, installService(cfg)
	case "uninstall":
		return true, uninstallService(cfg)
	case "start":
		return true, startService(cfg)
	case "stop":
		return true, stopService(cfg)
	case "status":
		return true, statusService(cfg)
	case "run":
		return true, runService(cfg)
	default:
		return true, fmt.Errorf("unknown service command: %s", cfg.serviceCommand)
	}
}

func runService(cfg config) error {
	closeHostLog, err := initServiceHostLogging(cfg)
	if err != nil {
		return err
	}
	defer closeHostLog()
	return svc.Run(cfg.serviceName, &hostService{cfg: cfg})
}

func initServiceHostLogging(cfg config) (func(), error) {
	if err := initUnifiedLoggingConfig(cfg.homeDir); err != nil {
		return nil, err
	}
	if err := prepareRuntimeDir(cfg); err != nil {
		return nil, err
	}
	closeHostLog, err := setupHostLogging(cfg)
	if err != nil {
		return nil, err
	}
	hostInfof("host service logging ready: pid=%d service=%s launchRequestedAtUnixMs=%d", os.Getpid(), cfg.serviceName, cfg.launchRequestedAtUnixMs)
	return closeHostLog, nil
}

type hostService struct {
	cfg config
}

func (h *hostService) Execute(_ []string, r <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}

	s, apiServer, err := startHostRuntime(h.cfg)
	if err != nil {
		status <- svc.Status{State: svc.Stopped}
		return false, 1
	}
	defer func() {
		_ = shutdownHostRuntime(s, apiServer)
	}()

	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}

	for c := range r {
		switch c.Cmd {
		case svc.Interrogate:
			status <- c.CurrentStatus
		case svc.Stop, svc.Shutdown:
			status <- svc.Status{State: svc.StopPending}
			return false, 0
		default:
		}
	}

	return false, 0
}

func installService(cfg config) error {
	exePath, err := os.Executable()
	if err != nil {
		return err
	}

	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()

	if existing, _ := m.OpenService(cfg.serviceName); existing != nil {
		_ = existing.Close()
		return fmt.Errorf("service %q already exists", cfg.serviceName)
	}

	args := buildServiceArgs(cfg)
	s, err := m.CreateService(cfg.serviceName, exePath, mgr.Config{
		DisplayName:      cfg.serviceDisplayName,
		Description:      cfg.serviceDescription,
		StartType:        mgr.StartAutomatic,
		DelayedAutoStart: true,
	}, args...)
	if err != nil {
		return err
	}
	defer s.Close()

	recovery := []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 15 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
	}
	if err := s.SetRecoveryActions(recovery, 24*60*60); err != nil {
		return err
	}
	if err := s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return err
	}

	if err := s.Start(); err != nil {
		return err
	}
	return waitForState(s, svc.Running, 20*time.Second)
}

func uninstallService(cfg config) (retErr error) {
	defer func() {
		terminateResidualRuntimeProcesses(cfg.coreBin)
		cleanupServiceRuntimeArtifacts(cfg)
	}()

	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()

	s, err := m.OpenService(cfg.serviceName)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return nil
		}
		return err
	}
	defer s.Close()

	st, err := s.Query()
	if err == nil && st.State != svc.Stopped {
		_, _ = s.Control(svc.Stop)
		_ = waitForState(s, svc.Stopped, 20*time.Second)
	}

	if err := s.Delete(); err != nil {
		return err
	}
	return nil
}

func startService(cfg config) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()

	s, err := m.OpenService(cfg.serviceName)
	if err != nil {
		return err
	}
	defer s.Close()

	if err := s.Start(); err != nil {
		return err
	}

	return waitForState(s, svc.Running, 20*time.Second)
}

func stopService(cfg config) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()

	s, err := m.OpenService(cfg.serviceName)
	if err != nil {
		return err
	}
	defer s.Close()

	_, err = s.Control(svc.Stop)
	if err != nil {
		return err
	}

	return waitForState(s, svc.Stopped, 20*time.Second)
}

func statusService(cfg config) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()

	s, err := m.OpenService(cfg.serviceName)
	if err != nil {
		return err
	}
	defer s.Close()

	st, err := s.Query()
	if err != nil {
		return err
	}

	_, _ = fmt.Fprintf(os.Stdout, "service=%s state=%s\n", cfg.serviceName, mapSvcState(st.State))
	return nil
}

func waitForState(s *mgr.Service, target svc.State, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st, err := s.Query()
		if err != nil {
			return err
		}
		if st.State == target {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return errors.New("wait for service state timeout")
}

func mapSvcState(st svc.State) string {
	switch st {
	case svc.Stopped:
		return "STOPPED"
	case svc.StartPending:
		return "START_PENDING"
	case svc.StopPending:
		return "STOP_PENDING"
	case svc.Running:
		return "RUNNING"
	case svc.ContinuePending:
		return "CONTINUE_PENDING"
	case svc.PausePending:
		return "PAUSE_PENDING"
	case svc.Paused:
		return "PAUSED"
	default:
		return fmt.Sprintf("UNKNOWN(%d)", st)
	}
}

func buildServiceArgs(cfg config) []string {
	args := []string{
		"-service", "run",
		"-service-name", cfg.serviceName,
		"-service-display-name", cfg.serviceDisplayName,
		"-service-description", cfg.serviceDescription,
		"-core-bin", cfg.coreBin,
		"-home-dir", cfg.homeDir,
		"-config", cfg.configPath,
		"-runtime-dir", cfg.runtimeDir,
		"-log-dir", cfg.logDir,
		"-environment-config", cfg.environmentConfig,
		"-business-api-base-url", cfg.businessAPIBaseURL,
		"-ctrl-api-base-url", cfg.ctrlAPIBaseURL,
		"-controller-type", string(cfg.controllerTyp),
		"-restart-delay", cfg.restartDelay.String(),
		"-max-restarts", fmt.Sprintf("%d", cfg.maxRestarts),
		"-restart-window", cfg.restartWindow.String(),
		"-glx-transport", string(cfg.glxTransport),
		"-glx-data-payload-mode", cfg.glxDataPayloadMode,
		"-glx-enforce-tunnel",
	}

	if cfg.secret != "" {
		args = append(args, "-secret", cfg.secret)
	}
	if cfg.controller != "" {
		args = append(args, "-controller", cfg.controller)
	}
	if cfg.hostAPI != "" {
		args = append(args, "-host-api", cfg.hostAPI)
	}
	if cfg.hostAPISecret != "" {
		args = append(args, "-host-api-secret", cfg.hostAPISecret)
	}
	args = append(args, "-mqtt-gateway-base-url", cfg.mqttGatewayBaseURL)
	if cfg.mqttGatewayEmbedded {
		args = append(args, "-mqtt-gateway-embedded")
	}
	if cfg.mqttGatewayAutoStart {
		args = append(args, "-mqtt-gateway-autostart")
	}
	if strings.TrimSpace(cfg.mqttGatewayBin) != "" {
		args = append(args, "-mqtt-gateway-bin", cfg.mqttGatewayBin)
	}
	if strings.TrimSpace(cfg.mqttGatewayConfig) != "" {
		args = append(args, "-mqtt-gateway-config", cfg.mqttGatewayConfig)
	}
	if strings.TrimSpace(cfg.mqttSNNELQueryURL) != "" {
		args = append(args, "-mqtt-sn-nel-query-url", cfg.mqttSNNELQueryURL)
	}
	if strings.TrimSpace(cfg.mqttSNNELAuthToken) != "" {
		args = append(args, "-mqtt-sn-nel-auth-token", cfg.mqttSNNELAuthToken)
	}
	if cfg.businessPasswordRSAFallback {
		args = append(args, "-business-password-rsa-fallback")
	}
	if cfg.businessRSAPublicKey != "" {
		args = append(args, "-business-rsa-public-key", cfg.businessRSAPublicKey)
	}
	if cfg.businessRSAPublicKeyFile != "" {
		args = append(args, "-business-rsa-public-key-file", cfg.businessRSAPublicKeyFile)
	}
	if cfg.once {
		args = append(args, "-once")
	}

	return args
}

func buildServiceBinaryPath(exePath string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, windows.EscapeArg(exePath))
	for _, arg := range args {
		parts = append(parts, windows.EscapeArg(arg))
	}
	return strings.Join(parts, " ")
}

func terminateResidualRuntimeProcesses(coreBin string) {
	terminateImageNameExceptCurrent("UgreenConnectHost.exe")

	rawCoreBin := strings.TrimSpace(coreBin)
	if rawCoreBin == "" {
		return
	}
	name := strings.TrimSpace(filepath.Base(rawCoreBin))
	if name == "" || name == "." {
		return
	}
	terminateImageName(name)
}

func terminateImageName(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	_ = exec.Command("taskkill", "/F", "/IM", name).Run()
}

func terminateImageNameExceptCurrent(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	_ = exec.Command(
		"taskkill",
		"/F",
		"/FI",
		fmt.Sprintf("IMAGENAME eq %s", name),
		"/FI",
		fmt.Sprintf("PID ne %d", os.Getpid()),
	).Run()
}

func cleanupServiceRuntimeArtifacts(cfg config) {
	homeDir := strings.TrimSpace(cfg.homeDir)
	if homeDir == "" {
		return
	}
	homeDir, err := filepath.Abs(homeDir)
	if err != nil {
		return
	}

	removeRuntimeOwnedPath(homeDir, cfg.runtimeDir)
	removeRuntimeOwnedPath(homeDir, cfg.logDir)
	removeRuntimeOwnedPath(homeDir, filepath.Join(homeDir, "logs"))
	removeRuntimeOwnedPath(homeDir, filepath.Join(homeDir, "cache.db"))
	removeRuntimeOwnedPath(homeDir, filepath.Join(homeDir, unifiedLoggingConfigFileName))
	removeRuntimeOwnedPath(homeDir, filepath.Join(homeDir, "config", unifiedLoggingConfigFileName))
	removeEmptyDirIfRuntimeOwned(homeDir, filepath.Join(homeDir, "app"))
}

func removeRuntimeOwnedPath(homeDir, path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return
	}
	if !isPathUnderDir(path, homeDir) {
		return
	}
	_ = os.RemoveAll(path)
}

func removeEmptyDirIfRuntimeOwned(homeDir, path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return
	}
	if !isPathUnderDir(path, homeDir) {
		return
	}
	_ = os.Remove(path)
}

func isPathUnderDir(path, dir string) bool {
	path = filepath.Clean(path)
	dir = filepath.Clean(dir)
	if strings.EqualFold(path, dir) {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}
