//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInitServiceHostLoggingWritesHostLog(t *testing.T) {
	tempDir := t.TempDir()
	runtimeDir := filepath.Join(tempDir, "runtime")
	logDir := filepath.Join(runtimeDir, "logs")
	cfg := config{
		homeDir:     tempDir,
		runtimeDir:  runtimeDir,
		logDir:      logDir,
		serviceName: "UgreenConnectHost",
	}

	closeHostLog, err := initServiceHostLogging(cfg)
	if err != nil {
		t.Fatalf("initServiceHostLogging() error = %v", err)
	}
	defer func() {
		closeHostLog()
		hostLoggerMu.Lock()
		hostLogger = newHostFallbackLogger()
		hostLoggerMu.Unlock()
	}()

	logPath := filepath.Join(logDir, "host.log")
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read host log: %v", err)
	}
	content := string(raw)
	if !strings.Contains(content, "host logging initialized path=") {
		t.Fatalf("host log missing init marker: %s", content)
	}
	if !strings.Contains(content, "host service logging ready:") {
		t.Fatalf("host log missing service marker: %s", content)
	}
}

func TestCleanupServiceRuntimeArtifactsRemovesRuntimeOwnedFiles(t *testing.T) {
	tempDir := t.TempDir()
	runtimeDir := filepath.Join(tempDir, "app", "runtime")
	logDir := filepath.Join(runtimeDir, "logs")
	uiLogDir := filepath.Join(tempDir, "logs")
	configDir := filepath.Join(tempDir, "config")
	cfg := config{
		homeDir:    tempDir,
		runtimeDir: runtimeDir,
		logDir:     logDir,
	}

	writeTestFile(t, filepath.Join(runtimeDir, "host-runtime.json"))
	writeTestFile(t, filepath.Join(runtimeDir, "runtime-cache.json"))
	writeTestFile(t, filepath.Join(logDir, "host.log"))
	writeTestFile(t, filepath.Join(uiLogDir, "ui.log"))
	writeTestFile(t, filepath.Join(tempDir, "cache.db"))
	writeTestFile(t, filepath.Join(tempDir, "ugreenconnect-logging.json"))
	writeTestFile(t, filepath.Join(configDir, "ugreenconnect-logging.json"))
	writeTestFile(t, filepath.Join(configDir, "config.yaml"))
	writeTestFile(t, filepath.Join(configDir, "mqtt-gateway.json"))

	cleanupServiceRuntimeArtifacts(cfg)

	for _, path := range []string{
		runtimeDir,
		uiLogDir,
		filepath.Join(tempDir, "cache.db"),
		filepath.Join(tempDir, "ugreenconnect-logging.json"),
		filepath.Join(configDir, "ugreenconnect-logging.json"),
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("expected runtime artifact removed: %s err=%v", path, err)
		}
	}

	for _, path := range []string{
		filepath.Join(configDir, "config.yaml"),
		filepath.Join(configDir, "mqtt-gateway.json"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("expected installed config preserved: %s err=%v", path, err)
		}
	}
}

func TestCleanupServiceRuntimeArtifactsDoesNotRemoveOutsideHome(t *testing.T) {
	tempDir := t.TempDir()
	outsideDir := t.TempDir()
	cfg := config{
		homeDir:    tempDir,
		runtimeDir: filepath.Join(outsideDir, "runtime"),
		logDir:     filepath.Join(outsideDir, "logs"),
	}

	writeTestFile(t, filepath.Join(cfg.runtimeDir, "host-runtime.json"))
	writeTestFile(t, filepath.Join(cfg.logDir, "host.log"))

	cleanupServiceRuntimeArtifacts(cfg)

	for _, path := range []string{
		filepath.Join(cfg.runtimeDir, "host-runtime.json"),
		filepath.Join(cfg.logDir, "host.log"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("outside-home artifact should be preserved: %s err=%v", path, err)
		}
	}
}

func TestBuildServiceArgsReadsEnvironmentFromRegistryAtProcessStart(t *testing.T) {
	cfg := config{
		serviceName:        "UgreenConnectHost",
		serviceDisplayName: "UgreenConnect Host",
		serviceDescription: "UgreenConnect host supervisor service",
		coreBin:            `C:\Program Files\UgreenConnect\UgreenConnectCore.exe`,
		homeDir:            `C:\Program Files\UgreenConnect`,
		configPath:         `C:\Program Files\UgreenConnect\config\config.yaml`,
		runtimeDir:         `C:\Program Files\UgreenConnect\app\runtime`,
		logDir:             `C:\Program Files\UgreenConnect\app\runtime\logs`,
		environmentName:    "test",
		environmentConfig:  `C:\Program Files\UgreenConnect\config\windows-environments.json`,
		businessAPIBaseURL: "http://app.v4.oceanbluecloud.com",
		ctrlAPIBaseURL:     "http://ctrl.v4.oceanbluecloud.com",
		mqttGatewayBaseURL: "http://127.0.0.1:18092",
		mqttGatewayConfig:  `C:\Program Files\UgreenConnect\config\mqtt-gateway.test.json`,
	}

	args := buildServiceArgs(cfg)
	assertArgMissing(t, args, "-environment")
	assertArgPair(t, args, "-environment-config", cfg.environmentConfig)
	assertArgPair(t, args, "-business-api-base-url", "http://app.v4.oceanbluecloud.com")
	assertArgPair(t, args, "-ctrl-api-base-url", "http://ctrl.v4.oceanbluecloud.com")
	assertArgPair(t, args, "-mqtt-gateway-config", cfg.mqttGatewayConfig)
}

func assertArgPair(t *testing.T, args []string, key, value string) {
	t.Helper()
	for i := 0; i < len(args)-1; i++ {
		if args[i] == key && args[i+1] == value {
			return
		}
	}
	t.Fatalf("missing arg pair %s %s in %#v", key, value, args)
}

func assertArgMissing(t *testing.T, args []string, key string) {
	t.Helper()
	for _, arg := range args {
		if arg == key {
			t.Fatalf("arg %s should be omitted so service restarts read SelectedEnvironment from registry: %#v", key, args)
		}
	}
}

func writeTestFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte("test"), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
