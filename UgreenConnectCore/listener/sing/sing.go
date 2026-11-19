package sing

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/metacubex/mihomo/adapter/inbound"
	"github.com/metacubex/mihomo/adapter/outbound"
	N "github.com/metacubex/mihomo/common/net"
	"github.com/metacubex/mihomo/common/utils"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"

	mux "github.com/metacubex/sing-mux"
	vmess "github.com/metacubex/sing-vmess"
	"github.com/metacubex/sing-vmess/packetaddr"
	"github.com/metacubex/sing/common"
	"github.com/metacubex/sing/common/buf"
	"github.com/metacubex/sing/common/bufio"
	"github.com/metacubex/sing/common/bufio/deadline"
	E "github.com/metacubex/sing/common/exceptions"
	M "github.com/metacubex/sing/common/metadata"
	"github.com/metacubex/sing/common/network"
	"github.com/metacubex/sing/common/uot"
)

const UDPTimeout = 5 * time.Minute

type ListenerConfig struct {
	Tunnel     C.Tunnel
	Type       C.Type
	Additions  []inbound.Addition
	UDPTimeout time.Duration
	MuxOption  MuxOption
}

type MuxOption struct {
	Padding bool          `yaml:"padding" json:"padding,omitempty"`
	Brutal  BrutalOptions `yaml:"brutal" json:"brutal,omitempty"`
}

type BrutalOptions struct {
	Enabled bool   `yaml:"enabled" json:"enabled"`
	Up      string `yaml:"up" json:"up,omitempty"`
	Down    string `yaml:"down" json:"down,omitempty"`
}

type ListenerHandler struct {
	ListenerConfig
	muxService *mux.Service
}

func UpstreamMetadata(metadata M.Metadata) M.Metadata {
	return M.Metadata{
		Source:      metadata.Source,
		Destination: metadata.Destination,
	}
}

func ConvertMetadata(metadata *C.Metadata) M.Metadata {
	return M.Metadata{
		Protocol:    metadata.Type.String(),
		Source:      M.SocksaddrFrom(metadata.SrcIP, metadata.SrcPort),
		Destination: M.ParseSocksaddrHostPort(metadata.String(), metadata.DstPort),
	}
}

func NewListenerHandler(lc ListenerConfig) (h *ListenerHandler, err error) {
	h = &ListenerHandler{ListenerConfig: lc}
	h.muxService, err = mux.NewService(mux.ServiceOptions{
		NewStreamContext: func(ctx context.Context, conn net.Conn) context.Context {
			return ctx
		},
		Logger:  log.SingInfoToDebugLogger, // convert sing-mux info log to debug
		Handler: h,
		Padding: lc.MuxOption.Padding,
		Brutal: mux.BrutalOptions{
			Enabled:    lc.MuxOption.Brutal.Enabled,
			SendBPS:    outbound.StringToBps(lc.MuxOption.Brutal.Up),
			ReceiveBPS: outbound.StringToBps(lc.MuxOption.Brutal.Down),
		},
	})
	return
}

func (h *ListenerHandler) IsSpecialFqdn(fqdn string) bool {
	switch fqdn {
	case mux.Destination.Fqdn,
		vmess.MuxDestination.Fqdn,
		uot.MagicAddress,
		uot.LegacyMagicAddress:
		return true
	default:
		return false
	}
}

func (h *ListenerHandler) ParseSpecialFqdn(ctx context.Context, conn net.Conn, metadata M.Metadata) error {
	switch metadata.Destination.Fqdn {
	case mux.Destination.Fqdn:
		return h.muxService.NewConnection(ctx, conn, UpstreamMetadata(metadata))
	case vmess.MuxDestination.Fqdn:
		return vmess.HandleMuxConnection(ctx, conn, metadata, h)
	case uot.MagicAddress:
		request, err := uot.ReadRequest(conn)
		if err != nil {
			return E.Cause(err, "read UoT request")
		}
		metadata.Destination = request.Destination
		return h.NewPacketConnection(ctx, uot.NewConn(conn, *request), metadata)
	case uot.LegacyMagicAddress:
		metadata.Destination = M.Socksaddr{Addr: netip.IPv4Unspecified()}
		return h.NewPacketConnection(ctx, uot.NewConn(conn, uot.Request{}), metadata)
	}
	return errors.New("not special fqdn")
}

func (h *ListenerHandler) NewConnection(ctx context.Context, conn net.Conn, metadata M.Metadata) error {
	if h.IsSpecialFqdn(metadata.Destination.Fqdn) {
		return h.ParseSpecialFqdn(ctx, conn, metadata)
	}

	if deadline.NeedAdditionalReadDeadline(conn) {
		conn = N.NewDeadlineConn(conn) // conn from sing should check NeedAdditionalReadDeadline
	}

	cMetadata := &C.Metadata{
		NetWork: C.TCP,
		Type:    h.Type,
	}
	if metadata.Source.IsIP() && metadata.Source.Fqdn == "" {
		cMetadata.RawSrcAddr = metadata.Source.Unwrap().TCPAddr()
	}
	if metadata.Destination.IsIP() && metadata.Destination.Fqdn == "" {
		cMetadata.RawDstAddr = metadata.Destination.Unwrap().TCPAddr()
	}
	inbound.ApplyAdditions(cMetadata, inbound.WithDstAddr(metadata.Destination), inbound.WithSrcAddr(metadata.Source), inbound.WithInAddr(conn.LocalAddr()))
	inbound.ApplyAdditions(cMetadata, h.Additions...)
	inbound.ApplyAdditions(cMetadata, getAdditions(ctx)...)

	h.Tunnel.HandleTCPConn(conn, cMetadata) // this goroutine must exit after conn unused
	return nil
}

func (h *ListenerHandler) NewPacketConnection(ctx context.Context, conn network.PacketConn, metadata M.Metadata) error {
	if metadata.Destination.Fqdn == packetaddr.SeqPacketMagicAddress {
		conn = packetaddr.NewConn(bufio.NewNetPacketConn(conn), M.Socksaddr{})
	}

	connID := utils.NewUUIDV4().String() // make a new SNAT key

	defer func() { _ = conn.Close() }()
	mutex := sync.Mutex{}
	writer := bufio.NewNetPacketWriter(conn) // a new interface to set nil in defer
	defer func() {
		mutex.Lock() // this goroutine must exit after all conn.WritePacket() is not running
		defer mutex.Unlock()
		writer = nil
	}()
	rwOptions := network.ReadWaitOptions{}
	readWaiter, isReadWaiter := bufio.CreatePacketReadWaiter(conn)
	if isReadWaiter {
		readWaiter.InitializeReadWaiter(rwOptions)
	}
	for {
		var (
			buff *buf.Buffer
			dest M.Socksaddr
			err  error
		)
		if isReadWaiter {
			buff, dest, err = readWaiter.WaitReadPacket()
		} else {
			buff = rwOptions.NewPacketBuffer()
			dest, err = conn.ReadPacket(buff)
			if buff != nil {
				rwOptions.PostReturn(buff)
			}
		}
		if err != nil {
			buff.Release()
			if ShouldIgnorePacketError(err) {
				break
			}
			return err
		}
		cPacket := &packet{
			writer: &writer,
			mutex:  &mutex,
			rAddr:  metadata.Source.UDPAddr(),
			lAddr:  conn.LocalAddr(),
			buff:   buff,
		}
		cPacket.rAddr = N.NewCustomAddr(h.Type.String(), connID, cPacket.rAddr) // for tunnel's handleUDPConn
		if lAddr := getInAddr(ctx); lAddr != nil {
			cPacket.lAddr = lAddr
		}
		h.handlePacket(ctx, cPacket, metadata.Source, dest)
	}
	return nil
}

type localAddr interface {
	LocalAddr() net.Addr
}

func (h *ListenerHandler) NewPacket(ctx context.Context, key netip.AddrPort, buffer *buf.Buffer, metadata M.Metadata, init func(natConn network.PacketConn) network.PacketWriter) {
	writer := bufio.NewNetPacketWriter(init(nil))
	mutex := sync.Mutex{}
	cPacket := &packet{
		writer: &writer,
		mutex:  &mutex,
		rAddr:  metadata.Source.UDPAddr(), // TODO: using key argument to make a SNAT key
		buff:   buffer,
	}
	if conn, ok := common.Cast[localAddr](writer); ok { // tun does not have real inAddr
		cPacket.lAddr = conn.LocalAddr()
	}
	h.handlePacket(ctx, cPacket, metadata.Source, metadata.Destination)
}

func (h *ListenerHandler) ShouldHandleIPPacket(ctx context.Context, metadata M.Metadata) bool {
	cMetadata := h.ipPacketMetadata(ctx, metadata)
	policy, ok := h.Tunnel.(interface {
		ShouldHandleIPPacket(metadata *C.Metadata) bool
	})
	return ok && policy.ShouldHandleIPPacket(cMetadata)
}

// NewIPPacket handles a complete IP packet selected for the L3 GLX path.
func (h *ListenerHandler) NewIPPacket(ctx context.Context, packet []byte, metadata M.Metadata) {
	cMetadata := h.ipPacketMetadata(ctx, metadata)
	h.Tunnel.HandleIPPacket(packet, cMetadata)
}

func (h *ListenerHandler) ipPacketMetadata(ctx context.Context, metadata M.Metadata) *C.Metadata {
	cMetadata := &C.Metadata{
		NetWork: C.TCP,
		Type:    h.Type,
	}
	inbound.ApplyAdditions(cMetadata, inbound.WithDstAddr(metadata.Destination), inbound.WithSrcAddr(metadata.Source))
	inbound.ApplyAdditions(cMetadata, h.Additions...)
	inbound.ApplyAdditions(cMetadata, getAdditions(ctx)...)
	return cMetadata
}

func (h *ListenerHandler) handlePacket(ctx context.Context, cPacket *packet, source M.Socksaddr, destination M.Socksaddr) {
	cMetadata := &C.Metadata{
		NetWork: C.UDP,
		Type:    h.Type,
	}
	if source.IsIP() && source.Fqdn == "" {
		cMetadata.RawSrcAddr = source.Unwrap().UDPAddr()
	}
	if destination.IsIP() && destination.Fqdn == "" {
		cMetadata.RawDstAddr = destination.Unwrap().UDPAddr()
	}
	inbound.ApplyAdditions(cMetadata, inbound.WithDstAddr(destination), inbound.WithSrcAddr(source), inbound.WithInAddr(cPacket.InAddr()))
	inbound.ApplyAdditions(cMetadata, h.Additions...)
	inbound.ApplyAdditions(cMetadata, getAdditions(ctx)...)

	// Only GLX-selected TUN UDP is promoted to L3. DIRECT keeps the native
	// packet path so mihomo can open a physical-interface UDP socket.
	if cMetadata.Type == C.TUN && shouldHandleRawIPPacket(h.Tunnel, cMetadata) {
		cMetadata.RawIPWriteBack = cPacket
		raw := buildRawUDPPacket(cMetadata.SrcIP, cMetadata.DstIP, cMetadata.SrcPort, cMetadata.DstPort, cPacket.Data())
		if len(raw) > 0 {
			h.Tunnel.HandleIPPacket(raw, cMetadata)
			cPacket.Drop()
			return
		}
	}
	h.Tunnel.HandleUDPPacket(cPacket, cMetadata)
}

func shouldHandleRawIPPacket(tunnel C.Tunnel, metadata *C.Metadata) bool {
	policy, ok := tunnel.(interface {
		ShouldHandleIPPacket(metadata *C.Metadata) bool
	})
	return ok && policy.ShouldHandleIPPacket(metadata)
}

func buildRawUDPPacket(srcIP, dstIP netip.Addr, srcPort, dstPort uint16, payload []byte) []byte {
	if srcIP.Is4() && dstIP.Is4() {
		return buildIPv4UDPPacket(srcIP, dstIP, srcPort, dstPort, payload)
	}
	if srcIP.Is6() && dstIP.Is6() {
		return buildIPv6UDPPacket(srcIP, dstIP, srcPort, dstPort, payload)
	}
	return nil
}

func buildIPv4UDPPacket(srcIP, dstIP netip.Addr, srcPort, dstPort uint16, payload []byte) []byte {
	if !srcIP.Is4() || !dstIP.Is4() {
		return nil
	}
	ipHeaderLen := 20
	udpHeaderLen := 8
	totalLen := ipHeaderLen + udpHeaderLen + len(payload)
	if totalLen > 0xffff {
		return nil
	}

	pkt := make([]byte, totalLen)
	// IPv4 header
	pkt[0] = 0x45 // version=4, ihl=5
	pkt[1] = 0x00 // dscp/ecn
	binary.BigEndian.PutUint16(pkt[2:4], uint16(totalLen))
	binary.BigEndian.PutUint16(pkt[4:6], 0)    // identification
	binary.BigEndian.PutUint16(pkt[6:8], 0x00) // flags/fragment offset
	pkt[8] = 64                                // ttl
	pkt[9] = 17                                // protocol=UDP
	copy(pkt[12:16], srcIP.AsSlice())
	copy(pkt[16:20], dstIP.AsSlice())
	csum := ipv4HeaderChecksum(pkt[:ipHeaderLen])
	binary.BigEndian.PutUint16(pkt[10:12], csum)

	// UDP header + payload
	binary.BigEndian.PutUint16(pkt[20:22], srcPort)
	binary.BigEndian.PutUint16(pkt[22:24], dstPort)
	binary.BigEndian.PutUint16(pkt[24:26], uint16(udpHeaderLen+len(payload)))
	binary.BigEndian.PutUint16(pkt[26:28], 0) // checksum optional in IPv4
	copy(pkt[28:], payload)
	return pkt
}

func buildIPv6UDPPacket(srcIP, dstIP netip.Addr, srcPort, dstPort uint16, payload []byte) []byte {
	if !srcIP.Is6() || !dstIP.Is6() {
		return nil
	}
	ipHeaderLen := 40
	udpHeaderLen := 8
	payloadLen := udpHeaderLen + len(payload)
	if payloadLen > 0xffff {
		return nil
	}
	totalLen := ipHeaderLen + payloadLen

	pkt := make([]byte, totalLen)
	// IPv6 header
	pkt[0] = 0x60 // version=6
	// traffic class + flow label are 0 by default
	binary.BigEndian.PutUint16(pkt[4:6], uint16(payloadLen))
	pkt[6] = 17 // next header = UDP
	pkt[7] = 64 // hop limit
	copy(pkt[8:24], srcIP.AsSlice())
	copy(pkt[24:40], dstIP.AsSlice())

	// UDP header + payload
	binary.BigEndian.PutUint16(pkt[40:42], srcPort)
	binary.BigEndian.PutUint16(pkt[42:44], dstPort)
	binary.BigEndian.PutUint16(pkt[44:46], uint16(payloadLen))
	udpChecksum := ipv6UDPChecksum(srcIP.As16(), dstIP.As16(), pkt[40:48], payload)
	binary.BigEndian.PutUint16(pkt[46:48], udpChecksum)
	copy(pkt[48:], payload)
	return pkt
}

func ipv4HeaderChecksum(hdr []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(hdr); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(hdr[i : i+2]))
	}
	for sum > 0xffff {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}

func ipv6UDPChecksum(src, dst [16]byte, udpHeader []byte, payload []byte) uint16 {
	var sum uint32
	add16 := func(v uint16) {
		sum += uint32(v)
	}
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
	add16(0x0011) // next header = UDP

	// UDP checksum field must be zero when computing checksum.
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

func (h *ListenerHandler) NewError(ctx context.Context, err error) {
	log.Warnln("%s listener get error: %+v", h.Type.String(), err)
}

func (h *ListenerHandler) TypeMutation(typ C.Type) *ListenerHandler {
	handler := *h
	handler.Type = typ
	return &handler
}

func ShouldIgnorePacketError(err error) bool {
	// ignore simple error
	if E.IsTimeout(err) || E.IsClosed(err) || E.IsCanceled(err) {
		return true
	}
	return false
}

type packet struct {
	writer *network.NetPacketWriter
	mutex  *sync.Mutex
	rAddr  net.Addr
	lAddr  net.Addr
	buff   *buf.Buffer
}

func (c *packet) Data() []byte {
	return c.buff.Bytes()
}

// WriteBack wirtes UDP packet with source(ip, port) = `addr`
func (c *packet) WriteBack(b []byte, addr net.Addr) (n int, err error) {
	if addr == nil {
		err = errors.New("address is invalid")
		return
	}

	c.mutex.Lock()
	defer c.mutex.Unlock()
	conn := *c.writer
	if conn == nil {
		err = errors.New("writeBack to closed connection")
		return
	}

	return conn.WriteTo(b, addr)
}

// LocalAddr returns the source IP/Port of UDP Packet
func (c *packet) LocalAddr() net.Addr {
	return c.rAddr
}

func (c *packet) Drop() {
	c.buff.Release()
}

func (c *packet) InAddr() net.Addr {
	return c.lAddr
}
