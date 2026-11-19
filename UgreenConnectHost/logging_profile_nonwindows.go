//go:build !windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

type unifiedLoggingConfig struct {
	DebugEnabled bool `json:"debugEnabled"`
}

func loadPlatformLoggingProfile(homeDir string) (runtimeLoggingProfile, error) {
	path := filepath.Join(strings.TrimSpace(homeDir), unifiedLoggingConfigFileName)
	cfg, err := loadOrCreateUnifiedLoggingConfig(path)
	if err != nil {
		return runtimeLoggingProfile{}, err
	}
	level := "info"
	if cfg.DebugEnabled {
		level = "debug"
	}
	return runtimeLoggingProfile{Level: level, Source: "platform_config"}, nil
}

func loadOrCreateUnifiedLoggingConfig(path string) (unifiedLoggingConfig, error) {
	cfg := unifiedLoggingConfig{DebugEnabled: true}
	if strings.TrimSpace(path) == "" {
		return cfg, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return cfg, err
	}
	raw, err := os.ReadFile(path)
	if err == nil {
		var parsed unifiedLoggingConfig
		if jsonErr := json.Unmarshal(raw, &parsed); jsonErr == nil {
			return parsed, nil
		}
	}
	payload, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return cfg, err
	}
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		return cfg, err
	}
	return cfg, nil
}
