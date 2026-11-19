package log

import (
	"context"
	"fmt"

	L "github.com/metacubex/sing/common/logger"
)

type singLogger struct{}

func writeSingLog(level LogLevel, args ...any) {
	if !Enabled(level) {
		return
	}
	message := fmt.Sprint(args...)
	switch level {
	case DEBUG:
		Debugln("%s", message)
	case INFO:
		Infoln("%s", message)
	case WARNING:
		Warnln("%s", message)
	default:
		Errorln("%s", message)
	}
}

func (l singLogger) TraceContext(ctx context.Context, args ...any) {
	writeSingLog(DEBUG, args...)
}

func (l singLogger) DebugContext(ctx context.Context, args ...any) {
	writeSingLog(DEBUG, args...)
}

func (l singLogger) InfoContext(ctx context.Context, args ...any) {
	writeSingLog(INFO, args...)
}

func (l singLogger) WarnContext(ctx context.Context, args ...any) {
	writeSingLog(WARNING, args...)
}

func (l singLogger) ErrorContext(ctx context.Context, args ...any) {
	writeSingLog(ERROR, args...)
}

func (l singLogger) FatalContext(ctx context.Context, args ...any) {
	Fatalln("%s", fmt.Sprint(args...))
}

func (l singLogger) PanicContext(ctx context.Context, args ...any) {
	Fatalln("%s", fmt.Sprint(args...))
}

func (l singLogger) Trace(args ...any) {
	writeSingLog(DEBUG, args...)
}

func (l singLogger) Debug(args ...any) {
	writeSingLog(DEBUG, args...)
}

func (l singLogger) Info(args ...any) {
	writeSingLog(INFO, args...)
}

func (l singLogger) Warn(args ...any) {
	writeSingLog(WARNING, args...)
}

func (l singLogger) Error(args ...any) {
	writeSingLog(ERROR, args...)
}

func (l singLogger) Fatal(args ...any) {
	Fatalln("%s", fmt.Sprint(args...))
}

func (l singLogger) Panic(args ...any) {
	Fatalln("%s", fmt.Sprint(args...))
}

type singInfoToDebugLogger struct {
	singLogger
}

func (l singInfoToDebugLogger) InfoContext(ctx context.Context, args ...any) {
	writeSingLog(DEBUG, args...)
}

func (l singInfoToDebugLogger) Info(args ...any) {
	writeSingLog(DEBUG, args...)
}

var SingLogger L.ContextLogger = singLogger{}
var SingInfoToDebugLogger L.ContextLogger = singInfoToDebugLogger{}
