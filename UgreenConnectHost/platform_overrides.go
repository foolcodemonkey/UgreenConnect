package main

import (
	"encoding/json"
	"os"
	"runtime"
	"strings"

	runtimecontract "github.com/oceanbluecloud/UgreenConnect/runtime-contract"
)

const (
	envBootstrapFile      = "UGREENCONNECT_BOOTSTRAP_FILE"
	envCoreBin            = "UGREENCONNECT_CORE_BIN"
	envMqttBin            = "UGREENCONNECT_MQTT_BIN"
	envHomeDir            = "UGREENCONNECT_HOME_DIR"
	envRuntimeDir         = "UGREENCONNECT_RUNTIME_DIR"
	envLogDir             = "UGREENCONNECT_LOG_DIR"
	envConfigPath         = "UGREENCONNECT_CONFIG_PATH"
	envMqttGatewayConfig  = "UGREENCONNECT_MQTT_CONFIG"
	envHostAPISecret      = "UGREENCONNECT_HOST_API_SECRET"
	envBusinessAPIBaseURL = "UGREENCONNECT_BUSINESS_API_BASE_URL"
	envCtrlAPIBaseURL     = "UGREENCONNECT_CTRL_API_BASE_URL"
)

type androidBootstrap = runtimecontract.AndroidBootstrap

func applyPlatformBinOverrides(cfg *config) error {
	if runtime.GOOS != "android" {
		return nil
	}

	file := strings.TrimSpace(os.Getenv(envBootstrapFile))
	if file != "" {
		raw, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		var bootstrap androidBootstrap
		if err := json.Unmarshal(raw, &bootstrap); err != nil {
			return err
		}
		if err := applyAndroidBootstrap(cfg, bootstrap); err != nil {
			return err
		}
	}

	return applyAndroidEnvOverrides(cfg)
}

func applyAndroidBootstrap(cfg *config, bootstrap androidBootstrap) error {
	if value := strings.TrimSpace(bootstrap.CoreBin); value != "" {
		path, err := absPath(value)
		if err != nil {
			return err
		}
		cfg.coreBin = path
	}
	if value := strings.TrimSpace(bootstrap.MqttGatewayBin); value != "" {
		path, err := absPath(value)
		if err != nil {
			return err
		}
		cfg.mqttGatewayBin = path
	}
	if value := strings.TrimSpace(bootstrap.HomeDir); value != "" {
		path, err := absPath(value)
		if err != nil {
			return err
		}
		cfg.homeDir = path
	}
	if value := strings.TrimSpace(bootstrap.RuntimeDir); value != "" {
		path, err := absPath(value)
		if err != nil {
			return err
		}
		cfg.runtimeDir = path
	}
	if value := strings.TrimSpace(bootstrap.LogDir); value != "" {
		path, err := absPath(value)
		if err != nil {
			return err
		}
		cfg.logDir = path
	}
	if value := strings.TrimSpace(bootstrap.ConfigPath); value != "" {
		path, err := absPath(value)
		if err != nil {
			return err
		}
		cfg.configPath = path
	}
	if value := strings.TrimSpace(bootstrap.MqttGatewayConfig); value != "" {
		path, err := absPath(value)
		if err != nil {
			return err
		}
		cfg.mqttGatewayConfig = path
	}
	if value := strings.TrimSpace(bootstrap.HostAPISecret); value != "" {
		cfg.hostAPISecret = value
	}
	if value := strings.TrimSpace(bootstrap.BusinessAPIBaseURL); value != "" {
		cfg.businessAPIBaseURL = strings.TrimRight(value, "/")
	}
	if value := strings.TrimSpace(bootstrap.CtrlAPIBaseURL); value != "" {
		cfg.ctrlAPIBaseURL = strings.TrimRight(value, "/")
	}
	if value := strings.TrimSpace(bootstrap.ControllerType); value != "" {
		switch controllerKind(strings.ToLower(value)) {
		case controllerAuto, controllerTCP, controllerUnix, controllerPipe:
			cfg.controllerTyp = controllerKind(strings.ToLower(value))
		}
	}
	if value := strings.TrimSpace(bootstrap.Controller); value != "" {
		cfg.controller = value
	}
	return nil
}

func applyAndroidEnvOverrides(cfg *config) error {
	if value := strings.TrimSpace(os.Getenv(envCoreBin)); value != "" {
		path, err := absPath(value)
		if err != nil {
			return err
		}
		cfg.coreBin = path
	}
	if value := strings.TrimSpace(os.Getenv(envMqttBin)); value != "" {
		path, err := absPath(value)
		if err != nil {
			return err
		}
		cfg.mqttGatewayBin = path
	}
	if value := strings.TrimSpace(os.Getenv(envHomeDir)); value != "" {
		path, err := absPath(value)
		if err != nil {
			return err
		}
		cfg.homeDir = path
	}
	if value := strings.TrimSpace(os.Getenv(envRuntimeDir)); value != "" {
		path, err := absPath(value)
		if err != nil {
			return err
		}
		cfg.runtimeDir = path
	}
	if value := strings.TrimSpace(os.Getenv(envLogDir)); value != "" {
		path, err := absPath(value)
		if err != nil {
			return err
		}
		cfg.logDir = path
	}
	if value := strings.TrimSpace(os.Getenv(envConfigPath)); value != "" {
		path, err := absPath(value)
		if err != nil {
			return err
		}
		cfg.configPath = path
	}
	if value := strings.TrimSpace(os.Getenv(envMqttGatewayConfig)); value != "" {
		path, err := absPath(value)
		if err != nil {
			return err
		}
		cfg.mqttGatewayConfig = path
	}
	if value := strings.TrimSpace(os.Getenv(envHostAPISecret)); value != "" {
		cfg.hostAPISecret = value
	}
	if value := strings.TrimSpace(os.Getenv(envBusinessAPIBaseURL)); value != "" {
		cfg.businessAPIBaseURL = strings.TrimRight(value, "/")
	}
	if value := strings.TrimSpace(os.Getenv(envCtrlAPIBaseURL)); value != "" {
		cfg.ctrlAPIBaseURL = strings.TrimRight(value, "/")
	}
	return nil
}
