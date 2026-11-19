//go:build !with_gvisor

package flowl3

import (
	"errors"
	"net/netip"
	"testing"
)

func TestAcquireFailsClosedWithoutGVisor(t *testing.T) {
	if Available() {
		t.Fatal("flow-l3 unexpectedly available without with_gvisor")
	}
	_, err := Acquire(Config{LocalIPv4: netip.MustParsePrefix("100.63.1.46/32")})
	if !errors.Is(err, ErrNotAvailable) {
		t.Fatalf("Acquire error = %v, want %v", err, ErrNotAvailable)
	}
}
