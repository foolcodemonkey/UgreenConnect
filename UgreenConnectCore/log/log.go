package log

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/metacubex/mihomo/common/observable"
	"gopkg.in/natefinch/lumberjack.v2"
)

const envRuntimeLogJSON = "UGREENCONNECT_LOG_JSON"

var (
	logCh           = make(chan Event)
	source          = observable.NewObservable[Event](logCh)
	level           atomic.Int32
	runtimeLevelVar slog.LevelVar
	loggerMu        sync.RWMutex
	logger          = newFallbackLogger()
	activeClosers   []io.Closer
)

type RuntimeIdentity struct {
	Platform   string
	Role       string
	LogRoot    string
	InstanceID string
	PID        int
}

func init() {
	level.Store(int32(INFO))
	runtimeLevelVar.Set(slog.LevelInfo)
	logDir := strings.TrimSpace(os.Getenv("UGREENCONNECT_LOG_DIR"))
	if logDir == "" {
		logDir = filepath.Join(".", "log")
	}
	console := os.Getenv("MIHOMO_LOG_STDOUT") == "1"
	_ = ConfigureRuntimeLogger(RuntimeIdentity{
		Platform: runtimePlatform(),
		Role:     "core",
		LogRoot:  logDir,
		PID:      os.Getpid(),
	}, console)
}

type Event struct {
	LogLevel LogLevel
	Payload  string
}

func (e *Event) Type() string {
	return e.LogLevel.String()
}

func Infoln(format string, v ...any) {
	if !Enabled(INFO) {
		return
	}
	event := newLog(INFO, format, v...)
	logCh <- event
	print(event)
}

func Warnln(format string, v ...any) {
	if !Enabled(WARNING) {
		return
	}
	event := newLog(WARNING, format, v...)
	logCh <- event
	print(event)
}

func Errorln(format string, v ...any) {
	if !Enabled(ERROR) {
		return
	}
	event := newLog(ERROR, format, v...)
	logCh <- event
	print(event)
}

func Debugln(format string, v ...any) {
	if !Enabled(DEBUG) {
		return
	}
	event := newLog(DEBUG, format, v...)
	logCh <- event
	print(event)
}

func Fatalln(format string, v ...any) {
	Errorln(format, v...)
	os.Exit(1)
}

func Subscribe() observable.Subscription[Event] {
	sub, _ := source.Subscribe()
	return sub
}

func UnSubscribe(sub observable.Subscription[Event]) {
	source.UnSubscribe(sub)
}

func Level() LogLevel {
	return LogLevel(level.Load())
}

func SetLevel(newLevel LogLevel) {
	level.Store(int32(newLevel))
	runtimeLevelVar.Set(toSlogLevel(newLevel))
}

func Enabled(logLevel LogLevel) bool {
	return logLevel >= Level()
}

func print(data Event) {
	if !Enabled(data.LogLevel) {
		return
	}
	loggerMu.RLock()
	active := logger
	loggerMu.RUnlock()
	active.Log(context.Background(), toSlogLevel(data.LogLevel), data.Payload)
}

func newLog(logLevel LogLevel, format string, v ...any) Event {
	return Event{
		LogLevel: logLevel,
		Payload:  fmt.Sprintf(format, v...),
	}
}

func ConfigureRuntimeLogger(identity RuntimeIdentity, console bool) error {
	if strings.TrimSpace(identity.Platform) == "" {
		identity.Platform = runtimePlatform()
	}
	if strings.TrimSpace(identity.Role) == "" {
		identity.Role = "core"
	}
	logRoot := strings.TrimSpace(identity.LogRoot)
	if logRoot == "" {
		logRoot = filepath.Join(".", "log")
	}
	if err := os.MkdirAll(logRoot, 0o755); err != nil {
		return err
	}

	logPath := filepath.Join(logRoot, identity.Role+".log")
	fileSink, err := newRollingLogSink(logPath)
	if err != nil {
		return err
	}

	targets := make([]io.Writer, 0, 3)
	targets = append(targets, fileSink)
	if console {
		targets = append(targets, os.Stdout)
	}

	platformWriter, platformCloser := newBestEffortPlatformSink(identity)
	if platformWriter != nil {
		targets = append(targets, platformWriter)
	}

	baseWriter := io.MultiWriter(targets...)
	handler := newRuntimeHandler(baseWriter)
	newLogger := slog.New(handler).With("role", identity.Role)

	loggerMu.Lock()
	for _, closer := range activeClosers {
		_ = closer.Close()
	}
	logger = newLogger
	activeClosers = activeClosers[:0]
	activeClosers = append(activeClosers, fileSink)
	if platformCloser != nil {
		activeClosers = append(activeClosers, platformCloser)
	}
	loggerMu.Unlock()

	return nil
}

func newFallbackLogger() *slog.Logger {
	runtimeLevelVar.Set(slog.LevelInfo)
	return slog.New(newRuntimeHandler(os.Stdout)).With("role", "core")
}

func newRuntimeHandler(output io.Writer) slog.Handler {
	options := &slog.HandlerOptions{Level: &runtimeLevelVar}
	if isTruthyEnv(os.Getenv(envRuntimeLogJSON)) {
		return slog.NewJSONHandler(output, options)
	}
	return slog.NewTextHandler(output, options)
}

func isTruthyEnv(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func toSlogLevel(l LogLevel) slog.Level {
	switch l {
	case DEBUG:
		return slog.LevelDebug
	case WARNING:
		return slog.LevelWarn
	case ERROR:
		return slog.LevelError
	case SILENT:
		return slog.Level(100)
	default:
		return slog.LevelInfo
	}
}

func runtimePlatform() string {
	return runtime.GOOS
}

func sanitizePart(part string) string {
	part = strings.TrimSpace(part)
	if part == "" {
		return "unknown"
	}
	part = strings.ReplaceAll(part, "\\", "-")
	part = strings.ReplaceAll(part, "/", "-")
	part = strings.ReplaceAll(part, " ", "-")
	part = strings.ReplaceAll(part, ":", "-")
	return part
}

func newRollingLogSink(path string) (io.WriteCloser, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	return &lumberjack.Logger{
		Filename:   path,
		MaxSize:    20,
		MaxBackups: 10,
		MaxAge:     7,
		Compress:   false,
		LocalTime:  true,
	}, nil
}
