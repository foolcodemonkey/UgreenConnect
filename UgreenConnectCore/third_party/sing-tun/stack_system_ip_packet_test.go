package tun

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/metacubex/sing-tun/internal/gtcpip/header"
	"github.com/metacubex/sing/common/buf"
	M "github.com/metacubex/sing/common/metadata"
	N "github.com/metacubex/sing/common/network"
)

func TestSystemProcessIPv4TCPUsesIPPacketWhenPolicyAllows(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	handler := &ipPacketPolicyTestHandler{useRawIP: true}
	system := newTestSystem(ctx, handler)
	packet := buildSystemTestIPv4TCPPacket(
		netip.MustParseAddr("100.63.1.46"),
		netip.MustParseAddr("142.251.45.138"),
		49152,
		443,
	)

	writeBack, err := system.processIPv4TCP(header.IPv4(packet), header.TCP(header.IPv4(packet).Payload()))
	if err != nil {
		t.Fatalf("process IPv4 TCP: %v", err)
	}
	if writeBack {
		t.Fatal("writeBack = true, want false when raw IPPacket handler consumes packet")
	}
	if handler.ipPacketCount != 1 {
		t.Fatalf("ipPacketCount = %d, want 1", handler.ipPacketCount)
	}
	if got := header.IPv4(packet).DestinationAddr(); got != netip.MustParseAddr("142.251.45.138") {
		t.Fatalf("destination after raw path = %s, want unchanged real IP", got)
	}
}

func TestSystemProcessIPv4TCPUsesNativePathWhenPolicyRejectsRawIP(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	handler := &ipPacketPolicyTestHandler{useRawIP: false}
	system := newTestSystem(ctx, handler)
	destinationIP := netip.MustParseAddr("114.114.114.114")
	sourceIP := netip.MustParseAddr("100.63.1.46")
	packet := buildSystemTestIPv4TCPPacket(sourceIP, destinationIP, 49152, 443)

	writeBack, err := system.processIPv4TCP(header.IPv4(packet), header.TCP(header.IPv4(packet).Payload()))
	if err != nil {
		t.Fatalf("process IPv4 TCP: %v", err)
	}
	if !writeBack {
		t.Fatal("writeBack = false, want native TCP redirect path")
	}
	if handler.ipPacketCount != 0 {
		t.Fatalf("ipPacketCount = %d, want 0", handler.ipPacketCount)
	}
	ipHdr := header.IPv4(packet)
	tcpHdr := header.TCP(ipHdr.Payload())
	if got := ipHdr.SourceAddr(); got != system.inet4NextAddress {
		t.Fatalf("source = %s, want native peer %s", got, system.inet4NextAddress)
	}
	if got := ipHdr.DestinationAddr(); got != system.inet4Address {
		t.Fatalf("destination = %s, want system stack %s", got, system.inet4Address)
	}
	if got := tcpHdr.DestinationPort(); got != system.tcpPort {
		t.Fatalf("destination port = %d, want system listener %d", got, system.tcpPort)
	}
	session := system.tcpNat.LookupBack(tcpHdr.SourcePort())
	if session == nil || session.Source != netip.AddrPortFrom(sourceIP, 49152) || session.Destination != netip.AddrPortFrom(destinationIP, 443) {
		t.Fatalf("native TCP session = %+v", session)
	}

	// A rule reload must not move an established native five-tuple to raw IP.
	handler.useRawIP = true
	nextPacket := buildSystemTestIPv4TCPPacket(sourceIP, destinationIP, 49152, 443)
	writeBack, err = system.processIPv4TCP(header.IPv4(nextPacket), header.TCP(header.IPv4(nextPacket).Payload()))
	if err != nil {
		t.Fatalf("process established native IPv4 TCP: %v", err)
	}
	if !writeBack || handler.ipPacketCount != 0 {
		t.Fatalf("established native flow writeBack=%v rawPackets=%d, want true/0", writeBack, handler.ipPacketCount)
	}

	// A genuinely new five-tuple still observes the new raw-IP policy.
	newFlowPacket := buildSystemTestIPv4TCPPacket(sourceIP, destinationIP, 49153, 443)
	writeBack, err = system.processIPv4TCP(header.IPv4(newFlowPacket), header.TCP(header.IPv4(newFlowPacket).Payload()))
	if err != nil {
		t.Fatalf("process new raw IPv4 TCP: %v", err)
	}
	if writeBack || handler.ipPacketCount != 1 {
		t.Fatalf("new flow writeBack=%v rawPackets=%d, want false/1", writeBack, handler.ipPacketCount)
	}
}

func TestSystemProcessIPv4TCPNativeReturnBypassesRawPolicy(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	handler := &ipPacketPolicyTestHandler{}
	system := newTestSystem(ctx, handler)
	sourceIP := netip.MustParseAddr("100.63.1.46")
	destinationIP := netip.MustParseAddr("114.114.114.114")
	request := buildSystemTestIPv4TCPPacket(sourceIP, destinationIP, 49152, 443)
	if _, err := system.processIPv4TCP(header.IPv4(request), header.TCP(header.IPv4(request).Payload())); err != nil {
		t.Fatalf("create native session: %v", err)
	}
	natPort := header.TCP(header.IPv4(request).Payload()).SourcePort()

	handler.useRawIP = true
	response := buildSystemTestIPv4TCPPacket(system.inet4Address, system.inet4NextAddress, system.tcpPort, natPort)
	writeBack, err := system.processIPv4TCP(header.IPv4(response), header.TCP(header.IPv4(response).Payload()))
	if err != nil {
		t.Fatalf("process native return: %v", err)
	}
	if !writeBack || handler.ipPacketCount != 0 {
		t.Fatalf("native return writeBack=%v rawPackets=%d, want true/0", writeBack, handler.ipPacketCount)
	}
	ipHdr := header.IPv4(response)
	tcpHdr := header.TCP(ipHdr.Payload())
	if ipHdr.SourceAddr() != destinationIP || tcpHdr.SourcePort() != 443 || ipHdr.DestinationAddr() != sourceIP || tcpHdr.DestinationPort() != 49152 {
		t.Fatalf("native return rewritten to %s:%d -> %s:%d", ipHdr.SourceAddr(), tcpHdr.SourcePort(), ipHdr.DestinationAddr(), tcpHdr.DestinationPort())
	}
}

func newTestSystem(ctx context.Context, handler Handler) *System {
	return &System{
		ctx:               ctx,
		handler:           handler,
		inet4Address:      netip.MustParseAddr("100.63.1.46"),
		inet4NextAddress:  netip.MustParseAddr("100.63.1.47"),
		tcpPort:           12345,
		tcpNat:            NewNat(ctx, time.Minute),
		txChecksumOffload: true,
	}
}

func buildSystemTestIPv4TCPPacket(srcIP, dstIP netip.Addr, srcPort, dstPort uint16) []byte {
	packet := make([]byte, header.IPv4MinimumSize+header.TCPMinimumSize)
	packet[0] = 0x45
	binary.BigEndian.PutUint16(packet[2:4], uint16(len(packet)))
	packet[8] = 64
	packet[9] = uint8(header.TCPProtocolNumber)
	copy(packet[12:16], srcIP.AsSlice())
	copy(packet[16:20], dstIP.AsSlice())
	binary.BigEndian.PutUint16(packet[20:22], srcPort)
	binary.BigEndian.PutUint16(packet[22:24], dstPort)
	packet[32] = 0x50
	return packet
}

type ipPacketPolicyTestHandler struct {
	ipPacketCount int
	useRawIP      bool
}

func (h *ipPacketPolicyTestHandler) ShouldHandleIPPacket(ctx context.Context, metadata M.Metadata) bool {
	_ = ctx
	_ = metadata
	return h.useRawIP
}

func (h *ipPacketPolicyTestHandler) NewIPPacket(ctx context.Context, packet []byte, metadata M.Metadata) {
	_ = ctx
	_ = packet
	_ = metadata
	h.ipPacketCount++
}

func (h *ipPacketPolicyTestHandler) PrepareConnection(network string, source M.Socksaddr, destination M.Socksaddr, routeContext DirectRouteContext, timeout time.Duration) (DirectRouteDestination, error) {
	_ = network
	_ = source
	_ = destination
	_ = routeContext
	_ = timeout
	return nil, nil
}

func (h *ipPacketPolicyTestHandler) NewConnection(ctx context.Context, conn net.Conn, metadata M.Metadata) error {
	_ = ctx
	_ = conn
	_ = metadata
	return nil
}

func (h *ipPacketPolicyTestHandler) NewPacket(ctx context.Context, key netip.AddrPort, buffer *buf.Buffer, metadata M.Metadata, init func(natConn N.PacketConn) N.PacketWriter) {
	_ = ctx
	_ = key
	_ = buffer
	_ = metadata
	_ = init
}

func (h *ipPacketPolicyTestHandler) NewError(ctx context.Context, err error) {
	_ = ctx
	_ = err
}
