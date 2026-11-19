package tunnel

import (
	"context"
	"net/netip"
	"testing"

	C "github.com/metacubex/mihomo/constant"
)

func TestResolveRawIPWriterRejectsDirectLeaf(t *testing.T) {
	direct := &ipPacketPolicyTestProxy{name: "DIRECT", adapterType: C.Direct}
	writer, leaf, reason := resolveRawIPWriter(direct, &C.Metadata{})
	if writer != nil {
		t.Fatal("DIRECT unexpectedly exposes RawIPWriter")
	}
	if leaf != direct || reason != "no_raw_ip_capability" {
		t.Fatalf("leaf=%v reason=%q, want DIRECT/no_raw_ip_capability", leaf, reason)
	}
}

func TestResolveRawIPWriterRejectsSelectorEndingAtDirect(t *testing.T) {
	direct := &ipPacketPolicyTestProxy{name: "DIRECT", adapterType: C.Direct}
	group := &ipPacketPolicyTestProxy{name: "GROUP", adapterType: C.Selector, next: direct}
	writer, leaf, reason := resolveRawIPWriter(group, &C.Metadata{})
	if writer != nil {
		t.Fatal("selector ending at DIRECT unexpectedly exposes RawIPWriter")
	}
	if leaf != direct || reason != "no_raw_ip_capability" {
		t.Fatalf("leaf=%v reason=%q, want DIRECT/no_raw_ip_capability", leaf, reason)
	}
}

func TestResolveRawIPWriterSkipsTCPUDPWhenAdapterRequiresFlow(t *testing.T) {
	raw := &flowModeRawIPPacketPolicyTestProxy{
		rawIPPacketPolicyTestProxy: &rawIPPacketPolicyTestProxy{
			ipPacketPolicyTestProxy: &ipPacketPolicyTestProxy{name: "PROXY_US", adapterType: C.GLX},
		},
	}
	for _, network := range []C.NetWork{C.TCP, C.UDP} {
		writer, leaf, reason := resolveRawIPWriter(raw, &C.Metadata{NetWork: network, Type: C.TUN})
		if writer != nil || leaf != raw || reason != "raw_ip_disabled_for_flow" {
			t.Fatalf("network=%s writer=%T leaf=%v reason=%q", network, writer, leaf, reason)
		}
	}

	writer, leaf, reason := resolveRawIPWriter(raw, &C.Metadata{NetWork: C.ALLNet, Type: C.TUN})
	if writer == nil || leaf != raw || reason != "" {
		t.Fatalf("non-flow packet writer=%T leaf=%v reason=%q", writer, leaf, reason)
	}
}

func TestDNSDialerUnwrapsSelectorToRawIPWriter(t *testing.T) {
	raw := &rawIPPacketPolicyTestProxy{
		ipPacketPolicyTestProxy: &ipPacketPolicyTestProxy{name: "NC_US", adapterType: C.GLX},
	}
	group := &ipPacketPolicyTestProxy{name: "PROXY_US", adapterType: C.Selector, next: raw}
	metadata := &C.Metadata{
		NetWork: C.UDP, Type: C.INNER,
		DstIP: netip.MustParseAddr("47.251.184.18"), DstPort: 53,
	}
	packetConn, ok, err := dialDNSRawIPPacketConn(group, metadata)
	if err != nil {
		t.Fatalf("dial raw-ip DNS: %v", err)
	}
	if !ok || packetConn == nil {
		t.Fatal("selector did not expose its GLX RawIPWriter to protected DNS")
	}
	if err := packetConn.Close(); err != nil {
		t.Fatalf("close raw-ip DNS packet conn: %v", err)
	}
}

func TestNativePathRawIPLeafOnlyRejectsTUNGLXFlow(t *testing.T) {
	raw := &rawIPPacketPolicyTestProxy{
		ipPacketPolicyTestProxy: &ipPacketPolicyTestProxy{name: "PROXY_US", adapterType: C.GLX},
	}

	leaf, rejected := nativePathRawIPLeaf(&C.Metadata{Type: C.TUN}, raw)
	if !rejected || leaf != raw {
		t.Fatalf("TUN raw leaf = %v rejected=%v, want PROXY_US/true", leaf, rejected)
	}

	leaf, rejected = nativePathRawIPLeaf(&C.Metadata{Type: C.SOCKS5}, raw)
	if rejected || leaf != nil {
		t.Fatalf("SOCKS raw leaf = %v rejected=%v, want nil/false", leaf, rejected)
	}

	direct := &ipPacketPolicyTestProxy{name: "DIRECT", adapterType: C.Direct}
	leaf, rejected = nativePathRawIPLeaf(&C.Metadata{Type: C.TUN}, direct)
	if rejected || leaf != nil {
		t.Fatalf("TUN DIRECT leaf = %v rejected=%v, want nil/false", leaf, rejected)
	}
}

func TestIPPacketPolicyPinsRawDecisionForExistingFiveTuple(t *testing.T) {
	ipPacketPolicyCache.Clear()
	oldStatus := status.Load()
	configMux.Lock()
	oldProxies := proxies
	raw := &rawIPPacketPolicyTestProxy{
		ipPacketPolicyTestProxy: &ipPacketPolicyTestProxy{name: "PROXY_US", adapterType: C.GLX},
	}
	proxies = map[string]C.Proxy{"PROXY_US": raw}
	configMux.Unlock()
	status.Store(Running)
	t.Cleanup(func() {
		ipPacketPolicyCache.Clear()
		status.Store(oldStatus)
		configMux.Lock()
		proxies = oldProxies
		configMux.Unlock()
	})

	metadata := &C.Metadata{
		NetWork: C.TCP, Type: C.TUN,
		SrcIP: netip.MustParseAddr("100.63.1.46"), DstIP: netip.MustParseAddr("142.251.45.138"),
		SrcPort: 49152, DstPort: 443, SpecialProxy: "PROXY_US",
	}
	if !Tunnel.ShouldHandleIPPacket(metadata) {
		t.Fatal("first GLX decision did not select raw IP")
	}

	configMux.Lock()
	proxies = map[string]C.Proxy{"PROXY_US": &ipPacketPolicyTestProxy{name: "PROXY_US", adapterType: C.Direct}}
	configMux.Unlock()
	if !Tunnel.ShouldHandleIPPacket(metadata.Clone()) {
		t.Fatal("existing five-tuple changed from raw to native after proxy reload")
	}

	newFlow := metadata.Clone()
	newFlow.SrcPort++
	if Tunnel.ShouldHandleIPPacket(newFlow) {
		t.Fatal("new five-tuple ignored the reloaded native policy")
	}
}

type ipPacketPolicyTestProxy struct {
	C.Proxy
	name        string
	adapterType C.AdapterType
	next        C.Proxy
}

func (p *ipPacketPolicyTestProxy) Name() string                     { return p.name }
func (p *ipPacketPolicyTestProxy) Type() C.AdapterType              { return p.adapterType }
func (p *ipPacketPolicyTestProxy) Addr() string                     { return "" }
func (p *ipPacketPolicyTestProxy) Adapter() C.ProxyAdapter          { return nil }
func (p *ipPacketPolicyTestProxy) Unwrap(*C.Metadata, bool) C.Proxy { return p.next }

type rawIPPacketPolicyTestProxy struct {
	*ipPacketPolicyTestProxy
}

func (p *rawIPPacketPolicyTestProxy) WriteIPPacket(context.Context, *C.Metadata, []byte) error {
	return nil
}

type flowModeRawIPPacketPolicyTestProxy struct {
	*rawIPPacketPolicyTestProxy
}

func (p *flowModeRawIPPacketPolicyTestProxy) ShouldHandleRawIP(metadata *C.Metadata) bool {
	return metadata == nil || (metadata.NetWork != C.TCP && metadata.NetWork != C.UDP)
}
