package tunnel

import (
	"encoding/binary"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/metacubex/mihomo/component/flowl3"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
)

type rawIPFlowEntry struct {
	writeBack C.WriteBack
	updatedAt time.Time
}

type rawIPL3OwnerEntry struct {
	expiresAt time.Time
}

type rawIPL3FragmentKey struct {
	protocol    uint8
	source      netip.Addr
	destination netip.Addr
	id          uint16
}

const (
	maxRawIPL3Owners    = 65536
	maxRawIPL3Fragments = 4096
	rawIPL3FragmentTTL  = 30 * time.Second
)

var (
	rawIPFlowWriteBackMu sync.RWMutex
	rawIPFlowWriteBack   = make(map[rawIPFlowKey]rawIPFlowEntry)
	rawIPL3OwnerMu       sync.Mutex
	rawIPL3Owners        = make(map[rawIPFlowKey]rawIPL3OwnerEntry)
	rawIPL3Fragments     = make(map[rawIPL3FragmentKey]time.Time)
	rawIPTunWriteBackMu  sync.RWMutex
	rawIPTunWriteBackFn  func(packet []byte) error
	rawIPLogOnce         sync.Once
	rawIPInjectOK        uint64
	rawIPInjectFail      uint64
	rawIPDropNoTun       uint64
	rawIPDropParse       uint64
	rawIPDropFlowMiss    uint64
	rawIPDropWriteFail   uint64
	rawIPWriteBackLog    atomic.Uint64
	rawIPFlowLog         atomic.Uint64
	rawIPInboundLog      atomic.Uint64
	flowL3InjectInbound  = flowl3.InjectInboundGlobal
)

type rawIPFlowKey struct {
	proto   uint8
	srcIP   netip.Addr
	dstIP   netip.Addr
	srcPort uint16
	dstPort uint16
}

func init() {
	C.RegisterRawIPInjector(handleInboundRawIPPacket)
	rawIPLogOnce.Do(func() { go rawIPMetricsLoop() })
}

// RegisterRawIPPacketWriteBack registers a raw IP packet writeback function.
// It is expected to inject complete L3 packets back into tun stack.
func RegisterRawIPPacketWriteBack(fn func(packet []byte) error) {
	rawIPTunWriteBackMu.Lock()
	defer rawIPTunWriteBackMu.Unlock()
	rawIPTunWriteBackFn = fn
}

func writeBackRawIPPacket(packet []byte) bool {
	rawIPTunWriteBackMu.RLock()
	fn := rawIPTunWriteBackFn
	rawIPTunWriteBackMu.RUnlock()
	if fn == nil {
		rawIPDropWithReason(&rawIPDropNoTun, "no_tun_injector")
		log.Warnln("[IP] raw-ip tun writeback SKIPPED - no injector registered bytes=%d", len(packet))
		return false
	}
	if err := fn(packet); err != nil {
		rawIPDropWithReason(&rawIPDropWriteFail, "tun_inject_failed")
		log.Warnln("[IP] raw-ip tun writeback FAILED bytes=%d err=%v", len(packet), err)
		return false
	}
	atomic.AddUint64(&rawIPInjectOK, 1)
	if sample, ok := sampleRawIPPacketLog(&rawIPWriteBackLog); ok {
		log.Debugln("[IP] raw-ip tun writeback SUCCESS sample=%d bytes=%d", sample, len(packet))
	}
	return true
}

func registerRawIPWriteBackFromOutbound(packet []byte, metadata *C.Metadata) {
	_ = metadata
	key, ok := parseRawIPL3Tuple(packet)
	if !ok {
		return
	}
	now := time.Now()
	ttl := 2 * time.Minute
	if key.proto == 6 {
		ttl = 5 * time.Minute
	}
	rawIPL3OwnerMu.Lock()
	if len(rawIPL3Owners) >= maxRawIPL3Owners {
		for current, entry := range rawIPL3Owners {
			if !entry.expiresAt.After(now) {
				delete(rawIPL3Owners, current)
			}
		}
	}
	if len(rawIPL3Owners) < maxRawIPL3Owners {
		rawIPL3Owners[key] = rawIPL3OwnerEntry{expiresAt: now.Add(ttl)}
	}
	rawIPL3OwnerMu.Unlock()
}

func ownedInboundRawIPL3Packet(packet []byte) bool {
	fragment, fragmentOffset, moreFragments, fragmentOK := parseRawIPv4Fragment(packet)
	if fragmentOK && fragmentOffset != 0 {
		now := time.Now()
		rawIPL3OwnerMu.Lock()
		defer rawIPL3OwnerMu.Unlock()
		expiresAt, found := rawIPL3Fragments[fragment]
		if !found {
			return false
		}
		if !expiresAt.After(now) {
			delete(rawIPL3Fragments, fragment)
			return false
		}
		return true
	}
	inbound, ok := parseRawIPL3Tuple(packet)
	if !ok {
		return false
	}
	forward := rawIPFlowKey{
		proto: inbound.proto, srcIP: inbound.dstIP, dstIP: inbound.srcIP,
		srcPort: inbound.dstPort, dstPort: inbound.srcPort,
	}
	now := time.Now()
	rawIPL3OwnerMu.Lock()
	defer rawIPL3OwnerMu.Unlock()
	entry, found := rawIPL3Owners[forward]
	if !found {
		return false
	}
	if !entry.expiresAt.After(now) {
		delete(rawIPL3Owners, forward)
		return false
	}
	if forward.proto == 6 {
		entry.expiresAt = now.Add(5 * time.Minute)
	} else {
		entry.expiresAt = now.Add(2 * time.Minute)
	}
	rawIPL3Owners[forward] = entry
	if fragmentOK && moreFragments {
		if len(rawIPL3Fragments) >= maxRawIPL3Fragments {
			for key, expiresAt := range rawIPL3Fragments {
				if !expiresAt.After(now) {
					delete(rawIPL3Fragments, key)
				}
			}
		}
		if len(rawIPL3Fragments) < maxRawIPL3Fragments {
			rawIPL3Fragments[fragment] = now.Add(rawIPL3FragmentTTL)
		}
	}
	return true
}

func resetRawIPL3OwnersForTest() {
	rawIPL3OwnerMu.Lock()
	rawIPL3Owners = make(map[rawIPFlowKey]rawIPL3OwnerEntry)
	rawIPL3Fragments = make(map[rawIPL3FragmentKey]time.Time)
	rawIPL3OwnerMu.Unlock()
}

func registerRawIPFlowWriteBack(key rawIPFlowKey, wb C.WriteBack) func() {
	rawIPFlowWriteBackMu.Lock()
	rawIPFlowWriteBack[key] = rawIPFlowEntry{writeBack: wb, updatedAt: time.Now()}
	rawIPFlowWriteBackMu.Unlock()
	return func() {
		rawIPFlowWriteBackMu.Lock()
		delete(rawIPFlowWriteBack, key)
		rawIPFlowWriteBackMu.Unlock()
	}
}

func dispatchInboundRawIPPacket(packet []byte) bool {
	key, payload, raddr, ok := parseInboundRawIPFlow(packet)
	if !ok {
		return false
	}
	rawIPFlowWriteBackMu.RLock()
	entry, found := rawIPFlowWriteBack[key]
	rawIPFlowWriteBackMu.RUnlock()
	if !found || entry.writeBack == nil {
		return false
	}
	if _, err := entry.writeBack.WriteBack(payload, raddr); err != nil {
		log.Warnln("[IP] inbound raw-ip flow writeback FAILED proto=%d src=%s dst=%s err=%v", key.proto, key.srcIP, key.dstIP, err)
		return false
	}
	rawIPFlowWriteBackMu.Lock()
	if cur, ok := rawIPFlowWriteBack[key]; ok {
		cur.updatedAt = time.Now()
		rawIPFlowWriteBack[key] = cur
	}
	rawIPFlowWriteBackMu.Unlock()
	if sample, ok := sampleRawIPPacketLog(&rawIPFlowLog); ok {
		log.Debugln("[IP] inbound raw-ip flow writeback SUCCESS sample=%d proto=%d src=%s:%d dst=%s:%d payload=%d",
			sample, key.proto, key.srcIP, key.srcPort, key.dstIP, key.dstPort, len(payload))
	}
	return true
}

func handleInboundRawIPPacket(packet []byte) {
	sample, samplePacket := sampleRawIPPacketLog(&rawIPInboundLog)
	if samplePacket {
		log.Debugln("[IP] inbound raw-ip packet received sample=%d bytes=%d", sample, len(packet))
	}
	if flowL3InjectInbound(packet) {
		if samplePacket {
			log.Debugln("[IP] inbound raw-ip packet handled by flow-l3 ownership sample=%d", sample)
		}
		return
	}
	if dispatchInboundRawIPPacket(packet) {
		return
	}
	if protocol, ok := rawIPTransportProtocol(packet); ok && (protocol == 6 || protocol == 17) && !ownedInboundRawIPL3Packet(packet) {
		rawIPDropWithReason(&rawIPDropFlowMiss, "tcp_udp_owner_miss")
		log.Warnln("[IP] inbound raw-ip TCP/UDP packet dropped: no FlowL3 or RAW_IP ownership bytes=%d", len(packet))
		return
	}
	// Prefer full-packet writeback path for strict L3 dataplane.
	if writeBackRawIPPacket(packet) {
		if samplePacket {
			log.Debugln("[IP] inbound raw-ip packet handled via tun writeback sample=%d", sample)
		}
		return
	}
	rawIPDropWithReason(&rawIPDropWriteFail, "tun_inject_failed")
	log.Warnln("[IP] inbound raw-ip packet dropped: tun writeback failed (no udp fallback)")
}

func sampleRawIPPacketLog(counter *atomic.Uint64) (uint64, bool) {
	n := counter.Add(1)
	return n, n == 1 || n%rawIPMatchLogSampleN == 0
}

func rawIPTransportProtocol(packet []byte) (uint8, bool) {
	if len(packet) < 1 {
		return 0, false
	}
	switch packet[0] >> 4 {
	case 4:
		if len(packet) < 20 {
			return 0, false
		}
		return packet[9], true
	case 6:
		if len(packet) < 40 {
			return 0, false
		}
		return packet[6], true
	default:
		return 0, false
	}
}

func parseRawIPL3Tuple(packet []byte) (rawIPFlowKey, bool) {
	protocol, ok := rawIPTransportProtocol(packet)
	if !ok || (protocol != 6 && protocol != 17) {
		return rawIPFlowKey{}, false
	}
	var source, destination netip.Addr
	var transportOffset int
	switch packet[0] >> 4 {
	case 4:
		headerLength := int(packet[0]&0x0f) * 4
		if headerLength < 20 || len(packet) < headerLength+4 || binary.BigEndian.Uint16(packet[6:8])&0x1fff != 0 {
			return rawIPFlowKey{}, false
		}
		totalLength := int(binary.BigEndian.Uint16(packet[2:4]))
		if totalLength < headerLength+4 || totalLength > len(packet) {
			return rawIPFlowKey{}, false
		}
		source, ok = netip.AddrFromSlice(packet[12:16])
		if !ok {
			return rawIPFlowKey{}, false
		}
		destination, ok = netip.AddrFromSlice(packet[16:20])
		if !ok {
			return rawIPFlowKey{}, false
		}
		transportOffset = headerLength
	case 6:
		if len(packet) < 44 {
			return rawIPFlowKey{}, false
		}
		source, ok = netip.AddrFromSlice(packet[8:24])
		if !ok {
			return rawIPFlowKey{}, false
		}
		destination, ok = netip.AddrFromSlice(packet[24:40])
		if !ok {
			return rawIPFlowKey{}, false
		}
		transportOffset = 40
	}
	return rawIPFlowKey{
		proto: protocol, srcIP: source.Unmap(), dstIP: destination.Unmap(),
		srcPort: binary.BigEndian.Uint16(packet[transportOffset : transportOffset+2]),
		dstPort: binary.BigEndian.Uint16(packet[transportOffset+2 : transportOffset+4]),
	}, true
}

func parseRawIPv4Fragment(packet []byte) (rawIPL3FragmentKey, uint16, bool, bool) {
	if len(packet) < 20 || packet[0]>>4 != 4 {
		return rawIPL3FragmentKey{}, 0, false, false
	}
	headerLength := int(packet[0]&0x0f) * 4
	if headerLength < 20 || len(packet) < headerLength {
		return rawIPL3FragmentKey{}, 0, false, false
	}
	protocol := packet[9]
	if protocol != 6 && protocol != 17 {
		return rawIPL3FragmentKey{}, 0, false, false
	}
	source, ok := netip.AddrFromSlice(packet[12:16])
	if !ok {
		return rawIPL3FragmentKey{}, 0, false, false
	}
	destination, ok := netip.AddrFromSlice(packet[16:20])
	if !ok {
		return rawIPL3FragmentKey{}, 0, false, false
	}
	fragment := binary.BigEndian.Uint16(packet[6:8])
	return rawIPL3FragmentKey{
		protocol: protocol, source: source.Unmap(), destination: destination.Unmap(),
		id: binary.BigEndian.Uint16(packet[4:6]),
	}, fragment & 0x1fff, fragment&0x2000 != 0, true
}

func rawIPDropWithReason(reasonCounter *uint64, reason string) {
	atomic.AddUint64(reasonCounter, 1)
	total := atomic.AddUint64(&rawIPInjectFail, 1)
	if total%100 == 0 {
		log.Debugln("[IP] drop reason every100 total=%d latest=%s noTunInjector=%d parseFailed=%d flowMiss=%d writeFail=%d",
			total,
			reason,
			atomic.LoadUint64(&rawIPDropNoTun),
			atomic.LoadUint64(&rawIPDropParse),
			atomic.LoadUint64(&rawIPDropFlowMiss),
			atomic.LoadUint64(&rawIPDropWriteFail),
		)
	}
}

func rawIPMetricsLoop() {
	tk := time.NewTicker(10 * time.Second)
	defer tk.Stop()
	var prevOK, prevFail uint64
	for range tk.C {
		ok := atomic.LoadUint64(&rawIPInjectOK)
		fail := atomic.LoadUint64(&rawIPInjectFail)
		log.Debugln("[IP] tun inject summary winSec=%d injectOK=%d injectFail=%d totalOK=%d totalFail=%d",
			10, ok-prevOK, fail-prevFail, ok, fail)
		prevOK = ok
		prevFail = fail
	}
}

func parseInboundRawIPFlow(packet []byte) (rawIPFlowKey, []byte, net.Addr, bool) {
	if len(packet) < 1 {
		return rawIPFlowKey{}, nil, nil, false
	}
	switch packet[0] >> 4 {
	case 4:
		return parseInboundIPv4UDPFlow(packet)
	case 6:
		return parseInboundIPv6UDPFlow(packet)
	default:
		return rawIPFlowKey{}, nil, nil, false
	}
}

func parseInboundIPv4UDPFlow(packet []byte) (rawIPFlowKey, []byte, net.Addr, bool) {
	if len(packet) < 20 {
		return rawIPFlowKey{}, nil, nil, false
	}
	ihl := int(packet[0]&0x0f) * 4
	if ihl < 20 || len(packet) < ihl+8 {
		return rawIPFlowKey{}, nil, nil, false
	}
	if packet[9] != 17 {
		return rawIPFlowKey{}, nil, nil, false
	}
	srcIP, ok := netip.AddrFromSlice(packet[12:16])
	if !ok {
		return rawIPFlowKey{}, nil, nil, false
	}
	dstIP, ok := netip.AddrFromSlice(packet[16:20])
	if !ok {
		return rawIPFlowKey{}, nil, nil, false
	}
	srcPort := binary.BigEndian.Uint16(packet[ihl : ihl+2])
	dstPort := binary.BigEndian.Uint16(packet[ihl+2 : ihl+4])
	udpLen := int(binary.BigEndian.Uint16(packet[ihl+4 : ihl+6]))
	if udpLen < 8 || len(packet) < ihl+udpLen {
		return rawIPFlowKey{}, nil, nil, false
	}
	payload := append([]byte(nil), packet[ihl+8:ihl+udpLen]...)
	key := rawIPFlowKey{proto: 17, srcIP: srcIP.Unmap(), dstIP: dstIP.Unmap(), srcPort: srcPort, dstPort: dstPort}
	addr := &net.UDPAddr{IP: srcIP.AsSlice(), Port: int(srcPort)}
	return key, payload, addr, true
}

func parseInboundIPv6UDPFlow(packet []byte) (rawIPFlowKey, []byte, net.Addr, bool) {
	if len(packet) < 48 {
		return rawIPFlowKey{}, nil, nil, false
	}
	if packet[6] != 17 {
		return rawIPFlowKey{}, nil, nil, false
	}
	srcIP, ok := netip.AddrFromSlice(packet[8:24])
	if !ok {
		return rawIPFlowKey{}, nil, nil, false
	}
	dstIP, ok := netip.AddrFromSlice(packet[24:40])
	if !ok {
		return rawIPFlowKey{}, nil, nil, false
	}
	srcPort := binary.BigEndian.Uint16(packet[40:42])
	dstPort := binary.BigEndian.Uint16(packet[42:44])
	udpLen := int(binary.BigEndian.Uint16(packet[44:46]))
	if udpLen < 8 || len(packet) < 40+udpLen {
		return rawIPFlowKey{}, nil, nil, false
	}
	payload := append([]byte(nil), packet[48:40+udpLen]...)
	key := rawIPFlowKey{proto: 17, srcIP: srcIP, dstIP: dstIP, srcPort: srcPort, dstPort: dstPort}
	addr := &net.UDPAddr{IP: srcIP.AsSlice(), Port: int(srcPort)}
	return key, payload, addr, true
}
