package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func effectiveCoreHomeDir(cfg config) string {
	if strings.TrimSpace(cfg.homeDir) != "" {
		return cfg.homeDir
	}
	return cfg.runtimeDir
}

// configureChildProcessEnv ensures core/mqtt children get usable paths on Android.
// linker64 often does not forward CLI flags to Go's flag.Parse in child ELFs.
// coreConfigFile overrides cfg.configPath for core (e.g. generated config -t validation).
func configureChildProcessEnv(cmd *exec.Cmd, role childRole, cfg config, mqttConfigPath string, coreConfigFile string) {
	env := os.Environ()
	logDir := strings.TrimSpace(cfg.logDir)
	if logDir == "" {
		logDir = filepath.Join(cfg.runtimeDir, "logs")
	}
	env = setEnvVar(env, envLogDir, logDir)
	if role == childCore {
		if isTruthyEnv(os.Getenv(envHostLogConsole)) {
			env = setEnvVar(env, envCoreLogStdout, "1")
		}
	}

	if runtime.GOOS != "android" {
		cmd.Env = env
		return
	}
	homeDir := effectiveCoreHomeDir(cfg)
	env = setEnvVar(env, "HOME", homeDir)
	env = setEnvVar(env, "CLASH_HOME_DIR", homeDir)
	if role == childCore {
		configPath := cfg.configPath
		if strings.TrimSpace(coreConfigFile) != "" {
			configPath = coreConfigFile
		}
		env = setEnvVar(env, "CLASH_CONFIG_FILE", configPath)
	}
	if role == childMQTT && mqttConfigPath != "" {
		env = setEnvVar(env, "UGREENCONNECT_MQTT_CONFIG", mqttConfigPath)
	}
	cmd.Env = env
	if homeDir != "" {
		cmd.Dir = homeDir
	}
}

type childRole int

const (
	childCore childRole = iota
	childMQTT
)

func setEnvVar(env []string, key, value string) []string {
	if value == "" {
		return env
	}
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, item := range env {
		if len(item) > len(prefix) && item[:len(prefix)] == prefix {
			continue
		}
		out = append(out, item)
	}
	return append(out, prefix+value)
}
