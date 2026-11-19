package main

import (
	"net/netip"
	"testing"
)

func TestLoadCNCIDRsFromGeoIPMetaDB(t *testing.T) {
	candidates := []string{
		`C:\Program Files\UgreenConnect\config\geoip.metadb`,
		`C:\Users\27786\AppData\Local\UgreenConnect\app\geoip.metadb`,
	}
	var path string
	for _, c := range candidates {
		if ok, _, _ := geoIPMetaDBHealth(c); ok {
			path = c
			break
		}
	}
	if path == "" {
		t.Skip("no geoip.metadb found; skipping")
	}

	cidrs, err := loadCNCIDRsFromGeoIPMetaDB(path)
	if err != nil {
		t.Fatalf("loadCNCIDRsFromGeoIPMetaDB(%q) error: %v", path, err)
	}
	if len(cidrs) == 0 {
		t.Fatalf("no CN CIDRs extracted from %s", path)
	}
	t.Logf("extracted %d CN CIDRs from %s (sample: %v)", len(cidrs), path, cidrs[:min(5, len(cidrs))])

	// Sanity: every entry must parse as a valid prefix.
	for _, cidr := range cidrs {
		p, err := netip.ParsePrefix(cidr)
		if err != nil {
			t.Errorf("invalid prefix %q: %v", cidr, err)
		}
		if !p.IsValid() {
			t.Errorf("prefix %q is not valid", cidr)
		}
	}

	// Sanity: known Chinese IP (114.114.114.114) must be covered.
	target, _ := netip.ParseAddr("114.114.114.114")
	found := false
	for _, cidr := range cidrs {
		p, _ := netip.ParsePrefix(cidr)
		if p.Contains(target) {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("114.114.114.114 (known CN IP) not covered by extracted CN CIDRs")
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
