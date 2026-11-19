package tunnel

import (
	"context"
	"io"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	C "github.com/metacubex/mihomo/constant"
)

func TestPacketSenderReusesResolvedDestination(t *testing.T) {
	sender := newPacketSender().(*packetSender)
	defer sender.Close()
	pc := &udpFlowTestPacketConn{resolvedIP: netip.MustParseAddr("203.0.113.8")}
	metadata := &C.Metadata{
		NetWork: C.UDP,
		Type:    C.TUN,
		SrcIP:   netip.MustParseAddr("100.63.1.46"),
		SrcPort: 53000,
		Host:    "direct.example",
		DstPort: 443,
	}

	first := C.NewPacketAdapter(newUDPFlowTestPacket([]byte("first"), metadata.SourceAddrPort()), metadata.Clone())
	second := C.NewPacketAdapter(newUDPFlowTestPacket([]byte("second"), metadata.SourceAddrPort()), metadata.Clone())
	sender.processPacket(pc, first)
	sender.processPacket(pc, second)

	pc.mu.Lock()
	defer pc.mu.Unlock()
	if pc.resolveCalls != 1 {
		t.Fatalf("ResolveUDP calls = %d, want 1 for one native UDP session", pc.resolveCalls)
	}
	if len(pc.writes) != 2 || string(pc.writes[0]) != "first" || string(pc.writes[1]) != "second" {
		t.Fatalf("writes = %q, want [first second]", pc.writes)
	}
	for i, addr := range pc.writeAddresses {
		if got := addr.(*net.UDPAddr).AddrPort(); got != netip.AddrPortFrom(pc.resolvedIP, 443) {
			t.Fatalf("write address %d = %s", i, got)
		}
	}
}

func TestHandleUDPToLocalRestoresOriginalDestination(t *testing.T) {
	sender := newPacketSender()
	originIP := netip.MustParseAddr("198.18.0.10")
	targetIP := netip.MustParseAddr("203.0.113.8")
	origin := &C.Metadata{NetWork: C.UDP, DstIP: originIP, DstPort: 443}
	target := &C.Metadata{NetWork: C.UDP, DstIP: targetIP, DstPort: 443}
	sender.AddMapping(origin, target)

	pc := &udpFlowTestPacketConn{
		readData: []byte("reply"),
		readAddr: net.UDPAddrFromAddrPort(netip.AddrPortFrom(targetIP, 443)),
	}
	writeBack := &udpFlowWriteBack{}
	handleUDPToLocal(writeBack, pc, sender, "udp-test-session", target.AddrPort())

	if string(writeBack.data) != "reply" {
		t.Fatalf("writeback data = %q", writeBack.data)
	}
	if got := writeBack.addr.(*net.UDPAddr).AddrPort(); got != netip.AddrPortFrom(originIP, 443) {
		t.Fatalf("writeback source = %s, want %s:443", got, originIP)
	}
	if !pc.closed {
		t.Fatal("packet connection was not closed after read loop ended")
	}
}

type udpFlowTestPacket struct {
	data      []byte
	localAddr net.Addr
	dropped   bool
}

func newUDPFlowTestPacket(data []byte, local netip.AddrPort) *udpFlowTestPacket {
	return &udpFlowTestPacket{data: append([]byte(nil), data...), localAddr: net.UDPAddrFromAddrPort(local)}
}

func (p *udpFlowTestPacket) Data() []byte { return p.data }

func (p *udpFlowTestPacket) WriteBack([]byte, net.Addr) (int, error) { return 0, nil }

func (p *udpFlowTestPacket) Drop() { p.dropped = true }

func (p *udpFlowTestPacket) LocalAddr() net.Addr { return p.localAddr }

type udpFlowTestPacketConn struct {
	C.PacketConn
	mu             sync.Mutex
	resolvedIP     netip.Addr
	resolveCalls   int
	writes         [][]byte
	writeAddresses []net.Addr
	readData       []byte
	readAddr       net.Addr
	read           bool
	closed         bool
}

func (c *udpFlowTestPacketConn) ResolveUDP(_ context.Context, metadata *C.Metadata) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resolveCalls++
	metadata.DstIP = c.resolvedIP
	return nil
}

func (c *udpFlowTestPacketConn) WriteTo(data []byte, addr net.Addr) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writes = append(c.writes, append([]byte(nil), data...))
	c.writeAddresses = append(c.writeAddresses, addr)
	return len(data), nil
}

func (c *udpFlowTestPacketConn) SetReadDeadline(time.Time) error { return nil }

func (c *udpFlowTestPacketConn) WaitReadFrom() ([]byte, func(), net.Addr, error) {
	if c.read {
		return nil, nil, nil, io.EOF
	}
	c.read = true
	return append([]byte(nil), c.readData...), func() {}, c.readAddr, nil
}

func (c *udpFlowTestPacketConn) Close() error {
	c.closed = true
	return nil
}

type udpFlowWriteBack struct {
	data []byte
	addr net.Addr
}

func (w *udpFlowWriteBack) WriteBack(data []byte, addr net.Addr) (int, error) {
	w.data = append([]byte(nil), data...)
	w.addr = addr
	return len(data), nil
}
