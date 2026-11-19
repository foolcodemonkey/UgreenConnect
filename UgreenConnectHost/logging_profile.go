package main

import (
	"fmt"
	"strings"
	"sync/atomic"
)

const (
	unifiedLoggingConfigFileName = "ugreenconnect-logging.json"
	defaultRuntimeLogLevel       = "debug"
)

type runtimeLoggingProfile struct {
	Level   string
	Source  string
	Warning string
}

var runtimeLoggingProfileValue atomic.Value

func init() {
	runtimeLoggingProfileValue.Store(runtimeLoggingProfile{
		Level:  defaultRuntimeLogLevel,
		Source: "default_debug",
	})
}

func initUnifiedLoggingConfig(homeDir string) error {
	profile, err := loadPlatformLoggingProfile(homeDir)
	if err != nil {
		return err
	}
	applyRuntimeLoggingProfile(profile)
	return nil
}

func normalizeRuntimeLogLevel(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return "debug", true
	case "info":
		return "info", true
	case "warn", "warning":
		return "warning", true
	case "error":
		return "error", true
	case "silent":
		return "silent", true
	default:
		return "", false
	}
}

func resolveRuntimeLoggingProfile(raw, source string, readErr error) runtimeLoggingProfile {
	if readErr != nil {
		return runtimeLoggingProfile{
			Level:   defaultRuntimeLogLevel,
			Source:  "default_debug",
			Warning: fmt.Sprintf("read %s log level: %v; using debug", source, readErr),
		}
	}
	if level, ok := normalizeRuntimeLogLevel(raw); ok {
		return runtimeLoggingProfile{Level: level, Source: strings.TrimSpace(source)}
	}
	warning := fmt.Sprintf("%s log level is missing; using debug", source)
	if strings.TrimSpace(raw) != "" {
		warning = fmt.Sprintf("invalid %s log level %q; using debug", source, strings.TrimSpace(raw))
	}
	return runtimeLoggingProfile{
		Level:   defaultRuntimeLogLevel,
		Source:  "default_debug",
		Warning: warning,
	}
}

func applyRuntimeLoggingProfile(profile runtimeLoggingProfile) {
	level, ok := normalizeRuntimeLogLevel(profile.Level)
	if !ok {
		level = defaultRuntimeLogLevel
		if profile.Warning == "" {
			profile.Warning = fmt.Sprintf("invalid runtime log level %q; using debug", profile.Level)
		}
		profile.Source = "default_debug"
	}
	profile.Level = level
	if strings.TrimSpace(profile.Source) == "" {
		profile.Source = "default_debug"
	}
	runtimeLoggingProfileValue.Store(profile)
}

func currentRuntimeLoggingProfile() runtimeLoggingProfile {
	return runtimeLoggingProfileValue.Load().(runtimeLoggingProfile)
}

func runtimeDebugEnabled() bool {
	return currentRuntimeLoggingProfile().Level == "debug"
}

func runtimeCoreLogLevelText() string {
	return currentRuntimeLoggingProfile().Level
}
