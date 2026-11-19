//go:build android

package main

import (
	"context"
	"os"

	coreruntime "github.com/metacubex/mihomo/runtime"
)

func startEmbeddedCoreRuntime(cfg config, kind controllerKind, addr string) (embeddedCoreRuntime, error) {
	opts := coreruntime.Options{
		HomeDir:    cfg.homeDir,
		ConfigFile: cfg.configPath,
		Secret:     cfg.secret,
	}
	switch kind {
	case controllerTCP:
		opts.ExternalController = addr
	case controllerUnix:
		opts.ExternalControllerUnix = addr
	case controllerPipe:
		opts.ExternalControllerPipe = addr
	}
	if cfg.runtimeDir != "" {
		_ = os.Setenv("UGREENCONNECT_RUNTIME_DIR", cfg.runtimeDir)
	}
	if cfg.homeDir != "" {
		_ = os.Setenv("CLASH_HOME_DIR", cfg.homeDir)
	}
	return coreruntime.Start(context.Background(), opts)
}
