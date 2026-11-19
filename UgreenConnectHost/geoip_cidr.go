package main

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"

	maxminddb "github.com/oschwald/maxminddb-golang"
)

type cnCIDRCacheEntry struct {
	size    int64
	modTime int64
	cidrs   []string
}

var cnCIDRCache struct {
	sync.Mutex
	entries map[string]cnCIDRCacheEntry
}

func loadCachedCNCIDRsFromGeoIPMetaDB(path string) ([]string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	cnCIDRCache.Lock()
	if entry, ok := cnCIDRCache.entries[path]; ok && entry.size == info.Size() && entry.modTime == info.ModTime().UnixNano() {
		out := append([]string(nil), entry.cidrs...)
		cnCIDRCache.Unlock()
		return out, nil
	}
	cnCIDRCache.Unlock()

	cidrs, err := loadCNCIDRsFromGeoIPMetaDB(path)
	if err != nil {
		return nil, err
	}
	cnCIDRCache.Lock()
	if cnCIDRCache.entries == nil {
		cnCIDRCache.entries = make(map[string]cnCIDRCacheEntry)
	}
	cnCIDRCache.entries[path] = cnCIDRCacheEntry{size: info.Size(), modTime: info.ModTime().UnixNano(), cidrs: append([]string(nil), cidrs...)}
	cnCIDRCache.Unlock()
	return cidrs, nil
}

// loadCNCIDRsFromGeoIPMetaDB opens path (a MaxMind-format .metadb file)
// and returns all IPv4/IPv6 prefixes whose country code is "CN".
//
// Three record formats are handled:
//   - MaxMind GeoIP2-Country: nested struct with Country.IsoCode
//   - sing-box single-string: each record is a plain country-code string
//   - mihomo metaV0: each record is a country-code string or []any of strings
func loadCNCIDRsFromGeoIPMetaDB(path string) ([]string, error) {
	db, err := maxminddb.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer db.Close()

	dbType := strings.ToLower(strings.TrimSpace(db.Metadata.DatabaseType))
	if strings.Contains(dbType, "country") ||
		strings.Contains(dbType, "geoip2") ||
		strings.Contains(dbType, "geolite2") {
		return extractCNCIDRsGeoIP2Country(db)
	}
	// sing-box / metaV0 / unknown — try string/any variants
	return extractCNCIDRsStringOrAny(db)
}

// extractCNCIDRsGeoIP2Country handles the standard MaxMind GeoIP2-Country
// format where each record carries a nested country.iso_code field.
func extractCNCIDRsGeoIP2Country(db *maxminddb.Reader) ([]string, error) {
	type countryRecord struct {
		Country struct {
			IsoCode string `maxminddb:"iso_code"`
		} `maxminddb:"country"`
	}
	var out []string
	networks := db.Networks(maxminddb.SkipAliasedNetworks)
	for networks.Next() {
		var r countryRecord
		ipNet, err := networks.Network(&r)
		if err != nil || !strings.EqualFold(r.Country.IsoCode, "CN") {
			continue
		}
		if p, ok := ipNetToPrefix(ipNet); ok {
			out = append(out, p.String())
		}
	}
	return uniqueStrings(out), networks.Err()
}

// extractCNCIDRsStringOrAny handles sing-box (plain string per record) and
// mihomo metaV0 (string or []any per record) database formats.
func extractCNCIDRsStringOrAny(db *maxminddb.Reader) ([]string, error) {
	var out []string
	networks := db.Networks(maxminddb.SkipAliasedNetworks)
	for networks.Next() {
		var record any
		ipNet, err := networks.Network(&record)
		if err != nil {
			continue
		}
		if !isCNRecord(record) {
			continue
		}
		if p, ok := ipNetToPrefix(ipNet); ok {
			out = append(out, p.String())
		}
	}
	return uniqueStrings(out), networks.Err()
}

// isCNRecord returns true when record represents the country code "CN".
// Supports plain string and []any (mihomo metaV0) shapes.
func isCNRecord(record any) bool {
	switch v := record.(type) {
	case string:
		return strings.EqualFold(v, "CN")
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && strings.EqualFold(s, "CN") {
				return true
			}
		}
	}
	return false
}

// ipNetToPrefix converts a *net.IPNet (returned by maxminddb) to a
// netip.Prefix, unmapping any IPv4-in-IPv6 addresses.
func ipNetToPrefix(n *net.IPNet) (netip.Prefix, bool) {
	if n == nil {
		return netip.Prefix{}, false
	}
	addr, ok := netip.AddrFromSlice(n.IP)
	if !ok {
		return netip.Prefix{}, false
	}
	ones, _ := n.Mask.Size()
	p := netip.PrefixFrom(addr.Unmap(), ones)
	return p, p.IsValid()
}
