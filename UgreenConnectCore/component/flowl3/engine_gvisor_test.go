//go:build with_gvisor

package flowl3

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/metacubex/gvisor/pkg/buffer"
	"github.com/metacubex/gvisor/pkg/tcpip/stack"
)

type capturedFlowPacket struct {
	target ExitTarget
	packet []byte
}

type captureFlowWriter struct {
	packets chan capturedFlowPacket
}

func (w *captureFlowWriter) WriteFlowIPPacket(_ context.Context, target ExitTarget, packet []byte) error {
	copyPacket := append([]byte(nil), packet...)
	w.packets <- capturedFlowPacket{target: target, packet: copyPacket}
	return nil
}

type capturePacketViewWriter struct {
	packets     chan capturedFlowPacket
	legacyCalls int
	viewCalls   int
}

func (w *capturePacketViewWriter) WriteFlowIPPacket(_ context.Context, target ExitTarget, packet []byte) error {
	w.legacyCalls++
	w.packets <- capturedFlowPacket{target: target, packet: append([]byte(nil), packet...)}
	return nil
}

func (w *capturePacketViewWriter) WriteFlowIPPacketView(_ context.Context, target ExitTarget, packet PacketView) error {
	w.viewCalls++
	copyPacket := make([]byte, packet.Len())
	if copied := packet.CopyTo(copyPacket); copied != len(copyPacket) {
		return fmt.Errorf("copy packet view: copied=%d want=%d", copied, len(copyPacket))
	}
	w.packets <- capturedFlowPacket{target: target, packet: copyPacket}
	return nil
}

func TestGVisorEngineRegistersTCPRouteBeforeSYN(t *testing.T) {
	engine, err := newGVisorEngine(Config{LocalIPv4: netip.MustParsePrefix("100.63.1.46/32")})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	defer engine.closeNow()

	writer := &captureFlowWriter{packets: make(chan capturedFlowPacket, 8)}
	route := Route{
		Exit:   ExitTarget{Code: "US", SN: "sn-us", RouteLabel: 19923216, Generation: 9},
		Writer: writer,
	}
	remote := netip.MustParseAddrPort("142.250.72.36:443")
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		conn, dialErr := engine.DialTCP(ctx, remote, route)
		if conn != nil {
			_ = conn.Close()
		}
		result <- dialErr
	}()

	select {
	case captured := <-writer.packets:
		tuple, ok := parseFlowTuple(captured.packet)
		if !ok || tuple.protocol != 6 {
			t.Fatalf("captured packet is not TCP: ok=%t tuple=%+v", ok, tuple)
		}
		if tuple.source != netip.MustParseAddr("100.63.1.46") || tuple.destination != remote.Addr() || tuple.destPort != 443 {
			t.Fatalf("SYN tuple = %+v", tuple)
		}
		if captured.target.Code != "US" || captured.target.RouteLabel != 19923216 || captured.target.Generation != 9 {
			t.Fatalf("SYN target = %+v", captured.target)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for outbound SYN")
	}

	cancel()
	select {
	case dialErr := <-result:
		if dialErr == nil {
			t.Fatal("dial unexpectedly succeeded without a SYN-ACK")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled TCP dial did not return")
	}
}

func TestGVisorEngineCompletesTCPHandshakeAndHonorsMTU(t *testing.T) {
	const mtu = 600
	engine, err := newGVisorEngine(Config{
		LocalIPv4:           netip.MustParsePrefix("100.63.1.46/32"),
		MTU:                 mtu,
		TCPTombstoneSeconds: 1,
	})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	defer engine.closeNow()

	writer := &captureFlowWriter{packets: make(chan capturedFlowPacket, 64)}
	remote := netip.MustParseAddrPort("142.250.72.36:443")
	type dialResult struct {
		conn net.Conn
		err  error
	}
	result := make(chan dialResult, 1)
	go func() {
		conn, dialErr := engine.DialTCP(context.Background(), remote, Route{
			Exit:   ExitTarget{Code: "US", RouteLabel: 19923216, Generation: 9},
			Writer: writer,
		})
		result <- dialResult{conn: conn, err: dialErr}
	}()

	var syn []byte
	select {
	case captured := <-writer.packets:
		syn = captured.packet
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SYN")
	}
	if len(syn) > mtu {
		t.Fatalf("SYN length = %d, MTU=%d", len(syn), mtu)
	}
	if mss, ok := testTCPMSS(syn); !ok || mss > mtu-40 {
		t.Fatalf("SYN MSS = %d, ok=%t, want <= %d packet=%x", mss, ok, mtu-40, syn)
	}
	if !engine.InjectInbound(testTCPSynAck(syn, 1000)) {
		t.Fatal("SYN-ACK did not match TCP ownership")
	}

	var conn net.Conn
	select {
	case dialed := <-result:
		if dialed.err != nil {
			t.Fatalf("dial after SYN-ACK: %v", dialed.err)
		}
		conn = dialed.conn
	case <-time.After(2 * time.Second):
		t.Fatal("TCP dial did not complete after SYN-ACK")
	}
	if _, err := conn.Write(make([]byte, 2048)); err != nil {
		t.Fatalf("write established TCP flow: %v", err)
	}

	deadline := time.After(500 * time.Millisecond)
	seenData := false
collectPackets:
	for {
		select {
		case captured := <-writer.packets:
			if len(captured.packet) > mtu {
				t.Fatalf("outbound packet length = %d, MTU=%d", len(captured.packet), mtu)
			}
			if testTCPPayloadLength(captured.packet) > 0 {
				seenData = true
				break collectPackets
			}
		case <-deadline:
			break collectPackets
		}
	}
	if !seenData {
		t.Fatal("established TCP flow emitted no data packet")
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("close TCP flow: %v", err)
	}
	if got := engine.Snapshot().ActiveTCP; got != 0 {
		t.Fatalf("active TCP after close = %d", got)
	}
	deadlineAt := time.Now().Add(2 * time.Second)
	for engine.Snapshot().RouteEntries != 0 && time.Now().Before(deadlineAt) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := engine.Snapshot().RouteEntries; got != 0 {
		t.Fatalf("TCP tombstone route entries = %d, want 0", got)
	}
}

func TestGVisorEngineUDPWriteAndInboundInjection(t *testing.T) {
	engine, err := newGVisorEngine(Config{LocalIPv4: netip.MustParsePrefix("100.63.1.46/32")})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	defer engine.closeNow()

	writer := &captureFlowWriter{packets: make(chan capturedFlowPacket, 8)}
	pc, err := engine.OpenUDP(context.Background(), Route{
		Exit:   ExitTarget{Code: "US", RouteLabel: 19923216, Generation: 9},
		Writer: writer,
	})
	if err != nil {
		t.Fatalf("open UDP: %v", err)
	}
	defer pc.Close()

	remote := netip.MustParseAddrPort("8.8.8.8:53")
	if _, err := pc.WriteTo([]byte("query"), net.UDPAddrFromAddrPort(remote)); err != nil {
		t.Fatalf("write UDP: %v", err)
	}

	var outbound capturedFlowPacket
	select {
	case outbound = <-writer.packets:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for outbound UDP packet")
	}
	tuple, ok := parseFlowTuple(outbound.packet)
	if !ok || tuple.protocol != 17 || tuple.destination != remote.Addr() || tuple.destPort != remote.Port() {
		t.Fatalf("outbound UDP tuple = %+v, ok=%t", tuple, ok)
	}

	local := netip.AddrPortFrom(tuple.source, tuple.sourcePort)
	response := testIPv4TransportPacket(17, remote, local, []byte("answer"))
	if !engine.InjectInbound(response) {
		t.Fatal("inbound UDP packet did not match Flow ownership")
	}
	if err := pc.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	buffer := make([]byte, 64)
	n, source, err := pc.ReadFrom(buffer)
	if err != nil {
		t.Fatalf("read UDP response: %v", err)
	}
	if string(buffer[:n]) != "answer" {
		t.Fatalf("response payload = %q", buffer[:n])
	}
	if source.(*net.UDPAddr).AddrPort() != remote {
		t.Fatalf("response source = %s, want %s", source, remote)
	}
}

func TestGVisorEnginePrefersPacketViewWriter(t *testing.T) {
	engine, err := newGVisorEngine(Config{LocalIPv4: netip.MustParsePrefix("100.63.1.46/32")})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	defer engine.closeNow()

	writer := &capturePacketViewWriter{packets: make(chan capturedFlowPacket, 1)}
	pc, err := engine.OpenUDP(context.Background(), Route{
		Exit:   ExitTarget{Code: "US", RouteLabel: 19923216, Generation: 9},
		Writer: writer,
	})
	if err != nil {
		t.Fatalf("open UDP: %v", err)
	}
	defer pc.Close()

	remote := netip.MustParseAddrPort("8.8.8.8:53")
	if _, err := pc.WriteTo([]byte("query"), net.UDPAddrFromAddrPort(remote)); err != nil {
		t.Fatalf("write UDP: %v", err)
	}
	select {
	case captured := <-writer.packets:
		tuple, ok := parseFlowTuple(captured.packet)
		if !ok || tuple.destination != remote.Addr() || tuple.destPort != remote.Port() {
			t.Fatalf("captured packet tuple=%+v ok=%t", tuple, ok)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for packet-view write")
	}
	if writer.viewCalls != 1 || writer.legacyCalls != 0 {
		t.Fatalf("writer calls: view=%d legacy=%d", writer.viewCalls, writer.legacyCalls)
	}
	if snapshot := engine.Snapshot(); snapshot.PacketViewWrites != 1 || snapshot.CopyFallbacks != 0 {
		t.Fatalf("packet writer snapshot=%+v", snapshot)
	}
}

func TestFlowLinkEndpointReleasesPacketOnRouteMiss(t *testing.T) {
	released := make(chan struct{}, 1)
	packet := testIPv4TransportPacket(
		17,
		netip.MustParseAddrPort("100.63.1.46:20000"),
		netip.MustParseAddrPort("8.8.8.8:53"),
		[]byte("query"),
	)
	packetBuffer := stack.NewPacketBuffer(stack.PacketBufferOptions{
		Payload:   buffer.MakeWithData(packet),
		OnRelease: func() { released <- struct{}{} },
	})
	var packets stack.PacketBufferList
	packets.PushBack(packetBuffer)
	endpoint := &flowLinkEndpoint{engine: &gvisorEngine{routes: newRouteTable()}}

	if written, err := endpoint.WritePackets(packets); err != nil || written != 1 {
		t.Fatalf("WritePackets()=(%d,%v), want (1,nil)", written, err)
	}
	packetBuffer.DecRef()
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("route-miss packet ownership was not released")
	}
}

func TestFlowLinkEndpointReleasesQueueFullAndDrainedPackets(t *testing.T) {
	engine := &gvisorEngine{
		routes:   newRouteTable(),
		outbound: make(chan outboundPacket, 1),
	}
	local := netip.MustParseAddrPort("100.63.1.46:20000")
	remote := netip.MustParseAddrPort("8.8.8.8:53")
	if _, err := engine.routes.registerUDP(local, Route{Writer: routeTableTestWriter{}}); err != nil {
		t.Fatalf("register UDP route: %v", err)
	}
	packet := testIPv4TransportPacket(17, local, remote, []byte("query"))
	released := []chan struct{}{make(chan struct{}, 1), make(chan struct{}, 1)}
	endpoint := &flowLinkEndpoint{engine: engine}
	for index := range released {
		index := index
		packetBuffer := stack.NewPacketBuffer(stack.PacketBufferOptions{
			Payload:   buffer.MakeWithData(packet),
			OnRelease: func() { released[index] <- struct{}{} },
		})
		var packets stack.PacketBufferList
		packets.PushBack(packetBuffer)
		if written, err := endpoint.WritePackets(packets); err != nil || written != 1 {
			t.Fatalf("WritePackets[%d]=(%d,%v)", index, written, err)
		}
		packetBuffer.DecRef()
	}

	select {
	case <-released[1]:
	case <-time.After(time.Second):
		t.Fatal("queue-full packet was not released")
	}
	if got := engine.queueDrops.Load(); got != 1 {
		t.Fatalf("queue drops=%d want=1", got)
	}
	engine.releaseQueuedPackets()
	select {
	case <-released[0]:
	case <-time.After(time.Second):
		t.Fatal("drained packet was not released")
	}
	if got := engine.queuedBytes.Load(); got != 0 {
		t.Fatalf("queued bytes=%d want=0", got)
	}
}

func TestGVisorEngineReleasesUDPOwnershipOnClose(t *testing.T) {
	const onlyPort = 20000
	engine, err := newGVisorEngine(Config{
		LocalIPv4:          netip.MustParsePrefix("100.63.1.46/32"),
		EphemeralPortStart: onlyPort,
		EphemeralPortEnd:   onlyPort,
	})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	defer engine.closeNow()

	route := Route{Writer: routeTableTestWriter{}}
	for attempt := 0; attempt < 32; attempt++ {
		pc, openErr := engine.OpenUDP(context.Background(), route)
		if openErr != nil {
			t.Fatalf("open UDP attempt %d: %v", attempt, openErr)
		}
		if got := pc.LocalAddr().(*net.UDPAddr).Port; got != onlyPort {
			t.Fatalf("local port attempt %d = %d, want %d", attempt, got, onlyPort)
		}
		if closeErr := pc.Close(); closeErr != nil {
			t.Fatalf("close UDP attempt %d: %v", attempt, closeErr)
		}
		if snapshot := engine.Snapshot(); snapshot.ActiveUDP != 0 || snapshot.RouteEntries != 0 {
			t.Fatalf("snapshot after close attempt %d = %+v, want no active UDP ownership", attempt, snapshot)
		}
	}
}

func TestGVisorEngineDropsInboundPacketAfterUDPClose(t *testing.T) {
	engine, err := newGVisorEngine(Config{LocalIPv4: netip.MustParsePrefix("100.63.1.46/32")})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	defer engine.closeNow()

	writer := &captureFlowWriter{packets: make(chan capturedFlowPacket, 1)}
	pc, err := engine.OpenUDP(context.Background(), Route{Writer: writer})
	if err != nil {
		t.Fatalf("open UDP: %v", err)
	}
	remote := netip.MustParseAddrPort("47.251.184.18:53")
	if _, err := pc.WriteTo([]byte("query"), net.UDPAddrFromAddrPort(remote)); err != nil {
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
		t.Fatal("outbound UDP packet has no flow tuple")
	}
	if err := pc.Close(); err != nil {
		t.Fatalf("close UDP: %v", err)
	}

	local := netip.AddrPortFrom(tuple.source, tuple.sourcePort)
	lateResponse := testIPv4TransportPacket(17, remote, local, []byte("late answer"))
	if engine.InjectInbound(lateResponse) {
		t.Fatal("late UDP response matched ownership after PacketConn close")
	}
}

func testTCPMSS(packet []byte) (uint16, bool) {
	if len(packet) < 40 {
		return 0, false
	}
	ipHeaderLength := int(packet[0]&0x0f) * 4
	if ipHeaderLength < 20 || len(packet) < ipHeaderLength+20 {
		return 0, false
	}
	tcpHeaderLength := int(packet[ipHeaderLength+12]>>4) * 4
	if tcpHeaderLength < 20 || len(packet) < ipHeaderLength+tcpHeaderLength {
		return 0, false
	}
	options := packet[ipHeaderLength+20 : ipHeaderLength+tcpHeaderLength]
	for len(options) > 0 {
		switch options[0] {
		case 0:
			return 0, false
		case 1:
			options = options[1:]
		default:
			if len(options) < 2 || int(options[1]) > len(options) || options[1] < 2 {
				return 0, false
			}
			if options[0] == 2 && options[1] == 4 {
				return binary.BigEndian.Uint16(options[2:4]), true
			}
			options = options[int(options[1]):]
		}
	}
	return 0, false
}

func testTCPPayloadLength(packet []byte) int {
	if len(packet) < 40 {
		return 0
	}
	ipHeaderLength := int(packet[0]&0x0f) * 4
	totalLength := int(binary.BigEndian.Uint16(packet[2:4]))
	if len(packet) < ipHeaderLength+20 || totalLength > len(packet) {
		return 0
	}
	tcpHeaderLength := int(packet[ipHeaderLength+12]>>4) * 4
	if tcpHeaderLength < 20 || totalLength < ipHeaderLength+tcpHeaderLength {
		return 0
	}
	return totalLength - ipHeaderLength - tcpHeaderLength
}

func testTCPSynAck(syn []byte, sequence uint32) []byte {
	ipHeaderLength := int(syn[0]&0x0f) * 4
	synTCP := syn[ipHeaderLength:]
	packet := make([]byte, 40)
	packet[0] = 0x45
	binary.BigEndian.PutUint16(packet[2:4], uint16(len(packet)))
	packet[8] = 64
	packet[9] = 6
	copy(packet[12:16], syn[16:20])
	copy(packet[16:20], syn[12:16])
	binary.BigEndian.PutUint16(packet[20:22], binary.BigEndian.Uint16(synTCP[2:4]))
	binary.BigEndian.PutUint16(packet[22:24], binary.BigEndian.Uint16(synTCP[0:2]))
	binary.BigEndian.PutUint32(packet[24:28], sequence)
	binary.BigEndian.PutUint32(packet[28:32], binary.BigEndian.Uint32(synTCP[4:8])+1)
	packet[32] = 0x50
	packet[33] = 0x12
	binary.BigEndian.PutUint16(packet[34:36], 65535)
	binary.BigEndian.PutUint16(packet[10:12], testInternetChecksum(packet[:20]))
	pseudoHeader := make([]byte, 12+20)
	copy(pseudoHeader[0:4], packet[12:16])
	copy(pseudoHeader[4:8], packet[16:20])
	pseudoHeader[9] = 6
	binary.BigEndian.PutUint16(pseudoHeader[10:12], 20)
	copy(pseudoHeader[12:], packet[20:])
	binary.BigEndian.PutUint16(packet[36:38], testInternetChecksum(pseudoHeader))
	return packet
}

func testInternetChecksum(data []byte) uint16 {
	var sum uint32
	for len(data) >= 2 {
		sum += uint32(binary.BigEndian.Uint16(data[:2]))
		data = data[2:]
	}
	if len(data) == 1 {
		sum += uint32(data[0]) << 8
	}
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
}
