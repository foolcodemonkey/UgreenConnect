package tunnel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	stdatomic "sync/atomic"
	"time"

	"github.com/metacubex/mihomo/common/atomic"
	"github.com/metacubex/mihomo/common/lru"
	N "github.com/metacubex/mihomo/common/net"
	"github.com/metacubex/mihomo/common/utils"
	"github.com/metacubex/mihomo/component/loopback"
	"github.com/metacubex/mihomo/component/nat"
	"github.com/metacubex/mihomo/component/process"
	"github.com/metacubex/mihomo/component/resolver"
	"github.com/metacubex/mihomo/component/slowdown"
	"github.com/metacubex/mihomo/component/sniffer"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/constant/features"
	P "github.com/metacubex/mihomo/constant/provider"
	icontext "github.com/metacubex/mihomo/context"
	"github.com/metacubex/mihomo/log"
	"github.com/metacubex/mihomo/tunnel/statistic"
)

const (
	queueCapacity         = 64  // chan capacity tcpQueue and udpQueue
	senderCapacity        = 128 // chan capacity of PacketSender
	rawIPMatchLogSampleN  = uint64(10000)
	ipPacketPolicyMaxAge  = int64(5 * time.Minute / time.Second)
	ipPacketPolicyMaxSize = 65536
)

var (
	status        = atomic.NewInt32Enum(Suspend)
	udpInit       sync.Once
	udpQueues     []chan C.PacketAdapter
	natTable      = nat.New()
	rules         []C.Rule
	listeners     = make(map[string]C.InboundListener)
	subRules      map[string][]C.Rule
	proxies       = make(map[string]C.Proxy)
	providers     map[string]P.ProxyProvider
	ruleProviders map[string]P.RuleProvider
	configMux     sync.RWMutex

	// for compatibility, lazy init
	tcpQueue  chan C.ConnContext
	tcpInOnce sync.Once
	udpQueue  chan C.PacketAdapter
	udpInOnce sync.Once

	// Outbound Rule
	mode = Rule

	// default timeout for UDP session
	udpTimeout = 60 * time.Second

	findProcessMode = atomic.NewInt32Enum(process.FindProcessStrict)

	snifferDispatcher *sniffer.Dispatcher
	sniffingEnable    = false

	ruleUpdateCallback   = utils.NewCallback[P.RuleProvider]()
	rawIPMatchLogCounter stdatomic.Uint64
	ipPacketPolicyCache  = lru.New[ipPacketPolicyKey, ipPacketPolicyDecision](
		lru.WithAge[ipPacketPolicyKey, ipPacketPolicyDecision](ipPacketPolicyMaxAge),
		lru.WithSize[ipPacketPolicyKey, ipPacketPolicyDecision](ipPacketPolicyMaxSize),
		lru.WithUpdateAgeOnGet[ipPacketPolicyKey, ipPacketPolicyDecision](),
	)
)

type tunnel struct{}

type ipPacketPolicyKey struct {
	Network      C.NetWork
	Inbound      C.Type
	Source       netip.AddrPort
	Destination  netip.AddrPort
	InboundName  string
	SpecialProxy string
	SpecialRules string
}

type ipPacketPolicyDecision struct {
	Raw       bool
	ProxyName string
}

var Tunnel = tunnel{}
var _ C.Tunnel = Tunnel
var _ P.Tunnel = Tunnel

const maxRawIPUnwrapDepth = 8

func (t tunnel) HandleTCPConn(conn net.Conn, metadata *C.Metadata) {
	connCtx := icontext.NewConnContext(conn, metadata)
	handleTCPConn(connCtx)
}

func initUDP() {
	numUDPWorkers := 4
	if num := runtime.GOMAXPROCS(0); num > numUDPWorkers {
		numUDPWorkers = num
	}

	udpQueues = make([]chan C.PacketAdapter, numUDPWorkers)
	for i := 0; i < numUDPWorkers; i++ {
		queue := make(chan C.PacketAdapter, queueCapacity)
		udpQueues[i] = queue
		go processUDP(queue)
	}
}

func (t tunnel) HandleUDPPacket(packet C.UDPPacket, metadata *C.Metadata) {
	udpInit.Do(initUDP)

	packetAdapter := C.NewPacketAdapter(packet, metadata)
	key := packetAdapter.Key()
	hash := utils.MapHash(key)
	queueNo := uint(hash) % uint(len(udpQueues))

	select {
	case udpQueues[queueNo] <- packetAdapter:
	default:
		packet.Drop()
	}
}

func (t tunnel) ShouldHandleIPPacket(metadata *C.Metadata) bool {
	if metadata == nil || !isHandle(metadata.Type) || !metadata.Valid() {
		return false
	}
	flowMetadata := metadata.Clone()
	fixMetadata(flowMetadata)
	key, cacheable := ipPacketPolicyCacheKey(flowMetadata)
	if cacheable {
		if decision, loaded := ipPacketPolicyCache.Get(key); loaded {
			return decision.Raw
		}
	}
	flowMetadata, err := prepareRawIPMetadata(flowMetadata)
	if err != nil {
		return false
	}
	proxy, _, err := resolveMetadata(flowMetadata.Clone())
	if err != nil {
		return false
	}
	rawWriter, _, _ := resolveRawIPWriter(proxy, flowMetadata.Clone())
	decision := ipPacketPolicyDecision{Raw: rawWriter != nil, ProxyName: proxy.Name()}
	if cacheable {
		ipPacketPolicyCache.Set(key, decision)
	}
	return decision.Raw
}

func (t tunnel) HandleIPPacket(packet []byte, metadata *C.Metadata) {
	if !isHandle(metadata.Type) {
		return
	}
	if len(packet) == 0 {
		return
	}
	if !metadata.Valid() {
		log.Warnln("[IP] metadata not valid: %#v", metadata)
		return
	}
	fixMetadata(metadata)
	policyKey, policyCacheable := ipPacketPolicyCacheKey(metadata)
	flowMetadata, err := prepareRawIPMetadata(metadata)
	if err != nil {
		log.Debugln("[IP] metadata pre-handle error: %s", err)
		return
	}

	var proxy C.Proxy
	var rule C.Rule
	if policyCacheable {
		if decision, loaded := ipPacketPolicyCache.Get(policyKey); loaded {
			if !decision.Raw {
				log.Warnln("[IP][ROUTE-INVARIANT] native policy reached raw packet path src=%s dst=%s; reject packet", flowMetadata.SourceDetail(), flowMetadata.RemoteAddress())
				return
			}
			if cachedProxy, exists := currentProxyByName(decision.ProxyName); exists {
				proxy = cachedProxy
			} else {
				log.Warnln("[IP][POLICY-STALE] selected proxy %s no longer exists src=%s dst=%s; reject packet", decision.ProxyName, flowMetadata.SourceDetail(), flowMetadata.RemoteAddress())
				return
			}
		}
	}
	if proxy == nil {
		var err error
		proxy, rule, err = resolveMetadata(flowMetadata.Clone())
		if err != nil {
			log.Warnln("[IP] parse metadata failed: %s", err.Error())
			return
		}
	}
	rawWriter, leaf, reason := resolveRawIPWriter(proxy, flowMetadata.Clone())
	if rawWriter == nil {
		leafName := "<nil>"
		if leaf != nil {
			leafName = leaf.Name()
		}
		log.Warnln("[IP][ROUTE-INVARIANT] TUN packet selected non-raw leaf; selected=%s leaf=%s reason=%s src=%s dst=%s; reject packet", proxy.Name(), leafName, reason, flowMetadata.SourceDetail(), flowMetadata.RemoteAddress())
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), C.DefaultUDPTimeout)
	defer cancel()
	dialMetadata, outboundPacket, err := prepareRawIPPacketForWrite(flowMetadata, packet)
	if err != nil {
		logMetadataErr(flowMetadata, rule, leaf, err)
		return
	}
	registerRawIPWriteBackFromOutbound(outboundPacket, dialMetadata)
	_, err = retry(ctx, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, rawWriter.WriteIPPacket(ctx, dialMetadata, outboundPacket)
	}, func(err error) {
		logMetadataErr(flowMetadata, rule, leaf, err)
	})
	if err != nil {
		return
	}
	if sample := rawIPMatchLogCounter.Add(1); sample == 1 || sample%rawIPMatchLogSampleN == 0 {
		log.Debugln("[IP] sample=%d %s --> %s match raw_ip using %s (selected %s)", sample, flowMetadata.SourceDetail(), flowMetadata.RemoteAddress(), leaf.Name(), proxy.Name())
	}
}

func resolveRawIPWriter(proxy C.Proxy, metadata *C.Metadata) (writer C.RawIPWriter, leaf C.Proxy, reason string) {
	current := proxy
	visited := make(map[string]struct{})

	for depth := 0; depth < maxRawIPUnwrapDepth; depth++ {
		if current == nil {
			return nil, nil, "nil_leaf"
		}
		log.Debugln(
			"[IP][RAW] resolve depth=%d current_name=%s current_type=%s current_addr=%s go_type=%s",
			depth, current.Name(), current.Type().String(), current.Addr(), reflect.TypeOf(current),
		)

		if rawWriter, ok := current.(C.RawIPWriter); ok {
			if !rawIPAllowed(current, metadata) {
				return nil, current, "raw_ip_disabled_for_flow"
			}
			log.Debugln("[IP][RAW-AUDIT] SUCCESS hit-direct depth=%d leaf=%s type=%T", depth, current.Name(), current)
			return rawWriter, current, ""
		}

		nextAdapter := current.Adapter()
		for layer := 0; nextAdapter != nil; layer++ {
			log.Debugln("[IP][RAW-AUDIT-STEP] depth=%d layer=%d name=%s runtime_type=%T", depth, layer, current.Name(), nextAdapter)

			if rawWriter, ok := nextAdapter.(C.RawIPWriter); ok {
				if !rawIPAllowed(nextAdapter, metadata) {
					return nil, current, "raw_ip_disabled_for_flow"
				}
				log.Debugln("[IP][RAW-AUDIT-SUCCESS] hit-adapter at depth=%d layer=%d final_type=%T", depth, layer, nextAdapter)
				return rawWriter, current, ""
			}

			if wrapper, ok := nextAdapter.(interface{ Outbound() C.ProxyAdapter }); ok {
				log.Debugln("[IP][RAW-AUDIT-ROUTE] Found interface{ Outbound() C.ProxyAdapter } at layer=%d", layer)
				nextAdapter = wrapper.Outbound()
				continue
			}

			log.Debugln("[IP][RAW-AUDIT-BLOCK] Chain broken at layer=%d type=%T has no unwrapper method", layer, nextAdapter)
			break
		}

		visitKey := fmt.Sprintf("%s|%s|%s", current.Name(), current.Type().String(), current.Addr())
		if _, ok := visited[visitKey]; ok {
			return nil, current, "unwrap_cycle"
		}
		visited[visitKey] = struct{}{}

		next := current.Unwrap(metadata, true)
		if next == nil {
			log.Debugln(
				"[IP][RAW] resolve stop depth=%d leaf=%s reason=no_raw_ip_capability go_type=%s",
				depth, current.Name(), reflect.TypeOf(current),
			)
			return nil, current, "no_raw_ip_capability"
		}
		log.Debugln(
			"[IP][RAW] resolve unwrap depth=%d from=%s(%s) to=%s(%s)",
			depth, current.Name(), reflect.TypeOf(current), next.Name(), reflect.TypeOf(next),
		)
		current = next
	}

	return nil, current, "unwrap_max_depth_exceeded"
}

func rawIPAllowed(candidate any, metadata *C.Metadata) bool {
	policy, ok := candidate.(C.RawIPPolicy)
	return !ok || policy.ShouldHandleRawIP(metadata)
}

func (t tunnel) NatTable() C.NatTable {
	return natTable
}

func (t tunnel) Providers() map[string]P.ProxyProvider {
	return providers
}

func (t tunnel) RuleProviders() map[string]P.RuleProvider {
	return ruleProviders
}

func (t tunnel) RuleUpdateCallback() *utils.Callback[P.RuleProvider] {
	return ruleUpdateCallback
}

func OnSuspend() {
	status.Store(Suspend)
	ipPacketPolicyCache.Clear()
}

func OnInnerLoading() {
	status.Store(Inner)
}

func OnRunning() {
	status.Store(Running)
}

func Status() TunnelStatus {
	return status.Load()
}

func SetSniffing(b bool) {
	if snifferDispatcher.Enable() {
		configMux.Lock()
		sniffingEnable = b
		configMux.Unlock()
	}
}

func IsSniffing() bool {
	return sniffingEnable
}

// TCPIn return fan-in queue
// Deprecated: using Tunnel instead
func TCPIn() chan<- C.ConnContext {
	tcpInOnce.Do(func() {
		tcpQueue = make(chan C.ConnContext, queueCapacity)
		go func() {
			for connCtx := range tcpQueue {
				go handleTCPConn(connCtx)
			}
		}()
	})
	return tcpQueue
}

// UDPIn return fan-in udp queue
// Deprecated: using Tunnel instead
func UDPIn() chan<- C.PacketAdapter {
	udpInOnce.Do(func() {
		udpQueue = make(chan C.PacketAdapter, queueCapacity)
		go func() {
			for packet := range udpQueue {
				Tunnel.HandleUDPPacket(packet, packet.Metadata())
			}
		}()
	})
	return udpQueue
}

// NatTable return nat table
func NatTable() C.NatTable {
	return natTable
}

// Rules return all rules
func Rules() []C.Rule {
	return rules
}

func Listeners() map[string]C.InboundListener {
	return listeners
}

// UpdateRules handle update rules
func UpdateRules(newRules []C.Rule, newSubRule map[string][]C.Rule, rp map[string]P.RuleProvider) {
	configMux.Lock()
	rules = newRules
	ruleProviders = rp
	subRules = newSubRule
	configMux.Unlock()
}

// Proxies return all proxies
func Proxies() map[string]C.Proxy {
	return proxies
}

// Providers return all compatible providers
func Providers() map[string]P.ProxyProvider {
	return providers
}

// RuleProviders return all loaded rule providers
func RuleProviders() map[string]P.RuleProvider {
	return ruleProviders
}

// UpdateProxies handle update proxies
func UpdateProxies(newProxies map[string]C.Proxy, newProviders map[string]P.ProxyProvider) {
	configMux.Lock()
	proxies = newProxies
	providers = newProviders
	configMux.Unlock()
}

func UpdateListeners(newListeners map[string]C.InboundListener) {
	configMux.Lock()
	defer configMux.Unlock()
	listeners = newListeners
}

func UpdateSniffer(dispatcher *sniffer.Dispatcher) {
	configMux.Lock()
	snifferDispatcher = dispatcher
	sniffingEnable = dispatcher.Enable()
	configMux.Unlock()
}

// Mode return current mode
func Mode() TunnelMode {
	return mode
}

// SetMode change the mode of tunnel
func SetMode(m TunnelMode) {
	mode = m
}

func FindProcessMode() process.FindProcessMode {
	return findProcessMode.Load()
}

// SetFindProcessMode replace SetAlwaysFindProcess
// always find process info if legacyAlways = true or mode.Always() = true, may be increase many memory
func SetFindProcessMode(mode process.FindProcessMode) {
	findProcessMode.Store(mode)
}

func isHandle(t C.Type) bool {
	status := status.Load()
	return status == Running || (status == Inner && t == C.INNER)
}

func fixMetadata(metadata *C.Metadata) {
	// first unmap dstIP
	metadata.DstIP = metadata.DstIP.Unmap()
	// handle IP string on host
	if ip, err := netip.ParseAddr(metadata.Host); err == nil {
		metadata.DstIP = ip.Unmap()
		metadata.Host = ""
	}
}

func needLookupIP(metadata *C.Metadata) bool {
	return resolver.MappingEnabled() && metadata.Host == "" && metadata.DstIP.IsValid()
}

func preHandleMetadata(metadata *C.Metadata) error {
	// preprocess enhanced-mode metadata
	if needLookupIP(metadata) {
		host, exist := resolver.FindHostByIP(metadata.DstIP)
		if exist {
			metadata.Host = host
			metadata.DNSMode = C.DNSMapping
			if resolver.IsFakeIP(metadata.DstIP) {
				// only clear dstIP if it is confirmed to be a fake IP
				metadata.DstIP = netip.Addr{}
				metadata.DNSMode = C.DNSFakeIP
			} else if node, ok := resolver.DefaultHosts.Search(host, false); ok {
				// redir-host should lookup the hosts
				metadata.DstIP, _ = node.RandIP()
			} else if node != nil && node.IsDomain {
				metadata.Host = node.Domain
			}
		} else if resolver.IsFakeIP(metadata.DstIP) {
			return fmt.Errorf("fake DNS record %s missing", metadata.DstIP)
		}
	} else if node, ok := resolver.DefaultHosts.Search(metadata.Host, true); ok {
		// try use domain mapping
		metadata.Host = node.Domain
	}

	return nil
}

func prepareRawIPMetadata(metadata *C.Metadata) (*C.Metadata, error) {
	if metadata == nil {
		return nil, errors.New("nil metadata")
	}
	flowMetadata := metadata.Clone()
	if err := preHandleMetadata(flowMetadata); err != nil {
		return nil, err
	}
	return flowMetadata, nil
}

func ipPacketPolicyCacheKey(metadata *C.Metadata) (ipPacketPolicyKey, bool) {
	if metadata == nil || !metadata.SrcIP.IsValid() || !metadata.DstIP.IsValid() {
		return ipPacketPolicyKey{}, false
	}
	return ipPacketPolicyKey{
		Network:      metadata.NetWork,
		Inbound:      metadata.Type,
		Source:       metadata.SourceAddrPort(),
		Destination:  metadata.AddrPort(),
		InboundName:  metadata.InName,
		SpecialProxy: metadata.SpecialProxy,
		SpecialRules: metadata.SpecialRules,
	}, true
}

func currentProxyByName(name string) (C.Proxy, bool) {
	configMux.RLock()
	defer configMux.RUnlock()
	proxy, exists := proxies[name]
	return proxy, exists
}

func isTUNFakeIPDomainFlow(metadata *C.Metadata) bool {
	return metadata != nil && metadata.Type == C.TUN && metadata.DNSMode == C.DNSFakeIP && metadata.Host != ""
}

func resolveMetadata(metadata *C.Metadata) (proxy C.Proxy, rule C.Rule, err error) {
	if metadata.SpecialProxy != "" {
		var exist bool
		proxy, exist = proxies[metadata.SpecialProxy]
		if !exist {
			err = fmt.Errorf("proxy %s not found", metadata.SpecialProxy)
		}
		return
	}
	var (
		resolved             bool
		attemptProcessLookup = metadata.Type != C.INNER
	)

	if node, ok := resolver.DefaultHosts.Search(metadata.Host, false); ok {
		metadata.DstIP, _ = node.RandIP()
		resolved = true
	}

	helper := C.RuleMatchHelper{
		ResolveIP: func() {
			if !resolved && metadata.Host != "" && !metadata.Resolved() {
				ctx, cancel := context.WithTimeout(context.Background(), resolver.DefaultDNSTimeout)
				defer cancel()
				ip, err := resolver.ResolveIP(ctx, metadata.Host)
				if err != nil {
					log.Debugln("[DNS] resolve %s error: %s", metadata.Host, err.Error())
				} else {
					log.Debugln("[DNS] %s --> %s", metadata.Host, ip.String())
					metadata.DstIP = ip
				}
				resolved = true
			}
		},
		FindProcess: func() {
			if attemptProcessLookup {
				attemptProcessLookup = false
				if !features.CMFA {
					// normal check for process
					uid, path, err := process.FindProcessNameWithDest(
						metadata.NetWork.String(),
						metadata.SrcIP,
						int(metadata.SrcPort),
						metadata.DstIP,
						int(metadata.DstPort),
					)
					if err != nil {
						log.Debugln("[Process] find process error for %s: %v", metadata.String(), err)
					} else {
						metadata.Uid = uid
						if path != "" {
							metadata.Process = filepath.Base(path)
							metadata.ProcessPath = path
						}

						if pkg, err := process.FindPackageName(metadata); err == nil { // for android (not CMFA) package names
							metadata.Process = pkg
						}
					}
				} else {
					// check package names
					pkg, err := process.FindPackageName(metadata)
					if err != nil {
						log.Debugln("[Process] find process error for %s: %v", metadata.String(), err)
					} else {
						metadata.Process = pkg
					}
				}
			}
		},
	}

	switch FindProcessMode() {
	case process.FindProcessAlways:
		helper.FindProcess()
		helper.FindProcess = nil
	case process.FindProcessOff:
		helper.FindProcess = nil
	}

	switch mode {
	case Direct:
		proxy = proxies["DIRECT"]
	case Global:
		proxy = proxies["GLOBAL"]
	// Rule
	default:
		proxy, rule, err = match(metadata, helper)
	}
	return
}

func processUDP(queue chan C.PacketAdapter) {
	for packet := range queue {
		handleUDPConn(packet)
	}
}

func handleUDPConn(packet C.PacketAdapter) {
	if !isHandle(packet.Metadata().Type) {
		packet.Drop()
		return
	}

	metadata := packet.Metadata()
	if !metadata.Valid() {
		packet.Drop()
		log.Warnln("[Metadata] not valid: %#v", metadata)
		return
	}
	fixMetadata(metadata)

	if err := preHandleMetadata(metadata.Clone()); err != nil {
		packet.Drop()
		log.Debugln("[Metadata PreHandle] error: %s", err)
		return
	}

	key := packet.Key()
	sender, loaded := natTable.GetOrCreate(key, func() C.PacketSender {
		sender := newPacketSender()
		if sniffingEnable && snifferDispatcher.Enable() {
			return snifferDispatcher.UDPSniff(packet, sender)
		}
		return sender
	})
	if !loaded {
		dial := func() (C.PacketConn, C.WriteBackProxy, error) {
			originMetadata := metadata
			metadata = metadata.Clone()

			if err := sender.DoSniff(metadata); err != nil {
				log.Warnln("[UDP] DoSniff error: %s", err.Error())
				return nil, nil, err
			}

			_ = preHandleMetadata(metadata)
			proxy, rule, err := resolveMetadata(metadata)
			if err != nil {
				log.Warnln("[UDP] Parse metadata failed: %s", err.Error())
				return nil, nil, err
			}
			if leaf, reject := nativePathRawIPLeaf(metadata, proxy); reject {
				leafName := proxy.Name()
				if leaf != nil {
					leafName = leaf.Name()
				}
				err = fmt.Errorf("GLX flow reached native UDP path")
				log.Warnln("[UDP][RAW-POLICY-MISS] selected=%s leaf=%s src=%s dst=%s; reject", proxy.Name(), leafName, metadata.SourceDetail(), metadata.RemoteAddress())
				return nil, nil, err
			}

			dialMetadata := metadata.Pure()
			ctx, cancel := context.WithTimeout(context.Background(), C.DefaultUDPTimeout)
			defer cancel()
			rawPC, err := retry(ctx, func(ctx context.Context) (C.PacketConn, error) {
				return proxy.ListenPacketContext(ctx, dialMetadata)
			}, func(err error) {
				logMetadataErr(metadata, rule, proxy, err)
			})
			if err != nil {
				return nil, nil, err
			}
			logMetadata(metadata, rule, rawPC)

			pc := statistic.NewUDPTracker(rawPC, statistic.DefaultManager, metadata, rule, 0, 0, true)
			sender.AddMapping(originMetadata, dialMetadata)
			oAddrPort := dialMetadata.AddrPort()
			writeBackProxy := nat.NewWriteBackProxy(packet)

			go handleUDPToLocal(writeBackProxy, pc, sender, key, oAddrPort)
			return pc, writeBackProxy, nil
		}

		go func() {
			pc, proxy, err := dial()
			if err != nil {
				sender.Close()
				natTable.Delete(key)
				return
			}
			sender.Process(pc, proxy)
		}()
	}
	sender.Send(packet)
}

func nativePathRawIPLeaf(metadata *C.Metadata, proxy C.Proxy) (C.Proxy, bool) {
	if metadata == nil || metadata.Type != C.TUN || proxy == nil {
		return nil, false
	}
	rawWriter, leaf, _ := resolveRawIPWriter(proxy, metadata.Clone())
	if rawWriter == nil {
		return nil, false
	}
	return leaf, true
}

func handleTCPConn(connCtx C.ConnContext) {
	if !isHandle(connCtx.Metadata().Type) {
		_ = connCtx.Conn().Close()
		return
	}

	defer func(conn net.Conn) {
		_ = conn.Close()
	}(connCtx.Conn())

	metadata := connCtx.Metadata()
	if !metadata.Valid() {
		log.Warnln("[Metadata] not valid: %#v", metadata)
		return
	}
	fixMetadata(metadata) // fix some metadata not set via metadata.SetRemoteAddr or metadata.SetRemoteAddress

	preHandleFailed := false
	if err := preHandleMetadata(metadata); err != nil {
		log.Debugln("[Metadata PreHandle] error: %s", err)
		preHandleFailed = true
	}

	conn := connCtx.Conn()
	conn.ResetPeeked() // reset before sniffer
	if sniffingEnable && snifferDispatcher.Enable() {
		// Try to sniff a domain when `preHandleMetadata` failed, this is usually
		// caused by a "Fake DNS record missing" error when enhanced-mode is fake-ip.
		if snifferDispatcher.TCPSniff(conn, metadata) {
			// we now have a domain name
			preHandleFailed = false
		}
	}

	// If both trials have failed, we can do nothing but give up
	if preHandleFailed {
		log.Debugln("[Metadata PreHandle] failed to sniff a domain for connection %s --> %s, give up",
			metadata.SourceDetail(), metadata.RemoteAddress())
		return
	}
	peekMutex := sync.Mutex{}
	if !conn.Peeked() {
		peekMutex.Lock()
		go func() {
			defer peekMutex.Unlock()
			_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
			_, _ = conn.Peek(1)
			_ = conn.SetReadDeadline(time.Time{})
		}()
	}

	proxy, rule, err := resolveMetadata(metadata)
	if err != nil {
		log.Warnln("[Metadata] parse failed: %s", err.Error())
		return
	}
	if leaf, reject := nativePathRawIPLeaf(metadata, proxy); reject {
		leafName := proxy.Name()
		if leaf != nil {
			leafName = leaf.Name()
		}
		log.Warnln("[TCP][RAW-POLICY-MISS] GLX flow reached native stream path selected=%s leaf=%s src=%s dst=%s; reject", proxy.Name(), leafName, metadata.SourceDetail(), metadata.RemoteAddress())
		return
	}

	dialMetadata := metadata
	if len(metadata.Host) > 0 {
		if node, ok := resolver.DefaultHosts.Search(metadata.Host, false); ok {
			if dstIp, _ := node.RandIP(); !resolver.IsFakeIP(dstIp) {
				dialMetadata.DstIP = dstIp
				dialMetadata.DNSMode = C.DNSHosts
				dialMetadata = dialMetadata.Pure()
			}
		}
	}

	var peekBytes []byte
	var peekLen int

	ctx, cancel := context.WithTimeout(context.Background(), C.DefaultTCPTimeout)
	defer cancel()
	remoteConn, err := retry(ctx, func(ctx context.Context) (remoteConn C.Conn, err error) {
		remoteConn, err = proxy.DialContext(ctx, dialMetadata)
		if err != nil {
			return
		}

		if N.NeedHandshake(remoteConn) {
			defer func() {
				for _, chain := range remoteConn.Chains() {
					if chain == "REJECT" {
						err = nil
						return
					}
				}
				if err != nil {
					remoteConn = nil
				}
			}()
			peekMutex.Lock()
			defer peekMutex.Unlock()
			peekBytes, _ = conn.Peek(conn.Buffered())
			_, err = remoteConn.Write(peekBytes)
			if err != nil {
				return
			}
			if peekLen = len(peekBytes); peekLen > 0 {
				_, _ = conn.Discard(peekLen)
			}
		}
		return
	}, func(err error) {
		logMetadataErr(metadata, rule, proxy, err)
	})
	if err != nil {
		return
	}
	logMetadata(metadata, rule, remoteConn)

	remoteConn = statistic.NewTCPTracker(remoteConn, statistic.DefaultManager, metadata, rule, int64(peekLen), 0, true)
	defer func(remoteConn C.Conn) {
		_ = remoteConn.Close()
	}(remoteConn)

	_ = conn.SetReadDeadline(time.Now()) // stop unfinished peek
	peekMutex.Lock()
	defer peekMutex.Unlock()
	_ = conn.SetReadDeadline(time.Time{}) // reset
	handleSocket(conn, remoteConn)
}

func logMetadataErr(metadata *C.Metadata, rule C.Rule, proxy C.ProxyAdapter, err error) {
	if rule == nil {
		log.Warnln("[%s] dial %s %s --> %s error: %s", strings.ToUpper(metadata.NetWork.String()), proxy.Name(), metadata.SourceDetail(), metadata.RemoteAddress(), err.Error())
	} else {
		log.Warnln("[%s] dial %s (match %s/%s) %s --> %s error: %s", strings.ToUpper(metadata.NetWork.String()), proxy.Name(), rule.RuleType().String(), rule.Payload(), metadata.SourceDetail(), metadata.RemoteAddress(), err.Error())
	}
}

func logMetadata(metadata *C.Metadata, rule C.Rule, remoteConn C.Connection) {
	switch {
	case metadata.SpecialProxy != "":
		log.Debugln("[%s] %s --> %s using %s", strings.ToUpper(metadata.NetWork.String()), metadata.SourceDetail(), metadata.RemoteAddress(), remoteConn.Chains().String())
	case rule != nil:
		if rule.Payload() != "" {
			log.Debugln("[%s] %s --> %s match %s using %s", strings.ToUpper(metadata.NetWork.String()), metadata.SourceDetail(), metadata.RemoteAddress(), fmt.Sprintf("%s(%s)", rule.RuleType().String(), rule.Payload()), remoteConn.Chains().String())
		} else {
			log.Debugln("[%s] %s --> %s match %s using %s", strings.ToUpper(metadata.NetWork.String()), metadata.SourceDetail(), metadata.RemoteAddress(), rule.RuleType().String(), remoteConn.Chains().String())
		}
	case mode == Global:
		log.Debugln("[%s] %s --> %s using GLOBAL", strings.ToUpper(metadata.NetWork.String()), metadata.SourceDetail(), metadata.RemoteAddress())
	case mode == Direct:
		log.Debugln("[%s] %s --> %s using DIRECT", strings.ToUpper(metadata.NetWork.String()), metadata.SourceDetail(), metadata.RemoteAddress())
	default:
		log.Debugln("[%s] %s --> %s doesn't match any rule using %s", strings.ToUpper(metadata.NetWork.String()), metadata.SourceDetail(), metadata.RemoteAddress(), remoteConn.Chains().String())
	}
}

func match(metadata *C.Metadata, helper C.RuleMatchHelper) (C.Proxy, C.Rule, error) {
	configMux.RLock()
	defer configMux.RUnlock()

	for _, rule := range getRules(metadata) {
		if matched, ada := rule.Match(metadata, helper); matched {
			adapter, ok := proxies[ada]
			if !ok {
				continue
			}

			// parse multi-layer nesting
			passed := false
			for adapter := adapter; adapter != nil; adapter = adapter.Unwrap(metadata, false) {
				if adapter.Type() == C.Pass {
					passed = true
					break
				}
			}
			if passed {
				log.Debugln("%s match Pass rule", adapter.Name())
				continue
			}

			if metadata.NetWork == C.UDP && !adapter.SupportUDP() {
				log.Debugln("%s UDP is not supported", adapter.Name())
				continue
			}

			return adapter, rule, nil
		}
	}

	return proxies["DIRECT"], nil, nil
}

func getRules(metadata *C.Metadata) []C.Rule {
	if sr, ok := subRules[metadata.SpecialRules]; ok {
		log.Debugln("[Rule] use %s rules", metadata.SpecialRules)
		return sr
	} else {
		log.Debugln("[Rule] use default rules")
		return rules
	}
}

func shouldStopRetry(err error) bool {
	if errors.Is(err, resolver.ErrIPNotFound) {
		return true
	}
	if errors.Is(err, resolver.ErrIPVersion) {
		return true
	}
	if errors.Is(err, resolver.ErrIPv6Disabled) {
		return true
	}
	if errors.Is(err, loopback.ErrReject) {
		return true
	}
	return false
}

func retry[T any](ctx context.Context, ft func(context.Context) (T, error), fe func(err error)) (t T, err error) {
	s := slowdown.New()
	for i := 0; i < 10; i++ {
		t, err = ft(ctx)
		if err != nil {
			if fe != nil {
				fe(err)
			}
			if shouldStopRetry(err) {
				return
			}
			if s.Wait(ctx) == nil {
				continue
			} else {
				return
			}
		} else {
			break
		}
	}
	return
}
