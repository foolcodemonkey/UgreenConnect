//go:build with_gvisor

package flowl3

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/metacubex/gvisor/pkg/buffer"
	"github.com/metacubex/gvisor/pkg/tcpip"
	"github.com/metacubex/gvisor/pkg/tcpip/adapters/gonet"
	"github.com/metacubex/gvisor/pkg/tcpip/header"
	"github.com/metacubex/gvisor/pkg/tcpip/network/ipv4"
	"github.com/metacubex/gvisor/pkg/tcpip/stack"
	"github.com/metacubex/gvisor/pkg/tcpip/transport/icmp"
	"github.com/metacubex/gvisor/pkg/tcpip/transport/tcp"
	"github.com/metacubex/gvisor/pkg/tcpip/transport/udp"
	"github.com/metacubex/gvisor/pkg/waiter"
)

const flowL3NIC tcpip.NICID = 1

const maxInboundBufferLeases = 256

type outboundPacket struct {
	binding routeBinding
	packet  *stack.PacketBuffer
}

type gvisorEngine struct {
	config   Config
	stack    *stack.Stack
	link     *flowLinkEndpoint
	routes   *routeTable
	ctx      context.Context
	cancel   context.CancelFunc
	outbound chan outboundPacket
	workers  sync.WaitGroup

	draining  atomic.Bool
	closed    atomic.Bool
	closeOnce sync.Once

	activeTCP        atomic.Uint64
	activeUDP        atomic.Uint64
	outboundPackets  atomic.Uint64
	inboundPackets   atomic.Uint64
	outboundBytes    atomic.Uint64
	inboundBytes     atomic.Uint64
	tupleMisses      atomic.Uint64
	queueDrops       atomic.Uint64
	writeErrors      atomic.Uint64
	packetViewWrites atomic.Uint64
	copyFallbacks    atomic.Uint64
	queuedBytes      atomic.Uint64
	peakQueuedBytes  atomic.Uint64

	inboundSlots             chan struct{}
	inboundViews             chan *buffer.View
	inboundPacketLeases      sync.Pool
	inboundOwnedWrites       atomic.Uint64
	inboundCopyFallbacks     atomic.Uint64
	inboundBufferPoolHits    atomic.Uint64
	inboundBufferPoolMisses  atomic.Uint64
	inboundBufferPoolBypass  atomic.Uint64
	inboundBufferReadWaiters atomic.Int64
	inboundBufferOutstanding atomic.Int64
}

type ownedInboundPacket struct {
	engine        *gvisorEngine
	view          *buffer.View
	leaseFinished bool
	returned      bool
	readStarted   bool
	readFinished  bool
	countedFrame  bool
}

func newGVisorEngine(rawConfig Config) (*gvisorEngine, error) {
	config, err := normalizeConfig(rawConfig)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	engine := &gvisorEngine{
		config:   config,
		routes:   newRouteTable(),
		ctx:      ctx,
		cancel:   cancel,
		outbound: make(chan outboundPacket, config.PacketQueueSize),
	}
	inboundLimit := config.PacketQueueSize
	if inboundLimit > maxInboundBufferLeases {
		inboundLimit = maxInboundBufferLeases
	}
	engine.inboundSlots = make(chan struct{}, inboundLimit)
	engine.inboundViews = make(chan *buffer.View, inboundLimit)
	engine.stack = stack.New(stack.Options{
		NetworkProtocols: []stack.NetworkProtocolFactory{
			ipv4.NewProtocol,
		},
		TransportProtocols: []stack.TransportProtocolFactory{
			tcp.NewProtocol,
			udp.NewProtocol,
			icmp.NewProtocol4,
		},
		HandleLocal: true,
	})
	engine.link = &flowLinkEndpoint{engine: engine, mtu: config.MTU}
	if err := engine.stack.CreateNIC(flowL3NIC, engine.link); err != nil {
		cancel()
		return nil, fmt.Errorf("create flow-l3 NIC: %s", err.String())
	}
	address := tcpip.AddrFrom4(config.LocalIPv4.Addr().As4())
	protocolAddress := tcpip.ProtocolAddress{
		Protocol: ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddressWithPrefix{
			Address:   address,
			PrefixLen: 32,
		},
	}
	if err := engine.stack.AddProtocolAddress(flowL3NIC, protocolAddress, stack.AddressProperties{}); err != nil {
		cancel()
		engine.stack.Close()
		return nil, fmt.Errorf("add flow-l3 IPv4 address: %s", err.String())
	}
	if err := engine.stack.SetPortRange(config.EphemeralPortStart, config.EphemeralPortEnd); err != nil {
		cancel()
		engine.stack.Close()
		return nil, fmt.Errorf("set flow-l3 ephemeral port range: %s", err.String())
	}
	sack := tcpip.TCPSACKEnabled(true)
	if err := engine.stack.SetTransportProtocolOption(tcp.ProtocolNumber, &sack); err != nil {
		cancel()
		engine.stack.Close()
		return nil, fmt.Errorf("enable flow-l3 TCP SACK: %s", err.String())
	}
	congestion := tcpip.CongestionControlOption("cubic")
	if err := engine.stack.SetTransportProtocolOption(tcp.ProtocolNumber, &congestion); err != nil {
		cancel()
		engine.stack.Close()
		return nil, fmt.Errorf("set flow-l3 congestion control: %s", err.String())
	}
	engine.stack.AddRoute(tcpip.Route{Destination: header.IPv4EmptySubnet, NIC: flowL3NIC})
	engine.workers.Add(1)
	go engine.packetWorker()
	return engine, nil
}

func (e *gvisorEngine) DialTCP(ctx context.Context, remote netip.AddrPort, route Route) (net.Conn, error) {
	if e == nil || e.closed.Load() || e.draining.Load() {
		return nil, ErrNotReady
	}
	if !remote.IsValid() || !remote.Addr().Is4() || remote.Port() == 0 {
		return nil, fmt.Errorf("%w: invalid IPv4 TCP target %s", ErrTargetUnresolved, remote)
	}
	if route.Writer == nil {
		return nil, ErrExitRouteMissing
	}

	var waitQueue waiter.Queue
	endpoint, endpointErr := e.stack.NewEndpoint(tcp.ProtocolNumber, ipv4.ProtocolNumber, &waitQueue)
	if endpointErr != nil {
		return nil, fmt.Errorf("create flow-l3 TCP endpoint: %s", endpointErr.String())
	}
	closeEndpoint := true
	defer func() {
		if closeEndpoint {
			endpoint.Close()
		}
	}()

	bindAddress := tcpip.FullAddress{
		NIC:  flowL3NIC,
		Addr: tcpip.AddrFrom4(e.config.LocalIPv4.Addr().As4()),
	}
	if bindErr := endpoint.Bind(bindAddress); bindErr != nil {
		return nil, fmt.Errorf("bind flow-l3 TCP endpoint: %s", bindErr.String())
	}
	localAddress, localErr := endpoint.GetLocalAddress()
	if localErr != nil {
		return nil, fmt.Errorf("get flow-l3 TCP local address: %s", localErr.String())
	}
	local := netip.AddrPortFrom(addrFromTCPIPAddress(localAddress.Addr), localAddress.Port)
	ownerID, err := e.routes.registerTCP(local, remote, route)
	if err != nil {
		return nil, err
	}
	registered := true
	defer func() {
		if registered {
			e.routes.removeOwner(ownerID)
		}
	}()

	waitEntry, notify := waiter.NewChannelEntry(waiter.WritableEvents)
	waitQueue.EventRegister(&waitEntry)
	defer waitQueue.EventUnregister(&waitEntry)
	remoteAddress := tcpip.FullAddress{
		NIC:  flowL3NIC,
		Addr: tcpip.AddrFrom4(remote.Addr().As4()),
		Port: remote.Port(),
	}
	connectErr := endpoint.Connect(remoteAddress)
	if _, started := connectErr.(*tcpip.ErrConnectStarted); started {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-e.ctx.Done():
			return nil, ErrNotReady
		case <-notify:
		}
		connectErr = endpoint.LastError()
	}
	if connectErr != nil {
		return nil, &net.OpError{
			Op:   "connect",
			Net:  "tcp",
			Addr: net.TCPAddrFromAddrPort(remote),
			Err:  gonet.TranslateNetstackError(connectErr),
		}
	}

	endpoint.SocketOptions().SetKeepAlive(true)
	keepAliveIdle := tcpip.KeepaliveIdleOption(15 * time.Second)
	_ = endpoint.SetSockOpt(&keepAliveIdle)
	keepAliveInterval := tcpip.KeepaliveIntervalOption(15 * time.Second)
	_ = endpoint.SetSockOpt(&keepAliveInterval)

	registered = false
	closeEndpoint = false
	e.activeTCP.Add(1)
	return &ownedTCPConn{
		TCPConn: gonet.NewTCPConn(&waitQueue, endpoint),
		engine:  e,
		ownerID: ownerID,
	}, nil
}

func (e *gvisorEngine) OpenUDP(_ context.Context, route Route) (net.PacketConn, error) {
	if e == nil || e.closed.Load() || e.draining.Load() {
		return nil, ErrNotReady
	}
	if route.Writer == nil {
		return nil, ErrExitRouteMissing
	}
	bindAddress := tcpip.FullAddress{
		NIC:  flowL3NIC,
		Addr: tcpip.AddrFrom4(e.config.LocalIPv4.Addr().As4()),
	}
	packetConn, err := gonet.DialUDP(e.stack, &bindAddress, nil, ipv4.ProtocolNumber)
	if err != nil {
		return nil, fmt.Errorf("open flow-l3 UDP endpoint: %w", err)
	}
	localUDP, ok := packetConn.LocalAddr().(*net.UDPAddr)
	if !ok || localUDP == nil {
		_ = packetConn.Close()
		return nil, fmt.Errorf("flow-l3 UDP endpoint returned invalid local address")
	}
	ownerID, err := e.routes.registerUDP(localUDP.AddrPort(), route)
	if err != nil {
		_ = packetConn.Close()
		return nil, err
	}
	e.activeUDP.Add(1)
	return &ownedPacketConn{
		PacketConn: packetConn,
		engine:     e,
		ownerID:    ownerID,
	}, nil
}

func (e *gvisorEngine) InjectInbound(packet []byte) bool {
	if e == nil || e.closed.Load() || len(packet) == 0 {
		return false
	}
	if _, ok := e.routes.lookupInbound(packet); !ok {
		e.tupleMisses.Add(1)
		return false
	}
	packetBuffer := stack.NewPacketBuffer(stack.PacketBufferOptions{
		Payload: buffer.MakeWithData(packet),
	})
	e.inboundCopyFallbacks.Add(1)
	e.link.deliver(ipv4.ProtocolNumber, packetBuffer)
	packetBuffer.DecRef()
	e.inboundPackets.Add(1)
	e.inboundBytes.Add(uint64(len(packet)))
	return true
}

func (e *gvisorEngine) acquireInboundPacket(size int) OwnedInboundPacket {
	if e == nil || e.closed.Load() || e.draining.Load() || size <= 0 || size > buffer.MaxChunkSize {
		if e != nil {
			e.inboundBufferPoolBypass.Add(1)
		}
		return nil
	}
	select {
	case e.inboundSlots <- struct{}{}:
	default:
		e.inboundBufferPoolBypass.Add(1)
		return nil
	}

	var view *buffer.View
	select {
	case view = <-e.inboundViews:
		e.inboundBufferPoolHits.Add(1)
		view.Reset()
		if view.Capacity() < size {
			view.Release()
			e.inboundBufferPoolMisses.Add(1)
			view = buffer.NewView(size)
		}
	default:
		e.inboundBufferPoolMisses.Add(1)
		view = buffer.NewView(size)
	}
	e.inboundBufferReadWaiters.Add(1)
	var packet *ownedInboundPacket
	if cached := e.inboundPacketLeases.Get(); cached != nil {
		packet = cached.(*ownedInboundPacket)
	} else {
		packet = &ownedInboundPacket{}
	}
	*packet = ownedInboundPacket{engine: e, view: view}
	return packet
}

type ownedInboundReadOnce struct {
	read func([]byte) (int, error)
	done bool
}

func (r *ownedInboundReadOnce) Read(destination []byte) (int, error) {
	if len(destination) == 0 {
		return 0, nil
	}
	if r.done || r.read == nil {
		return 0, io.EOF
	}
	r.done = true
	n, err := r.read(destination)
	if err == nil {
		err = io.EOF
	}
	return n, err
}

func (p *ownedInboundPacket) ReadFrom(read func([]byte) (int, error)) (n int, err error) {
	if p == nil || p.leaseFinished || p.returned || p.view == nil || p.readStarted {
		return 0, ErrNotReady
	}
	p.readStarted = true
	defer func() {
		p.readFinished = true
		p.engine.inboundBufferReadWaiters.Add(-1)
		if n > 0 {
			p.countedFrame = true
			p.engine.inboundBufferOutstanding.Add(1)
		}
	}()
	reader := ownedInboundReadOnce{read: read}
	readCount, readErr := p.view.ReadFrom(&reader)
	return int(readCount), readErr
}

func (p *ownedInboundPacket) Bytes() []byte {
	if p == nil || p.leaseFinished || p.returned || p.view == nil {
		return nil
	}
	return p.view.AsSlice()
}

func (p *ownedInboundPacket) CommitFrame(frameLength int, payloadOffset int) bool {
	if p == nil || p.leaseFinished || p.returned || p.view == nil || p.engine == nil {
		return false
	}
	if frameLength <= 0 || frameLength > p.view.Size() || payloadOffset < 0 || payloadOffset >= frameLength {
		return false
	}
	engine := p.engine
	if engine.closed.Load() || engine.draining.Load() {
		return false
	}
	payload := p.view.AsSlice()[payloadOffset:frameLength]
	if _, ok := engine.routes.lookupInbound(payload); !ok {
		return false
	}

	p.view.CapLength(frameLength)
	p.view.TrimFront(payloadOffset)
	payloadLength := len(payload)
	packetBuffer := stack.NewPacketBuffer(stack.PacketBufferOptions{
		Payload: buffer.MakeWithView(p.view),
	})
	p.view = nil
	func() {
		defer packetBuffer.DecRef()
		engine.link.deliver(ipv4.ProtocolNumber, packetBuffer)
	}()
	engine.inboundOwnedWrites.Add(1)
	engine.inboundPackets.Add(1)
	engine.inboundBytes.Add(uint64(payloadLength))
	p.finishLease()
	return true
}

func (p *ownedInboundPacket) Release() {
	if p == nil || p.returned {
		return
	}
	if p.view != nil {
		engine := p.engine
		view := p.view
		p.view = nil
		view.Reset()
		if engine != nil && !engine.closed.Load() {
			select {
			case engine.inboundViews <- view:
			default:
				engine.inboundBufferPoolBypass.Add(1)
				view.Release()
			}
		} else {
			view.Release()
		}
	}
	p.finishLease()
	engine := p.engine
	p.engine = nil
	p.returned = true
	if engine != nil && !engine.closed.Load() {
		engine.inboundPacketLeases.Put(p)
	}
}

func (p *ownedInboundPacket) finishLease() {
	if p == nil || p.leaseFinished {
		return
	}
	p.leaseFinished = true
	if p.engine != nil {
		if !p.readFinished {
			p.readFinished = true
			p.engine.inboundBufferReadWaiters.Add(-1)
		}
		if p.countedFrame {
			p.countedFrame = false
			p.engine.inboundBufferOutstanding.Add(-1)
		}
		<-p.engine.inboundSlots
	}
}

func (e *gvisorEngine) Drain(ctx context.Context) error {
	if e == nil {
		return nil
	}
	e.draining.Store(true)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for e.activeTCP.Load() != 0 || e.activeUDP.Load() != 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
	e.closeNow()
	return nil
}

func (e *gvisorEngine) Snapshot() Snapshot {
	if e == nil {
		return Snapshot{}
	}
	return Snapshot{
		Available:        true,
		Ready:            !e.closed.Load() && !e.draining.Load(),
		Draining:         e.draining.Load(),
		LocalIPv4:        e.config.LocalIPv4.String(),
		MTU:              e.config.MTU,
		ActiveTCP:        e.activeTCP.Load(),
		ActiveUDP:        e.activeUDP.Load(),
		RouteEntries:     e.routes.len(),
		OutboundPackets:  e.outboundPackets.Load(),
		InboundPackets:   e.inboundPackets.Load(),
		OutboundBytes:    e.outboundBytes.Load(),
		InboundBytes:     e.inboundBytes.Load(),
		TupleMisses:      e.tupleMisses.Load(),
		QueueDrops:       e.queueDrops.Load(),
		WriteErrors:      e.writeErrors.Load(),
		PacketViewWrites: e.packetViewWrites.Load(),
		CopyFallbacks:    e.copyFallbacks.Load(),
		QueuedBytes:      e.queuedBytes.Load(),
		PeakQueuedBytes:  e.peakQueuedBytes.Load(),

		InboundOwnedWrites:       e.inboundOwnedWrites.Load(),
		InboundCopyFallbacks:     e.inboundCopyFallbacks.Load(),
		InboundBufferPoolHits:    e.inboundBufferPoolHits.Load(),
		InboundBufferPoolMisses:  e.inboundBufferPoolMisses.Load(),
		InboundBufferPoolBypass:  e.inboundBufferPoolBypass.Load(),
		InboundBufferReadWaiters: uint64(max(e.inboundBufferReadWaiters.Load(), 0)),
		InboundBufferOutstanding: uint64(max(e.inboundBufferOutstanding.Load(), 0)),
	}
}

func (e *gvisorEngine) closeNow() {
	if e == nil {
		return
	}
	e.closeOnce.Do(func() {
		e.closed.Store(true)
		e.draining.Store(true)
		e.cancel()
		e.stack.Close()
		for _, endpoint := range e.stack.CleanupEndpoints() {
			endpoint.Abort()
		}
		e.stack.Wait()
		e.workers.Wait()
		e.releaseQueuedPackets()
		for {
			select {
			case view := <-e.inboundViews:
				view.Release()
			default:
				return
			}
		}
	})
}

func (e *gvisorEngine) packetWorker() {
	defer e.workers.Done()
	for {
		select {
		case <-e.ctx.Done():
			return
		case outbound := <-e.outbound:
			e.subtractQueuedBytes(outbound.packet.Size())
			view := packetBufferView{packet: outbound.packet}
			var err error
			if writer, ok := outbound.binding.route.Writer.(PacketViewWriter); ok {
				e.packetViewWrites.Add(1)
				err = writer.WriteFlowIPPacketView(e.ctx, outbound.binding.route.Exit, view)
			} else {
				e.copyFallbacks.Add(1)
				packet := make([]byte, view.Len())
				if copied := view.CopyTo(packet); copied != len(packet) {
					err = fmt.Errorf("copy flow-l3 packet: copied=%d want=%d", copied, len(packet))
				} else {
					err = outbound.binding.route.Writer.WriteFlowIPPacket(e.ctx, outbound.binding.route.Exit, packet)
				}
			}
			outbound.packet.DecRef()
			if err != nil && !errors.Is(err, context.Canceled) {
				e.writeErrors.Add(1)
			}
		}
	}
}

func (e *gvisorEngine) enqueuePacket(packet *stack.PacketBuffer) {
	if packet == nil {
		return
	}
	if e == nil || e.closed.Load() {
		packet.DecRef()
		return
	}
	view := packetBufferView{packet: packet}
	binding, ok := e.routes.lookupOutboundView(view)
	if !ok {
		e.tupleMisses.Add(1)
		packet.DecRef()
		return
	}
	packetSize := packet.Size()
	queued := e.queuedBytes.Add(uint64(packetSize))
	e.updatePeakQueuedBytes(queued)
	select {
	case e.outbound <- outboundPacket{binding: binding, packet: packet}:
		e.outboundPackets.Add(1)
		e.outboundBytes.Add(uint64(packetSize))
	default:
		e.subtractQueuedBytes(packetSize)
		e.queueDrops.Add(1)
		packet.DecRef()
	}
}

func (e *gvisorEngine) updatePeakQueuedBytes(current uint64) {
	for peak := e.peakQueuedBytes.Load(); current > peak; peak = e.peakQueuedBytes.Load() {
		if e.peakQueuedBytes.CompareAndSwap(peak, current) {
			return
		}
	}
}

func (e *gvisorEngine) subtractQueuedBytes(size int) {
	if size > 0 {
		e.queuedBytes.Add(^uint64(size - 1))
	}
}

func (e *gvisorEngine) releaseQueuedPackets() {
	for {
		select {
		case outbound := <-e.outbound:
			e.subtractQueuedBytes(outbound.packet.Size())
			outbound.packet.DecRef()
		default:
			return
		}
	}
}

type ownedTCPConn struct {
	*gonet.TCPConn
	engine  *gvisorEngine
	ownerID uint64
	once    sync.Once
}

func (c *ownedTCPConn) Close() error {
	err := c.TCPConn.Close()
	c.once.Do(func() {
		c.engine.activeTCP.Add(^uint64(0))
		time.AfterFunc(time.Duration(c.engine.config.TCPTombstoneSeconds)*time.Second, func() {
			c.engine.routes.removeOwner(c.ownerID)
		})
	})
	return err
}

type ownedPacketConn struct {
	net.PacketConn
	engine   *gvisorEngine
	ownerID  uint64
	once     sync.Once
	closeErr error
}

func (c *ownedPacketConn) Close() error {
	c.once.Do(func() {
		// A closed UDP endpoint cannot consume late packets. Release its route
		// ownership before gVisor can recycle the local port for another flow.
		c.engine.routes.removeOwner(c.ownerID)
		c.closeErr = c.PacketConn.Close()
		c.engine.activeUDP.Add(^uint64(0))
	})
	return c.closeErr
}

type flowLinkEndpoint struct {
	engine     *gvisorEngine
	mtu        uint32
	mu         sync.RWMutex
	dispatcher stack.NetworkDispatcher
}

func (e *flowLinkEndpoint) MTU() uint32 { return e.mtu }

func (e *flowLinkEndpoint) SetMTU(mtu uint32) { e.mtu = mtu }

func (e *flowLinkEndpoint) MaxHeaderLength() uint16 { return 0 }

func (e *flowLinkEndpoint) LinkAddress() tcpip.LinkAddress { return "" }

func (e *flowLinkEndpoint) SetLinkAddress(tcpip.LinkAddress) {}

func (e *flowLinkEndpoint) Capabilities() stack.LinkEndpointCapabilities {
	return stack.CapabilityRXChecksumOffload
}

func (e *flowLinkEndpoint) Attach(dispatcher stack.NetworkDispatcher) {
	e.mu.Lock()
	e.dispatcher = dispatcher
	e.mu.Unlock()
}

func (e *flowLinkEndpoint) IsAttached() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.dispatcher != nil
}

func (e *flowLinkEndpoint) Wait() {}

func (e *flowLinkEndpoint) ARPHardwareType() header.ARPHardwareType {
	return header.ARPHardwareNone
}

func (e *flowLinkEndpoint) AddHeader(*stack.PacketBuffer) {}

func (e *flowLinkEndpoint) ParseHeader(*stack.PacketBuffer) bool { return true }

func (e *flowLinkEndpoint) WritePackets(list stack.PacketBufferList) (int, tcpip.Error) {
	packets := list.AsSlice()
	for _, packetBuffer := range packets {
		// The stack releases its send reference after WritePackets returns.
		// Keep a distinct reference for the asynchronous GLX writer queue.
		e.engine.enqueuePacket(packetBuffer.IncRef())
	}
	return len(packets), nil
}

func (e *flowLinkEndpoint) Close() {}

func (e *flowLinkEndpoint) SetOnCloseAction(func()) {}

func (e *flowLinkEndpoint) deliver(protocol tcpip.NetworkProtocolNumber, packet *stack.PacketBuffer) {
	e.mu.RLock()
	dispatcher := e.dispatcher
	e.mu.RUnlock()
	if dispatcher != nil {
		dispatcher.DeliverNetworkPacket(protocol, packet)
	}
}

func addrFromTCPIPAddress(address tcpip.Address) netip.Addr {
	if address.Len() == 4 {
		return netip.AddrFrom4(address.As4())
	}
	return netip.Addr{}
}

type packetBufferView struct {
	packet *stack.PacketBuffer
}

func (p packetBufferView) Len() int {
	if p.packet == nil {
		return 0
	}
	return p.packet.Size()
}

func (p packetBufferView) CopyTo(dst []byte) int {
	if p.packet == nil || len(dst) == 0 {
		return 0
	}
	views, offset := p.packet.AsViewList()
	written := 0
	for view := views.Front(); view != nil && written < len(dst); view = view.Next() {
		part := view.AsSlice()
		if offset >= len(part) {
			offset -= len(part)
			continue
		}
		part = part[offset:]
		offset = 0
		written += copy(dst[written:], part)
	}
	return written
}
