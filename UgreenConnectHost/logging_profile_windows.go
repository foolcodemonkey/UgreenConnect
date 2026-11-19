//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const windowsLogLevelRegistryValue = "LogLevel"

var readWindowsRegistryLogLevel = readWindowsRegistryLogLevelValue

func loadPlatformLoggingProfile(homeDir string) (runtimeLoggingProfile, error) {
	raw, found, readErr := readWindowsRegistryLogLevel()
	if !found && readErr == nil {
		raw = ""
	}
	profile := resolveRuntimeLoggingProfile(raw, "windows_registry", readErr)
	if cleanupErr := cleanupLegacyWindowsLoggingProfile(homeDir); cleanupErr != nil {
		cleanupWarning := fmt.Sprintf("remove legacy logging profile: %v", cleanupErr)
		if profile.Warning == "" {
			profile.Warning = cleanupWarning
		} else {
			profile.Warning += "; " + cleanupWarning
		}
	}
	return profile, nil
}

func readWindowsRegistryLogLevelValue() (string, bool, error) {
	key, err := registry.OpenKey(
		registry.LOCAL_MACHINE,
		ugreenConnectRegistryPath,
		registry.QUERY_VALUE|registry.WOW64_64KEY,
	)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return "", false, nil
		}
		return "", false, err
	}
	defer key.Close()
	value, _, err := key.GetStringValue(windowsLogLevelRegistryValue)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return "", false, nil
		}
		return "", false, err
	}
	return strings.TrimSpace(value), true, nil
}

func cleanupLegacyWindowsLoggingProfile(homeDir string) error {
	homeDir = strings.TrimSpace(homeDir)
	if homeDir == "" {
		return nil
	}
	path := filepath.Join(homeDir, unifiedLoggingConfigFileName)
	err := os.Remove(path)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
