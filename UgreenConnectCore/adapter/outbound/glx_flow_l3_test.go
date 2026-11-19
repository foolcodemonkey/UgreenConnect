//go:build with_gvisor

package outbound

import (
	"bytes"
	"context"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/metacubex/mihomo/component/flowl3"
	C "github.com/metacubex/mihomo/constant"
)

type splitPacketView struct {
	parts [][]byte
}

func (p splitPacketView) Len() int {
	length := 0
	for _, part := range p.parts {
		length += len(part)
	}
	return length
}

func (p splitPacketView) CopyTo(dst []byte) int {
	written := 0
	for _, part := range p.parts {
		written += copy(dst[written:], part)
		if written == len(dst) {
			break
		}
	}
	return written
}

type fakeGLXFlowEngine struct {
	remote netip.AddrPort
	route  flowl3.Route
}

func (e *fakeGLXFlowEngine) DialTCP(_ context.Context, remote netip.AddrPort, route flowl3.Route) (net.Conn, error) {
	e.remote = remote
	e.route = route
	left, right := net.Pipe()
	_ = right.Close()
	return left, nil
}

func (e *fakeGLXFlowEngine) OpenUDP(context.Context, flowl3.Route) (net.PacketConn, error) {
	return nil, nil
}

func (e *fakeGLXFlowEngine) InjectInbound([]byte) bool { return false }

func (e *fakeGLXFlowEngine) Drain(context.Context) error { return nil }

func (e *fakeGLXFlowEngine) Snapshot() flowl3.Snapshot {
	return flowl3.Snapshot{Available: true, Ready: true}
}

func TestGLXFlowL3DialUsesLocalEngineAndPinnedExitTarget(t *testing.T) {
	glx, err := NewGLX(GLXOption{
		Name:                   "PROXY_US",
		Server:                 "61.145.124.80",
		Port:                   2288,
		TunnelID:               275,
		LinkID:                 276,
		RouteLabel:             19923216,
		PayloadMode:            "flow_over_l3",
		FlowL3LocalAddress:     "100.63.1.46/32",
		FlowL3MTU:              1400,
		TargetExitCode:         "US",
		TargetExitSN:           "sn-us",
		TargetNEL:              "19.17.0",
		TargetRouteExt:         0,
		TargetRouteLabel:       19923216,
		TargetGeneration:       9,
		StrictTargetRouteLabel: true,
		RawIPRoutes: []GLXRawIPRouteOption{
			{CIDR: "0.0.0.0/0", RouteLabel: 19923216},
		},
	})
	if err != nil {
		t.Fatalf("new GLX: %v", err)
	}
	fakeEngine := &fakeGLXFlowEngine{}
	glx.flowEngine = fakeEngine

	conn, err := glx.DialContext(context.Background(), &C.Metadata{
		NetWork: C.TCP,
		Type:    C.TUN,
		DstIP:   netip.MustParseAddr("142.250.72.36"),
		DstPort: 443,
		Host:    "www.google.com",
	})
	if err != nil {
		t.Fatalf("flow-l3 dial: %v", err)
	}
	defer conn.Close()

	if fakeEngine.remote != netip.MustParseAddrPort("142.250.72.36:443") {
		t.Fatalf("remote = %s", fakeEngine.remote)
	}
	if fakeEngine.route.Exit.Code != "US" || fakeEngine.route.Exit.SN != "sn-us" || fakeEngine.route.Exit.NEL != "19.17.0" {
		t.Fatalf("exit target = %+v", fakeEngine.route.Exit)
	}
	if fakeEngine.route.Exit.RouteLabel != 19923216 || fakeEngine.route.Exit.Generation != 9 {
		t.Fatalf("pinned route = %+v", fakeEngine.route.Exit)
	}
	if fakeEngine.route.Writer != glx {
		t.Fatalf("packet writer = %T, want GLX", fakeEngine.route.Writer)
	}
	if fakeEngine.route.Domain != "www.google.com" {
		t.Fatalf("route domain = %q", fakeEngine.route.Domain)
	}
}

func TestGLXFlowL3DialResolvesDomainThroughCoreResolver(t *testing.T) {
	originalResolver := resolveGLXFlowIP
	defer func() { resolveGLXFlowIP = originalResolver }()
	wantIP := netip.MustParseAddr("142.250.72.36")
	resolveCalls := 0
	resolveGLXFlowIP = func(_ context.Context, host string) (netip.Addr, error) {
		resolveCalls++
		if host != "www.google.com" {
			t.Fatalf("resolver host=%q", host)
		}
		return wantIP, nil
	}

	glx, err := NewGLX(GLXOption{
		Name: "PROXY_US", Server: "61.145.124.80", Port: 2288,
		TunnelID: 275, LinkID: 276, RouteLabel: 19923216,
		PayloadMode: "flow_over_l3", FlowL3LocalAddress: "100.63.1.46/32", FlowL3MTU: 1400,
		TargetExitCode: "US", TargetExitSN: "sn-us", TargetNEL: "19.17.0",
		TargetRouteLabel: 19923216, TargetGeneration: 9, StrictTargetRouteLabel: true,
	})
	if err != nil {
		t.Fatalf("new GLX: %v", err)
	}
	fakeEngine := &fakeGLXFlowEngine{}
	glx.flowEngine = fakeEngine
	conn, err := glx.DialContext(context.Background(), &C.Metadata{
		NetWork: C.TCP, Type: C.TUN, Host: "www.google.com", DstPort: 443,
	})
	if err != nil {
		t.Fatalf("flow-l3 domain dial: %v", err)
	}
	defer conn.Close()
	if resolveCalls != 1 {
		t.Fatalf("resolver calls=%d want 1", resolveCalls)
	}
	if fakeEngine.remote != netip.AddrPortFrom(wantIP, 443) {
		t.Fatalf("gVisor remote=%s want %s:443", fakeEngine.remote, wantIP)
	}
	if fakeEngine.route.Domain != "www.google.com" {
		t.Fatalf("route domain=%q", fakeEngine.route.Domain)
	}
}

func TestGLXRuntimeSnapshotIncludesFlowL3(t *testing.T) {
	snapshot := GLXRuntimeSnapshot()
	flowSnapshot, ok := snapshot["flowL3"].(flowl3.Snapshot)
	if !ok {
		t.Fatalf("flowL3 snapshot = %T, want flowl3.Snapshot", snapshot["flowL3"])
	}
	if !flowSnapshot.Available {
		t.Fatal("flow-l3 should be available in with_gvisor build")
	}
}

func TestGLXFrameWriterPreservesSegmentedPacketPayload(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("listen UDP: %v", err)
	}
	defer server.Close()
	client, err := net.DialUDP("udp4", nil, server.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatalf("dial UDP: %v", err)
	}
	defer client.Close()

	session := &glxSession{
		remoteAddr: server.LocalAddr().String(),
		udpConn:    client,
		key:        glxSessionKey{linkID: 276},
	}
	payload := splitPacketView{parts: [][]byte{
		{0x45, 0x00, 0x00, 0x1c},
		{0x12, 0x34, 0x00, 0x00, 0x40, 0x11},
		make([]byte, 18),
	}}
	if err := session.writeFrameViewWithRoute(payload, 7, 19923216); err != nil {
		t.Fatalf("write segmented frame: %v", err)
	}

	if err := server.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	frame := make([]byte, 2048)
	n, _, err := server.ReadFromUDP(frame)
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	frame = frame[:n]
	if len(frame) != glxFrameHeaderSize+glxFrameDataHeaderSize+payload.Len() {
		t.Fatalf("frame length=%d", len(frame))
	}
	header := decodeGLXHeader24(frame[:glxFrameHeaderSize])
	if header.magic != glxMagicValue || header.dstLinkID != 276 || header.flowID != glxNoFlowID {
		t.Fatalf("GLX header=%+v", header)
	}
	dataHeader := decodeGLXDataHeader8(frame[glxFrameHeaderSize : glxFrameHeaderSize+glxFrameDataHeaderSize])
	if dataHeader.routeExt != 7 || dataHeader.routeLow != 19923216 {
		t.Fatalf("data header=%+v", dataHeader)
	}
	wantPayload := make([]byte, payload.Len())
	payload.CopyTo(wantPayload)
	if got := frame[glxFrameHeaderSize+glxFrameDataHeaderSize:]; !bytes.Equal(got, wantPayload) {
		t.Fatalf("payload=%x want=%x", got, wantPayload)
	}
	if got := atomic.LoadUint64(&session.txPacketViewWrites); got != 1 {
		t.Fatalf("packet-view writes=%d want=1", got)
	}
}

func TestGLXDataPayloadBorrowsOnlyInnerPacket(t *testing.T) {
	body := append(make([]byte, glxFrameDataHeaderSize), []byte{0x45, 0x00, 0x00, 0x14}...)
	payload := borrowGLXDataPayload(body)
	if !bytes.Equal(payload, []byte{0x45, 0x00, 0x00, 0x14}) {
		t.Fatalf("payload=%x", payload)
	}
	if cap(payload) != len(payload) {
		t.Fatalf("payload capacity=%d want=%d", cap(payload), len(payload))
	}
	payload[0] = 0x46
	if body[glxFrameDataHeaderSize] != 0x46 {
		t.Fatal("payload was copied instead of borrowing the read buffer")
	}
}

func TestGLXFramePoolBypassesOversizedFrame(t *testing.T) {
	session := &glxSession{}
	frame, pooled := session.acquireDataFrame(glxPooledDataFrameSize + 1)
	if len(frame) != glxPooledDataFrameSize+1 || pooled != nil {
		t.Fatalf("oversized frame len=%d pooled=%t", len(frame), pooled != nil)
	}
	if got := atomic.LoadUint64(&session.txFramePoolBypass); got != 1 {
		t.Fatalf("pool bypass=%d want=1", got)
	}
}
