package tunnel

import (
	"encoding/binary"
	"net/netip"
	"testing"
)

func TestInboundRawIPPrefersFlowL3BeforeTunWriteBack(t *testing.T) {
	originalFlowInject := flowL3InjectInbound
	defer func() {
		flowL3InjectInbound = originalFlowInject
		RegisterRawIPPacketWriteBack(nil)
	}()

	flowCalls := 0
	tunCalls := 0
	flowL3InjectInbound = func(packet []byte) bool {
		flowCalls++
		return len(packet) == 4
	}
	RegisterRawIPPacketWriteBack(func([]byte) error {
		tunCalls++
		return nil
	})

	handleInboundRawIPPacket([]byte{0x45, 0, 0, 0})
	if flowCalls != 1 {
		t.Fatalf("flow-l3 inject calls = %d, want 1", flowCalls)
	}
	if tunCalls != 0 {
		t.Fatalf("TUN writeback calls = %d, want 0", tunCalls)
	}
}

func TestInboundUnknownTCPIsNotInjectedIntoTun(t *testing.T) {
	originalFlowInject := flowL3InjectInbound
	defer func() {
		flowL3InjectInbound = originalFlowInject
		RegisterRawIPPacketWriteBack(nil)
	}()
	flowL3InjectInbound = func([]byte) bool { return false }
	tunCalls := 0
	RegisterRawIPPacketWriteBack(func([]byte) error {
		tunCalls++
		return nil
	})

	packet := testRawIPTCPPacket(
		netip.MustParseAddrPort("142.250.72.36:443"),
		netip.MustParseAddrPort("100.63.1.46:20001"),
	)
	handleInboundRawIPPacket(packet)
	if tunCalls != 0 {
		t.Fatalf("unknown TCP packet injected into TUN %d times", tunCalls)
	}
}

func TestInboundOwnedRawTCPIsInjectedIntoTun(t *testing.T) {
	originalFlowInject := flowL3InjectInbound
	defer func() {
		flowL3InjectInbound = originalFlowInject
		RegisterRawIPPacketWriteBack(nil)
		resetRawIPL3OwnersForTest()
	}()
	resetRawIPL3OwnersForTest()
	flowL3InjectInbound = func([]byte) bool { return false }
	tunCalls := 0
	RegisterRawIPPacketWriteBack(func([]byte) error {
		tunCalls++
		return nil
	})

	local := netip.MustParseAddrPort("100.63.1.46:20001")
	remote := netip.MustParseAddrPort("142.250.72.36:443")
	registerRawIPWriteBackFromOutbound(testRawIPTCPPacket(local, remote), nil)
	handleInboundRawIPPacket(testRawIPTCPPacket(remote, local))
	if tunCalls != 1 {
		t.Fatalf("owned raw TCP packet injected into TUN %d times, want 1", tunCalls)
	}
}

func TestInboundOwnedRawUDPFragmentsAreInjectedIntoTun(t *testing.T) {
	originalFlowInject := flowL3InjectInbound
	defer func() {
		flowL3InjectInbound = originalFlowInject
		RegisterRawIPPacketWriteBack(nil)
		resetRawIPL3OwnersForTest()
	}()
	resetRawIPL3OwnersForTest()
	flowL3InjectInbound = func([]byte) bool { return false }
	tunCalls := 0
	RegisterRawIPPacketWriteBack(func([]byte) error {
		tunCalls++
		return nil
	})

	local := netip.MustParseAddrPort("100.63.1.46:20002")
	remote := netip.MustParseAddrPort("8.8.8.8:53")
	registerRawIPWriteBackFromOutbound(testRawIPUDPPacket(local, remote), nil)
	handleInboundRawIPPacket(testRawIPFragment(17, remote, local, 73, 0, true, true))
	handleInboundRawIPPacket(testRawIPFragment(17, remote, local, 73, 2, false, false))
	if tunCalls != 2 {
		t.Fatalf("owned raw UDP fragments injected into TUN %d times, want 2", tunCalls)
	}
}

func testRawIPTCPPacket(source, destination netip.AddrPort) []byte {
	packet := make([]byte, 40)
	packet[0] = 0x45
	binary.BigEndian.PutUint16(packet[2:4], uint16(len(packet)))
	packet[8] = 64
	packet[9] = 6
	src := source.Addr().As4()
	dst := destination.Addr().As4()
	copy(packet[12:16], src[:])
	copy(packet[16:20], dst[:])
	binary.BigEndian.PutUint16(packet[20:22], source.Port())
	binary.BigEndian.PutUint16(packet[22:24], destination.Port())
	packet[32] = 0x50
	return packet
}

func testRawIPUDPPacket(source, destination netip.AddrPort) []byte {
	packet := make([]byte, 28)
	packet[0] = 0x45
	binary.BigEndian.PutUint16(packet[2:4], uint16(len(packet)))
	packet[8] = 64
	packet[9] = 17
	src := source.Addr().As4()
	dst := destination.Addr().As4()
	copy(packet[12:16], src[:])
	copy(packet[16:20], dst[:])
	binary.BigEndian.PutUint16(packet[20:22], source.Port())
	binary.BigEndian.PutUint16(packet[22:24], destination.Port())
	binary.BigEndian.PutUint16(packet[24:26], 8)
	return packet
}

func testRawIPFragment(protocol uint8, source, destination netip.AddrPort, id, offset uint16, more, includePorts bool) []byte {
	packet := make([]byte, 28)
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
		if protocol == 17 {
			binary.BigEndian.PutUint16(packet[24:26], 16)
		}
	}
	return packet
}
