package tunnel

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
)

type dnsRawIPUDPPacketConn struct {
	writer     C.RawIPWriter
	localIP    netip.Addr
	remoteIP   netip.Addr
	localPort  uint16
	remotePort uint16
	localAddr  *net.UDPAddr
	remoteAddr *net.UDPAddr

	mu            sync.RWMutex
	readDeadline  time.Time
	writeDeadline time.Time
	closed        bool
	ch            chan dnsRawIPPacket
	done          chan struct{}
	unregister    func()
}

type dnsRawIPPacket struct {
	payload []byte
	addr    net.Addr
}

var (
	currentTunIPv4SourceProviderMu sync.RWMutex
	currentTunIPv4SourceProvider   func() (netip.Addr, bool)
	dnsRawIPPortSequence           atomic.Uint32
)

func newDNSRawIPUDPPacketConn(writer C.RawIPWriter, metadata *C.Metadata) (net.PacketConn, error) {
	if writer == nil || metadata == nil || !metadata.DstIP.IsValid() {
		return nil, errors.New("invalid raw-ip dns packet conn")
	}
	localIP, err := pickDNSRawIPSource(metadata.DstIP)
	if err != nil {
		return nil, err
	}
	localPort := nextDNSRawIPPort()
	pc := &dnsRawIPUDPPacketConn{
		writer:     writer,
		localIP:    localIP,
		remoteIP:   metadata.DstIP,
		localPort:  localPort,
		remotePort: metadata.DstPort,
		localAddr:  &net.UDPAddr{IP: localIP.AsSlice(), Port: int(localPort)},
		remoteAddr: &net.UDPAddr{IP: metadata.DstIP.AsSlice(), Port: int(metadata.DstPort)},
		ch:         make(chan dnsRawIPPacket, 16),
		done:       make(chan struct{}),
	}
	replyKey := rawIPFlowKey{
		proto:   17,
		srcIP:   metadata.DstIP,
		dstIP:   localIP,
		srcPort: metadata.DstPort,
		dstPort: localPort,
	}
	pc.unregister = registerRawIPFlowWriteBack(replyKey, pc)
	log.Infoln("[DNS] raw-ip UDP session created local=%s remote=%s", pc.localAddr, pc.remoteAddr)
	return pc, nil
}

func (c *dnsRawIPUDPPacketConn) ReadFrom(b []byte) (n int, addr net.Addr, err error) {
	for {
		c.mu.RLock()
		if c.closed {
			c.mu.RUnlock()
			return 0, nil, net.ErrClosed
		}
		deadline := c.readDeadline
		c.mu.RUnlock()

		var timer <-chan time.Time
		if !deadline.IsZero() {
			wait := time.Until(deadline)
			if wait <= 0 {
				return 0, nil, osErrDeadlineExceeded()
			}
			timer = time.After(wait)
		}

		select {
		case <-c.done:
			return 0, nil, net.ErrClosed
		case pkt, ok := <-c.ch:
			if !ok {
				return 0, nil, net.ErrClosed
			}
			n = copy(b, pkt.payload)
			return n, pkt.addr, nil
		case <-timer:
			return 0, nil, osErrDeadlineExceeded()
		}
	}
}

func (c *dnsRawIPUDPPacketConn) WriteTo(b []byte, addr net.Addr) (n int, err error) {
	c.mu.RLock()
	if c.closed {
		c.mu.RUnlock()
		return 0, net.ErrClosed
	}
	deadline := c.writeDeadline
	c.mu.RUnlock()

	remote := c.remoteAddr
	if addr != nil {
		udpAddr, ok := addr.(*net.UDPAddr)
		if !ok {
			return 0, errors.New("dns raw-ip expects udp addr")
		}
		remote = udpAddr
	}
	dstIP, ok := netip.AddrFromSlice(remote.IP)
	if !ok {
		return 0, errors.New("invalid remote ip")
	}
	packet := buildDNSRawUDPPacket(c.localIP, dstIP.Unmap(), c.localPort, uint16(remote.Port), b)
	if len(packet) == 0 {
		return 0, errors.New("build raw udp packet failed")
	}
	md := &C.Metadata{
		NetWork: C.UDP,
		Type:    C.INNER,
		SrcIP:   c.localIP,
		DstIP:   dstIP.Unmap(),
		SrcPort: c.localPort,
		DstPort: uint16(remote.Port),
	}
	ctx := context.Background()
	if !deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	} else {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	if err := c.writer.WriteIPPacket(ctx, md, packet); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (c *dnsRawIPUDPPacketConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	if c.unregister != nil {
		c.unregister()
		c.unregister = nil
	}
	close(c.done)
	c.mu.Unlock()
	return nil
}

func (c *dnsRawIPUDPPacketConn) LocalAddr() net.Addr { return c.localAddr }

func (c *dnsRawIPUDPPacketConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.writeDeadline = t
	c.mu.Unlock()
	return nil
}

func (c *dnsRawIPUDPPacketConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.mu.Unlock()
	return nil
}

func (c *dnsRawIPUDPPacketConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.writeDeadline = t
	c.mu.Unlock()
	return nil
}

func (c *dnsRawIPUDPPacketConn) WriteBack(b []byte, addr net.Addr) (n int, err error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.closed {
		return 0, net.ErrClosed
	}
	payload := append([]byte(nil), b...)
	select {
	case c.ch <- dnsRawIPPacket{payload: payload, addr: addr}:
		return len(payload), nil
	default:
		return 0, io.ErrShortBuffer
	}
}

func pickDNSRawIPSource(dstIP netip.Addr) (netip.Addr, error) {
	if dstIP.Is4() {
		if addr, ok := currentTunIPv4Source(); ok {
			return addr, nil
		}
		return netip.MustParseAddr("198.18.0.1"), nil
	}
	if dstIP.Is6() {
		return netip.MustParseAddr("fdfe:dcba:9876::1"), nil
	}
	return netip.Addr{}, errors.New("unsupported dns raw-ip family")
}

// RegisterCurrentTunIPv4SourceProvider exposes the currently active TUN IPv4
// source without pulling higher-level runtime packages into tunnel.
func RegisterCurrentTunIPv4SourceProvider(fn func() (netip.Addr, bool)) {
	currentTunIPv4SourceProviderMu.Lock()
	currentTunIPv4SourceProvider = fn
	currentTunIPv4SourceProviderMu.Unlock()
}

func currentTunIPv4Source() (netip.Addr, bool) {
	currentTunIPv4SourceProviderMu.RLock()
	fn := currentTunIPv4SourceProvider
	currentTunIPv4SourceProviderMu.RUnlock()
	if fn == nil {
		return netip.Addr{}, false
	}
	addr, ok := fn()
	if !ok || !addr.IsValid() || !addr.Is4() {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

func nextDNSRawIPPort() uint16 {
	return uint16(40000 + dnsRawIPPortSequence.Add(1)%20000)
}

func buildDNSRawUDPPacket(srcIP, dstIP netip.Addr, srcPort, dstPort uint16, payload []byte) []byte {
	if srcIP.Is4() && dstIP.Is4() {
		return buildDNSIPv4UDPPacket(srcIP, dstIP, srcPort, dstPort, payload)
	}
	if srcIP.Is6() && dstIP.Is6() {
		return buildDNSIPv6UDPPacket(srcIP, dstIP, srcPort, dstPort, payload)
	}
	return nil
}

func buildDNSIPv4UDPPacket(srcIP, dstIP netip.Addr, srcPort, dstPort uint16, payload []byte) []byte {
	ipHeaderLen := 20
	udpHeaderLen := 8
	totalLen := ipHeaderLen + udpHeaderLen + len(payload)
	if totalLen > 0xffff {
		return nil
	}
	pkt := make([]byte, totalLen)
	pkt[0] = 0x45
	binary.BigEndian.PutUint16(pkt[2:4], uint16(totalLen))
	pkt[8] = 64
	pkt[9] = 17
	copy(pkt[12:16], srcIP.AsSlice())
	copy(pkt[16:20], dstIP.AsSlice())
	binary.BigEndian.PutUint16(pkt[10:12], dnsIPv4HeaderChecksum(pkt[:ipHeaderLen]))
	binary.BigEndian.PutUint16(pkt[20:22], srcPort)
	binary.BigEndian.PutUint16(pkt[22:24], dstPort)
	binary.BigEndian.PutUint16(pkt[24:26], uint16(udpHeaderLen+len(payload)))
	copy(pkt[28:], payload)
	return pkt
}

func buildDNSIPv6UDPPacket(srcIP, dstIP netip.Addr, srcPort, dstPort uint16, payload []byte) []byte {
	ipHeaderLen := 40
	udpHeaderLen := 8
	payloadLen := udpHeaderLen + len(payload)
	if payloadLen > 0xffff {
		return nil
	}
	totalLen := ipHeaderLen + payloadLen
	pkt := make([]byte, totalLen)
	pkt[0] = 0x60
	binary.BigEndian.PutUint16(pkt[4:6], uint16(payloadLen))
	pkt[6] = 17
	pkt[7] = 64
	copy(pkt[8:24], srcIP.AsSlice())
	copy(pkt[24:40], dstIP.AsSlice())
	binary.BigEndian.PutUint16(pkt[40:42], srcPort)
	binary.BigEndian.PutUint16(pkt[42:44], dstPort)
	binary.BigEndian.PutUint16(pkt[44:46], uint16(payloadLen))
	binary.BigEndian.PutUint16(pkt[46:48], dnsIPv6UDPChecksum(srcIP.As16(), dstIP.As16(), pkt[40:48], payload))
	copy(pkt[48:], payload)
	return pkt
}

func dnsIPv4HeaderChecksum(hdr []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(hdr); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(hdr[i : i+2]))
	}
	for sum > 0xffff {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}

func dnsIPv6UDPChecksum(src, dst [16]byte, udpHeader []byte, payload []byte) uint16 {
	var sum uint32
	add16 := func(v uint16) { sum += uint32(v) }
	addBytes := func(b []byte) {
		for i := 0; i+1 < len(b); i += 2 {
			add16(binary.BigEndian.Uint16(b[i : i+2]))
		}
		if len(b)%2 == 1 {
			add16(uint16(b[len(b)-1]) << 8)
		}
	}
	addBytes(src[:])
	addBytes(dst[:])
	udpLen := uint32(len(udpHeader) + len(payload))
	add16(uint16(udpLen >> 16))
	add16(uint16(udpLen & 0xffff))
	add16(0x0011)
	tmp := make([]byte, len(udpHeader))
	copy(tmp, udpHeader)
	tmp[6], tmp[7] = 0, 0
	addBytes(tmp)
	addBytes(payload)
	for sum > 0xffff {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	csum := ^uint16(sum)
	if csum == 0 {
		return 0xffff
	}
	return csum
}

func osErrDeadlineExceeded() error {
	return &net.OpError{Op: "read", Err: osDeadlineExceeded{}}
}

type osDeadlineExceeded struct{}

func (osDeadlineExceeded) Error() string   { return "i/o timeout" }
func (osDeadlineExceeded) Timeout() bool   { return true }
func (osDeadlineExceeded) Temporary() bool { return true }
