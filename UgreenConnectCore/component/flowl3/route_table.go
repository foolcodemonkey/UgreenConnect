package flowl3

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"sync"
	"time"
)

const (
	fragmentBindingTTL  = 30 * time.Second
	maxFragmentBindings = 4096
	maxFlowHeaderBytes  = 80
)

type flowTuple struct {
	protocol    uint8
	source      netip.Addr
	destination netip.Addr
	sourcePort  uint16
	destPort    uint16
}

type localTuple struct {
	protocol uint8
	address  netip.Addr
	port     uint16
}

type fragmentKey struct {
	protocol    uint8
	source      netip.Addr
	destination netip.Addr
	id          uint16
}

type fragmentRouteBinding struct {
	routeBinding
	expiresAt int64
}

type routeBinding struct {
	ownerID uint64
	route   Route
}

type routeTable struct {
	mu          sync.RWMutex
	nextOwnerID uint64
	exact       map[flowTuple]routeBinding
	udpLocal    map[localTuple]routeBinding
	ownerExact  map[uint64]map[flowTuple]struct{}
	ownerLocal  map[uint64]localTuple
	fragments   map[fragmentKey]fragmentRouteBinding
	ownerFrags  map[uint64]map[fragmentKey]struct{}
}

func newRouteTable() *routeTable {
	return &routeTable{
		exact:      make(map[flowTuple]routeBinding),
		udpLocal:   make(map[localTuple]routeBinding),
		ownerExact: make(map[uint64]map[flowTuple]struct{}),
		ownerLocal: make(map[uint64]localTuple),
		fragments:  make(map[fragmentKey]fragmentRouteBinding),
		ownerFrags: make(map[uint64]map[fragmentKey]struct{}),
	}
}

func (t *routeTable) registerTCP(local, remote netip.AddrPort, route Route) (uint64, error) {
	if err := validateRouteRegistration(local, route); err != nil {
		return 0, err
	}
	if !remote.IsValid() || !remote.Addr().Is4() || remote.Port() == 0 {
		return 0, fmt.Errorf("%w: invalid remote TCP address %s", ErrTupleCollision, remote)
	}
	key := tupleFromAddrPorts(6, local, remote)

	t.mu.Lock()
	defer t.mu.Unlock()
	if _, exists := t.exact[key]; exists {
		return 0, fmt.Errorf("%w: TCP tuple already registered", ErrTupleCollision)
	}
	ownerID := t.allocateOwnerLocked()
	t.exact[key] = routeBinding{ownerID: ownerID, route: route}
	t.ownerExact[ownerID] = map[flowTuple]struct{}{key: {}}
	return ownerID, nil
}

func (t *routeTable) registerUDP(local netip.AddrPort, route Route) (uint64, error) {
	if err := validateRouteRegistration(local, route); err != nil {
		return 0, err
	}
	key := localTuple{protocol: 17, address: local.Addr().Unmap(), port: local.Port()}

	t.mu.Lock()
	defer t.mu.Unlock()
	if _, exists := t.udpLocal[key]; exists {
		return 0, fmt.Errorf("%w: UDP local tuple already registered", ErrTupleCollision)
	}
	ownerID := t.allocateOwnerLocked()
	t.udpLocal[key] = routeBinding{ownerID: ownerID, route: route}
	t.ownerExact[ownerID] = make(map[flowTuple]struct{})
	t.ownerLocal[ownerID] = key
	return ownerID, nil
}

func validateRouteRegistration(local netip.AddrPort, route Route) error {
	if !local.IsValid() || !local.Addr().Is4() || local.Port() == 0 {
		return fmt.Errorf("%w: invalid local address %s", ErrTupleCollision, local)
	}
	if route.Writer == nil {
		return fmt.Errorf("%w: packet writer is nil", ErrExitRouteMissing)
	}
	return nil
}

func (t *routeTable) allocateOwnerLocked() uint64 {
	t.nextOwnerID++
	if t.nextOwnerID == 0 {
		t.nextOwnerID++
	}
	return t.nextOwnerID
}

func (t *routeTable) lookupOutbound(packet []byte) (routeBinding, bool) {
	return t.lookupOutboundHeader(packet, len(packet))
}

func (t *routeTable) lookupOutboundView(packet PacketView) (routeBinding, bool) {
	if packet == nil || packet.Len() == 0 {
		return routeBinding{}, false
	}
	var header [maxFlowHeaderBytes]byte
	n := packet.CopyTo(header[:])
	return t.lookupOutboundHeader(header[:n], packet.Len())
}

func (t *routeTable) lookupOutboundHeader(header []byte, packetLength int) (routeBinding, bool) {
	fragment, fragmentOffset, moreFragments, fragmentOK := parseIPv4FragmentKeyLength(header, packetLength)
	if fragmentOK && fragmentOffset != 0 {
		return t.lookupFragment(fragment)
	}
	tuple, ok := parseFlowTupleLength(header, packetLength)
	if !ok {
		return routeBinding{}, false
	}

	t.mu.RLock()
	binding, found := t.exact[tuple]
	t.mu.RUnlock()
	if found {
		if fragmentOK && moreFragments && !t.rememberFragment(fragment, binding) {
			return routeBinding{}, false
		}
		return binding, true
	}
	if tuple.protocol != 17 {
		return binding, found
	}

	local := localTuple{protocol: 17, address: tuple.source, port: tuple.sourcePort}
	t.mu.Lock()
	defer t.mu.Unlock()
	if binding, found = t.exact[tuple]; found {
		return binding, true
	}
	binding, found = t.udpLocal[local]
	if !found {
		return routeBinding{}, false
	}
	t.exact[tuple] = binding
	keys := t.ownerExact[binding.ownerID]
	if keys == nil {
		keys = make(map[flowTuple]struct{})
		t.ownerExact[binding.ownerID] = keys
	}
	keys[tuple] = struct{}{}
	if fragmentOK && moreFragments && !t.rememberFragmentLocked(fragment, binding, time.Now()) {
		return routeBinding{}, false
	}
	return binding, true
}

func (t *routeTable) lookupInbound(packet []byte) (routeBinding, bool) {
	fragment, fragmentOffset, moreFragments, fragmentOK := parseIPv4FragmentKey(packet)
	if fragmentOK && fragmentOffset != 0 {
		return t.lookupFragment(fragment)
	}
	tuple, ok := parseFlowTuple(packet)
	if !ok {
		return routeBinding{}, false
	}
	reverse := flowTuple{
		protocol:    tuple.protocol,
		source:      tuple.destination,
		destination: tuple.source,
		sourcePort:  tuple.destPort,
		destPort:    tuple.sourcePort,
	}
	t.mu.RLock()
	binding, found := t.exact[reverse]
	t.mu.RUnlock()
	if found && fragmentOK && moreFragments && !t.rememberFragment(fragment, binding) {
		return routeBinding{}, false
	}
	return binding, found
}

func (t *routeTable) lookupFragment(key fragmentKey) (routeBinding, bool) {
	now := time.Now().UnixNano()
	t.mu.Lock()
	defer t.mu.Unlock()
	binding, found := t.fragments[key]
	if !found {
		return routeBinding{}, false
	}
	if binding.expiresAt <= now {
		t.removeFragmentLocked(key, binding.ownerID)
		return routeBinding{}, false
	}
	return binding.routeBinding, true
}

func (t *routeTable) rememberFragment(key fragmentKey, binding routeBinding) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rememberFragmentLocked(key, binding, time.Now())
}

func (t *routeTable) rememberFragmentLocked(key fragmentKey, binding routeBinding, now time.Time) bool {
	t.purgeExpiredFragmentsLocked(now.UnixNano())
	if current, found := t.fragments[key]; found {
		if current.ownerID != binding.ownerID {
			return false
		}
		current.expiresAt = now.Add(fragmentBindingTTL).UnixNano()
		t.fragments[key] = current
		return true
	}
	if len(t.fragments) >= maxFragmentBindings {
		return false
	}
	t.fragments[key] = fragmentRouteBinding{
		routeBinding: binding,
		expiresAt:    now.Add(fragmentBindingTTL).UnixNano(),
	}
	keys := t.ownerFrags[binding.ownerID]
	if keys == nil {
		keys = make(map[fragmentKey]struct{})
		t.ownerFrags[binding.ownerID] = keys
	}
	keys[key] = struct{}{}
	return true
}

func (t *routeTable) purgeExpiredFragmentsLocked(now int64) {
	for key, binding := range t.fragments {
		if binding.expiresAt <= now {
			t.removeFragmentLocked(key, binding.ownerID)
		}
	}
}

func (t *routeTable) removeFragmentLocked(key fragmentKey, ownerID uint64) {
	delete(t.fragments, key)
	if keys := t.ownerFrags[ownerID]; keys != nil {
		delete(keys, key)
		if len(keys) == 0 {
			delete(t.ownerFrags, ownerID)
		}
	}
}

func (t *routeTable) removeOwner(ownerID uint64) {
	if ownerID == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for key := range t.ownerExact[ownerID] {
		if binding, ok := t.exact[key]; ok && binding.ownerID == ownerID {
			delete(t.exact, key)
		}
	}
	delete(t.ownerExact, ownerID)
	if key, ok := t.ownerLocal[ownerID]; ok {
		if binding, found := t.udpLocal[key]; found && binding.ownerID == ownerID {
			delete(t.udpLocal, key)
		}
		delete(t.ownerLocal, ownerID)
	}
	for key := range t.ownerFrags[ownerID] {
		if binding, ok := t.fragments[key]; ok && binding.ownerID == ownerID {
			delete(t.fragments, key)
		}
	}
	delete(t.ownerFrags, ownerID)
}

func (t *routeTable) len() int {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return len(t.exact) + len(t.udpLocal) + len(t.fragments)
}

func tupleFromAddrPorts(protocol uint8, local, remote netip.AddrPort) flowTuple {
	return flowTuple{
		protocol:    protocol,
		source:      local.Addr().Unmap(),
		destination: remote.Addr().Unmap(),
		sourcePort:  local.Port(),
		destPort:    remote.Port(),
	}
}

func parseFlowTuple(packet []byte) (flowTuple, bool) {
	return parseFlowTupleLength(packet, len(packet))
}

func parseFlowTupleLength(packet []byte, packetLength int) (flowTuple, bool) {
	if len(packet) < 20 || packet[0]>>4 != 4 {
		return flowTuple{}, false
	}
	headerLength := int(packet[0]&0x0f) * 4
	if headerLength < 20 || len(packet) < headerLength+8 {
		return flowTuple{}, false
	}
	totalLength := int(binary.BigEndian.Uint16(packet[2:4]))
	if totalLength < headerLength+8 || totalLength > packetLength {
		return flowTuple{}, false
	}
	fragment := binary.BigEndian.Uint16(packet[6:8])
	if fragment&0x1fff != 0 {
		return flowTuple{}, false
	}
	protocol := packet[9]
	if protocol != 6 && protocol != 17 {
		return flowTuple{}, false
	}
	if protocol == 6 && totalLength < headerLength+20 {
		return flowTuple{}, false
	}
	source, ok := netip.AddrFromSlice(packet[12:16])
	if !ok {
		return flowTuple{}, false
	}
	destination, ok := netip.AddrFromSlice(packet[16:20])
	if !ok {
		return flowTuple{}, false
	}
	return flowTuple{
		protocol:    protocol,
		source:      source.Unmap(),
		destination: destination.Unmap(),
		sourcePort:  binary.BigEndian.Uint16(packet[headerLength : headerLength+2]),
		destPort:    binary.BigEndian.Uint16(packet[headerLength+2 : headerLength+4]),
	}, true
}

func parseIPv4FragmentKey(packet []byte) (fragmentKey, uint16, bool, bool) {
	return parseIPv4FragmentKeyLength(packet, len(packet))
}

func parseIPv4FragmentKeyLength(packet []byte, packetLength int) (fragmentKey, uint16, bool, bool) {
	if len(packet) < 20 || packet[0]>>4 != 4 {
		return fragmentKey{}, 0, false, false
	}
	headerLength := int(packet[0]&0x0f) * 4
	if headerLength < 20 || len(packet) < headerLength {
		return fragmentKey{}, 0, false, false
	}
	totalLength := int(binary.BigEndian.Uint16(packet[2:4]))
	if totalLength < headerLength || totalLength > packetLength {
		return fragmentKey{}, 0, false, false
	}
	protocol := packet[9]
	if protocol != 6 && protocol != 17 {
		return fragmentKey{}, 0, false, false
	}
	source, ok := netip.AddrFromSlice(packet[12:16])
	if !ok {
		return fragmentKey{}, 0, false, false
	}
	destination, ok := netip.AddrFromSlice(packet[16:20])
	if !ok {
		return fragmentKey{}, 0, false, false
	}
	fragment := binary.BigEndian.Uint16(packet[6:8])
	return fragmentKey{
		protocol:    protocol,
		source:      source.Unmap(),
		destination: destination.Unmap(),
		id:          binary.BigEndian.Uint16(packet[4:6]),
	}, fragment & 0x1fff, fragment&0x2000 != 0, true
}
