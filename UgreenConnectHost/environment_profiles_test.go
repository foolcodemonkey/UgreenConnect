package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveWindowsEnvironmentAppliesSelectedProfile(t *testing.T) {
	withNoRegistryEnvironment(t)
	dir := t.TempDir()
	writeEnvTestFile(t, filepath.Join(dir, "mqtt-gateway.prod.json"))
	writeEnvTestFile(t, filepath.Join(dir, "mqtt-gateway.test.json"))
	configPath := filepath.Join(dir, windowsEnvironmentConfigName)
	writeEnvTestFile(t, configPath, `{
  "defaultEnvironment": "test",
  "profiles": {
    "production": {
      "businessApiBaseUrl": "https://app.prod.example.com",
      "ctrlApiBaseUrl": "https://ctrl.prod.example.com",
      "mqttGatewayConfig": "mqtt-gateway.prod.json"
    },
    "test": {
      "businessApiBaseUrl": "http://app.v4.oceanbluecloud.com",
      "ctrlApiBaseUrl": "http://ctrl.v4.oceanbluecloud.com",
      "mqttGatewayConfig": "mqtt-gateway.test.json"
    }
  }
}`)

	cfg := config{
		homeDir:           dir,
		environmentName:   "test",
		environmentConfig: configPath,
	}
	if err := applyWindowsEnvironmentProfile(&cfg); err != nil {
		t.Fatalf("applyWindowsEnvironmentProfile() error = %v", err)
	}

	if cfg.environmentName != "test" {
		t.Fatalf("environmentName = %q, want test", cfg.environmentName)
	}
	if cfg.businessAPIBaseURL != "http://app.v4.oceanbluecloud.com" {
		t.Fatalf("businessAPIBaseURL = %q", cfg.businessAPIBaseURL)
	}
	if cfg.ctrlAPIBaseURL != "http://ctrl.v4.oceanbluecloud.com" {
		t.Fatalf("ctrlAPIBaseURL = %q", cfg.ctrlAPIBaseURL)
	}
	if want := filepath.Join(dir, "mqtt-gateway.test.json"); cfg.mqttGatewayConfig != want {
		t.Fatalf("mqttGatewayConfig = %q, want %q", cfg.mqttGatewayConfig, want)
	}
}

func TestResolveWindowsEnvironmentUsesTestConfigDefault(t *testing.T) {
	withNoRegistryEnvironment(t)
	dir := t.TempDir()
	writeEnvTestFile(t, filepath.Join(dir, "mqtt-gateway.test.json"))
	configPath := filepath.Join(dir, windowsEnvironmentConfigName)
	writeEnvTestFile(t, configPath, `{
  "defaultEnvironment": "test",
  "profiles": {
    "test": {
      "businessApiBaseUrl": "http://app.v4.oceanbluecloud.com",
      "ctrlApiBaseUrl": "http://ctrl.v4.oceanbluecloud.com",
      "mqttGatewayConfig": "mqtt-gateway.test.json"
    }
  }
}`)

	cfg := config{
		homeDir:           dir,
		environmentConfig: configPath,
	}
	if err := applyWindowsEnvironmentProfile(&cfg); err != nil {
		t.Fatalf("applyWindowsEnvironmentProfile() error = %v", err)
	}

	if cfg.environmentName != "test" {
		t.Fatalf("environmentName = %q, want test", cfg.environmentName)
	}
	if cfg.businessAPIBaseURL != "http://app.v4.oceanbluecloud.com" {
		t.Fatalf("businessAPIBaseURL = %q", cfg.businessAPIBaseURL)
	}
	if cfg.ctrlAPIBaseURL != "http://ctrl.v4.oceanbluecloud.com" {
		t.Fatalf("ctrlAPIBaseURL = %q", cfg.ctrlAPIBaseURL)
	}
}

func TestResolveWindowsEnvironmentRejectsIncompleteProfile(t *testing.T) {
	withNoRegistryEnvironment(t)
	dir := t.TempDir()
	writeEnvTestFile(t, filepath.Join(dir, "mqtt-gateway.test.json"))
	configPath := filepath.Join(dir, windowsEnvironmentConfigName)
	writeEnvTestFile(t, configPath, `{
  "profiles": {
    "test": {
      "businessApiBaseUrl": "",
      "ctrlApiBaseUrl": "http://ctrl.v4.oceanbluecloud.com",
      "mqttGatewayConfig": "mqtt-gateway.test.json"
    }
  }
}`)

	cfg := config{
		homeDir:           dir,
		environmentName:   "test",
		environmentConfig: configPath,
	}
	if err := applyWindowsEnvironmentProfile(&cfg); err == nil {
		t.Fatalf("applyWindowsEnvironmentProfile() expected error")
	}
}

func TestResolveWindowsEnvironmentFallsBackWhenNoMetadataExists(t *testing.T) {
	withNoRegistryEnvironment(t)
	dir := t.TempDir()
	cfg := config{
		homeDir:            dir,
		environmentConfig:  filepath.Join(dir, windowsEnvironmentConfigName),
		businessAPIBaseURL: "https://custom.example.com",
		ctrlAPIBaseURL:     "https://custom-ctrl.example.com",
	}
	if err := applyWindowsEnvironmentProfile(&cfg); err != nil {
		t.Fatalf("applyWindowsEnvironmentProfile() error = %v", err)
	}
	if cfg.businessAPIBaseURL != "https://custom.example.com" {
		t.Fatalf("businessAPIBaseURL should remain explicit value, got %q", cfg.businessAPIBaseURL)
	}
	if cfg.environmentName != defaultWindowsEnvironmentName {
		t.Fatalf("environmentName = %q, want %q", cfg.environmentName, defaultWindowsEnvironmentName)
	}
}

func withNoRegistryEnvironment(t *testing.T) {
	t.Helper()
	previous := readSelectedWindowsEnvironmentValue
	readSelectedWindowsEnvironmentValue = func() string { return "" }
	t.Cleanup(func() {
		readSelectedWindowsEnvironmentValue = previous
	})
}

func writeEnvTestFile(t *testing.T, path string, content ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	value := "test"
	if len(content) > 0 {
		value = content[0]
	}
	if err := os.WriteFile(path, []byte(value), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
