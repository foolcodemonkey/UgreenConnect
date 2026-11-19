package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"gopkg.in/natefinch/lumberjack.v2"
)

const (
	envHostLogJSON    = "UGREENCONNECT_LOG_JSON"
	envHostLogConsole = "UGREENCONNECT_LOG_CONSOLE"
	envCoreLogStdout  = "MIHOMO_LOG_STDOUT"
)

var (
	hostLogLevelVar slog.LevelVar
	hostLoggerMu    sync.RWMutex
	hostLogger      = newHostFallbackLogger()
)

type stdioCapture struct {
	origStdout *os.File
	origStderr *os.File
	reader     *os.File
	writer     *os.File
	done       chan struct{}
}

func newHostFallbackLogger() *slog.Logger {
	hostLogLevelVar.Set(slog.LevelDebug)
	return slog.New(newHostHandler(os.Stderr)).With("role", "host")
}

func initHostLogger(logPath string) (func(), error) {
	logDir := filepath.Dir(logPath)
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return nil, err
	}

	hostLogLevelVar.Set(hostSlogLevel(runtimeCoreLogLevelText()))

	sink, err := newRollingLogSink(logPath)
	if err != nil {
		return nil, err
	}

	output := io.Writer(sink)
	if isTruthyEnv(os.Getenv(envHostLogConsole)) {
		output = io.MultiWriter(os.Stderr, sink)
	}

	logger := slog.New(newHostHandler(output)).With("role", "host")
	hostLoggerMu.Lock()
	hostLogger = logger
	hostLoggerMu.Unlock()
	profile := currentRuntimeLoggingProfile()
	hostInfof("runtime logging profile level=%s source=%s", profile.Level, profile.Source)
	if profile.Warning != "" {
		hostWarnf("runtime logging fallback: %s", profile.Warning)
	}

	capture, err := startHostStdioCapture()
	if err != nil {
		_ = sink.Close()
		return nil, err
	}

	hostInfof("host logging initialized path=%s", logPath)
	return func() {
		capture.close()
		_ = sink.Close()
	}, nil
}

func startHostStdioCapture() (*stdioCapture, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}

	capture := &stdioCapture{
		origStdout: os.Stdout,
		origStderr: os.Stderr,
		reader:     reader,
		writer:     writer,
		done:       make(chan struct{}),
	}

	os.Stdout = writer
	os.Stderr = writer

	go func() {
		defer close(capture.done)
		scanner := bufio.NewScanner(reader)
		buf := make([]byte, 0, 64*1024)
		scanner.Buffer(buf, 1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			hostLogLine(line)
		}
	}()

	return capture, nil
}

func (c *stdioCapture) close() {
	if c == nil {
		return
	}
	if c.origStdout != nil {
		os.Stdout = c.origStdout
	}
	if c.origStderr != nil {
		os.Stderr = c.origStderr
	}
	if c.writer != nil {
		_ = c.writer.Close()
	}
	if c.done != nil {
		<-c.done
	}
	if c.reader != nil {
		_ = c.reader.Close()
	}
}

func hostLogLine(line string) {
	level := inferCapturedLevel(line)
	switch level {
	case slog.LevelDebug:
		hostDebugf("%s", line)
	case slog.LevelWarn:
		hostWarnf("%s", line)
	case slog.LevelError:
		hostErrorf("%s", line)
	default:
		hostInfof("%s", line)
	}
}

func inferCapturedLevel(line string) slog.Level {
	lower := strings.ToLower(line)
	switch {
	case strings.Contains(lower, "panic:"), strings.Contains(lower, "[error]"), strings.Contains(lower, " error:"), strings.Contains(lower, " failed"), strings.Contains(lower, "fatal"):
		return slog.LevelError
	case strings.Contains(lower, "[warn]"), strings.Contains(lower, " warn:"), strings.Contains(lower, " warning"):
		return slog.LevelWarn
	case strings.Contains(lower, "[debug]"), strings.Contains(lower, " debug:"):
		return slog.LevelDebug
	default:
		return slog.LevelInfo
	}
}

func hostInfof(format string, args ...any) {
	hostLogf(slog.LevelInfo, format, args...)
}

func hostWarnf(format string, args ...any) {
	hostLogf(slog.LevelWarn, format, args...)
}

func hostErrorf(format string, args ...any) {
	hostLogf(slog.LevelError, format, args...)
}

func hostDebugf(format string, args ...any) {
	hostLogf(slog.LevelDebug, format, args...)
}

func hostLogf(level slog.Level, format string, args ...any) {
	hostLoggerMu.RLock()
	logger := hostLogger
	hostLoggerMu.RUnlock()
	ctx := context.Background()
	if !logger.Enabled(ctx, level) {
		return
	}
	msg := format
	if len(args) != 0 {
		msg = fmt.Sprintf(format, args...)
	}
	logger.Log(ctx, level, msg)
}

func openRollingLogSink(logPath string) (io.WriteCloser, error) {
	return newRollingLogSink(logPath)
}

func newHostHandler(output io.Writer) slog.Handler {
	options := &slog.HandlerOptions{Level: &hostLogLevelVar}
	if isTruthyEnv(os.Getenv(envHostLogJSON)) {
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

func hostSlogLevel(level string) slog.Level {
	switch level {
	case "debug":
		return slog.LevelDebug
	case "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	case "silent":
		return slog.Level(100)
	default:
		return slog.LevelInfo
	}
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
