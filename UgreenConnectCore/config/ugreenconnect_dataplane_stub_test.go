//go:build !with_gvisor

package config

import (
	"errors"
	"testing"

	"github.com/metacubex/mihomo/component/flowl3"
)

func TestParseUgreenConnectDataplaneFailsWithoutGVisor(t *testing.T) {
	_, err := parseUgreenConnectDataplane(RawUgreenConnectDataplane{
		SchemaVersion: 1,
		Mode:          "flow_over_l3",
	})
	if !errors.Is(err, flowl3.ErrNotAvailable) {
		t.Fatalf("parse error = %v, want %v", err, flowl3.ErrNotAvailable)
	}
}
