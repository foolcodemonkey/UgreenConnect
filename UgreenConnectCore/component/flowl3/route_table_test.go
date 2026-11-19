package flowl3

import (
	"context"
	"encoding/binary"
	"net/netip"
	"testing"
)

type routeTableTestWriter struct{}

func (routeTableTestWriter) WriteFlowIPPacket(context.Context, ExitTarget, []byte) error {
	return nil
}

func TestRouteTableMatchesTCPInBothDirections(t *testing.T) {
	table := newRouteTable()
	local := netip.MustParseAddrPort("100.63.1.46:20001")
	remote := netip.MustParseAddrPort("142.250.72.36:443")
	route := Route{
		Exit:   ExitTarget{Code: "US", RouteLabel: 19923216, Generation: 7},
		Writer: routeTableTestWriter{},
	}
	owner, err := table.registerTCP(local, remote, route)
	if err != nil {
		t.Fatalf("register TCP: %v", err)
	}

	outbound := testIPv4TransportPacket(6, local, remote, nil)
	binding, ok := table.lookupOutbound(outbound)
	if !ok || binding.ownerID != owner || binding.route.Exit.Code != "US" {
		t.Fatalf("outbound binding = %+v, ok=%t", binding, ok)
	}

	inbound := testIPv4TransportPacket(6, remote, local, nil)
	binding, ok = table.lookupInbound(inbound)
	if !ok || binding.ownerID != owner || binding.route.Exit.RouteLabel != 19923216 {
		t.Fatalf("inbound binding = %+v, ok=%t", binding, ok)
	}
}

func TestRouteTableRejectsTupleCollision(t *testing.T) {
	table := newRouteTable()
	local := netip.MustParseAddrPort("100.63.1.46:20001")
	remote := netip.MustParseAddrPort("142.250.72.36:443")
	route := Route{Exit: ExitTarget{Code: "US"}, Writer: routeTableTestWriter{}}
	if _, err := table.registerTCP(local, remote, route); err != nil {
		t.Fatalf("first register: %v", err)
	}
	if _, err := table.registerTCP(local, remote, route); err == nil {
		t.Fatal("duplicate tuple unexpectedly registered")
	}
}

func TestRouteTableLearnsUDPRemoteTupleWithoutChangingOwnership(t *testing.T) {
	table := newRouteTable()
	local := netip.MustParseAddrPort("100.63.1.46:20002")
	remote := netip.MustParseAddrPort("8.8.8.8:53")
	route := Route{
		Exit:   ExitTarget{Code: "US", RouteLabel: 19923216, Generation: 7},
		Writer: routeTableTestWriter{},
	}
	owner, err := table.registerUDP(local, route)
	if err != nil {
		t.Fatalf("register UDP: %v", err)
	}

	outbound := testIPv4TransportPacket(17, local, remote, []byte("query"))
	binding, ok := table.lookupOutbound(outbound)
	if !ok || binding.ownerID != owner {
		t.Fatalf("outbound UDP binding = %+v, ok=%t", binding, ok)
	}

	inbound := testIPv4TransportPacket(17, remote, local, []byte("answer"))
	binding, ok = table.lookupInbound(inbound)
	if !ok || binding.ownerID != owner || binding.route.Exit.Code != "US" {
		t.Fatalf("inbound UDP binding = %+v, ok=%t", binding, ok)
	}

	table.removeOwner(owner)
	if _, ok := table.lookupInbound(inbound); ok {
		t.Fatal("removed UDP owner still matches inbound packet")
	}
}

func TestRouteTableKeepsIPv4FragmentsOnTheOwningFlow(t *testing.T) {
	table := newRouteTable()
	local := netip.MustParseAddrPort("100.63.1.46:20002")
	remote := netip.MustParseAddrPort("8.8.8.8:53")
	route := Route{
		Exit:   ExitTarget{Code: "US", RouteLabel: 19923216, Generation: 7},
		Writer: routeTableTestWriter{},
	}
	owner, err := table.registerUDP(local, route)
	if err != nil {
		t.Fatalf("register UDP: %v", err)
	}

	outboundFirst := testIPv4Fragment(17, local, remote, 41, 0, true, true)
	outboundLater := testIPv4Fragment(17, local, remote, 41, 2, false, false)
	for _, packet := range [][]byte{outboundFirst, outboundLater} {
		binding, ok := table.lookupOutbound(packet)
		if !ok || binding.ownerID != owner {
			t.Fatalf("outbound fragment binding = %+v, ok=%t", binding, ok)
		}
	}

	inboundFirst := testIPv4Fragment(17, remote, local, 92, 0, true, true)
	inboundLater := testIPv4Fragment(17, remote, local, 92, 2, false, false)
	for _, packet := range [][]byte{inboundFirst, inboundLater} {
		binding, ok := table.lookupInbound(packet)
		if !ok || binding.ownerID != owner {
			t.Fatalf("inbound fragment binding = %+v, ok=%t", binding, ok)
		}
	}

	table.removeOwner(owner)
	if _, ok := table.lookupOutbound(outboundLater); ok {
		t.Fatal("removed owner still matches outbound fragment")
	}
	if _, ok := table.lookupInbound(inboundLater); ok {
		t.Fatal("removed owner still matches inbound fragment")
	}
}

func testIPv4TransportPacket(protocol uint8, source, destination netip.AddrPort, payload []byte) []byte {
	headerLen := 20
	transportLen := 8
	if protocol == 6 {
		transportLen = 20
	}
	packet := make([]byte, headerLen+transportLen+len(payload))
	packet[0] = 0x45
	binary.BigEndian.PutUint16(packet[2:4], uint16(len(packet)))
	packet[8] = 64
	packet[9] = protocol
	src := source.Addr().As4()
	dst := destination.Addr().As4()
	copy(packet[12:16], src[:])
	copy(packet[16:20], dst[:])
	binary.BigEndian.PutUint16(packet[20:22], source.Port())
	binary.BigEndian.PutUint16(packet[22:24], destination.Port())
	if protocol == 17 {
		binary.BigEndian.PutUint16(packet[24:26], uint16(transportLen+len(payload)))
	}
	copy(packet[headerLen+transportLen:], payload)
	return packet
}

func testIPv4Fragment(protocol uint8, source, destination netip.AddrPort, id, offset uint16, more, includePorts bool) []byte {
	payloadLen := 8
	packet := make([]byte, 20+payloadLen)
	packet[0] = 0x45
	binary.BigEndian.PutUint16(packet[2:4], uint16(len(packet)))
	binary.BigEndian.PutUint16(packet[4:6], id)
	fragment := offset & 0x1fff
	if more {
		fragment |= 0x2000
	}
	binary.BigEndian.PutUint16(packet[6:8], fragment)
	packet[8] = 64
	packet[9] = protocol
	src := source.Addr().As4()
	dst := destination.Addr().As4()
	copy(packet[12:16], src[:])
	copy(packet[16:20], dst[:])
	if includePorts {
		binary.BigEndian.PutUint16(packet[20:22], source.Port())
		binary.BigEndian.PutUint16(packet[22:24], destination.Port())
	}
	return packet
}
