// Package logging contains an experimental capture-oriented logger that is not
// used by the Host main runtime path. It remains buildable for comparison and
// migration work, but the production path is `host_logging.go`.
package logging

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/natefinch/lumberjack.v2"
)

type Identity struct {
	Platform   string
	Role       string
	InstanceID string
	PID        int
	StartedAt  time.Time
}

type Config struct {
	JSONFormat          bool
	MaxSizeMB           int
	MaxBackups          int
	MaxAgeDays          int
	ConsoleEnabled      bool
	PlatformSinkEnabled bool
}

type FileSet struct {
	LogRoot      string
	Role         string
	InstanceID   string
	RoleDir      string
	InstancePath string
	CurrentPath  string

	instanceWriter io.Writer
	currentWriter  io.Writer
	instanceCloser io.Closer
	currentCloser  io.Closer
}

func ResolveLogRoot(configuredRoot, runtimeDir string) string {
	if strings.TrimSpace(configuredRoot) != "" {
		return configuredRoot
	}
	return filepath.Join(runtimeDir, "logs")
}

func NewIdentity(platform, role, instanceID string, now time.Time) Identity {
	if strings.TrimSpace(platform) == "" {
		platform = "unknown"
	}
	if strings.TrimSpace(role) == "" {
		role = "unknown"
	}
	if strings.TrimSpace(instanceID) == "" {
		instanceID = NewInstanceID(platform, role, os.Getpid(), now)
	}
	return Identity{
		Platform:   sanitizePart(platform),
		Role:       sanitizePart(role),
		InstanceID: sanitizePart(instanceID),
		PID:        os.Getpid(),
		StartedAt:  now,
	}
}

func NewInstanceID(platform, role string, pid int, now time.Time) string {
	return fmt.Sprintf("%s-%s-%s-%d",
		sanitizePart(platform),
		sanitizePart(role),
		now.Format("20060102150405"),
		pid,
	)
}

func NewChildInstanceID(parentID, role string, now time.Time) string {
	return fmt.Sprintf("%s-%s-%d",
		sanitizePart(parentID),
		sanitizePart(role),
		now.UnixNano(),
	)
}

func InstanceLogPath(logRoot, role, instanceID string) string {
	role = sanitizePart(role)
	return filepath.Join(logRoot, role, fmt.Sprintf("%s-%s.log", role, sanitizePart(instanceID)))
}

func CurrentLogPath(logRoot, role string) string {
	return filepath.Join(logRoot, fmt.Sprintf("%s.log", sanitizePart(role)))
}

func OpenFileSet(logRoot, role, instanceID string, cfg Config) (*FileSet, error) {
	cfg = cfg.withDefaults()
	logRoot = filepath.Clean(logRoot)
	role = sanitizePart(role)
	instanceID = sanitizePart(instanceID)
	if err := os.MkdirAll(logRoot, 0o755); err != nil {
		return nil, err
	}
	roleDir := filepath.Join(logRoot, role)
	if err := os.MkdirAll(roleDir, 0o755); err != nil {
		return nil, err
	}
	instancePath := InstanceLogPath(logRoot, role, instanceID)
	currentPath := CurrentLogPath(logRoot, role)

	instanceWriter, instanceCloser, err := openLogWriter(instancePath, cfg)
	if err != nil {
		return nil, err
	}
	currentWriter, currentCloser, err := openLogWriter(currentPath, cfg)
	if err != nil {
		if instanceCloser != nil {
			_ = instanceCloser.Close()
		}
		return nil, err
	}
	return &FileSet{
		LogRoot:        logRoot,
		Role:           role,
		InstanceID:     instanceID,
		RoleDir:        roleDir,
		InstancePath:   instancePath,
		CurrentPath:    currentPath,
		instanceWriter: instanceWriter,
		currentWriter:  currentWriter,
		instanceCloser: instanceCloser,
		currentCloser:  currentCloser,
	}, nil
}

func (f *FileSet) Writer() io.Writer {
	return io.MultiWriter(f.instanceWriter, f.currentWriter)
}

func (f *FileSet) Close() error {
	var firstErr error
	if f.instanceCloser != nil {
		if err := f.instanceCloser.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		f.instanceCloser = nil
	}
	if f.currentCloser != nil {
		if err := f.currentCloser.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		f.currentCloser = nil
	}
	return firstErr
}

type ProcessCapture struct {
	Identity   Identity
	FileSet    *FileSet
	Config     Config
	reader     *os.File
	writer     *os.File
	done       chan struct{}
	target     io.Writer
	sinkCloser io.Closer
	origStdout *os.File
	origStderr *os.File
}

func StartProcessCapture(logRoot string, identity Identity, cfg Config) (*ProcessCapture, error) {
	cfg = cfg.withDefaults()
	fileSet, err := OpenFileSet(logRoot, identity.Role, identity.InstanceID, cfg)
	if err != nil {
		return nil, err
	}

	reader, writer, err := os.Pipe()
	if err != nil {
		_ = fileSet.Close()
		return nil, err
	}

	capture := &ProcessCapture{
		Identity:   identity,
		FileSet:    fileSet,
		Config:     cfg,
		reader:     reader,
		writer:     writer,
		done:       make(chan struct{}),
		origStdout: os.Stdout,
		origStderr: os.Stderr,
	}

	targets := []io.Writer{fileSet.Writer()}
	if cfg.ConsoleEnabled && capture.origStdout != nil {
		targets = append(targets, capture.origStdout)
	}
	if sinkWriter, sinkCloser := newPlatformSink(cfg, identity); sinkWriter != nil {
		targets = append(targets, sinkWriter)
		capture.sinkCloser = sinkCloser
	}
	capture.target = io.MultiWriter(targets...)

	os.Stdout = writer
	os.Stderr = writer

	go func() {
		defer close(capture.done)
		if capture.Config.JSONFormat {
			writeStructuredLines(reader, capture.target, capture.Identity)
			return
		}
		_, _ = io.Copy(capture.target, reader)
	}()

	return capture, nil
}

func (c *ProcessCapture) Close() error {
	if c == nil {
		return nil
	}
	if c.origStdout != nil {
		os.Stdout = c.origStdout
	}
	if c.origStderr != nil {
		os.Stderr = c.origStderr
	}
	if c.writer != nil {
		_ = c.writer.Close()
		c.writer = nil
	}
	if c.done != nil {
		<-c.done
		c.done = nil
	}
	if c.reader != nil {
		_ = c.reader.Close()
		c.reader = nil
	}
	if c.sinkCloser != nil {
		_ = c.sinkCloser.Close()
		c.sinkCloser = nil
	}
	if c.FileSet != nil {
		return c.FileSet.Close()
	}
	return nil
}

func (c Config) withDefaults() Config {
	if c.MaxSizeMB <= 0 {
		c.MaxSizeMB = 20
	}
	if c.MaxBackups <= 0 {
		c.MaxBackups = 10
	}
	if c.MaxAgeDays <= 0 {
		c.MaxAgeDays = 7
	}
	return c
}

func openLogWriter(path string, cfg Config) (io.Writer, io.Closer, error) {
	if cfg.MaxSizeMB > 0 {
		writer, err := newRollingLogSink(path, cfg.MaxSizeMB, cfg.MaxBackups, cfg.MaxAgeDays)
		if err != nil {
			return nil, nil, err
		}
		return writer, writer, nil
	}

	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, nil, err
	}
	return file, file, nil
}

func newPlatformSink(cfg Config, identity Identity) (io.Writer, io.Closer) {
	if !cfg.PlatformSinkEnabled {
		return nil, nil
	}
	return newBestEffortPlatformSink(identity)
}

func writeStructuredLines(reader io.Reader, target io.Writer, identity Identity) {
	bufReader := bufio.NewReader(reader)
	for {
		line, err := bufReader.ReadBytes('\n')
		if len(line) > 0 {
			writeStructuredLine(target, identity, line)
		}
		if err == nil {
			continue
		}
		if errors.Is(err, io.EOF) {
			return
		}
		return
	}
}

func writeStructuredLine(target io.Writer, identity Identity, raw []byte) {
	message := strings.TrimSpace(string(raw))
	if message == "" {
		return
	}
	entry := map[string]any{
		"timestamp":  time.Now().Format(time.RFC3339Nano),
		"level":      inferLevel(message),
		"platform":   identity.Platform,
		"role":       identity.Role,
		"pid":        identity.PID,
		"instanceId": identity.InstanceID,
		"bootTime":   identity.StartedAt.Format(time.RFC3339Nano),
		"message":    message,
	}
	encoded, err := json.Marshal(entry)
	if err != nil {
		_, _ = target.Write(raw)
		return
	}
	_, _ = target.Write(append(encoded, '\n'))
}

func inferLevel(message string) string {
	normalized := strings.ToLower(message)
	switch {
	case strings.Contains(normalized, "[error]"), strings.Contains(normalized, " level=error"), strings.Contains(normalized, " error "):
		return "error"
	case strings.Contains(normalized, "[warn]"), strings.Contains(normalized, " level=warning"), strings.Contains(normalized, " warning "):
		return "warning"
	case strings.Contains(normalized, "[debug]"), strings.Contains(normalized, " level=debug"), strings.Contains(normalized, " debug "):
		return "debug"
	default:
		return "info"
	}
}

func newRollingLogSink(path string, maxSizeMB, maxBackups, maxAgeDays int) (io.WriteCloser, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	return &lumberjack.Logger{
		Filename:   path,
		MaxSize:    maxSizeMB,
		MaxBackups: maxBackups,
		MaxAge:     maxAgeDays,
		Compress:   false,
		LocalTime:  true,
	}, nil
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
