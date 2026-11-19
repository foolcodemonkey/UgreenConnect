package flowl3

import (
	"net/netip"
	"testing"
)

func TestNormalizeConfigAppliesConservativeDefaults(t *testing.T) {
	cfg, err := normalizeConfig(Config{
		LocalIPv4: netip.MustParsePrefix("100.63.1.46/32"),
	})
	if err != nil {
		t.Fatalf("normalize config: %v", err)
	}
	if cfg.MTU != 1400 {
		t.Fatalf("MTU = %d, want 1400", cfg.MTU)
	}
	if cfg.PacketQueueSize != 1024 {
		t.Fatalf("PacketQueueSize = %d, want 1024", cfg.PacketQueueSize)
	}
	if cfg.EphemeralPortStart != 20000 || cfg.EphemeralPortEnd != 29999 {
		t.Fatalf("ephemeral range = %d-%d, want 20000-29999", cfg.EphemeralPortStart, cfg.EphemeralPortEnd)
	}
	if cfg.TCPTombstoneSeconds != 120 || cfg.UDPIdleSeconds != 60 {
		t.Fatalf("cleanup defaults = tcp:%d udp:%d, want 120/60", cfg.TCPTombstoneSeconds, cfg.UDPIdleSeconds)
	}
}

func TestNormalizeConfigRejectsInvalidIPv4AndPortRange(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
	}{
		{
			name: "missing address",
			cfg:  Config{},
		},
		{
			name: "ipv6 address",
			cfg:  Config{LocalIPv4: netip.MustParsePrefix("fd00::1/128")},
		},
		{
			name: "network instead of host",
			cfg:  Config{LocalIPv4: netip.MustParsePrefix("100.63.1.0/24")},
		},
		{
			name: "reversed port range",
			cfg: Config{
				LocalIPv4:          netip.MustParsePrefix("100.63.1.46/32"),
				EphemeralPortStart: 30000,
				EphemeralPortEnd:   20000,
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := normalizeConfig(test.cfg); err == nil {
				t.Fatal("normalize config unexpectedly succeeded")
			}
		})
	}
}
