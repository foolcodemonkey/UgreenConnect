package chaintrace

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"sort"
	"sync"
	"time"

	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
)

const (
	defaultFlushInterval = 10 * time.Second
	defaultTopN          = 20
	flowTTL              = 60 * time.Second
)

type Config struct {
	Enabled       bool
	FlushInterval time.Duration
	FlowEnabled   bool
	DNSEnabled    bool
	TopN          int
}

type packetKey struct {
	proto   uint8
	src     netip.Addr
	dst     netip.Addr
	srcPort uint16
	dstPort uint16
}

type appKey struct {
	uid uint32
	pkg string
}

type flowEntry struct {
	app        appKey
	packet     packetKey
	proxyName  string
	leafName   string
	glxRemote  string
	routeExt   uint8
	routeLabel uint32
	lastSeen   time.Time

	tunTxPkts  uint64
	tunTxBytes uint64
	glxRoute   uint64
	glxRxPkts  uint64
	glxRxBytes uint64
	injectOK   uint64
	injectFail uint64
}

type appEntry struct {
	key      appKey
	lastSeen time.Time

	tunTxPkts  uint64
	tunTxBytes uint64
	glxRxPkts  uint64
	glxRxBytes uint64
	injectOK   uint64
	injectFail uint64
}

type dnsHijackKey struct {
	proto  string
	target string
}

type dnsHijackEntry struct {
	key      dnsHijackKey
	lastSeen time.Time
	req      uint64
}

type dnsUpstreamEntry struct {
	upstream string
	lastSeen time.Time
	session  uint64
	req      uint64
	resp     uint64
	fail     uint64
}

type summaryEntry struct {
	tunEgress       uint64
	glxRoute        uint64
	glxRxBiz        uint64
	injectOK        uint64
	injectFail      uint64
	dnsHijack       uint64
	dnsUpstreamReq  uint64
	dnsUpstreamResp uint64
	dnsUpstreamFail uint64
}

type aggregator struct {
	mu           sync.Mutex
	lastFlushAt  time.Time
	flows        map[packetKey]*flowEntry
	reverseFlows map[packetKey]*flowEntry
	apps         map[appKey]*appEntry
	dnsHijacks   map[dnsHijackKey]*dnsHijackEntry
	dnsUpstreams map[string]*dnsUpstreamEntry
	summary      summaryEntry
}

var (
	configMu      sync.RWMutex
	currentConfig = normalizeConfig(Config{
		Enabled:       true,
		FlushInterval: defaultFlushInterval,
		FlowEnabled:   true,
		DNSEnabled:    true,
		TopN:          defaultTopN,
	})
	defaultAggregator = newAggregator()
)

func init() {
	go defaultAggregator.run()
}

func SetConfig(cfg Config) {
	configMu.Lock()
	currentConfig = normalizeConfig(cfg)
	configMu.Unlock()
}

func GetConfig() Config {
	configMu.RLock()
	defer configMu.RUnlock()
	return currentConfig
}

func TraceTunEgress(packet []byte, metadata *C.Metadata, proxyName, leafName string) {
	if metadata == nil {
		return
	}
	cfg := GetConfig()
	if !cfg.Enabled {
		return
	}
	key, err := parsePacketKey(packet)
	if err != nil {
		key = packetKey{
			proto:   networkToProto(metadata.NetWork),
			src:     metadata.SrcIP.Unmap(),
			dst:     metadata.DstIP.Unmap(),
			srcPort: metadata.SrcPort,
			dstPort: metadata.DstPort,
		}
	}
	if !key.src.IsValid() || !key.dst.IsValid() {
		return
	}
	defaultAggregator.traceTunEgress(time.Now(), key, metadata, proxyName, leafName, len(packet))
}

func TraceGLXRoute(packet []byte, glxRemote string, routeExt uint8, routeLabel uint32) {
	cfg := GetConfig()
	if !cfg.Enabled {
		return
	}
	key, err := parsePacketKey(packet)
	if err != nil {
		return
	}
	defaultAggregator.traceGLXRoute(time.Now(), key, glxRemote, routeExt, routeLabel)
}

func TraceGLXBusiness(packet []byte, glxRemote string, routeExt uint8, routeLabel uint32) {
	cfg := GetConfig()
	if !cfg.Enabled {
		return
	}
	key, err := parsePacketKey(packet)
	if err != nil {
		return
	}
	defaultAggregator.traceGLXBusiness(time.Now(), key, glxRemote, routeExt, routeLabel, len(packet))
}

func TraceTunInject(packet []byte, ok bool) {
	cfg := GetConfig()
	if !cfg.Enabled {
		return
	}
	key, err := parsePacketKey(packet)
	if err != nil {
		return
	}
	defaultAggregator.traceTunInject(time.Now(), key, ok)
}

func TraceDNSHijack(proto string, src, dst netip.AddrPort) {
	cfg := GetConfig()
	if !cfg.Enabled || !cfg.DNSEnabled {
		return
	}
	defaultAggregator.traceDNSHijack(time.Now(), proto, src, dst)
}

func TraceDNSUpstreamSession(local, remote netip.AddrPort) {
	cfg := GetConfig()
	if !cfg.Enabled || !cfg.DNSEnabled {
		return
	}
	defaultAggregator.traceDNSUpstreamSession(time.Now(), local, remote)
}

func TraceDNSUpstreamRequest(local, remote netip.AddrPort, _ int) {
	cfg := GetConfig()
	if !cfg.Enabled || !cfg.DNSEnabled {
		return
	}
	defaultAggregator.traceDNSUpstreamRequest(time.Now(), local, remote)
}

func TraceDNSUpstreamResponse(local, remote netip.AddrPort, _ int) {
	cfg := GetConfig()
	if !cfg.Enabled || !cfg.DNSEnabled {
		return
	}
	defaultAggregator.traceDNSUpstreamResponse(time.Now(), local, remote)
}

func TraceDNSUpstreamFailure(local, remote netip.AddrPort) {
	cfg := GetConfig()
	if !cfg.Enabled || !cfg.DNSEnabled {
		return
	}
	defaultAggregator.traceDNSUpstreamFailure(time.Now(), local, remote)
}

func newAggregator() *aggregator {
	return &aggregator{
		lastFlushAt:  time.Now(),
		flows:        make(map[packetKey]*flowEntry),
		reverseFlows: make(map[packetKey]*flowEntry),
		apps:         make(map[appKey]*appEntry),
		dnsHijacks:   make(map[dnsHijackKey]*dnsHijackEntry),
		dnsUpstreams: make(map[string]*dnsUpstreamEntry),
	}
}

func (a *aggregator) run() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for now := range ticker.C {
		cfg := GetConfig()
		if !cfg.Enabled {
			a.resetFlushClock(now)
			continue
		}
		if now.Sub(a.lastFlush()) < cfg.FlushInterval {
			continue
		}
		a.flush(now, cfg)
	}
}

func (a *aggregator) resetFlushClock(now time.Time) {
	a.mu.Lock()
	a.lastFlushAt = now
	a.mu.Unlock()
}

func (a *aggregator) lastFlush() time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lastFlushAt
}

func (a *aggregator) traceTunEgress(now time.Time, key packetKey, metadata *C.Metadata, proxyName, leafName string, packetBytes int) {
	a.mu.Lock()
	defer a.mu.Unlock()

	flow := a.ensureFlowLocked(now, key, metadata)
	flow.proxyName = proxyName
	flow.leafName = leafName
	flow.tunTxPkts++
	flow.tunTxBytes += uint64(packetBytes)

	app := a.ensureAppLocked(now, flow.app)
	app.tunTxPkts++
	app.tunTxBytes += uint64(packetBytes)

	a.summary.tunEgress++
}

func (a *aggregator) traceGLXRoute(now time.Time, key packetKey, glxRemote string, routeExt uint8, routeLabel uint32) {
	a.mu.Lock()
	defer a.mu.Unlock()

	flow := a.flows[key]
	if flow == nil {
		return
	}
	flow.lastSeen = now
	flow.glxRemote = glxRemote
	flow.routeExt = routeExt
	flow.routeLabel = routeLabel
	flow.glxRoute++

	a.summary.glxRoute++
}

func (a *aggregator) traceGLXBusiness(now time.Time, inboundKey packetKey, glxRemote string, routeExt uint8, routeLabel uint32, packetBytes int) {
	a.mu.Lock()
	defer a.mu.Unlock()

	flow := a.reverseFlows[inboundKey]
	if flow != nil {
		flow.lastSeen = now
		flow.glxRemote = glxRemote
		flow.routeExt = routeExt
		flow.routeLabel = routeLabel
		flow.glxRxPkts++
		flow.glxRxBytes += uint64(packetBytes)

		app := a.ensureAppLocked(now, flow.app)
		app.glxRxPkts++
		app.glxRxBytes += uint64(packetBytes)
	}

	a.summary.glxRxBiz++
}

func (a *aggregator) traceTunInject(now time.Time, inboundKey packetKey, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()

	flow := a.reverseFlows[inboundKey]
	if flow != nil {
		flow.lastSeen = now
		app := a.ensureAppLocked(now, flow.app)
		if ok {
			flow.injectOK++
			app.injectOK++
		} else {
			flow.injectFail++
			app.injectFail++
		}
	}

	if ok {
		a.summary.injectOK++
	} else {
		a.summary.injectFail++
	}
}

func (a *aggregator) traceDNSHijack(now time.Time, proto string, _ netip.AddrPort, dst netip.AddrPort) {
	key := dnsHijackKey{
		proto:  proto,
		target: dst.String(),
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	entry := a.dnsHijacks[key]
	if entry == nil {
		entry = &dnsHijackEntry{key: key}
		a.dnsHijacks[key] = entry
	}
	entry.lastSeen = now
	entry.req++
	a.summary.dnsHijack++
}

func (a *aggregator) traceDNSUpstreamSession(now time.Time, _ netip.AddrPort, remote netip.AddrPort) {
	a.mu.Lock()
	defer a.mu.Unlock()

	entry := a.ensureDNSUpstreamLocked(remote.String())
	entry.lastSeen = now
	entry.session++
}

func (a *aggregator) traceDNSUpstreamRequest(now time.Time, _ netip.AddrPort, remote netip.AddrPort) {
	a.mu.Lock()
	defer a.mu.Unlock()

	entry := a.ensureDNSUpstreamLocked(remote.String())
	entry.lastSeen = now
	entry.req++
	a.summary.dnsUpstreamReq++
}

func (a *aggregator) traceDNSUpstreamResponse(now time.Time, _ netip.AddrPort, remote netip.AddrPort) {
	a.mu.Lock()
	defer a.mu.Unlock()

	entry := a.ensureDNSUpstreamLocked(remote.String())
	entry.lastSeen = now
	entry.resp++
	a.summary.dnsUpstreamResp++
}

func (a *aggregator) traceDNSUpstreamFailure(now time.Time, _ netip.AddrPort, remote netip.AddrPort) {
	a.mu.Lock()
	defer a.mu.Unlock()

	entry := a.ensureDNSUpstreamLocked(remote.String())
	entry.lastSeen = now
	entry.fail++
	a.summary.dnsUpstreamFail++
}

func (a *aggregator) ensureFlowLocked(now time.Time, key packetKey, metadata *C.Metadata) *flowEntry {
	if flow := a.flows[key]; flow != nil {
		flow.lastSeen = now
		return flow
	}

	app := appKey{
		uid: metadata.Uid,
		pkg: packageName(metadata.Process),
	}
	flow := &flowEntry{
		app:      app,
		packet:   key,
		lastSeen: now,
	}
	a.flows[key] = flow
	a.reverseFlows[key.reverse()] = flow
	return flow
}

func (a *aggregator) ensureAppLocked(now time.Time, key appKey) *appEntry {
	app := a.apps[key]
	if app == nil {
		app = &appEntry{key: key}
		a.apps[key] = app
	}
	app.lastSeen = now
	return app
}

func (a *aggregator) ensureDNSUpstreamLocked(upstream string) *dnsUpstreamEntry {
	entry := a.dnsUpstreams[upstream]
	if entry == nil {
		entry = &dnsUpstreamEntry{upstream: upstream}
		a.dnsUpstreams[upstream] = entry
	}
	return entry
}

func (a *aggregator) flush(now time.Time, cfg Config) {
	a.mu.Lock()
	defer a.mu.Unlock()

	winSec := int(cfg.FlushInterval / time.Second)
	if winSec <= 0 {
		winSec = int(defaultFlushInterval / time.Second)
	}

	activeFlows := 0
	activeApps := 0
	for _, flow := range a.flows {
		if now.Sub(flow.lastSeen) <= flowTTL {
			activeFlows++
		}
	}
	for _, app := range a.apps {
		if now.Sub(app.lastSeen) <= flowTTL {
			activeApps++
		}
	}

	if a.hasSummaryLocked() {
		log.Infoln("[CHAIN][SUMMARY] win=%ds activeApps=%d activeFlows=%d tunEgress=%d glxRoute=%d glxRxBiz=%d injectOK=%d injectFail=%d dnsHijack=%d dnsUpstreamReq=%d dnsUpstreamResp=%d dnsUpstreamFail=%d",
			winSec, activeApps, activeFlows,
			a.summary.tunEgress, a.summary.glxRoute, a.summary.glxRxBiz,
			a.summary.injectOK, a.summary.injectFail,
			a.summary.dnsHijack, a.summary.dnsUpstreamReq, a.summary.dnsUpstreamResp, a.summary.dnsUpstreamFail,
		)
	}

	a.flushAppsLocked(winSec)
	if cfg.FlowEnabled {
		a.flushFlowsLocked(winSec, cfg.TopN)
	}
	if cfg.DNSEnabled {
		a.flushDNSLocked(winSec)
	}

	a.summary = summaryEntry{}
	a.lastFlushAt = now
	a.pruneLocked(now)
	a.resetWindowLocked()
}

func (a *aggregator) flushAppsLocked(winSec int) {
	type appLog struct {
		app      *appEntry
		tcpFlows int
		udpFlows int
		score    uint64
	}

	flowByAppTCP := make(map[appKey]map[packetKey]struct{})
	flowByAppUDP := make(map[appKey]map[packetKey]struct{})
	for _, flow := range a.flows {
		if !flow.hasWindowActivity() {
			continue
		}
		switch flow.packet.proto {
		case 6:
			if flowByAppTCP[flow.app] == nil {
				flowByAppTCP[flow.app] = make(map[packetKey]struct{})
			}
			flowByAppTCP[flow.app][flow.packet] = struct{}{}
		case 17:
			if flowByAppUDP[flow.app] == nil {
				flowByAppUDP[flow.app] = make(map[packetKey]struct{})
			}
			flowByAppUDP[flow.app][flow.packet] = struct{}{}
		}
	}

	var logs []appLog
	for _, app := range a.apps {
		if !app.hasWindowActivity() {
			continue
		}
		logs = append(logs, appLog{
			app:      app,
			tcpFlows: len(flowByAppTCP[app.key]),
			udpFlows: len(flowByAppUDP[app.key]),
			score:    app.tunTxBytes + app.glxRxBytes,
		})
	}
	sort.Slice(logs, func(i, j int) bool { return logs[i].score > logs[j].score })

	for _, item := range logs {
		app := item.app
		log.Infoln("[CHAIN][APP] win=%ds uid=%d pkg=%s tcpFlows=%d udpFlows=%d tunTxPkts=%d tunTxBytes=%d glxRxPkts=%d glxRxBytes=%d injectOK=%d injectFail=%d",
			winSec, app.key.uid, app.key.pkg, item.tcpFlows, item.udpFlows,
			app.tunTxPkts, app.tunTxBytes, app.glxRxPkts, app.glxRxBytes, app.injectOK, app.injectFail,
		)
	}
}

func (a *aggregator) flushFlowsLocked(winSec int, topN int) {
	var flows []*flowEntry
	for _, flow := range a.flows {
		if flow.hasWindowActivity() {
			flows = append(flows, flow)
		}
	}
	sort.Slice(flows, func(i, j int) bool {
		iScore := flows[i].tunTxBytes + flows[i].glxRxBytes
		jScore := flows[j].tunTxBytes + flows[j].glxRxBytes
		return iScore > jScore
	})
	if topN > 0 && len(flows) > topN {
		flows = flows[:topN]
	}

	for _, flow := range flows {
		log.Infoln("[CHAIN][FLOW] win=%ds uid=%d pkg=%s proto=%s dst=%s proxy=%s leaf=%s route=%d:%d glxRemote=%s tunTxPkts=%d tunTxBytes=%d glxRoute=%d glxRxPkts=%d glxRxBytes=%d injectOK=%d injectFail=%d",
			winSec, flow.app.uid, flow.app.pkg, protoName(flow.packet.proto), remoteOf(flow.packet),
			emptyOr(flow.proxyName, "-"), emptyOr(flow.leafName, "-"),
			flow.routeExt, flow.routeLabel, emptyOr(flow.glxRemote, "-"),
			flow.tunTxPkts, flow.tunTxBytes, flow.glxRoute, flow.glxRxPkts, flow.glxRxBytes, flow.injectOK, flow.injectFail,
		)
	}
}

func (a *aggregator) flushDNSLocked(winSec int) {
	var hijacks []*dnsHijackEntry
	for _, entry := range a.dnsHijacks {
		if entry.req > 0 {
			hijacks = append(hijacks, entry)
		}
	}
	sort.Slice(hijacks, func(i, j int) bool { return hijacks[i].req > hijacks[j].req })
	for _, entry := range hijacks {
		log.Infoln("[CHAIN][DNS] win=%ds stage=hijack proto=%s hijackTo=%s req=%d",
			winSec, entry.key.proto, entry.key.target, entry.req)
	}

	var upstreams []*dnsUpstreamEntry
	for _, entry := range a.dnsUpstreams {
		if entry.session > 0 || entry.req > 0 || entry.resp > 0 || entry.fail > 0 {
			upstreams = append(upstreams, entry)
		}
	}
	sort.Slice(upstreams, func(i, j int) bool {
		iScore := upstreams[i].req + upstreams[i].resp
		jScore := upstreams[j].req + upstreams[j].resp
		return iScore > jScore
	})
	for _, entry := range upstreams {
		log.Infoln("[CHAIN][DNS] win=%ds stage=upstream upstream=%s session=%d req=%d resp=%d fail=%d",
			winSec, entry.upstream, entry.session, entry.req, entry.resp, entry.fail)
	}
}

func (a *aggregator) pruneLocked(now time.Time) {
	for key, flow := range a.flows {
		if now.Sub(flow.lastSeen) > flowTTL && !flow.hasWindowActivity() {
			delete(a.flows, key)
			delete(a.reverseFlows, key.reverse())
		}
	}
	for key, app := range a.apps {
		if now.Sub(app.lastSeen) > flowTTL && !app.hasWindowActivity() {
			delete(a.apps, key)
		}
	}
	for key, entry := range a.dnsHijacks {
		if now.Sub(entry.lastSeen) > flowTTL && entry.req == 0 {
			delete(a.dnsHijacks, key)
		}
	}
	for key, entry := range a.dnsUpstreams {
		if now.Sub(entry.lastSeen) > flowTTL && entry.session == 0 && entry.req == 0 && entry.resp == 0 && entry.fail == 0 {
			delete(a.dnsUpstreams, key)
		}
	}
}

func (a *aggregator) resetWindowLocked() {
	for _, flow := range a.flows {
		flow.tunTxPkts = 0
		flow.tunTxBytes = 0
		flow.glxRoute = 0
		flow.glxRxPkts = 0
		flow.glxRxBytes = 0
		flow.injectOK = 0
		flow.injectFail = 0
	}
	for _, app := range a.apps {
		app.tunTxPkts = 0
		app.tunTxBytes = 0
		app.glxRxPkts = 0
		app.glxRxBytes = 0
		app.injectOK = 0
		app.injectFail = 0
	}
	for _, entry := range a.dnsHijacks {
		entry.req = 0
	}
	for _, entry := range a.dnsUpstreams {
		entry.session = 0
		entry.req = 0
		entry.resp = 0
		entry.fail = 0
	}
}

func (a *aggregator) hasSummaryLocked() bool {
	return a.summary.tunEgress > 0 ||
		a.summary.glxRoute > 0 ||
		a.summary.glxRxBiz > 0 ||
		a.summary.injectOK > 0 ||
		a.summary.injectFail > 0 ||
		a.summary.dnsHijack > 0 ||
		a.summary.dnsUpstreamReq > 0 ||
		a.summary.dnsUpstreamResp > 0 ||
		a.summary.dnsUpstreamFail > 0
}

func (f *flowEntry) hasWindowActivity() bool {
	return f.tunTxPkts > 0 ||
		f.tunTxBytes > 0 ||
		f.glxRoute > 0 ||
		f.glxRxPkts > 0 ||
		f.glxRxBytes > 0 ||
		f.injectOK > 0 ||
		f.injectFail > 0
}

func (a *appEntry) hasWindowActivity() bool {
	return a.tunTxPkts > 0 ||
		a.tunTxBytes > 0 ||
		a.glxRxPkts > 0 ||
		a.glxRxBytes > 0 ||
		a.injectOK > 0 ||
		a.injectFail > 0
}

func (k packetKey) reverse() packetKey {
	return packetKey{
		proto:   k.proto,
		src:     k.dst,
		dst:     k.src,
		srcPort: k.dstPort,
		dstPort: k.srcPort,
	}
}

func parsePacketKey(packet []byte) (packetKey, error) {
	if len(packet) < 1 {
		return packetKey{}, fmt.Errorf("short packet")
	}
	switch packet[0] >> 4 {
	case 4:
		return parseIPv4PacketKey(packet)
	case 6:
		return parseIPv6PacketKey(packet)
	default:
		return packetKey{}, fmt.Errorf("unsupported ip version")
	}
}

func parseIPv4PacketKey(packet []byte) (packetKey, error) {
	if len(packet) < 20 {
		return packetKey{}, fmt.Errorf("ipv4 short packet")
	}
	ihl := int(packet[0]&0x0f) * 4
	if ihl < 20 || len(packet) < ihl {
		return packetKey{}, fmt.Errorf("ipv4 invalid header")
	}
	totalLen := int(binary.BigEndian.Uint16(packet[2:4]))
	if totalLen >= ihl && len(packet) >= totalLen {
		packet = packet[:totalLen]
	}
	key := packetKey{
		proto: packet[9],
		src:   netip.AddrFrom4([4]byte{packet[12], packet[13], packet[14], packet[15]}).Unmap(),
		dst:   netip.AddrFrom4([4]byte{packet[16], packet[17], packet[18], packet[19]}).Unmap(),
	}
	if key.proto == 6 || key.proto == 17 {
		if len(packet) < ihl+4 {
			return packetKey{}, fmt.Errorf("l4 short packet")
		}
		key.srcPort = binary.BigEndian.Uint16(packet[ihl : ihl+2])
		key.dstPort = binary.BigEndian.Uint16(packet[ihl+2 : ihl+4])
	}
	return key, nil
}

func parseIPv6PacketKey(packet []byte) (packetKey, error) {
	if len(packet) < 40 {
		return packetKey{}, fmt.Errorf("ipv6 short packet")
	}
	payloadLen := int(binary.BigEndian.Uint16(packet[4:6]))
	if len(packet) >= 40+payloadLen {
		packet = packet[:40+payloadLen]
	}
	key := packetKey{
		src: netip.AddrFrom16([16]byte{
			packet[8], packet[9], packet[10], packet[11],
			packet[12], packet[13], packet[14], packet[15],
			packet[16], packet[17], packet[18], packet[19],
			packet[20], packet[21], packet[22], packet[23],
		}),
		dst: netip.AddrFrom16([16]byte{
			packet[24], packet[25], packet[26], packet[27],
			packet[28], packet[29], packet[30], packet[31],
			packet[32], packet[33], packet[34], packet[35],
			packet[36], packet[37], packet[38], packet[39],
		}),
	}

	nextHeader := packet[6]
	offset := 40
	for {
		switch nextHeader {
		case 6, 17, 1, 58:
			key.proto = nextHeader
			if (nextHeader == 6 || nextHeader == 17) && len(packet) >= offset+4 {
				key.srcPort = binary.BigEndian.Uint16(packet[offset : offset+2])
				key.dstPort = binary.BigEndian.Uint16(packet[offset+2 : offset+4])
			}
			return key, nil
		case 0, 43, 60:
			if len(packet) < offset+2 {
				return packetKey{}, fmt.Errorf("ipv6 extension short")
			}
			nextHeader = packet[offset]
			offset += (int(packet[offset+1]) + 1) * 8
		case 44:
			if len(packet) < offset+8 {
				return packetKey{}, fmt.Errorf("ipv6 fragment short")
			}
			nextHeader = packet[offset]
			offset += 8
		case 51:
			if len(packet) < offset+2 {
				return packetKey{}, fmt.Errorf("ipv6 ah short")
			}
			nextHeader = packet[offset]
			offset += (int(packet[offset+1]) + 2) * 4
		default:
			key.proto = nextHeader
			return key, nil
		}
		if offset > len(packet) {
			return packetKey{}, fmt.Errorf("ipv6 extension exceeds packet")
		}
	}
}

func normalizeConfig(cfg Config) Config {
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = defaultFlushInterval
	}
	if cfg.TopN <= 0 {
		cfg.TopN = defaultTopN
	}
	return cfg
}

func networkToProto(network C.NetWork) uint8 {
	switch network {
	case C.TCP:
		return 6
	case C.UDP:
		return 17
	default:
		return 0
	}
}

func packageName(pkg string) string {
	if pkg == "" {
		return "<unknown>"
	}
	return pkg
}

func protoName(proto uint8) string {
	switch proto {
	case 1:
		return "icmp"
	case 6:
		return "tcp"
	case 17:
		return "udp"
	case 58:
		return "icmpv6"
	default:
		return fmt.Sprintf("proto_%d", proto)
	}
}

func remoteOf(key packetKey) string {
	if key.dstPort == 0 {
		return key.dst.String()
	}
	return netip.AddrPortFrom(key.dst, key.dstPort).String()
}

func emptyOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
