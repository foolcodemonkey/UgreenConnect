package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	defaultWindowsEnvironmentName    = "test"
	productionWindowsEnvironmentName = "production"
	testWindowsEnvironmentName       = "test"
	windowsEnvironmentConfigName     = "windows-environments.json"
)

var readSelectedWindowsEnvironmentValue = readSelectedWindowsEnvironment

type windowsEnvironmentFile struct {
	DefaultEnvironment string                               `json:"defaultEnvironment"`
	Profiles           map[string]windowsEnvironmentProfile `json:"profiles"`
}

type windowsEnvironmentProfile struct {
	Label              string `json:"label"`
	BusinessAPIBaseURL string `json:"businessApiBaseUrl"`
	CtrlAPIBaseURL     string `json:"ctrlApiBaseUrl"`
	MQTTGatewayConfig  string `json:"mqttGatewayConfig"`
}

type resolvedWindowsEnvironment struct {
	name                  string
	source                string
	profile               windowsEnvironmentProfile
	mqttGatewayConfigPath string
	applyProfile          bool
}

func applyWindowsEnvironmentProfile(cfg *config) error {
	resolved, err := resolveWindowsEnvironment(*cfg)
	if err != nil {
		return err
	}
	cfg.environmentName = resolved.name
	cfg.environmentSource = resolved.source
	if !resolved.applyProfile {
		return nil
	}

	cfg.businessAPIBaseURL = strings.TrimRight(strings.TrimSpace(resolved.profile.BusinessAPIBaseURL), "/")
	cfg.ctrlAPIBaseURL = strings.TrimRight(strings.TrimSpace(resolved.profile.CtrlAPIBaseURL), "/")
	cfg.mqttGatewayConfig = resolved.mqttGatewayConfigPath
	return nil
}

func resolveWindowsEnvironment(cfg config) (resolvedWindowsEnvironment, error) {
	selected := normalizeWindowsEnvironmentName(cfg.environmentName)
	source := "flag"
	if selected == "" {
		if registrySelected := normalizeWindowsEnvironmentName(readSelectedWindowsEnvironmentValue()); registrySelected != "" {
			selected = registrySelected
			source = "registry"
		}
	}

	envFile, envFileExists, err := loadWindowsEnvironmentFile(cfg.environmentConfig)
	if err != nil {
		return resolvedWindowsEnvironment{}, err
	}

	if selected == "" && envFileExists {
		selected = normalizeWindowsEnvironmentName(envFile.DefaultEnvironment)
		source = "config-default"
	}
	if selected == "" {
		selected = defaultWindowsEnvironmentName
		source = "builtin-default"
		return resolvedWindowsEnvironment{name: selected, source: source, applyProfile: false}, nil
	}

	if profile, ok := envFile.Profiles[selected]; ok {
		mqttPath := resolveEnvironmentConfigPath(filepath.Dir(cfg.environmentConfig), profile.MQTTGatewayConfig)
		if err := validateWindowsEnvironmentProfile(selected, profile, mqttPath); err != nil {
			return resolvedWindowsEnvironment{}, err
		}
		return resolvedWindowsEnvironment{
			name:                  selected,
			source:                source,
			profile:               profile,
			mqttGatewayConfigPath: mqttPath,
			applyProfile:          true,
		}, nil
	}

	if selected == defaultWindowsEnvironmentName && !envFileExists {
		profile := windowsEnvironmentProfile{
			Label:              "Test",
			BusinessAPIBaseURL: "http://app.v4.oceanbluecloud.com",
			CtrlAPIBaseURL:     "http://ctrl.v4.oceanbluecloud.com",
			MQTTGatewayConfig:  filepath.Join(cfg.homeDir, "config", "mqtt-gateway.json"),
		}
		mqttPath := resolveEnvironmentConfigPath(filepath.Dir(cfg.environmentConfig), profile.MQTTGatewayConfig)
		return resolvedWindowsEnvironment{
			name:                  selected,
			source:                source,
			profile:               profile,
			mqttGatewayConfigPath: mqttPath,
			applyProfile:          true,
		}, nil
	}

	return resolvedWindowsEnvironment{}, fmt.Errorf("windows environment profile %q not found in %s", selected, cfg.environmentConfig)
}

func loadWindowsEnvironmentFile(path string) (windowsEnvironmentFile, bool, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return windowsEnvironmentFile{}, false, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return windowsEnvironmentFile{}, false, nil
		}
		return windowsEnvironmentFile{}, false, fmt.Errorf("read windows environment config: %w", err)
	}
	var file windowsEnvironmentFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return windowsEnvironmentFile{}, true, fmt.Errorf("parse windows environment config %s: %w", path, err)
	}
	if file.Profiles == nil {
		file.Profiles = map[string]windowsEnvironmentProfile{}
	}
	normalized := make(map[string]windowsEnvironmentProfile, len(file.Profiles))
	for name, profile := range file.Profiles {
		normalizedName := normalizeWindowsEnvironmentName(name)
		if normalizedName != "" {
			normalized[normalizedName] = profile
		}
	}
	file.Profiles = normalized
	return file, true, nil
}

func validateWindowsEnvironmentProfile(name string, profile windowsEnvironmentProfile, mqttPath string) error {
	if err := validateBaseURL("businessApiBaseUrl", profile.BusinessAPIBaseURL); err != nil {
		return fmt.Errorf("windows environment %s: %w", name, err)
	}
	if err := validateBaseURL("ctrlApiBaseUrl", profile.CtrlAPIBaseURL); err != nil {
		return fmt.Errorf("windows environment %s: %w", name, err)
	}
	if strings.TrimSpace(mqttPath) == "" {
		return fmt.Errorf("windows environment %s: mqttGatewayConfig is empty", name)
	}
	if _, err := os.Stat(mqttPath); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("windows environment %s: mqttGatewayConfig not found: %s", name, mqttPath)
		}
		return fmt.Errorf("windows environment %s: stat mqttGatewayConfig %s: %w", name, mqttPath, err)
	}
	return nil
}

func validateBaseURL(label, value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return fmt.Errorf("%s is empty", label)
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed == nil || !parsed.IsAbs() || parsed.Host == "" {
		return fmt.Errorf("%s is not an absolute URL", label)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
		return nil
	default:
		return fmt.Errorf("%s must use http or https", label)
	}
}

func resolveEnvironmentConfigPath(baseDir, value string) string {
	value = strings.TrimSpace(value)
	if value == "" || filepath.IsAbs(value) {
		return filepath.Clean(value)
	}
	return filepath.Clean(filepath.Join(baseDir, value))
}

func normalizeWindowsEnvironmentName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}
