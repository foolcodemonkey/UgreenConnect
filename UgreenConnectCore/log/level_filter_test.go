package log

import (
	"fmt"
	"sync/atomic"
	"testing"
)

type countedStringer struct {
	calls atomic.Int32
}

func (s *countedStringer) String() string {
	s.calls.Add(1)
	return "formatted"
}

func TestDisabledDebugLogDoesNotFormatArguments(t *testing.T) {
	original := Level()
	SetLevel(INFO)
	t.Cleanup(func() { SetLevel(original) })

	value := &countedStringer{}
	Debugln("disabled value=%s", fmt.Stringer(value))
	if got := value.calls.Load(); got != 0 {
		t.Fatalf("disabled debug argument formatted %d times", got)
	}
}

func TestEnabledReportsConfiguredThreshold(t *testing.T) {
	original := Level()
	SetLevel(WARNING)
	t.Cleanup(func() { SetLevel(original) })

	if Enabled(DEBUG) || Enabled(INFO) {
		t.Fatal("debug/info should be disabled at warning")
	}
	if !Enabled(WARNING) || !Enabled(ERROR) {
		t.Fatal("warning/error should be enabled at warning")
	}
}
