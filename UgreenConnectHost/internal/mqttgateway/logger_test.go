package mqttgateway

import (
	"fmt"
	"sync/atomic"
	"testing"
)

type countedStringer struct {
	calls *atomic.Int32
}

func (s countedStringer) String() string {
	s.calls.Add(1)
	return "formatted"
}

func TestLogLevelSkipsDisabledFormatting(t *testing.T) {
	SetLogLevel(LogLevelInfo)
	t.Cleanup(func() {
		SetLogLevel(LogLevelDebug)
		SetLogger(nil)
	})

	var delivered atomic.Int32
	SetLogger(func(LogLevel, string) {
		delivered.Add(1)
	})
	var formatted atomic.Int32
	value := countedStringer{calls: &formatted}

	debugf("debug %s", value)
	if got := formatted.Load(); got != 0 {
		t.Fatalf("disabled debug formatting calls = %d", got)
	}
	if got := delivered.Load(); got != 0 {
		t.Fatalf("disabled debug deliveries = %d", got)
	}

	infof("info %s", value)
	if got := formatted.Load(); got != 1 {
		t.Fatalf("enabled info formatting calls = %d", got)
	}
	if got := delivered.Load(); got != 1 {
		t.Fatalf("enabled info deliveries = %d", got)
	}
}

func TestLogLevelSilentDisablesAllFormatting(t *testing.T) {
	SetLogLevel(LogLevelSilent)
	t.Cleanup(func() { SetLogLevel(LogLevelDebug) })
	var calls atomic.Int32
	errorf("error %s", countedStringer{calls: &calls})
	if got := calls.Load(); got != 0 {
		t.Fatalf("silent formatting calls = %d", got)
	}
}

var _ fmt.Stringer = countedStringer{}
