//go:build windows

package physicalnet

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	ipUnicastIF   = 31
	ipv6UnicastIF = 31
)

var virtualAddressPrefixes = []netip.Prefix{
	netip.MustParsePrefix("100.63.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
}

func ConfigureDialer(dialer *net.Dialer) {
	if dialer == nil {
		return
	}
	previous := dialer.ControlContext
	dialer.ControlContext = func(ctx context.Context, network, address string, raw syscall.RawConn) error {
		if previous != nil {
			if err := previous(ctx, network, address, raw); err != nil {
				return err
			}
		}
		family, local := socketFamily(network, address)
		if local {
			return nil
		}
		candidate, err := currentPhysicalRoute(family)
		if err != nil {
			return err
		}
		return bindRawConn(raw, family, candidate.interfaceIndex)
	}
}

func ValidateConn(conn net.Conn) error {
	if conn == nil || isLoopbackAddr(conn.RemoteAddr()) {
		return nil
	}
	localIP := addrIP(conn.LocalAddr())
	if !localIP.IsValid() {
		_ = conn.Close()
		return fmt.Errorf("physical bypass has invalid local address %v", conn.LocalAddr())
	}
	for _, prefix := range virtualAddressPrefixes {
		if prefix.Contains(localIP.Unmap()) {
			_ = conn.Close()
			return fmt.Errorf("physical bypass invariant failed: local address %s is virtual", localIP)
		}
	}
	return nil
}

func currentPhysicalRoute(family uint16) (routeCandidate, error) {
	var table *windows.MibIpForwardTable2
	if err := windows.GetIpForwardTable2(family, &table); err != nil {
		return routeCandidate{}, fmt.Errorf("read Windows route table: %w", err)
	}
	if table == nil {
		return routeCandidate{}, errors.New("read Windows route table: empty table")
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))

	candidates := make([]routeCandidate, 0, table.NumEntries)
	for _, row := range table.Rows() {
		if row.DestinationPrefix.PrefixLength != 0 {
			continue
		}
		metric := uint64(row.Metric)
		var interfaceRow windows.MibIpInterfaceRow
		interfaceRow.Family = family
		interfaceRow.InterfaceLuid = row.InterfaceLuid
		interfaceRow.InterfaceIndex = row.InterfaceIndex
		if err := windows.GetIpInterfaceEntry(&interfaceRow); err == nil {
			metric += uint64(interfaceRow.Metric)
		}
		candidates = append(candidates, routeCandidate{
			interfaceIndex: row.InterfaceIndex,
			metric:         metric,
			virtual:        isVirtualInterface(row.InterfaceIndex),
		})
	}
	candidate, err := selectPhysicalRoute(candidates)
	if err != nil {
		return routeCandidate{}, fmt.Errorf("select Windows physical route: %w", err)
	}
	return candidate, nil
}

func isVirtualInterface(index uint32) bool {
	iface, err := net.InterfaceByIndex(int(index))
	if err != nil || iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
		return true
	}
	name := strings.ToLower(strings.TrimSpace(iface.Name))
	for _, marker := range []string{"meta", "wintun", "wireguard", "tailscale", "zerotier", "loopback", "tunnel"} {
		if strings.Contains(name, marker) {
			return true
		}
	}
	addrs, _ := iface.Addrs()
	for _, raw := range addrs {
		value := raw.String()
		if host, _, err := net.SplitHostPort(value); err == nil {
			value = host
		} else if slash := strings.IndexByte(value, '/'); slash >= 0 {
			value = value[:slash]
		}
		addr, err := netip.ParseAddr(strings.Trim(value, "[]"))
		if err != nil {
			continue
		}
		for _, prefix := range virtualAddressPrefixes {
			if prefix.Contains(addr.Unmap()) {
				return true
			}
		}
	}
	return false
}

func socketFamily(network, address string) (uint16, bool) {
	host, _, err := net.SplitHostPort(address)
	if err == nil {
		if addr, parseErr := netip.ParseAddr(strings.Trim(host, "[]")); parseErr == nil {
			if addr.IsLoopback() {
				return windows.AF_UNSPEC, true
			}
			if addr.Is6() {
				return windows.AF_INET6, false
			}
			return windows.AF_INET, false
		}
	}
	if strings.HasSuffix(network, "6") {
		return windows.AF_INET6, false
	}
	return windows.AF_INET, false
}

func bindRawConn(raw syscall.RawConn, family uint16, interfaceIndex uint32) error {
	var bindErr error
	if err := raw.Control(func(fd uintptr) {
		handle := windows.Handle(fd)
		if family == windows.AF_INET6 {
			bindErr = windows.SetsockoptInt(handle, windows.IPPROTO_IPV6, ipv6UnicastIF, int(interfaceIndex))
			return
		}
		var encoded [4]byte
		binary.BigEndian.PutUint32(encoded[:], interfaceIndex)
		value := *(*uint32)(unsafe.Pointer(&encoded[0]))
		bindErr = windows.SetsockoptInt(handle, windows.IPPROTO_IP, ipUnicastIF, int(value))
	}); err != nil {
		return err
	}
	if bindErr != nil {
		return fmt.Errorf("bind socket to physical interface %d: %w", interfaceIndex, bindErr)
	}
	return nil
}

func addrIP(addr net.Addr) netip.Addr {
	if addr == nil {
		return netip.Addr{}
	}
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return netip.Addr{}
	}
	ip, _ := netip.ParseAddr(strings.Trim(host, "[]"))
	return ip
}

func isLoopbackAddr(addr net.Addr) bool {
	return addrIP(addr).IsLoopback()
}
