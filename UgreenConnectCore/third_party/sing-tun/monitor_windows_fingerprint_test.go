package tun

import (
	"net/netip"
	"testing"
)

func TestWindowsPhysicalNetworkFingerprintIsStableAndSensitive(t *testing.T) {
	addressesA := []netip.Prefix{
		netip.MustParsePrefix("192.168.130.66/24"),
		netip.MustParsePrefix("fe80::1/64"),
	}
	dnsA := []netip.Addr{netip.MustParseAddr("223.5.5.5"), netip.MustParseAddr("1.1.1.1")}
	base := windowsPhysicalNetworkFingerprint(12, addressesA, netip.MustParseAddr("192.168.130.250"), dnsA)

	reordered := windowsPhysicalNetworkFingerprint(12,
		[]netip.Prefix{addressesA[1], addressesA[0]},
		netip.MustParseAddr("192.168.130.250"),
		[]netip.Addr{dnsA[1], dnsA[0]},
	)
	if base != reordered {
		t.Fatalf("fingerprint changed after address/DNS reorder: %q != %q", base, reordered)
	}

	for name, changed := range map[string]string{
		"interface": windowsPhysicalNetworkFingerprint(13, addressesA, netip.MustParseAddr("192.168.130.250"), dnsA),
		"address":   windowsPhysicalNetworkFingerprint(12, []netip.Prefix{netip.MustParsePrefix("192.168.130.67/24")}, netip.MustParseAddr("192.168.130.250"), dnsA),
		"gateway":   windowsPhysicalNetworkFingerprint(12, addressesA, netip.MustParseAddr("192.168.130.1"), dnsA),
		"dns":       windowsPhysicalNetworkFingerprint(12, addressesA, netip.MustParseAddr("192.168.130.250"), []netip.Addr{netip.MustParseAddr("8.8.8.8")}),
	} {
		if base == changed {
			t.Errorf("%s change did not alter physical network fingerprint", name)
		}
	}
}
