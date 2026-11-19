//go:build with_gvisor

package flowl3

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestOwnedInboundPacketTransfersViewToGVisor(t *testing.T) {
	engine, err := newGVisorEngine(Config{LocalIPv4: netip.MustParsePrefix("100.63.1.46/32")})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	defer engine.closeNow()

	writer := &captureFlowWriter{packets: make(chan capturedFlowPacket, 8)}
	packetConn, err := engine.OpenUDP(context.Background(), Route{
		Exit:   ExitTarget{Code: "US", RouteLabel: 19923216, Generation: 9},
		Writer: writer,
	})
	if err != nil {
		t.Fatalf("open UDP: %v", err)
	}
	defer packetConn.Close()

	remote := netip.MustParseAddrPort("8.8.8.8:53")
	if _, err := packetConn.WriteTo([]byte("query"), net.UDPAddrFromAddrPort(remote)); err != nil {
		t.Fatalf("write UDP: %v", err)
	}

	var outbound capturedFlowPacket
	select {
	case outbound = <-writer.packets:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for outbound UDP packet")
	}
	tuple, ok := parseFlowTuple(outbound.packet)
	if !ok {
		t.Fatalf("parse outbound tuple: %x", outbound.packet)
	}
	local := netip.AddrPortFrom(tuple.source, tuple.sourcePort)
	response := testIPv4TransportPacket(17, remote, local, []byte("answer"))

	const payloadOffset = 32
	owned := engine.acquireInboundPacket(64 * 1024)
	if owned == nil {
		t.Fatal("owned inbound packet was not acquired")
	}
	frameLength := payloadOffset + len(response)
	if n, err := owned.ReadFrom(func(destination []byte) (int, error) {
		copy(destination[payloadOffset:], response)
		return frameLength, nil
	}); err != nil || n != frameLength {
		t.Fatalf("read owned frame: n=%d err=%v", n, err)
	}
	if !owned.CommitFrame(frameLength, payloadOffset) {
		t.Fatal("owned inbound packet did not match Flow ownership")
	}
	owned.Release() // Commit transfers ownership; a deferred Release remains safe.

	if err := packetConn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	readBuffer := make([]byte, 64)
	n, _, err := packetConn.ReadFrom(readBuffer)
	if err != nil {
		t.Fatalf("read UDP response: %v", err)
	}
	if got := string(readBuffer[:n]); got != "answer" {
		t.Fatalf("response payload = %q", got)
	}

	snapshot := engine.Snapshot()
	if snapshot.InboundOwnedWrites != 1 || snapshot.InboundCopyFallbacks != 0 {
		t.Fatalf("owned inbound counters = %+v", snapshot)
	}
	if snapshot.InboundBufferOutstanding != 0 {
		t.Fatalf("owned inbound outstanding = %d", snapshot.InboundBufferOutstanding)
	}
}

func TestOwnedInboundPacketRouteMissRetainsCallerOwnership(t *testing.T) {
	engine, err := newGVisorEngine(Config{LocalIPv4: netip.MustParsePrefix("100.63.1.46/32")})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	defer engine.closeNow()

	owned := engine.acquireInboundPacket(64 * 1024)
	if owned == nil {
		t.Fatal("owned inbound packet was not acquired")
	}
	packet := testIPv4TransportPacket(
		17,
		netip.MustParseAddrPort("8.8.8.8:53"),
		netip.MustParseAddrPort("100.63.1.46:25000"),
		[]byte("miss"),
	)
	if n, err := owned.ReadFrom(func(destination []byte) (int, error) {
		return copy(destination, packet), nil
	}); err != nil || n != len(packet) {
		t.Fatalf("read owned packet: n=%d err=%v", n, err)
	}
	if owned.CommitFrame(len(packet), 0) {
		t.Fatal("route miss unexpectedly committed ownership")
	}
	if got := engine.Snapshot().InboundBufferOutstanding; got != 1 {
		t.Fatalf("outstanding before release = %d, want 1", got)
	}
	owned.Release()
	owned.Release()
	if got := engine.Snapshot().InboundBufferOutstanding; got != 0 {
		t.Fatalf("outstanding after release = %d", got)
	}
}

func TestOwnedInboundPacketBoundedExhaustionFallsBack(t *testing.T) {
	engine, err := newGVisorEngine(Config{LocalIPv4: netip.MustParsePrefix("100.63.1.46/32")})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	defer engine.closeNow()
	engine.inboundSlots = make(chan struct{}, 1)

	first := engine.acquireInboundPacket(64 * 1024)
	if first == nil {
		t.Fatal("first owned inbound packet was not acquired")
	}
	if second := engine.acquireInboundPacket(64 * 1024); second != nil {
		second.Release()
		t.Fatal("bounded pool exhaustion unexpectedly allocated another packet")
	}
	if snapshot := engine.Snapshot(); snapshot.InboundBufferReadWaiters != 1 || snapshot.InboundBufferOutstanding != 0 {
		t.Fatalf("blocked read counters = %+v", snapshot)
	}
	first.Release()
	reused := engine.acquireInboundPacket(64 * 1024)
	if reused == nil {
		t.Fatal("released inbound view was not reusable")
	}
	reused.Release()

	snapshot := engine.Snapshot()
	if snapshot.InboundBufferPoolBypass != 1 || snapshot.InboundBufferPoolHits != 1 || snapshot.InboundBufferPoolMisses != 1 || snapshot.InboundBufferReadWaiters != 0 || snapshot.InboundBufferOutstanding != 0 {
		t.Fatalf("bounded inbound counters = %+v", snapshot)
	}
}

func BenchmarkOwnedInboundPacketAcquireRelease(b *testing.B) {
	engine, err := newGVisorEngine(Config{LocalIPv4: netip.MustParsePrefix("100.63.1.46/32")})
	if err != nil {
		b.Fatalf("new engine: %v", err)
	}
	defer engine.closeNow()
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		owned := engine.acquireInboundPacket(2048)
		if owned == nil {
			b.Fatal("owned inbound packet was not acquired")
		}
		owned.Release()
	}
}
