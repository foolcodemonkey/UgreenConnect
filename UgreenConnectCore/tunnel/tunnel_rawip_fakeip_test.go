package tunnel

import (
	"encoding/binary"
	"net/netip"
	"strings"
	"testing"

	"github.com/metacubex/mihomo/component/resolver"
	C "github.com/metacubex/mihomo/constant"
)

func TestPrepareRawIPMetadataRestoresFakeIPDomain(t *testing.T) {
	fakeIP := netip.MustParseAddr("198.18.0.4")

	origMapper := resolver.DefaultHostMapper
	resolver.DefaultHostMapper = fakeIPTestMapper{ip: fakeIP, host: "www.google.com"}
	defer func() { resolver.DefaultHostMapper = origMapper }()

	metadata := &C.Metadata{
		NetWork: C.TCP,
		Type:    C.TUN,
		SrcIP:   netip.MustParseAddr("100.63.1.46"),
		SrcPort: 49152,
		DstIP:   fakeIP,
		DstPort: 443,
	}
	flowMetadata, err := prepareRawIPMetadata(metadata)
	if err != nil {
		t.Fatalf("prepare raw-ip metadata: %v", err)
	}

	if flowMetadata.Host != "www.google.com" {
		t.Fatalf("flow metadata host = %q, want www.google.com", flowMetadata.Host)
	}
	if flowMetadata.DstIP.IsValid() {
		t.Fatalf("flow metadata dst ip = %s, want cleared fake-ip", flowMetadata.DstIP)
	}
	if flowMetadata.DNSMode != C.DNSFakeIP {
		t.Fatalf("flow metadata DNS mode = %s, want fake-ip", flowMetadata.DNSMode)
	}
	if metadata.Host != "" || metadata.DstIP != fakeIP {
		t.Fatalf("original metadata mutated: host=%q dst=%s", metadata.Host, metadata.DstIP)
	}
}

func TestPrepareRawIPPacketForWriteRejectsFakeIPRawIP(t *testing.T) {
	fakeIP := netip.MustParseAddr("198.18.0.4")
	localIP := netip.MustParseAddr("100.63.1.46")

	origMapper := resolver.DefaultHostMapper
	resolver.DefaultHostMapper = fakeIPTestMapper{ip: fakeIP, host: "www.google.com"}
	defer func() { resolver.DefaultHostMapper = origMapper }()

	metadata := &C.Metadata{
		NetWork: C.TCP,
		Type:    C.TUN,
		SrcIP:   localIP,
		SrcPort: 49152,
		DstPort: 443,
		Host:    "www.google.com",
		DNSMode: C.DNSFakeIP,
	}
	originalPacket := buildTestIPv4TCPPacket(localIP, fakeIP, 49152, 443)

	dialMetadata, rewrittenPacket, err := prepareRawIPPacketForWrite(metadata, originalPacket)
	if err == nil {
		t.Fatal("prepare raw-ip packet for write succeeded, want fake-ip rejection")
	}
	if !strings.Contains(err.Error(), "fake-ip packet rejected from raw-ip dataplane") {
		t.Fatalf("error = %v, want fake-ip raw-ip rejection", err)
	}
	if dialMetadata != nil {
		t.Fatalf("dial metadata = %#v, want nil on fake-ip raw-ip rejection", dialMetadata)
	}
	if got := testIPv4Dst(rewrittenPacket); got != fakeIP {
		t.Fatalf("returned packet dst = %s, want original fake-ip %s", got, fakeIP)
	}
	if got := testIPv4Dst(originalPacket); got != fakeIP {
		t.Fatalf("original packet mutated dst = %s, want %s", got, fakeIP)
	}
}

func TestPrepareRawIPPacketForWriteAllowsRealIPv6RawIP(t *testing.T) {
	dstIP := netip.MustParseAddr("2001:4860:4860::8888")
	packet := buildTestIPv6Packet(netip.MustParseAddr("fd00::1"), dstIP)
	metadata := &C.Metadata{
		NetWork: C.TCP,
		Type:    C.TUN,
		SrcIP:   netip.MustParseAddr("fd00::1"),
		SrcPort: 49152,
		DstIP:   dstIP,
		DstPort: 443,
	}

	dialMetadata, outboundPacket, err := prepareRawIPPacketForWrite(metadata, packet)
	if err != nil {
		t.Fatalf("prepare raw-ip packet for write: %v", err)
	}
	if dialMetadata == nil || dialMetadata.DstIP != dstIP {
		t.Fatalf("dial metadata dst = %#v, want %s", dialMetadata, dstIP)
	}
	if &outboundPacket[0] != &packet[0] {
		t.Fatal("real IPv6 raw-ip packet should be passed through without copy/rewrite")
	}
}

func buildTestIPv4TCPPacket(srcIP, dstIP netip.Addr, srcPort, dstPort uint16) []byte {
	pkt := make([]byte, 40)
	pkt[0] = 0x45
	binary.BigEndian.PutUint16(pkt[2:4], uint16(len(pkt)))
	pkt[8] = 64
	pkt[9] = 6
	copy(pkt[12:16], srcIP.AsSlice())
	copy(pkt[16:20], dstIP.AsSlice())
	binary.BigEndian.PutUint16(pkt[20:22], srcPort)
	binary.BigEndian.PutUint16(pkt[22:24], dstPort)
	binary.BigEndian.PutUint16(pkt[10:12], rawIPChecksum(pkt[:20]))
	binary.BigEndian.PutUint16(pkt[36:38], rawIPIPv4TransportChecksum(pkt, 20, 6))
	return pkt
}

func buildTestIPv6Packet(srcIP, dstIP netip.Addr) []byte {
	pkt := make([]byte, 40)
	pkt[0] = 0x60
	copy(pkt[8:24], srcIP.AsSlice())
	copy(pkt[24:40], dstIP.AsSlice())
	return pkt
}

func testIPv4Src(pkt []byte) netip.Addr {
	addr, _ := netip.AddrFromSlice(pkt[12:16])
	return addr.Unmap()
}

func testIPv4Dst(pkt []byte) netip.Addr {
	addr, _ := netip.AddrFromSlice(pkt[16:20])
	return addr.Unmap()
}

type fakeIPTestMapper struct {
	ip   netip.Addr
	host string
}

func (m fakeIPTestMapper) FakeIPEnabled() bool { return true }

func (m fakeIPTestMapper) MappingEnabled() bool { return true }

func (m fakeIPTestMapper) IsFakeIP(ip netip.Addr) bool { return ip == m.ip }

func (m fakeIPTestMapper) IsFakeBroadcastIP(ip netip.Addr) bool { return false }

func (m fakeIPTestMapper) IsExistFakeIP(ip netip.Addr) bool { return ip == m.ip }

func (m fakeIPTestMapper) FindHostByIP(ip netip.Addr) (string, bool) {
	if ip == m.ip {
		return m.host, true
	}
	return "", false
}

func (m fakeIPTestMapper) FlushFakeIP() error { return nil }

func (m fakeIPTestMapper) InsertHostByIP(ip netip.Addr, host string) {}

func (m fakeIPTestMapper) StoreFakePoolState() {}
