package sing_tun

import (
	"net"
	"net/netip"
	"testing"
	"time"

	tun "github.com/metacubex/sing-tun"
	"github.com/metacubex/sing/common/control"
)

func TestUgreenConnectRoutePlanRecoveryBarrier(t *testing.T) {
	changedAt := time.Now()
	tests := []struct {
		name        string
		status      tun.UgreenConnectRoutePlanStatus
		wantSettled bool
		wantReady   bool
	}{
		{name: "disabled", status: tun.UgreenConnectRoutePlanStatus{State: "DISABLED"}, wantSettled: true, wantReady: true},
		{name: "unsupported", status: tun.UgreenConnectRoutePlanStatus{State: "UNSUPPORTED"}, wantSettled: true, wantReady: true},
		{name: "applying", status: tun.UgreenConnectRoutePlanStatus{State: "APPLYING", UpdatedAt: changedAt.Add(time.Millisecond)}},
		{name: "stale ready", status: tun.UgreenConnectRoutePlanStatus{State: "READY", UpdatedAt: changedAt.Add(-time.Millisecond)}},
		{name: "new ready", status: tun.UgreenConnectRoutePlanStatus{State: "READY", UpdatedAt: changedAt.Add(time.Millisecond)}, wantSettled: true, wantReady: true},
		{name: "new failed", status: tun.UgreenConnectRoutePlanStatus{State: "FAILED", UpdatedAt: changedAt.Add(time.Millisecond)}, wantSettled: true, wantReady: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			settled, ready := ugreenConnectRoutePlanRecoveryBarrier(tt.status, changedAt)
			if settled != tt.wantSettled || ready != tt.wantReady {
				t.Fatalf("barrier=(%t,%t) want (%t,%t)", settled, ready, tt.wantSettled, tt.wantReady)
			}
		})
	}
}

func TestGLXNetworkEgressFromInterface(t *testing.T) {
	observedAt := time.Now()
	status := tun.UgreenConnectRoutePlanStatus{State: "READY", Version: "route-v3"}
	physical := &control.Interface{
		Index: 10,
		Name:  "WLAN",
		Flags: net.FlagUp,
		Addresses: []netip.Prefix{
			netip.MustParsePrefix("192.168.130.66/24"),
			netip.MustParsePrefix("fe80::1/64"),
		},
	}

	egress := glxNetworkEgressFromInterface(physical, "Meta", status, observedAt)
	if egress.InterfaceName != "WLAN" || egress.InterfaceIndex != 10 {
		t.Fatalf("egress interface=%s/%d want WLAN/10", egress.InterfaceName, egress.InterfaceIndex)
	}
	if egress.TunInterface != "Meta" || egress.RoutePlanState != "READY" || egress.RoutePlanVersion != "route-v3" {
		t.Fatalf("unexpected egress metadata: %+v", egress)
	}
	if len(egress.Addresses) != 2 || egress.Addresses[0] != netip.MustParseAddr("192.168.130.66") {
		t.Fatalf("egress addresses=%v", egress.Addresses)
	}
}
