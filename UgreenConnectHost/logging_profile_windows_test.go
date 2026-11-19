//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadPlatformLoggingProfileReadsRegistryAndRemovesLegacyJSON(t *testing.T) {
	originalReader := readWindowsRegistryLogLevel
	readWindowsRegistryLogLevel = func() (string, bool, error) {
		return "WARN", true, nil
	}
	t.Cleanup(func() { readWindowsRegistryLogLevel = originalReader })

	homeDir := t.TempDir()
	legacyPath := filepath.Join(homeDir, unifiedLoggingConfigFileName)
	if err := os.WriteFile(legacyPath, []byte(`{"debugEnabled":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	profile, err := loadPlatformLoggingProfile(homeDir)
	if err != nil {
		t.Fatalf("loadPlatformLoggingProfile: %v", err)
	}
	if profile.Level != "warning" || profile.Source != "windows_registry" || profile.Warning != "" {
		t.Fatalf("profile=%+v", profile)
	}
	if _, err := os.Stat(legacyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy logging JSON still exists: %v", err)
	}
}

func TestLoadPlatformLoggingProfileMissingRegistryFallsBackToDebug(t *testing.T) {
	originalReader := readWindowsRegistryLogLevel
	readWindowsRegistryLogLevel = func() (string, bool, error) {
		return "", false, nil
	}
	t.Cleanup(func() { readWindowsRegistryLogLevel = originalReader })

	profile, err := loadPlatformLoggingProfile(t.TempDir())
	if err != nil {
		t.Fatalf("loadPlatformLoggingProfile: %v", err)
	}
	if profile.Level != "debug" || profile.Source != "default_debug" || profile.Warning == "" {
		t.Fatalf("profile=%+v", profile)
	}
}
