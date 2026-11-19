package mqttgateway

import (
	"fmt"
	"log"
	"sync"
	"sync/atomic"
)

type LogLevel int

const (
	LogLevelDebug LogLevel = iota
	LogLevelInfo
	LogLevelWarn
	LogLevelError
	LogLevelSilent
)

type LoggerFunc func(level LogLevel, msg string)

var (
	loggerMu sync.RWMutex
	loggerFn LoggerFunc = defaultLogger
	logLevel atomic.Int32
)

func SetLogLevel(level LogLevel) {
	if level < LogLevelDebug || level > LogLevelSilent {
		level = LogLevelDebug
	}
	logLevel.Store(int32(level))
}

func logEnabled(level LogLevel) bool {
	return level >= LogLevel(logLevel.Load())
}

func SetLogger(fn LoggerFunc) {
	loggerMu.Lock()
	defer loggerMu.Unlock()
	if fn == nil {
		loggerFn = defaultLogger
		return
	}
	loggerFn = fn
}

func defaultLogger(_ LogLevel, msg string) {
	log.Printf("%s", msg)
}

func logf(level LogLevel, format string, args ...any) {
	if !logEnabled(level) {
		return
	}
	msg := format
	if len(args) != 0 {
		msg = fmt.Sprintf(format, args...)
	}
	loggerMu.RLock()
	fn := loggerFn
	loggerMu.RUnlock()
	fn(level, msg)
}

func debugf(format string, args ...any) {
	logf(LogLevelDebug, format, args...)
}

func infof(format string, args ...any) {
	logf(LogLevelInfo, format, args...)
}

func warnf(format string, args ...any) {
	logf(LogLevelWarn, format, args...)
}

func errorf(format string, args ...any) {
	logf(LogLevelError, format, args...)
}
