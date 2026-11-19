package coreruntime

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/metacubex/mihomo/component/geodata"
	"github.com/metacubex/mihomo/component/updater"
	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub"
	"github.com/metacubex/mihomo/hub/executor"
	"go.uber.org/automaxprocs/maxprocs"
)

type Options struct {
	HomeDir                string
	ConfigFile             string
	ConfigString           string
	ConfigBytes            []byte
	ExternalUI             string
	ExternalController     string
	ExternalControllerUnix string
	ExternalControllerPipe string
	Secret                 string
	GeodataMode            bool
}

type Runtime struct {
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

func Start(ctx context.Context, opts Options) (*Runtime, error) {
	installResolverGuard()
	_, _ = maxprocs.Set(maxprocs.Logger(func(string, ...any) {}))

	configBytes, err := applyOptions(opts)
	if err != nil {
		return nil, err
	}

	var options []hub.Option
	if opts.ExternalUI != "" {
		options = append(options, hub.WithExternalUI(opts.ExternalUI))
	}
	if opts.ExternalController != "" {
		options = append(options, hub.WithExternalController(opts.ExternalController))
	}
	if opts.ExternalControllerUnix != "" {
		options = append(options, hub.WithExternalControllerUnix(opts.ExternalControllerUnix))
	}
	if opts.ExternalControllerPipe != "" {
		options = append(options, hub.WithExternalControllerPipe(opts.ExternalControllerPipe))
	}
	if opts.Secret != "" {
		options = append(options, hub.WithSecret(opts.Secret))
	}

	if err := hub.Parse(configBytes, options...); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	InitAndroidProtectHook()
	StartAndroidTunBridge()
	if updater.GeoAutoUpdate() {
		updater.RegisterGeoUpdater()
	}

	childCtx, cancel := context.WithCancel(ctx)
	rt := &Runtime{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(rt.done)
		<-childCtx.Done()
		executor.Shutdown()
	}()
	return rt, nil
}

func (r *Runtime) Stop() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		if r.cancel != nil {
			r.cancel()
		}
		<-r.done
	})
}

func Reload(configBytes []byte, opts Options) error {
	var options []hub.Option
	if opts.ExternalUI != "" {
		options = append(options, hub.WithExternalUI(opts.ExternalUI))
	}
	if opts.ExternalController != "" {
		options = append(options, hub.WithExternalController(opts.ExternalController))
	}
	if opts.ExternalControllerUnix != "" {
		options = append(options, hub.WithExternalControllerUnix(opts.ExternalControllerUnix))
	}
	if opts.ExternalControllerPipe != "" {
		options = append(options, hub.WithExternalControllerPipe(opts.ExternalControllerPipe))
	}
	if opts.Secret != "" {
		options = append(options, hub.WithSecret(opts.Secret))
	}
	return hub.Parse(configBytes, options...)
}

func applyOptions(opts Options) ([]byte, error) {
	if opts.HomeDir != "" {
		homeDir := opts.HomeDir
		if !filepath.IsAbs(homeDir) {
			currentDir, _ := os.Getwd()
			homeDir = filepath.Join(currentDir, homeDir)
		}
		C.SetHomeDir(homeDir)
	}
	if opts.GeodataMode {
		geodata.SetGeodataMode(true)
	}
	if opts.ConfigString != "" {
		configBytes, err := base64.StdEncoding.DecodeString(opts.ConfigString)
		if err != nil {
			return nil, fmt.Errorf("decode config string: %w", err)
		}
		return configBytes, nil
	}
	if len(opts.ConfigBytes) != 0 {
		return opts.ConfigBytes, nil
	}
	configFile := opts.ConfigFile
	if configFile == "-" {
		configBytes, err := io.ReadAll(os.Stdin)
		if err != nil {
			return nil, fmt.Errorf("read stdin config: %w", err)
		}
		return configBytes, nil
	}
	if configFile != "" {
		if !filepath.IsAbs(configFile) {
			currentDir, _ := os.Getwd()
			configFile = filepath.Join(currentDir, configFile)
		}
	} else {
		configFile = filepath.Join(C.Path.HomeDir(), C.Path.Config())
	}
	C.SetConfig(configFile)
	if err := config.Init(C.Path.HomeDir()); err != nil {
		return nil, fmt.Errorf("initial configuration directory: %w", err)
	}
	return nil, nil
}

func TestConfig(opts Options) error {
	configBytes, err := applyOptions(opts)
	if err != nil {
		return err
	}
	if len(configBytes) != 0 {
		_, err = executor.ParseWithBytes(configBytes)
		return err
	}
	_, err = executor.Parse()
	return err
}

func VersionString() string {
	parts := []string{
		"Mihomo Meta",
		C.Version,
		runtime.GOOS,
		runtime.GOARCH,
		"with",
		runtime.Version(),
		C.BuildTime,
	}
	return strings.Join(parts, " ")
}

func installResolverGuard() {
	net.DefaultResolver.PreferGo = true
	net.DefaultResolver.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		buf := make([]byte, 1024)
		for {
			n := runtime.Stack(buf, true)
			if n < len(buf) {
				buf = buf[:n]
				break
			}
			buf = make([]byte, 2*len(buf))
		}
		fmt.Fprintf(os.Stderr, "panic: should never be called\n\n%s", buf)
		os.Exit(2)
		return nil, nil
	}
}
