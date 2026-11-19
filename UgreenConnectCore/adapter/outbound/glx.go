package outbound

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"

	"github.com/metacubex/mihomo/component/flowl3"
	"github.com/metacubex/mihomo/component/loopback"
	"github.com/metacubex/mihomo/component/resolver"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
)

// GLX is a core-direct data path adapter entry.
// Current implementation uses core-owned direct transport semantics so
// data no longer traverses host local SOCKS dataplane.
// GLX control/data protocol details will be incrementally aligned with NC later.
type GLX struct {
	*Base
	option       *GLXOption
	loopBack     *loopback.Detector
	flowEngineMu sync.Mutex
	flowEngine   flowl3.Engine
}

// Compile-time contract: GLX must always satisfy raw-ip writer capability.
var _ C.RawIPWriter = (*GLX)(nil)
var _ C.RawIPPolicy = (*GLX)(nil)
var _ C.FlowAdapter = (*GLX)(nil)
var _ C.FlowAdapterDescriptor = (*GLX)(nil)
var _ flowl3.PacketWriter = (*GLX)(nil)
var _ flowl3.PacketViewWriter = (*GLX)(nil)

var resolveGLXFlowIP = resolver.ResolveIP

type GLXOption struct {
	BasicOption
	Name                     string                `proxy:"name"`
	Server                   string                `proxy:"server"`
	Port                     int                   `proxy:"port"`
	UDP                      bool                  `proxy:"udp,omitempty"`
	TunnelID                 int                   `proxy:"tunnel-id,omitempty"`
	LinkID                   int                   `proxy:"link-id,omitempty"`
	IsTCP                    bool                  `proxy:"is-tcp,omitempty"`
	RouteExt                 uint8                 `proxy:"route-ext,omitempty"`
	RouteLabel               uint32                `proxy:"route-label,omitempty"`
	LocalRouteExt            uint8                 `proxy:"local-route-ext,omitempty"`
	LocalRouteLabel          uint32                `proxy:"local-route-label,omitempty"`
	PayloadMode              string                `proxy:"glx-data-payload-mode,omitempty"`
	RouteResolverRuntimeDir  string                `proxy:"route-resolver-runtime-dir,omitempty"`
	RouteResolverHomeDir     string                `proxy:"route-resolver-home-dir,omitempty"`
	RouteResolverIPSNTTLMS   int                   `proxy:"route-resolver-ip-sn-ttl-ms,omitempty"`
	RouteResolverSNNELTTLMS  int                   `proxy:"route-resolver-sn-nel-ttl-ms,omitempty"`
	RouteResolverTimeoutMS   int                   `proxy:"route-resolver-timeout-ms,omitempty"`
	MQTTSNNELQueryURL        string                `proxy:"mqtt-sn-nel-query-url,omitempty"`
	MQTTSNNELAuthToken       string                `proxy:"mqtt-sn-nel-auth-token,omitempty"`
	SNNELCtrlFallbackURL     string                `proxy:"sn-nel-ctrl-fallback-url,omitempty"`
	SNNELCtrlFallbackToken   string                `proxy:"sn-nel-ctrl-fallback-token,omitempty"`
	HostRouteResolverURL     string                `proxy:"host-route-resolver-url,omitempty"`
	HostRouteResolverSecret  string                `proxy:"host-route-resolver-secret,omitempty"`
	HostRouteResolverTimeout int                   `proxy:"host-route-resolver-timeout-ms,omitempty"`
	TargetExitCode           string                `proxy:"target-exit-code,omitempty"`
	TargetExitSN             string                `proxy:"target-exit-sn,omitempty"`
	TargetNEL                string                `proxy:"target-nel,omitempty"`
	TargetRouteExt           uint8                 `proxy:"target-route-ext,omitempty"`
	TargetRouteLabel         uint32                `proxy:"target-route-label,omitempty"`
	TargetGeneration         uint64                `proxy:"target-generation,omitempty"`
	FlowL3LocalAddress       string                `proxy:"flow-l3-local-address,omitempty"`
	FlowL3MTU                uint32                `proxy:"flow-l3-mtu,omitempty"`
	FlowL3PacketQueueSize    int                   `proxy:"flow-l3-packet-queue-size,omitempty"`
	FlowL3EphemeralPortStart uint16                `proxy:"flow-l3-ephemeral-port-start,omitempty"`
	FlowL3EphemeralPortEnd   uint16                `proxy:"flow-l3-ephemeral-port-end,omitempty"`
	ConfiguredFlowTargets    []flowl3.ExitTarget   `proxy:"-"`
	StrictTargetRouteLabel   bool                  `proxy:"strict-target-routelabel,omitempty"`
	RawIPRoutes              []GLXRawIPRouteOption `proxy:"raw-ip-routes,omitempty"`
}

type GLXRawIPRouteOption struct {
	CIDR       string `proxy:"cidr"`
	RouteExt   uint8  `proxy:"route-ext"`
	RouteLabel uint32 `proxy:"route-label"`
}

const (
	glxFrameHeaderSize      = 24
	glxFrameDataHeaderSize  = 8
	glxNoFlowID             = uint32(0)
	glxDataVerFlags         = 0x10
	glxDataCtlType          = 0x00
	glxCtrlVerFlags         = 0x08
	glxCtrlPortRegister     = 0x01
	glxCtrlTimeSync         = 0x02
	glxCtrlTimeNotify       = 0x03
	glxCtrlLinkQuality      = 0x04
	glxCtrlLinkConfig       = 0x05
	glxPortRegisterAckBit   = 0x20
	glxTimeSyncAckBit       = 0x20
	glxTimeNotifyAckBit     = 0x20
	glxTimeNotifyEpochShift = 4
	glxActiveTimeEpoch      = 1
	glxLinkConfigAckBit     = 0x20
	glxMagicValue           = 0x8587
	glxRouteExtInvalid      = 0xff
	glxRouteLowInvalid      = 0xffffffff
	glxRouteLabelInvalid    = uint64(0xffffffffff)
	glxRouteLabelLinkProbe  = glxRouteLabelInvalid
	glxRouteLabelTunProbe   = uint64(0xfffffffffe)
	glxBFDUDPPort           = uint16(3784)
	glxPktSeqLinkMask       = uint32(0x3ff)
	glxPktSeqFlowMask       = uint32(0x3fff)
	glxPerPacketLogSampleN  = uint64(10000)
	glxHostRouteCacheTTL    = 5 * time.Second
)

type glxFrameKind uint8

const (
	glxFrameKindUnknown glxFrameKind = iota
	glxFrameKindData
	glxFrameKindControl
)

func classifyGLXFrame(verFlags uint8) glxFrameKind {
	if verFlags&glxDataVerFlags != 0 {
		return glxFrameKindData
	}
	if verFlags&glxCtrlVerFlags != 0 {
		return glxFrameKindControl
	}
	return glxFrameKindUnknown
}

type glxSessionKey struct {
	server   string
	port     int
	tunnelID int
	linkID   int
}

type glxSessionManager struct {
	mu       sync.Mutex
	sessions map[glxSessionKey]*glxSession
}

var sharedGLXSessionManager = &glxSessionManager{sessions: make(map[glxSessionKey]*glxSession)}
var glxNetworkGeneration atomic.Uint64
var glxDraining atomic.Bool

// GLXNetworkEgress is the physical source information selected by the TUN
// route manager for a network generation. Recovery sockets must not let the
// OS select Meta/TUN while a physical interface is changing.
type GLXNetworkEgress struct {
	InterfaceName    string
	InterfaceIndex   int
	TunInterface     string
	Addresses        []netip.Addr
	RoutePlanState   string
	RoutePlanVersion string
	ObservedAt       time.Time
}

type glxNetworkEgressSnapshot struct {
	Generation   uint64
	Interface    string
	Index        int
	TunInterface string
	Addresses    []netip.Addr
	RouteState   string
	RouteVersion string
	ObservedAt   time.Time
}

type glxNetworkEgressRegistry struct {
	mu       sync.RWMutex
	snapshot glxNetworkEgressSnapshot
	ready    bool
}

var sharedGLXNetworkEgress glxNetworkEgressRegistry

func cloneGLXNetworkEgressSnapshot(generation uint64, egress GLXNetworkEgress) glxNetworkEgressSnapshot {
	return glxNetworkEgressSnapshot{
		Generation:   generation,
		Interface:    strings.TrimSpace(egress.InterfaceName),
		Index:        egress.InterfaceIndex,
		TunInterface: strings.TrimSpace(egress.TunInterface),
		Addresses:    append([]netip.Addr(nil), egress.Addresses...),
		RouteState:   strings.TrimSpace(egress.RoutePlanState),
		RouteVersion: strings.TrimSpace(egress.RoutePlanVersion),
		ObservedAt:   egress.ObservedAt,
	}
}

func storeGLXNetworkEgress(generation uint64, egress GLXNetworkEgress) {
	sharedGLXNetworkEgress.mu.Lock()
	sharedGLXNetworkEgress.snapshot = cloneGLXNetworkEgressSnapshot(generation, egress)
	sharedGLXNetworkEgress.ready = true
	sharedGLXNetworkEgress.mu.Unlock()
}

func currentGLXNetworkEgress() (glxNetworkEgressSnapshot, bool) {
	sharedGLXNetworkEgress.mu.RLock()
	defer sharedGLXNetworkEgress.mu.RUnlock()
	if !sharedGLXNetworkEgress.ready {
		return glxNetworkEgressSnapshot{}, false
	}
	snapshot := sharedGLXNetworkEgress.snapshot
	snapshot.Addresses = append([]netip.Addr(nil), snapshot.Addresses...)
	return snapshot, true
}

// PublishGLXNetworkEgress seeds or refreshes the current physical egress
// without forcing an otherwise healthy GLX session to reconnect.
func PublishGLXNetworkEgress(egress GLXNetworkEgress) {
	storeGLXNetworkEgress(glxNetworkGeneration.Load(), egress)
	sharedGLXSessionManager.mu.Lock()
	sessions := make([]*glxSession, 0, len(sharedGLXSessionManager.sessions))
	for _, session := range sharedGLXSessionManager.sessions {
		sessions = append(sessions, session)
	}
	sharedGLXSessionManager.mu.Unlock()
	for _, session := range sessions {
		session.signalRecoveryWake()
	}
}

type glxConfigRegistry struct {
	mu      sync.Mutex
	configs map[glxSessionKey]GLXOption
	pending map[glxSessionKey]GLXOption
}

var sharedGLXConfigRegistry = &glxConfigRegistry{
	configs: make(map[glxSessionKey]GLXOption),
}

// BeginPendingGLXConfig resets the staging registry used during config parsing.
func BeginPendingGLXConfig() {
	sharedGLXConfigRegistry.mu.Lock()
	defer sharedGLXConfigRegistry.mu.Unlock()
	sharedGLXConfigRegistry.pending = make(map[glxSessionKey]GLXOption)
}

// CommitPendingGLXConfig promotes the staging registry to the active config set.
func CommitPendingGLXConfig() {
	sharedGLXConfigRegistry.mu.Lock()
	defer sharedGLXConfigRegistry.mu.Unlock()
	if sharedGLXConfigRegistry.pending == nil {
		return
	}
	sharedGLXConfigRegistry.configs = sharedGLXConfigRegistry.pending
	sharedGLXConfigRegistry.pending = nil
	if len(sharedGLXConfigRegistry.configs) > 0 {
		glxDraining.Store(false)
	}
}

// AbortPendingGLXConfig discards the staging registry after a parse failure.
func AbortPendingGLXConfig() {
	sharedGLXConfigRegistry.mu.Lock()
	defer sharedGLXConfigRegistry.mu.Unlock()
	sharedGLXConfigRegistry.pending = nil
}

func registerConfiguredGLXOption(option GLXOption) error {
	key := glxSessionKey{
		server:   option.Server,
		port:     option.Port,
		tunnelID: option.TunnelID,
		linkID:   option.LinkID,
	}
	sharedGLXConfigRegistry.mu.Lock()
	defer sharedGLXConfigRegistry.mu.Unlock()
	if sharedGLXConfigRegistry.pending != nil {
		merged, err := mergeConfiguredGLXOptions(sharedGLXConfigRegistry.pending[key], option)
		if err != nil {
			return err
		}
		sharedGLXConfigRegistry.pending[key] = merged
		return nil
	}
	merged, err := mergeConfiguredGLXOptions(sharedGLXConfigRegistry.configs[key], option)
	if err != nil {
		return err
	}
	sharedGLXConfigRegistry.configs[key] = merged
	return nil
}

func mergeConfiguredGLXOptions(current, next GLXOption) (GLXOption, error) {
	if current.Server == "" {
		current = next
	} else {
		currentMode := current.PayloadMode
		if currentMode == "" {
			currentMode = "raw_ip"
		}
		nextMode := next.PayloadMode
		if nextMode == "" {
			nextMode = "raw_ip"
		}
		if currentMode != nextMode || current.RouteExt != next.RouteExt || current.RouteLabel != next.RouteLabel ||
			current.LocalRouteExt != next.LocalRouteExt || current.LocalRouteLabel != next.LocalRouteLabel ||
			current.FlowL3LocalAddress != next.FlowL3LocalAddress || current.FlowL3MTU != next.FlowL3MTU ||
			current.StrictTargetRouteLabel != next.StrictTargetRouteLabel {
			return GLXOption{}, fmt.Errorf("conflicting GLX options for shared NC session %s:%d tunnel=%d link=%d", next.Server, next.Port, next.TunnelID, next.LinkID)
		}
	}

	targets := append([]flowl3.ExitTarget(nil), current.ConfiguredFlowTargets...)
	if target, ok := flowTargetFromGLXOption(current); ok {
		var err error
		targets, err = appendUniqueConfiguredFlowTarget(targets, target)
		if err != nil {
			return GLXOption{}, err
		}
	}
	for _, target := range next.ConfiguredFlowTargets {
		var err error
		targets, err = appendUniqueConfiguredFlowTarget(targets, target)
		if err != nil {
			return GLXOption{}, err
		}
	}
	if target, ok := flowTargetFromGLXOption(next); ok {
		var err error
		targets, err = appendUniqueConfiguredFlowTarget(targets, target)
		if err != nil {
			return GLXOption{}, err
		}
	}
	current.ConfiguredFlowTargets = targets
	current.RawIPRoutes = appendUniqueGLXRawIPRouteOptions(current.RawIPRoutes, next.RawIPRoutes...)
	return current, nil
}

func flowTargetFromGLXOption(option GLXOption) (flowl3.ExitTarget, bool) {
	if strings.TrimSpace(option.TargetExitCode) == "" {
		return flowl3.ExitTarget{}, false
	}
	return flowl3.ExitTarget{
		Code:       strings.TrimSpace(option.TargetExitCode),
		SN:         strings.TrimSpace(option.TargetExitSN),
		NEL:        strings.TrimSpace(option.TargetNEL),
		RouteExt:   option.TargetRouteExt,
		RouteLabel: option.TargetRouteLabel,
		Generation: option.TargetGeneration,
	}, true
}

func appendUniqueConfiguredFlowTarget(targets []flowl3.ExitTarget, target flowl3.ExitTarget) ([]flowl3.ExitTarget, error) {
	for _, current := range targets {
		if strings.EqualFold(current.Code, target.Code) {
			if current != target {
				return nil, fmt.Errorf("conflicting Flow target for exit %s", target.Code)
			}
			return targets, nil
		}
	}
	return append(targets, target), nil
}

func appendUniqueGLXRawIPRouteOptions(routes []GLXRawIPRouteOption, additions ...GLXRawIPRouteOption) []GLXRawIPRouteOption {
	seen := make(map[GLXRawIPRouteOption]struct{}, len(routes)+len(additions))
	for _, route := range routes {
		seen[route] = struct{}{}
	}
	for _, addition := range additions {
		if _, found := seen[addition]; found {
			continue
		}
		seen[addition] = struct{}{}
		routes = append(routes, addition)
	}
	return routes
}

func configuredGLXOptionsSnapshot() []GLXOption {
	sharedGLXConfigRegistry.mu.Lock()
	defer sharedGLXConfigRegistry.mu.Unlock()
	if len(sharedGLXConfigRegistry.configs) == 0 {
		return nil
	}
	out := make([]GLXOption, 0, len(sharedGLXConfigRegistry.configs))
	for _, option := range sharedGLXConfigRegistry.configs {
		option.RawIPRoutes = append([]GLXRawIPRouteOption(nil), option.RawIPRoutes...)
		option.ConfiguredFlowTargets = append([]flowl3.ExitTarget(nil), option.ConfiguredFlowTargets...)
		out = append(out, option)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TunnelID != out[j].TunnelID {
			return out[i].TunnelID < out[j].TunnelID
		}
		if out[i].LinkID != out[j].LinkID {
			return out[i].LinkID < out[j].LinkID
		}
		if out[i].Server != out[j].Server {
			return out[i].Server < out[j].Server
		}
		return out[i].Port < out[j].Port
	})
	return out
}

// ActivateConfiguredGLXSessions eagerly instantiates GLX sessions for the active config.
func ActivateConfiguredGLXSessions() map[string]any {
	options := configuredGLXOptionsSnapshot()
	result := map[string]any{
		"configuredCount": len(options),
		"activatedCount":  0,
		"errors":          []string{},
	}
	if len(options) == 0 {
		return result
	}
	errorsList := make([]string, 0)
	activated := 0
	for _, option := range options {
		opt := option
		if _, err := sharedGLXSessionManager.getOrCreate(&opt); err != nil {
			errorsList = append(errorsList, fmt.Sprintf("remote=%s:%d tunnel=%d link=%d err=%v",
				opt.Server, opt.Port, opt.TunnelID, opt.LinkID, err))
			continue
		}
		activated++
	}
	result["activatedCount"] = activated
	result["errors"] = errorsList
	return result
}

// NotifyGLXNetworkChange asks every live shared GLX session to bind a fresh
// UDP socket after the platform route manager has selected a new egress.
func NotifyGLXNetworkChange(reason string) uint64 {
	egress, _ := currentGLXNetworkEgress()
	return notifyGLXNetworkChange(reason, GLXNetworkEgress{
		InterfaceName:    egress.Interface,
		InterfaceIndex:   egress.Index,
		TunInterface:     egress.TunInterface,
		Addresses:        egress.Addresses,
		RoutePlanState:   egress.RouteState,
		RoutePlanVersion: egress.RouteVersion,
		ObservedAt:       egress.ObservedAt,
	})
}

// NotifyGLXNetworkChangeWithEgress advances the generation and publishes the
// route-manager-approved physical source before waking recovery workers.
func NotifyGLXNetworkChangeWithEgress(reason string, egress GLXNetworkEgress) uint64 {
	return notifyGLXNetworkChange(reason, egress)
}

func notifyGLXNetworkChange(reason string, egress GLXNetworkEgress) uint64 {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "network-change"
	}
	generation := glxNetworkGeneration.Add(1)
	storeGLXNetworkEgress(generation, egress)
	sharedGLXSessionManager.mu.Lock()
	sessions := make([]*glxSession, 0, len(sharedGLXSessionManager.sessions))
	for _, session := range sharedGLXSessionManager.sessions {
		sessions = append(sessions, session)
	}
	sharedGLXSessionManager.mu.Unlock()
	requested := 0
	for _, session := range sessions {
		if session.requestRecovery(reason, generation) {
			requested++
		}
	}
	log.Warnln("[GLX] network change notified generation=%d reason=%s sessions=%d recoveryRequested=%d",
		generation, reason, len(sessions), requested)
	return generation
}

var glxConnIDSeq uint64
var glxRawIPRouteSelectedLogCounter atomic.Uint64
var glxTXFrameLogCounter atomic.Uint64
var glxRXDatagramLogCounter atomic.Uint64

type GLXDrainResult struct {
	Closed        int    `json:"closed"`
	Drained       bool   `json:"drained"`
	Remaining     int    `json:"remaining"`
	FlowL3Drained bool   `json:"flowL3Drained"`
	FlowL3Error   string `json:"flowL3Error,omitempty"`
}

// DrainAllGLXSessions closes all live GLX sessions and waits for their read
// and recovery workers before the caller disables TUN.
func DrainAllGLXSessions(reason string, timeout time.Duration) GLXDrainResult {
	glxDraining.Store(true)
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "manual"
	}
	flowL3Drained := true
	flowL3Error := ""
	if snapshot := flowl3.SnapshotGlobal(); snapshot.Ready || snapshot.Draining {
		drainContext, cancel := context.WithTimeout(context.Background(), timeout)
		if err := flowl3.DrainGlobal(drainContext); err != nil {
			flowL3Drained = false
			flowL3Error = err.Error()
			log.Warnln("[GLX] flow-l3 drain timeout reason=%s activeTCP=%d activeUDP=%d err=%v", reason, snapshot.ActiveTCP, snapshot.ActiveUDP, err)
		}
		cancel()
	}

	sharedGLXSessionManager.mu.Lock()
	sessions := make([]*glxSession, 0, len(sharedGLXSessionManager.sessions))
	for _, session := range sharedGLXSessionManager.sessions {
		sessions = append(sessions, session)
	}
	sharedGLXSessionManager.mu.Unlock()

	for _, session := range sessions {
		session.closeSession(fmt.Errorf("close_all:%s", reason))
	}
	remaining := 0
	for _, session := range sessions {
		deadline := time.Now().Add(timeout)
		drained := session.waitReadLoopDrain(time.Until(deadline))
		for drained && session.recoveryInFlight.Load() && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if session.recoveryInFlight.Load() {
			drained = false
		}
		if !drained {
			remaining++
			log.Warnln("[GLX] read loop drain timeout remote=%s reason=%s", session.remoteAddr, reason)
		}
	}
	if !flowL3Drained {
		remaining++
	}
	return GLXDrainResult{
		Closed: len(sessions), Drained: remaining == 0, Remaining: remaining,
		FlowL3Drained: flowL3Drained, FlowL3Error: flowL3Error,
	}
}

// CloseAllGLXSessions keeps the original count-only contract for internal
// callers while using the same drain behavior as the runtime endpoint.
func CloseAllGLXSessions(reason string) int {
	return DrainAllGLXSessions(reason, 2*time.Second).Closed
}

func genRegisterOpaqueCore() uint32 {
	for i := 0; i < 8; i++ {
		var b [4]byte
		if _, err := rand.Read(b[:]); err == nil {
			v := binary.BigEndian.Uint32(b[:])
			if v != 0xffffffff {
				return v
			}
		}
	}
	v := uint32(time.Now().UnixNano())
	if v == 0xffffffff {
		return 0xfffffffe
	}
	return v
}

type glxHeader24 struct {
	magic      uint16
	verFlags   uint8
	flagsRsvCt uint8
	dstLinkID  uint32
	flowID     uint32
	grpID      uint16
	grpPktInfo uint8
	grpIdxEp   uint8
	timestamp  uint32
	pktSeq     uint32
}

func (h glxHeader24) encode(dst []byte) {
	binary.BigEndian.PutUint16(dst[0:2], h.magic)
	dst[2] = h.verFlags
	dst[3] = h.flagsRsvCt
	binary.BigEndian.PutUint32(dst[4:8], h.dstLinkID)
	binary.BigEndian.PutUint32(dst[8:12], h.flowID)
	binary.BigEndian.PutUint16(dst[12:14], h.grpID)
	dst[14] = h.grpPktInfo
	dst[15] = h.grpIdxEp
	binary.BigEndian.PutUint32(dst[16:20], h.timestamp)
	binary.BigEndian.PutUint32(dst[20:24], h.pktSeq)
}

func decodeGLXHeader24(src []byte) glxHeader24 {
	return glxHeader24{
		magic:      binary.BigEndian.Uint16(src[0:2]),
		verFlags:   src[2],
		flagsRsvCt: src[3],
		dstLinkID:  binary.BigEndian.Uint32(src[4:8]),
		flowID:     binary.BigEndian.Uint32(src[8:12]),
		grpID:      binary.BigEndian.Uint16(src[12:14]),
		grpPktInfo: src[14],
		grpIdxEp:   src[15],
		timestamp:  binary.BigEndian.Uint32(src[16:20]),
		pktSeq:     binary.BigEndian.Uint32(src[20:24]),
	}
}

type glxDataHeader8 struct {
	verCosNp uint8
	flagsRsv uint8
	rsv2Seg  uint8
	routeExt uint8
	routeLow uint32
}

type glxCtrlPortReg struct {
	VerFlags   uint8
	PiRsv      uint8
	Rsv        uint16
	TunnelID   uint32
	Opaque     uint32
	RouteLabel uint64
	Seq        uint16
	VarLen     uint16
}

type glxCtrlLinkCfg struct {
	VerFlags   uint8
	Rsv1       uint8
	Rsv2       uint16
	CfgVersion uint32
	OptsLength uint16
	Opts       []byte
}

type glxCtrlTimeSyncMsg struct {
	VerFlags       uint8
	TimeEpochIndex uint8
	Rsv            uint16
	ActiveTxTime   uint64
	ActiveRxTime   uint64
	PassiveTxTime  uint64
	PassiveRxTime  uint64
}

type glxCtrlTimeNotifyMsg struct {
	VerFlags  uint8
	TimeEpoch uint8
	Rsv       uint16
	TimeBase  uint64
	TimeDiff  int32
}

type glxCtrlLinkQualityMsg struct {
	VerFlags   uint8
	TimeEpoch  uint8
	Rsv2       uint16
	Timestamp  int32
	AvgLatency uint16
	MaxLatency uint16
	AvgJitter  uint16
	MaxJitter  uint16
	LossRate   float32
}

func (m *glxCtrlPortReg) size() int       { return 24 }
func (m *glxCtrlLinkCfg) size() int       { return 10 }
func (m *glxCtrlTimeSyncMsg) size() int   { return 36 }
func (m *glxCtrlTimeNotifyMsg) size() int { return 16 }
func (m *glxCtrlLinkQualityMsg) size() int {
	return 20
}

func (m *glxCtrlPortReg) encode(buf []byte) error {
	if len(buf) < m.size() {
		return fmt.Errorf("port-register encode: short buf")
	}
	buf[0] = m.VerFlags
	buf[1] = m.PiRsv
	binary.BigEndian.PutUint16(buf[2:4], m.Rsv)
	binary.BigEndian.PutUint32(buf[4:8], m.TunnelID)
	binary.BigEndian.PutUint32(buf[8:12], m.Opaque)
	binary.BigEndian.PutUint64(buf[12:20], m.RouteLabel)
	binary.BigEndian.PutUint16(buf[20:22], m.Seq)
	binary.BigEndian.PutUint16(buf[22:24], m.VarLen)
	return nil
}

func (m *glxCtrlPortReg) decode(buf []byte) error {
	if len(buf) < m.size() {
		return fmt.Errorf("port-register decode: short buf")
	}
	m.VerFlags = buf[0]
	m.PiRsv = buf[1]
	m.Rsv = binary.BigEndian.Uint16(buf[2:4])
	m.TunnelID = binary.BigEndian.Uint32(buf[4:8])
	m.Opaque = binary.BigEndian.Uint32(buf[8:12])
	m.RouteLabel = binary.BigEndian.Uint64(buf[12:20])
	m.Seq = binary.BigEndian.Uint16(buf[20:22])
	m.VarLen = binary.BigEndian.Uint16(buf[22:24])
	return nil
}

func (m *glxCtrlLinkCfg) encode(buf []byte) error {
	if len(buf) < m.size()+int(m.OptsLength) {
		return fmt.Errorf("link-config encode: short buf")
	}
	buf[0] = m.VerFlags
	buf[1] = m.Rsv1
	binary.BigEndian.PutUint16(buf[2:4], m.Rsv2)
	binary.BigEndian.PutUint32(buf[4:8], m.CfgVersion)
	binary.BigEndian.PutUint16(buf[8:10], m.OptsLength)
	copy(buf[10:], m.Opts)
	return nil
}

func (m *glxCtrlLinkCfg) decode(buf []byte) error {
	if len(buf) < m.size() {
		return fmt.Errorf("link-config decode: short buf")
	}
	m.VerFlags = buf[0]
	m.Rsv1 = buf[1]
	m.Rsv2 = binary.BigEndian.Uint16(buf[2:4])
	m.CfgVersion = binary.BigEndian.Uint32(buf[4:8])
	m.OptsLength = binary.BigEndian.Uint16(buf[8:10])
	if len(buf) < m.size()+int(m.OptsLength) {
		return fmt.Errorf("link-config decode: short opts")
	}
	if int(m.OptsLength) > 0 {
		m.Opts = append(m.Opts[:0], buf[10:10+int(m.OptsLength)]...)
	}
	return nil
}

func (m *glxCtrlTimeSyncMsg) encode(buf []byte) error {
	if len(buf) < m.size() {
		return fmt.Errorf("time-sync encode: short buf")
	}
	buf[0] = m.VerFlags
	buf[1] = m.TimeEpochIndex
	binary.BigEndian.PutUint16(buf[2:4], m.Rsv)
	binary.BigEndian.PutUint64(buf[4:12], m.ActiveTxTime)
	binary.BigEndian.PutUint64(buf[12:20], m.ActiveRxTime)
	binary.BigEndian.PutUint64(buf[20:28], m.PassiveTxTime)
	binary.BigEndian.PutUint64(buf[28:36], m.PassiveRxTime)
	return nil
}

func (m *glxCtrlTimeSyncMsg) decode(buf []byte) error {
	if len(buf) < m.size() {
		return fmt.Errorf("time-sync decode: short buf")
	}
	m.VerFlags = buf[0]
	m.TimeEpochIndex = buf[1]
	m.Rsv = binary.BigEndian.Uint16(buf[2:4])
	m.ActiveTxTime = binary.BigEndian.Uint64(buf[4:12])
	m.ActiveRxTime = binary.BigEndian.Uint64(buf[12:20])
	m.PassiveTxTime = binary.BigEndian.Uint64(buf[20:28])
	m.PassiveRxTime = binary.BigEndian.Uint64(buf[28:36])
	return nil
}

func (m *glxCtrlTimeNotifyMsg) encode(buf []byte) error {
	if len(buf) < m.size() {
		return fmt.Errorf("time-notify encode: short buf")
	}
	buf[0] = m.VerFlags
	buf[1] = m.TimeEpoch
	binary.BigEndian.PutUint16(buf[2:4], m.Rsv)
	binary.BigEndian.PutUint64(buf[4:12], m.TimeBase)
	binary.BigEndian.PutUint32(buf[12:16], uint32(m.TimeDiff))
	return nil
}

func (m *glxCtrlTimeNotifyMsg) decode(buf []byte) error {
	if len(buf) < m.size() {
		return fmt.Errorf("time-notify decode: short buf")
	}
	m.VerFlags = buf[0]
	m.TimeEpoch = buf[1]
	m.Rsv = binary.BigEndian.Uint16(buf[2:4])
	m.TimeBase = binary.BigEndian.Uint64(buf[4:12])
	m.TimeDiff = int32(binary.BigEndian.Uint32(buf[12:16]))
	return nil
}

func (m *glxCtrlLinkQualityMsg) decode(buf []byte) error {
	if len(buf) < m.size() {
		return fmt.Errorf("link-quality decode: short buf")
	}
	m.VerFlags = buf[0]
	m.TimeEpoch = buf[1]
	m.Rsv2 = binary.BigEndian.Uint16(buf[2:4])
	m.Timestamp = int32(binary.BigEndian.Uint32(buf[4:8]))
	m.AvgLatency = binary.BigEndian.Uint16(buf[8:10])
	m.MaxLatency = binary.BigEndian.Uint16(buf[10:12])
	m.AvgJitter = binary.BigEndian.Uint16(buf[12:14])
	m.MaxJitter = binary.BigEndian.Uint16(buf[14:16])
	m.LossRate = math.Float32frombits(binary.BigEndian.Uint32(buf[16:20]))
	return nil
}

func (h glxDataHeader8) encode(dst []byte) {
	dst[0] = h.verCosNp
	dst[1] = h.flagsRsv
	dst[2] = h.rsv2Seg
	dst[3] = h.routeExt
	binary.BigEndian.PutUint32(dst[4:8], h.routeLow)
}

func decodeGLXDataHeader8(src []byte) glxDataHeader8 {
	return glxDataHeader8{
		verCosNp: src[0],
		flagsRsv: src[1],
		rsv2Seg:  src[2],
		routeExt: src[3],
		routeLow: binary.BigEndian.Uint32(src[4:8]),
	}
}

type glxSessionState uint8

const (
	glxStateInit glxSessionState = iota
	glxStateRegistering
	glxStateActive
	glxStateRecovering
)

type glxUDPDialFunc func(network string, localAddr, remoteAddr *net.UDPAddr) (*net.UDPConn, error)
type glxRecoveryEgressProvider func() (glxNetworkEgressSnapshot, bool)
type glxRecoveryEgressValidator func(glxNetworkEgressSnapshot, netip.Addr) error

type glxTimeSnapshot struct {
	epoch  uint8
	baseMs uint64
	diff   int32
}

type glxSession struct {
	remoteAddr             string
	udpConn                *net.UDPConn
	dialUDP                glxUDPDialFunc
	connMu                 sync.Mutex
	readLoopWG             sync.WaitGroup
	handshakeMu            sync.Mutex
	connID                 uint64
	connSerial             uint64
	key                    glxSessionKey
	routeExt               uint8
	routeLabel             uint32
	localRouteExt          uint8
	localRouteLabel        uint32
	payloadMode            string
	rawIPRoutes            []glxRawIPRoute
	routeConfigMu          sync.RWMutex
	localRouteResolver     *glxLocalRouteResolver
	hostRouteResolver      *glxHostRouteResolver
	strictTargetRouteLabel bool

	pktSeqCounter uint32

	mu                        sync.RWMutex
	ctrlWaiters               map[uint8]chan []byte
	lastTimeSyncAck           *glxCtrlTimeSyncMsg
	glxTime                   atomic.Pointer[glxTimeSnapshot]
	closed                    chan struct{}
	closeOnce                 sync.Once
	closeErr                  error
	lastRxUnixNano            atomic.Int64
	lastTxUnixNano            atomic.Int64
	lastPortRegAt             time.Time
	lastKeepAliveAt           time.Time
	lastReadyAt               time.Time
	lastTransitionAt          time.Time
	lastRuntimeError          string
	txPackets                 uint64
	rxPackets                 uint64
	txBytes                   uint64
	rxBytes                   uint64
	txPacketViewWrites        uint64
	txPacketViewFallbacks     uint64
	txFramePoolHits           uint64
	txFramePoolMisses         uint64
	txFramePoolBypass         uint64
	oooRx                     uint64
	dropRx                    uint64
	dropShortFrame            uint64
	dropBadMagic              uint64
	dropLinkMismatch          uint64
	dropShortDataHdr          uint64
	dropNonRawFlow            uint64
	rxCtrlFrames              uint64
	rxCtrlCt0                 uint64
	rxCtrlReqCt2              uint64
	rxCtrlReqCt3              uint64
	rxCtrlReqCt5              uint64
	rxCtrlCt4                 uint64
	rxCtrlUnknown             uint64
	ctrlReqDecodeErr          uint64
	rxDbitProbe               uint64
	rxDbitTunProbe            uint64
	rxDbitBusiness            uint64
	txCtrlReplyCt0            uint64
	txCtrlReplyCt2            uint64
	txCtrlReplyCt3            uint64
	txCtrlReplyCt5            uint64
	txDbitProbe               uint64
	txDbitTunProbeRsp         uint64
	txLinkBfdPkts             uint64
	txTunBfdPkts              uint64
	routeMatchRx              uint64
	routeMismatchRx           uint64
	rawInjectOK               uint64
	rawInjectFail             uint64
	resumeCount               uint64
	recoveryFailures          uint64
	logTickOnce               sync.Once
	recoveryInFlight          atomic.Bool
	networkGeneration         atomic.Uint64
	requirePhysicalEgress     bool
	recoveryEgressProvider    glxRecoveryEgressProvider
	recoveryEgressValidator   glxRecoveryEgressValidator
	recoveryMu                sync.Mutex
	recoveryWake              chan struct{}
	recoveryAttemptCancel     context.CancelFunc
	recoveryAttemptGeneration uint64
	recoveryPhase             string
	recoveryBlockedReason     string
	generationPreemptions     atomic.Uint64
	invalidEgressRejects      atomic.Uint64
	state                     glxSessionState
	ready                     chan struct{}
	readyOnce                 sync.Once
	opaque                    uint32
	ctrlSeq                   uint16
	cfgVersion                uint32
	businessRoutes            map[uint64]struct{}
	bfdLinkState              atomic.Uint32
	bfdTunnelState            atomic.Uint32
	bfdLinkDisc               uint32
	bfdTunnelDisc             uint32
	bfdLinkLastRecvUS         atomic.Int64
	bfdTunLastRecvUS          atomic.Int64
	bfdLinkDetectMult         atomic.Uint32
	bfdTunDetectMult          atomic.Uint32
	bfdLinkDesiredUS          atomic.Uint32
	bfdTunDesiredUS           atomic.Uint32
	bfdLinkPeerDisc           atomic.Uint32
	bfdTunPeerDisc            atomic.Uint32
	bfdLinkLocalIPv4          atomic.Uint32
	bfdLinkPeerIPv4           atomic.Uint32
	bfdTunLocalIPv4           atomic.Uint32
	bfdTunPeerIPv4            atomic.Uint32
	lastRouteLogKey           string
	lastRecoveryReason        string
	ownedInboundReadSize      atomic.Int64
}

const (
	glxReadDeadline    = 8 * time.Second
	glxRegSendInterval = 5 * time.Second
	glxPortRegInterval = 5 * time.Second

	glxDefaultFlowL3MTU        = 1400
	glxMinOwnedInboundReadSize = 2048
	glxMaxDatagramSize         = 64 * 1024
)

func glxOwnedInboundReadSize(mtu uint32) int {
	if mtu == 0 {
		mtu = glxDefaultFlowL3MTU
	}
	size := int(mtu) + glxFrameHeaderSize + glxFrameDataHeaderSize
	if size < glxMinOwnedInboundReadSize {
		return glxMinOwnedInboundReadSize
	}
	return min(size, glxMaxDatagramSize)
}

func (s *glxSession) raiseOwnedInboundReadSize(mtu uint32) {
	next := int64(glxOwnedInboundReadSize(mtu))
	for {
		current := s.ownedInboundReadSize.Load()
		if current >= next || s.ownedInboundReadSize.CompareAndSwap(current, next) {
			return
		}
	}
}

func (s *glxSession) connSnapshotLocked() (id uint64, serial uint64, local string, remote string) {
	id = s.connID
	serial = s.connSerial
	if s.udpConn == nil {
		return id, serial, "<nil>", "<nil>"
	}
	if la := s.udpConn.LocalAddr(); la != nil {
		local = la.String()
	} else {
		local = "<nil>"
	}
	if ra := s.udpConn.RemoteAddr(); ra != nil {
		remote = ra.String()
	} else {
		remote = "<nil>"
	}
	return id, serial, local, remote
}

func (s *glxSession) writeDatagram(packet []byte, source string) (id uint64, serial uint64, local string, remote string, err error) {
	s.connMu.Lock()
	id, serial, local, remote = s.connSnapshotLocked()
	if s.udpConn == nil {
		err = fmt.Errorf("glx udp connection is nil")
	} else {
		_, err = s.udpConn.Write(packet)
	}
	s.connMu.Unlock()
	if err != nil {
		s.requestRecovery("write-"+strings.TrimSpace(source)+":"+err.Error(), s.networkGeneration.Load())
	}
	return id, serial, local, remote, err
}

func (s *glxSession) closeSession(reason error) {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.lastTransitionAt = time.Now()
		if reason != nil {
			s.lastRuntimeError = reason.Error()
		}
		s.mu.Unlock()
		s.closeErr = reason
		close(s.closed)
		s.connMu.Lock()
		if s.udpConn != nil {
			_ = s.udpConn.Close()
		}
		s.connMu.Unlock()
		sharedGLXSessionManager.mu.Lock()
		cur, ok := sharedGLXSessionManager.sessions[s.key]
		if ok && cur == s {
			delete(sharedGLXSessionManager.sessions, s.key)
		}
		sharedGLXSessionManager.mu.Unlock()
		log.Warnln("[GLX] session closed remote=%s tunnel=%d link=%d reason=%v",
			s.remoteAddr, s.key.tunnelID, s.key.linkID, reason)
	})
}

type glxRawIPRoute struct {
	prefix     netip.Prefix
	routeExt   uint8
	routeLabel uint32
}

type glxHostRouteResolver struct {
	url    string
	secret string
	client *http.Client

	cacheMu sync.RWMutex
	cache   map[string]glxHostRouteCacheEntry
}

type glxHostRouteCacheEntry struct {
	routeExt   uint8
	routeLabel uint32
	source     string
	sn         string
	nel        string
	expiresAt  time.Time
}

type GLXRouteEvidence struct {
	ExitCode   string
	ExitSN     string
	Generation uint64
	RouteExt   uint8
	RouteLabel uint32
	NEL        string
	Source     string
	UpdatedAt  time.Time
}

var glxRouteEvidenceRegistry sync.Map

func glxRouteEvidenceKey(exitSN string, generation uint64) string {
	return fmt.Sprintf("%d|%s", generation, strings.TrimSpace(exitSN))
}

func recordGLXRouteEvidence(hint glxRouteHint, entry glxHostRouteCacheEntry) {
	if !hint.valid() {
		return
	}
	glxRouteEvidenceRegistry.Store(glxRouteEvidenceKey(hint.ExitSN, hint.Generation), GLXRouteEvidence{
		ExitCode: hint.ExitCode, ExitSN: hint.ExitSN, Generation: hint.Generation,
		RouteExt: entry.routeExt, RouteLabel: entry.routeLabel, NEL: entry.nel, Source: entry.source, UpdatedAt: time.Now(),
	})
}

func LastGLXRouteEvidence(exitSN string, generation uint64) (GLXRouteEvidence, bool) {
	value, ok := glxRouteEvidenceRegistry.Load(glxRouteEvidenceKey(exitSN, generation))
	if !ok {
		return GLXRouteEvidence{}, false
	}
	evidence, ok := value.(GLXRouteEvidence)
	return evidence, ok
}

type glxRouteHint struct {
	ExitCode   string
	ExitSN     string
	Generation uint64
}

func (h glxRouteHint) valid() bool {
	return strings.TrimSpace(h.ExitCode) != "" && strings.TrimSpace(h.ExitSN) != "" && h.Generation != 0
}

type glxHostResolveRequest struct {
	DstIP      string `json:"dstIP"`
	ExitCode   string `json:"exitCode"`
	ExitSN     string `json:"exitSN"`
	Generation uint64 `json:"generation"`
	SessionKey string `json:"sessionKey,omitempty"`
}

type glxHostResolveReply struct {
	Code int `json:"code"`
	Data struct {
		DstIP      string `json:"dstIP"`
		DstSN      string `json:"dstSN"`
		DstNEL     string `json:"dstNEL"`
		Route40    uint64 `json:"route40"`
		RouteExt   uint8  `json:"routeExt"`
		RouteLabel uint32 `json:"routeLabel"`
		Source     string `json:"routeLabelSource"`
		ExitCode   string `json:"exitCode"`
		Generation uint64 `json:"generation"`
	} `json:"data"`
	Message string `json:"message"`
}

func newGLXHostRouteResolver(option *GLXOption) *glxHostRouteResolver {
	u := strings.TrimSpace(option.HostRouteResolverURL)
	if u == "" {
		return nil
	}
	timeout := option.HostRouteResolverTimeout
	if timeout <= 0 {
		timeout = 3000
	}
	return &glxHostRouteResolver{
		url:    u,
		secret: strings.TrimSpace(option.HostRouteResolverSecret),
		client: &http.Client{Timeout: time.Duration(timeout) * time.Millisecond},
		cache:  make(map[string]glxHostRouteCacheEntry),
	}
}

func (r *glxHostRouteResolver) Resolve(ctx context.Context, dst netip.Addr, hint glxRouteHint) (routeExt uint8, routeLabel uint32, source, sn, nel string, err error) {
	if cached, ok := r.lookupCache(dst, hint); ok {
		recordGLXRouteEvidence(hint, cached)
		log.Debugln("[GLX] host route cache hit dst=%s exit=%s sn=%s generation=%d nel=%s route=%d:%d source=%s",
			dst.String(), hint.ExitCode, cached.sn, hint.Generation, cached.nel, cached.routeExt, cached.routeLabel, cached.source)
		return cached.routeExt, cached.routeLabel, cached.source, cached.sn, cached.nel, nil
	}
	method := http.MethodGet
	reqURL := r.url
	var requestBody io.Reader
	if hint.valid() {
		method = http.MethodPost
		raw, marshalErr := json.Marshal(glxHostResolveRequest{
			DstIP: dst.String(), ExitCode: hint.ExitCode, ExitSN: hint.ExitSN, Generation: hint.Generation,
		})
		if marshalErr != nil {
			return 0, 0, "", "", "", marshalErr
		}
		requestBody = bytes.NewReader(raw)
	} else if strings.Contains(reqURL, "?") {
		reqURL += "&dst=" + url.QueryEscape(dst.String())
	} else {
		reqURL += "?dst=" + url.QueryEscape(dst.String())
	}
	req, err := http.NewRequestWithContext(ctx, method, reqURL, requestBody)
	if err != nil {
		return 0, 0, "", "", "", err
	}
	if hint.valid() {
		req.Header.Set("Content-Type", "application/json")
	}
	if r.secret != "" {
		req.Header.Set("Authorization", "Bearer "+r.secret)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return 0, 0, "", "", "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return 0, 0, "", "", "", fmt.Errorf("host resolver status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var reply glxHostResolveReply
	if err := json.Unmarshal(body, &reply); err != nil {
		return 0, 0, "", "", "", fmt.Errorf("decode host resolver: %w", err)
	}
	if reply.Code != 0 {
		return 0, 0, "", "", "", fmt.Errorf("host resolver code=%d msg=%s", reply.Code, reply.Message)
	}
	if reply.Data.RouteExt == 0 && reply.Data.RouteLabel == 0 {
		return 0, 0, "", "", "", fmt.Errorf("empty route from host resolver dst=%s", dst.String())
	}
	if hint.valid() {
		if !strings.EqualFold(strings.TrimSpace(reply.Data.ExitCode), strings.TrimSpace(hint.ExitCode)) || strings.TrimSpace(reply.Data.DstSN) != strings.TrimSpace(hint.ExitSN) {
			return 0, 0, "", "", "", fmt.Errorf("host resolver exit mismatch requested=%s/%s got=%s/%s", hint.ExitCode, hint.ExitSN, reply.Data.ExitCode, reply.Data.DstSN)
		}
		if reply.Data.Generation != hint.Generation {
			return 0, 0, "", "", "", fmt.Errorf("host resolver generation mismatch requested=%d got=%d", hint.Generation, reply.Data.Generation)
		}
	}
	entry := glxHostRouteCacheEntry{
		routeExt:   reply.Data.RouteExt,
		routeLabel: reply.Data.RouteLabel,
		source:     reply.Data.Source,
		sn:         reply.Data.DstSN,
		nel:        reply.Data.DstNEL,
		expiresAt:  time.Now().Add(glxHostRouteCacheTTL),
	}
	r.storeCache(dst, hint, entry)
	recordGLXRouteEvidence(hint, entry)
	log.Infoln("[GLX] host route resolved dst=%s exit=%s sn=%s generation=%d nel=%s route=%d:%d source=%s",
		dst.String(), hint.ExitCode, reply.Data.DstSN, hint.Generation, reply.Data.DstNEL, reply.Data.RouteExt, reply.Data.RouteLabel, reply.Data.Source)
	return reply.Data.RouteExt, reply.Data.RouteLabel, reply.Data.Source, reply.Data.DstSN, reply.Data.DstNEL, nil
}

func (r *glxHostRouteResolver) cacheKey(dst netip.Addr, hint glxRouteHint) string {
	if hint.valid() {
		return fmt.Sprintf("v2|%d|%s", hint.Generation, strings.TrimSpace(hint.ExitSN))
	}
	return "v1|" + dst.String()
}

func (r *glxHostRouteResolver) lookupCache(dst netip.Addr, hint glxRouteHint) (glxHostRouteCacheEntry, bool) {
	key := r.cacheKey(dst, hint)
	now := time.Now()
	r.cacheMu.RLock()
	entry, ok := r.cache[key]
	r.cacheMu.RUnlock()
	if !ok || now.After(entry.expiresAt) {
		if ok {
			r.cacheMu.Lock()
			delete(r.cache, key)
			r.cacheMu.Unlock()
		}
		return glxHostRouteCacheEntry{}, false
	}
	return entry, true
}

func (r *glxHostRouteResolver) storeCache(dst netip.Addr, hint glxRouteHint, entry glxHostRouteCacheEntry) {
	r.cacheMu.Lock()
	r.cache[r.cacheKey(dst, hint)] = entry
	r.cacheMu.Unlock()
}

func shouldSamplePerPacketLog(counter *atomic.Uint64) (uint64, bool) {
	n := counter.Add(1)
	return n, n == 1 || n%glxPerPacketLogSampleN == 0
}

func (m *glxSessionManager) getOrCreate(option *GLXOption) (*glxSession, error) {
	if glxDraining.Load() {
		return nil, fmt.Errorf("GLX sessions are draining")
	}
	k := glxSessionKey{server: option.Server, port: option.Port, tunnelID: option.TunnelID, linkID: option.LinkID}
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[k]; ok {
		if err := s.mergeConfiguredOption(option); err != nil {
			return nil, err
		}
		return s, nil
	}
	rawIPRoutes, err := buildGLXRawIPRoutes(option.RawIPRoutes)
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(option.Server, strconv.Itoa(option.Port))
	udpAddr, err := resolveUDPAddr(context.Background(), "udp", addr, option.IPVersion)
	if err != nil {
		return nil, fmt.Errorf("glx udp session dial %s: %w", addr, err)
	}
	uc, err := net.DialUDP("udp", nil, udpAddr)
	if err != nil {
		return nil, fmt.Errorf("glx udp dial %s: %w", addr, err)
	}
	session := &glxSession{
		remoteAddr:             addr,
		udpConn:                uc,
		dialUDP:                net.DialUDP,
		key:                    k,
		routeExt:               option.RouteExt,
		routeLabel:             option.RouteLabel,
		localRouteExt:          option.LocalRouteExt,
		localRouteLabel:        option.LocalRouteLabel,
		payloadMode:            option.PayloadMode,
		rawIPRoutes:            rawIPRoutes,
		ctrlWaiters:            make(map[uint8]chan []byte),
		closed:                 make(chan struct{}),
		opaque:                 genRegisterOpaqueCore(),
		cfgVersion:             1,
		localRouteResolver:     newGLXLocalRouteResolver(option),
		hostRouteResolver:      newGLXHostRouteResolver(option),
		strictTargetRouteLabel: option.StrictTargetRouteLabel,
		businessRoutes:         make(map[uint64]struct{}),
		requirePhysicalEgress:  runtime.GOOS == "windows",
		recoveryWake:           make(chan struct{}, 1),
	}
	session.raiseOwnedInboundReadSize(option.FlowL3MTU)
	now := time.Now()
	session.markRxAt(now)
	session.markTxAt(now)
	session.networkGeneration.Store(glxNetworkGeneration.Load())
	session.bfdLinkState.Store(uint32(glxBFDStateDown))
	session.bfdTunnelState.Store(uint32(glxBFDStateDown))
	session.bfdLinkDisc = genRegisterOpaqueCore()
	session.bfdTunnelDisc = genRegisterOpaqueCore()
	for session.bfdTunnelDisc == session.bfdLinkDisc {
		session.bfdTunnelDisc = genRegisterOpaqueCore()
	}
	session.bfdLinkDetectMult.Store(uint32(glxBFDDetectMultDefault))
	session.bfdTunDetectMult.Store(uint32(glxBFDDetectMultDefault))
	session.bfdLinkDesiredUS.Store(glxBFDDesiredMinTxIntervalUS)
	session.bfdTunDesiredUS.Store(glxBFDDesiredMinTxIntervalTunUS)
	session.connID = atomic.AddUint64(&glxConnIDSeq, 1)
	session.connSerial = 1
	if session.routeExt == glxRouteExtInvalid && session.routeLabel == glxRouteLowInvalid {
		_ = session.udpConn.Close()
		return nil, fmt.Errorf("glx invalid route label from config remote=%s tunnel=%d link=%d",
			session.remoteAddr, session.key.tunnelID, session.key.linkID)
	}
	if session.routeExt == 0 && session.routeLabel == 0 {
		_ = session.udpConn.Close()
		return nil, fmt.Errorf("glx empty route label from config remote=%s tunnel=%d link=%d",
			session.remoteAddr, session.key.tunnelID, session.key.linkID)
	}
	if session.payloadMode == "" {
		session.payloadMode = "raw_ip"
	}
	if session.payloadMode == "raw_ip" && len(session.rawIPRoutes) == 0 {
		_ = session.udpConn.Close()
		return nil, fmt.Errorf("glx raw_ip_routes is required remote=%s tunnel=%d link=%d",
			session.remoteAddr, session.key.tunnelID, session.key.linkID)
	}
	session.businessRoutes[glxRoute40(session.localRouteExt, session.localRouteLabel)] = struct{}{}
	for _, it := range session.rawIPRoutes {
		route40 := glxRoute40(it.routeExt, it.routeLabel)
		if route40 == glxRouteLabelInvalid || route40 == glxRouteLabelTunProbe {
			continue
		}
		session.businessRoutes[route40] = struct{}{}
	}
	for _, target := range option.ConfiguredFlowTargets {
		session.addBusinessTargetLocked(target)
	}
	if target, ok := flowTargetFromGLXOption(*option); ok {
		session.addBusinessTargetLocked(target)
	}
	m.sessions[k] = session
	session.state = glxStateInit
	session.ready = make(chan struct{})
	log.Debugln("[GLX] session created remote=%s tunnel=%d link=%d route=%d:%d payloadMode=%s strictTargetRouteLabel=%t localResolver=%t hostResolver=%t connId=%d connSerial=%d local=%s peer=%s",
		session.remoteAddr, session.key.tunnelID, session.key.linkID, session.routeExt, session.routeLabel, session.payloadMode, session.strictTargetRouteLabel, session.localRouteResolver != nil, session.hostRouteResolver != nil,
		session.connID, session.connSerial, session.udpConn.LocalAddr(), session.udpConn.RemoteAddr())
	session.logTickOnce.Do(func() { go session.metricsLoop() })
	session.startReadLoop(session.udpConn, session.connID, session.connSerial)
	go session.controlLoop()
	go session.bfdStateLoop()
	go session.bfdTransmitLoop()
	return session, nil
}

func selectGLXRecoveryLocalAddress(snapshot glxNetworkEgressSnapshot, remote netip.Addr) (netip.Addr, error) {
	if !strings.EqualFold(strings.TrimSpace(snapshot.RouteState), "READY") {
		return netip.Addr{}, fmt.Errorf("physical egress route plan is not ready: state=%s", snapshot.RouteState)
	}
	if snapshot.Interface == "" || snapshot.Index <= 0 {
		return netip.Addr{}, fmt.Errorf("physical egress interface is missing")
	}
	if snapshot.TunInterface != "" && strings.EqualFold(snapshot.Interface, snapshot.TunInterface) {
		return netip.Addr{}, fmt.Errorf("physical egress resolved to TUN interface %s", snapshot.Interface)
	}
	for _, address := range snapshot.Addresses {
		address = address.Unmap()
		if !address.IsValid() || address.IsUnspecified() || address.IsLoopback() || address.IsMulticast() || address.IsLinkLocalUnicast() {
			continue
		}
		if remote.Is4() != address.Is4() {
			continue
		}
		return address, nil
	}
	return netip.Addr{}, fmt.Errorf("physical egress %s has no usable address for %s", snapshot.Interface, remote)
}

func validateGLXRecoveryEgress(snapshot glxNetworkEgressSnapshot, local netip.Addr) error {
	if !local.IsValid() {
		return fmt.Errorf("physical egress local address is invalid")
	}
	iface, err := net.InterfaceByIndex(snapshot.Index)
	if err != nil {
		return fmt.Errorf("physical egress interface index=%d: %w", snapshot.Index, err)
	}
	if iface.Flags&net.FlagUp == 0 {
		return fmt.Errorf("physical egress interface %s is down", iface.Name)
	}
	if !strings.EqualFold(iface.Name, snapshot.Interface) {
		return fmt.Errorf("physical egress identity changed: snapshot=%s current=%s", snapshot.Interface, iface.Name)
	}
	addresses, err := iface.Addrs()
	if err != nil {
		return fmt.Errorf("physical egress interface %s addresses: %w", iface.Name, err)
	}
	for _, raw := range addresses {
		prefix, parseErr := netip.ParsePrefix(raw.String())
		if parseErr == nil && prefix.Addr().Unmap() == local.Unmap() {
			return nil
		}
		addr, parseAddrErr := netip.ParseAddr(raw.String())
		if parseAddrErr == nil && addr.Unmap() == local.Unmap() {
			return nil
		}
	}
	return fmt.Errorf("physical egress address %s is no longer assigned to %s", local, iface.Name)
}

func (s *glxSession) recoveryEgressSnapshot() (glxNetworkEgressSnapshot, bool) {
	if s.recoveryEgressProvider != nil {
		return s.recoveryEgressProvider()
	}
	return currentGLXNetworkEgress()
}

func (s *glxSession) redial() error {
	snapshot, _ := s.recoveryEgressSnapshot()
	return s.redialWithEgress(snapshot)
}

func (s *glxSession) redialWithEgress(snapshot glxNetworkEgressSnapshot) error {
	addr := net.JoinHostPort(s.key.server, strconv.Itoa(s.key.port))
	udpAddr, err := resolveUDPAddr(context.Background(), "udp", addr, C.DualStack)
	if err != nil {
		return err
	}
	var localAddr *net.UDPAddr
	network := "udp"
	if s.requirePhysicalEgress {
		remote, ok := netip.AddrFromSlice(udpAddr.IP)
		if !ok {
			return fmt.Errorf("invalid GLX remote address %s", udpAddr)
		}
		remote = remote.Unmap()
		local, selectErr := selectGLXRecoveryLocalAddress(snapshot, remote)
		if selectErr != nil {
			s.invalidEgressRejects.Add(1)
			return selectErr
		}
		validator := s.recoveryEgressValidator
		if validator == nil {
			validator = validateGLXRecoveryEgress
		}
		if validateErr := validator(snapshot, local); validateErr != nil {
			s.invalidEgressRejects.Add(1)
			return validateErr
		}
		localAddr = &net.UDPAddr{IP: net.IP(local.AsSlice())}
		if local.Is4() {
			network = "udp4"
		} else {
			network = "udp6"
		}
	}
	dialUDP := s.dialUDP
	if dialUDP == nil {
		dialUDP = net.DialUDP
	}
	uc, err := dialUDP(network, localAddr, udpAddr)
	if err != nil {
		log.Warnln("[GLX] session reset failed remote=%s err=%v", s.remoteAddr, err)
		return err
	}
	if localAddr != nil {
		actual, ok := uc.LocalAddr().(*net.UDPAddr)
		if !ok || !actual.IP.Equal(localAddr.IP) {
			_ = uc.Close()
			s.invalidEgressRejects.Add(1)
			return fmt.Errorf("GLX recovery source mismatch interface=%s expected=%s actual=%v", snapshot.Interface, localAddr.IP, uc.LocalAddr())
		}
	}
	if s.requirePhysicalEgress && snapshot.Generation != s.networkGeneration.Load() {
		_ = uc.Close()
		return fmt.Errorf("GLX recovery egress generation superseded: attempt=%d desired=%d", snapshot.Generation, s.networkGeneration.Load())
	}
	select {
	case <-s.closed:
		_ = uc.Close()
		return fmt.Errorf("glx session closed during redial remote=%s", s.remoteAddr)
	default:
	}

	s.connMu.Lock()
	if s.requirePhysicalEgress && snapshot.Generation != s.networkGeneration.Load() {
		s.connMu.Unlock()
		_ = uc.Close()
		return fmt.Errorf("GLX recovery egress generation superseded before socket swap: attempt=%d desired=%d", snapshot.Generation, s.networkGeneration.Load())
	}
	select {
	case <-s.closed:
		s.connMu.Unlock()
		_ = uc.Close()
		return fmt.Errorf("glx session closed during redial remote=%s", s.remoteAddr)
	default:
	}
	prevID, prevSerial, prevLocal, prevPeer := s.connSnapshotLocked()
	old := s.udpConn
	s.udpConn = uc
	s.connID = atomic.AddUint64(&glxConnIDSeq, 1)
	s.connSerial++
	atomic.AddUint64(&s.resumeCount, 1)
	curID, curSerial, curLocal, curPeer := s.connSnapshotLocked()
	s.connMu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	s.resetBFDForNewConnection()
	log.Warnln("[GLX] session reset success remote=%s resumes=%d prevConnId=%d prevSerial=%d prevLocal=%s prevPeer=%s newConnId=%d newSerial=%d newLocal=%s newPeer=%s",
		s.remoteAddr, atomic.LoadUint64(&s.resumeCount), prevID, prevSerial, prevLocal, prevPeer, curID, curSerial, curLocal, curPeer)
	s.mu.Lock()
	if s.state != glxStateRecovering {
		s.state = glxStateRecovering
		s.ready = make(chan struct{})
		s.readyOnce = sync.Once{}
	}
	s.lastTransitionAt = time.Now()
	s.mu.Unlock()
	select {
	case <-s.closed:
		return fmt.Errorf("glx session closed before read loop restart remote=%s", s.remoteAddr)
	default:
	}
	s.startReadLoop(s.udpConn, s.connID, s.connSerial)
	return nil
}

func (s *glxSession) startReadLoop(conn *net.UDPConn, connID, connSerial uint64) {
	s.readLoopWG.Add(1)
	go func() {
		defer s.readLoopWG.Done()
		s.readLoop(conn, connID, connSerial)
	}()
}

func (s *glxSession) waitReadLoopDrain(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		s.readLoopWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

func (s *glxSession) resetBFDForNewConnection() {
	s.setLinkBFDState(glxBFDStateDown)
	s.setTunnelBFDState(glxBFDStateDown)
	s.bfdLinkLastRecvUS.Store(0)
	s.bfdTunLastRecvUS.Store(0)
	s.bfdLinkPeerDisc.Store(0)
	s.bfdTunPeerDisc.Store(0)
	s.bfdLinkLocalIPv4.Store(0)
	s.bfdLinkPeerIPv4.Store(0)
	s.bfdTunLocalIPv4.Store(0)
	s.bfdTunPeerIPv4.Store(0)
}

func (s *glxSession) signalRecoveryWake() {
	s.recoveryMu.Lock()
	if s.recoveryWake == nil {
		s.recoveryWake = make(chan struct{}, 1)
	}
	wake := s.recoveryWake
	s.recoveryMu.Unlock()
	select {
	case wake <- struct{}{}:
	default:
	}
}

func (s *glxSession) recoveryWakeChannel() <-chan struct{} {
	s.recoveryMu.Lock()
	defer s.recoveryMu.Unlock()
	if s.recoveryWake == nil {
		s.recoveryWake = make(chan struct{}, 1)
	}
	return s.recoveryWake
}

func (s *glxSession) setRecoveryPhase(phase, blockedReason string) {
	s.recoveryMu.Lock()
	s.recoveryPhase = phase
	s.recoveryBlockedReason = blockedReason
	s.recoveryMu.Unlock()
}

func (s *glxSession) beginRecoveryAttempt(generation uint64, cancel context.CancelFunc) {
	s.recoveryMu.Lock()
	s.recoveryAttemptGeneration = generation
	s.recoveryAttemptCancel = cancel
	s.recoveryMu.Unlock()
}

func (s *glxSession) endRecoveryAttempt(generation uint64) {
	s.recoveryMu.Lock()
	if s.recoveryAttemptGeneration == generation {
		s.recoveryAttemptGeneration = 0
		s.recoveryAttemptCancel = nil
	}
	s.recoveryMu.Unlock()
}

func (s *glxSession) waitForRecoveryEgress(generation uint64) (glxNetworkEgressSnapshot, error) {
	if !s.requirePhysicalEgress {
		return glxNetworkEgressSnapshot{}, nil
	}
	wake := s.recoveryWakeChannel()
	for {
		select {
		case <-s.closed:
			return glxNetworkEgressSnapshot{}, fmt.Errorf("glx session closed while waiting for physical egress")
		default:
		}
		snapshot, ok := s.recoveryEgressSnapshot()
		if ok && snapshot.Generation >= generation && strings.EqualFold(snapshot.RouteState, "READY") && snapshot.Interface != "" && len(snapshot.Addresses) > 0 {
			s.setRecoveryPhase("DIALING", "")
			return snapshot, nil
		}
		reason := "physical egress snapshot unavailable"
		if ok {
			reason = fmt.Sprintf("physical egress not ready generation=%d desired=%d interface=%s routeState=%s", snapshot.Generation, generation, snapshot.Interface, snapshot.RouteState)
		}
		s.setRecoveryPhase("WAITING_EGRESS", reason)
		select {
		case <-s.closed:
			return glxNetworkEgressSnapshot{}, fmt.Errorf("glx session closed while waiting for physical egress")
		case <-wake:
		case <-time.After(100 * time.Millisecond):
		}
		generation = s.networkGeneration.Load()
	}
}

func glxRecoveryReasonPriority(reason string) int {
	reason = strings.ToLower(strings.TrimSpace(reason))
	switch {
	case strings.HasPrefix(reason, "default-interface") || strings.Contains(reason, "network-change"):
		return 3
	case strings.HasPrefix(reason, "write-") || strings.HasPrefix(reason, "read-"):
		return 2
	case strings.Contains(reason, "bfd") || strings.HasPrefix(reason, "keepalive"):
		return 1
	default:
		return 0
	}
}

func (s *glxSession) requestRecovery(reason string, generation uint64) bool {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "unspecified"
	}
	generationAdvanced := false
	if generation != 0 {
		for {
			current := s.networkGeneration.Load()
			if current >= generation {
				break
			}
			if s.networkGeneration.CompareAndSwap(current, generation) {
				generationAdvanced = true
				break
			}
		}
	}
	s.mu.Lock()
	if generationAdvanced || s.lastRecoveryReason == "" || glxRecoveryReasonPriority(reason) >= glxRecoveryReasonPriority(s.lastRecoveryReason) {
		s.lastRecoveryReason = reason
	}
	s.mu.Unlock()
	select {
	case <-s.closed:
		return false
	default:
	}
	if generationAdvanced {
		s.recoveryMu.Lock()
		if s.recoveryAttemptCancel != nil && generation > s.recoveryAttemptGeneration {
			s.generationPreemptions.Add(1)
			s.recoveryAttemptCancel()
		}
		s.recoveryMu.Unlock()
	}
	s.signalRecoveryWake()
	if !s.recoveryInFlight.CompareAndSwap(false, true) {
		return false
	}
	go s.recoverUntilReady(reason)
	return true
}

func (s *glxSession) recoverUntilReady(initialReason string) {
	defer func() {
		s.setRecoveryPhase("", "")
		s.recoveryInFlight.Store(false)
	}()
	backoff := 250 * time.Millisecond
	for attempt := 1; ; attempt++ {
		select {
		case <-s.closed:
			return
		default:
		}

		s.mu.Lock()
		previousState := s.state
		if s.state != glxStateRecovering {
			s.state = glxStateRecovering
			s.ready = make(chan struct{})
			s.readyOnce = sync.Once{}
		}
		s.lastTransitionAt = time.Now()
		s.mu.Unlock()
		if attempt == 1 {
			log.Warnln("[GLX] recovery started remote=%s reason=%s generation=%d previousState=%d",
				s.remoteAddr, initialReason, s.networkGeneration.Load(), previousState)
		}

		generation := s.networkGeneration.Load()
		egress, err := s.waitForRecoveryEgress(generation)
		if err != nil {
			return
		}
		generation = s.networkGeneration.Load()
		ctx, cancel := context.WithCancel(context.Background())
		s.beginRecoveryAttempt(generation, cancel)
		s.setRecoveryPhase("DIALING", "")
		err = s.redialWithEgress(egress)
		if err == nil {
			s.setRecoveryPhase("HANDSHAKING", "")
			err = s.runControlHandshakeOnceContext(ctx)
		}
		cancel()
		s.endRecoveryAttempt(generation)
		if s.networkGeneration.Load() != generation || errors.Is(err, context.Canceled) {
			backoff = 250 * time.Millisecond
			continue
		}
		if err == nil {
			log.Warnln("[GLX] recovery succeeded remote=%s reason=%s generation=%d attempts=%d",
				s.remoteAddr, initialReason, generation, attempt)
			return
		}
		atomic.AddUint64(&s.recoveryFailures, 1)
		s.mu.Lock()
		s.lastRuntimeError = err.Error()
		s.lastTransitionAt = time.Now()
		s.mu.Unlock()
		log.Warnln("[GLX] recovery attempt failed remote=%s reason=%s generation=%d attempt=%d retryIn=%s err=%v",
			s.remoteAddr, initialReason, s.networkGeneration.Load(), attempt, backoff, err)

		timer := time.NewTimer(backoff)
		select {
		case <-s.closed:
			if !timer.Stop() {
				<-timer.C
			}
			return
		case <-s.recoveryWakeChannel():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			backoff = 250 * time.Millisecond
			continue
		case <-timer.C:
		}
		if backoff < 2*time.Second {
			backoff *= 2
			if backoff > 2*time.Second {
				backoff = 2 * time.Second
			}
		}
	}
}

func (s *glxSession) isCurrentConnection(connID, connSerial uint64) bool {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	return s.connID == connID && s.connSerial == connSerial
}

func (s *glxSession) nextPktSeq() uint32 {
	// Keep wire-format aligned with obcSdwan3:
	// pktSeq = linkSeq[10bits] << 22. obc3 does not populate flowSeq for
	// D-bit link/tunnel frames, including tunnel BFD.
	seq := atomic.AddUint32(&s.pktSeqCounter, 1)
	linkSeq := seq & glxPktSeqLinkMask
	return linkSeq << 22
}

func (s *glxSession) adaptGLXHeaderTimestamp(h *glxHeader24) bool {
	snapshot := s.glxTime.Load()
	if snapshot == nil || snapshot.baseMs == 0 {
		return false
	}
	now := uint64(time.Now().UnixMilli())
	if now < snapshot.baseMs {
		return false
	}
	h.grpIdxEp = (h.grpIdxEp & 0xf0) | (snapshot.epoch & 0x0f)
	h.timestamp = uint32(now - snapshot.baseMs)
	return true
}

func (s *glxSession) markGLXTimeStable(epoch uint8, baseMs uint64, diff int32) {
	if epoch == 0 || baseMs == 0 {
		return
	}
	s.glxTime.Store(&glxTimeSnapshot{epoch: epoch & 0x0f, baseMs: baseMs, diff: diff})
}

func (s *glxSession) markRxAt(value time.Time) {
	s.lastRxUnixNano.Store(value.UnixNano())
}

func (s *glxSession) markTxAt(value time.Time) {
	s.lastTxUnixNano.Store(value.UnixNano())
}

func atomicSessionTime(value int64) time.Time {
	if value == 0 {
		return time.Time{}
	}
	return time.Unix(0, value).Local()
}

func (s *glxSession) lastRxTime() time.Time {
	return atomicSessionTime(s.lastRxUnixNano.Load())
}

func (s *glxSession) lastTxTime() time.Time {
	return atomicSessionTime(s.lastTxUnixNano.Load())
}

func glxTimeSyncDiff(m glxCtrlTimeSyncMsg) int32 {
	return int32((int64(m.ActiveRxTime) - int64(m.ActiveTxTime) +
		int64(m.PassiveTxTime) - int64(m.PassiveRxTime)) / 2)
}

func (s *glxSession) writeRawIPPacket(packet []byte, hint glxRouteHint) error {
	normalized, err := normalizeGLXInnerIPPayload(packet)
	if err != nil {
		log.Warnln("[GLX] raw_ip payload normalize failed remote=%s err=%v", s.remoteAddr, err)
		return err
	}
	routeExt, routeLabel, dstIP, routeSource, matchCIDR, dstSN, dstNEL, err := s.selectRouteForRawIP(normalized, hint)
	if err != nil {
		log.Warnln("[GLX] raw_ip drop remote=%s reason=%v", s.remoteAddr, err)
		return err
	}
	if sample, ok := shouldSamplePerPacketLog(&glxRawIPRouteSelectedLogCounter); ok {
		log.Debugln("[GLX] raw_ip route selected sample=%d remote=%s dst=%s sn=%s nel=%s cidr=%s route=%d:%d source=%s",
			sample, s.remoteAddr, dstIP.String(), dstSN, dstNEL, matchCIDR, routeExt, routeLabel, routeSource)
	}
	s.logRouteSelectionChange(dstIP, routeExt, routeLabel, routeSource, matchCIDR, dstSN, dstNEL)
	return s.writeFrameWithRoute(normalized, routeExt, routeLabel)
}

func (s *glxSession) logRouteSelectionChange(dstIP netip.Addr, routeExt uint8, routeLabel uint32, routeSource string, matchCIDR string, dstSN string, dstNEL string) {
	routeKey := fmt.Sprintf("%d:%d|%s|%s|%s|%s", routeExt, routeLabel, routeSource, matchCIDR, dstSN, dstNEL)
	s.mu.Lock()
	if s.lastRouteLogKey == routeKey {
		s.mu.Unlock()
		return
	}
	prevKey := s.lastRouteLogKey
	s.lastRouteLogKey = routeKey
	s.mu.Unlock()
	log.Infoln("[GLX] effective business route changed remote=%s dst=%s prev=%s nextRoute=%d:%d source=%s cidr=%s sn=%s nel=%s",
		s.remoteAddr, dstIP.String(), prevKey, routeExt, routeLabel, routeSource, matchCIDR, dstSN, dstNEL)
}

func (s *glxSession) writeFrameWithRoute(payload []byte, routeExt uint8, routeLabel uint32) error {
	return s.writeDataFrameView(flowl3.BytesPacketView(payload), glxDataHeader8{
		verCosNp: 0,
		flagsRsv: 0,
		rsv2Seg:  0,
		routeExt: routeExt,
		routeLow: routeLabel,
	}, "data")
}

func (s *glxSession) writeFrameWithRouteDH(payload []byte, dh glxDataHeader8) error {
	return s.writeDataFrameView(flowl3.BytesPacketView(payload), dh, "data-dh")
}

func (s *glxSession) readLoop(conn *net.UDPConn, readConnID uint64, readConnSerial uint64) {
	fallbackBuffer := make([]byte, glxMaxDatagramSize)
	local := "<nil>"
	peer := "<nil>"
	if conn != nil {
		if la := conn.LocalAddr(); la != nil {
			local = la.String()
		}
		if ra := conn.RemoteAddr(); ra != nil {
			peer = ra.String()
		}
	}
	log.Debugln("[GLX] read loop start remote=%s connId=%d connSerial=%d local=%s peer=%s", s.remoteAddr, readConnID, readConnSerial, local, peer)
	for {
		select {
		case <-s.closed:
			log.Debugln("[GLX] read loop stop by session close remote=%s connId=%d connSerial=%d", s.remoteAddr, readConnID, readConnSerial)
			return
		default:
		}
		if conn == nil {
			log.Warnln("[GLX] read loop nil conn remote=%s connId=%d connSerial=%d", s.remoteAddr, readConnID, readConnSerial)
			time.Sleep(200 * time.Millisecond)
			continue
		}
		var owned flowl3.OwnedInboundPacket
		if s.payloadMode == "flow_over_l3" {
			ownedReadSize := int(s.ownedInboundReadSize.Load())
			if ownedReadSize <= 0 {
				ownedReadSize = glxOwnedInboundReadSize(0)
			}
			owned = flowl3.AcquireInboundPacketGlobal(ownedReadSize)
		}
		_ = conn.SetReadDeadline(time.Now().Add(glxReadDeadline))
		var datagram []byte
		var n int
		var err error
		if owned != nil {
			n, err = owned.ReadFrom(conn.Read)
			datagram = owned.Bytes()
		} else {
			n, err = conn.Read(fallbackBuffer)
			datagram = fallbackBuffer[:n]
		}
		if err != nil {
			if owned != nil {
				owned.Release()
			}
			if !s.isCurrentConnection(readConnID, readConnSerial) {
				log.Debugln("[GLX] read loop stop for superseded connection remote=%s connId=%d connSerial=%d", s.remoteAddr, readConnID, readConnSerial)
				return
			}
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			log.Warnln("[GLX] read loop error remote=%s err=%v connId=%d connSerial=%d local=%s peer=%s",
				s.remoteAddr, err, readConnID, readConnSerial, local, peer)
			time.Sleep(200 * time.Millisecond)
			continue
		}
		if !s.isCurrentConnection(readConnID, readConnSerial) {
			if owned != nil {
				owned.Release()
			}
			log.Debugln("[GLX] stale datagram ignored for superseded connection remote=%s connId=%d connSerial=%d", s.remoteAddr, readConnID, readConnSerial)
			return
		}
		if len(datagram) != n {
			if owned != nil {
				owned.Release()
			}
			log.Warnln("[GLX] read loop invalid owned datagram length remote=%s got=%d want=%d", s.remoteAddr, len(datagram), n)
			continue
		}
		if s.handleReadDatagram(datagram, owned, readConnID, readConnSerial) {
			return
		}
	}
}

func (s *glxSession) handleReadDatagram(datagram []byte, owned flowl3.OwnedInboundPacket, readConnID uint64, readConnSerial uint64) (stop bool) {
	if owned != nil {
		defer owned.Release()
	}
	n := len(datagram)
	sample, samplePacket := shouldSamplePerPacketLog(&glxRXDatagramLogCounter)
	if samplePacket {
		log.Debugln("[GLX] rx datagram sample=%d remote=%s bytes=%d connId=%d connSerial=%d", sample, s.remoteAddr, n, readConnID, readConnSerial)
	}
	if samplePacket && n > 100 {
		hexLen := min(n, 64)
		log.Debugln("[GLX] rx datagram sample=%d remote=%s bytes=%d firstBytes=%x", sample, s.remoteAddr, n, datagram[:hexLen])
	}
	if n < glxFrameHeaderSize {
		s.addDrop(&s.dropShortFrame, "short_frame")
		return false
	}
	h := decodeGLXHeader24(datagram[:glxFrameHeaderSize])
	if samplePacket {
		log.Debugln("[GLX] rx header sample=%d remote=%s magic=0x%04x verFlags=0x%02x ct=%d link=%d grp=%d ts=%d pktSeq=%d bodyLen=%d",
			sample, s.remoteAddr, h.magic, h.verFlags, h.flagsRsvCt, h.dstLinkID, h.grpID, h.timestamp, h.pktSeq, n-glxFrameHeaderSize)
	}
	if h.magic != glxMagicValue {
		s.addDrop(&s.dropBadMagic, "bad_magic")
		return false
	}
	if int(h.dstLinkID) != s.key.linkID {
		s.addDrop(&s.dropLinkMismatch, "link_mismatch")
		log.Debugln("[GLX] drop frame link mismatch remote=%s gotLink=%d expectLink=%d", s.remoteAddr, h.dstLinkID, s.key.linkID)
		return false
	}
	body := datagram[glxFrameHeaderSize:]
	switch classifyGLXFrame(h.verFlags) {
	case glxFrameKindControl:
		atomic.AddUint64(&s.rxCtrlFrames, 1)
		s.handleControlFrame(h, body)
		return false
	case glxFrameKindUnknown:
		s.addDrop(&s.dropNonRawFlow, "non_data_non_ctrl")
		log.Debugln("[GLX] drop frame without C/D bits remote=%s verFlags=0x%02x bytes=%d",
			s.remoteAddr, h.verFlags, n)
		return false
	}
	if n < glxFrameHeaderSize+glxFrameDataHeaderSize {
		s.addDrop(&s.dropShortDataHdr, "short_data_header")
		return false
	}
	dh := decodeGLXDataHeader8(datagram[glxFrameHeaderSize : glxFrameHeaderSize+glxFrameDataHeaderSize])
	route40 := glxRoute40(dh.routeExt, dh.routeLow)
	payload := borrowGLXDataPayload(body)
	if samplePacket {
		log.Debugln("[GLX] rx data header sample=%d remote=%s route=%d:%d payloadBytes=%d",
			sample, s.remoteAddr, dh.routeExt, dh.routeLow, len(payload))
	}
	if s.isProbeRouteLabel(route40) {
		atomic.AddUint64(&s.rxDbitProbe, 1)
		if route40 == glxRouteLabelTunProbe {
			atomic.AddUint64(&s.rxDbitTunProbe, 1)
		}
		if samplePacket {
			log.Debugln("[GLX] rx dbit probe sample=%d remote=%s route=%d:%d bytes=%d",
				sample, s.remoteAddr, dh.routeExt, dh.routeLow, n)
		}
		if route40 == glxRouteLabelTunProbe {
			if s.tryReplyTunnelProbeBFD(payload, dh) {
				atomic.AddUint64(&s.txDbitTunProbeRsp, 1)
			} else if samplePacket {
				log.Debugln("[GLX] tunnel-probe ignored (bfd state not updated) remote=%s route=%d:%d payloadBytes=%d",
					s.remoteAddr, dh.routeExt, dh.routeLow, len(payload))
			}
		} else if s.tryReplyLegacyControlBFD(payload) {
			atomic.AddUint64(&s.txLinkBfdPkts, 1)
		} else if samplePacket {
			log.Debugln("[GLX] link-probe ignored (no bfd payload) remote=%s route=%d:%d payloadBytes=%d",
				s.remoteAddr, dh.routeExt, dh.routeLow, len(payload))
		}
		return false
	}
	if !s.isBusinessRouteLabel(route40) {
		atomic.AddUint64(&s.routeMismatchRx, 1)
		log.Warnln("[GLX] drop route mismatch data frame remote=%s got=%d:%d bytes=%d",
			s.remoteAddr, dh.routeExt, dh.routeLow, n)
		return false
	}
	atomic.AddUint64(&s.routeMatchRx, 1)
	atomic.AddUint64(&s.rxDbitBusiness, 1)
	if samplePacket {
		log.Debugln("[GLX] rx dbit business sample=%d remote=%s route=%d:%d bytes=%d",
			sample, s.remoteAddr, dh.routeExt, dh.routeLow, n)
	}
	atomic.AddUint64(&s.rxPackets, 1)
	atomic.AddUint64(&s.rxBytes, uint64(n))
	s.markRxAt(time.Now())
	if len(payload) == 0 {
		log.Debugln("[GLX] rx business empty payload remote=%s route=%d:%d", s.remoteAddr, dh.routeExt, dh.routeLow)
		return false
	}
	if samplePacket {
		log.Debugln("[GLX] rx raw payload sample=%d remote=%s payloadBytes=%d firstByte=0x%02x",
			sample, s.remoteAddr, len(payload), payload[0])
	}
	select {
	case <-s.closed:
		log.Debugln("[GLX] raw-ip inject skipped during session drain remote=%s bytes=%d", s.remoteAddr, len(payload))
		return true
	default:
	}
	if samplePacket {
		log.Debugln("[GLX] rx raw-ip inject begin sample=%d remote=%s payloadBytes=%d", sample, s.remoteAddr, len(payload))
	}
	if owned != nil && owned.CommitFrame(n, glxFrameHeaderSize+glxFrameDataHeaderSize) {
		atomic.AddUint64(&s.rawInjectOK, 1)
		if samplePacket {
			log.Debugln("[GLX] rx raw-ip owned inject SUCCESS sample=%d remote=%s bytes=%d", sample, s.remoteAddr, len(payload))
		}
		return false
	}
	if !C.InjectRawIPPacket(payload) {
		atomic.AddUint64(&s.rawInjectFail, 1)
		log.Warnln("[GLX] raw-ip inject FAILED remote=%s bytes=%d - NO INJECTOR REGISTERED", s.remoteAddr, len(payload))
	} else {
		atomic.AddUint64(&s.rawInjectOK, 1)
		if samplePacket {
			log.Debugln("[GLX] rx raw-ip inject SUCCESS sample=%d remote=%s bytes=%d", sample, s.remoteAddr, len(payload))
		}
	}
	return false
}

func (s *glxSession) handleControlFrame(h glxHeader24, body []byte) {
	switch h.flagsRsvCt {
	case glxDataCtlType:
		atomic.AddUint64(&s.rxCtrlCt0, 1)
		if s.tryReplyLegacyControlBFD(body) {
			atomic.AddUint64(&s.txCtrlReplyCt0, 1)
			return
		}
		log.Debugln("[GLX] ctrl rx ct=0 ignored remote=%s link=%d bodyLen=%d",
			s.remoteAddr, h.dstLinkID, len(body))

	case glxCtrlPortRegister:
		var msg glxCtrlPortReg
		if err := msg.decode(body); err != nil {
			atomic.AddUint64(&s.ctrlReqDecodeErr, 1)
			log.Debugln("[GLX] ctrl decode failed ct=1 remote=%s link=%d bodyLen=%d err=%v",
				s.remoteAddr, h.dstLinkID, len(body), err)
			return
		}
		ackBit := (msg.VerFlags & glxPortRegisterAckBit) != 0
		log.Debugln("[GLX] ctrl rx ct=1 remote=%s link=%d verFlags=0x%02x ack=%t bodyLen=%d",
			s.remoteAddr, h.dstLinkID, msg.VerFlags, ackBit, len(body))
		if ackBit {
			s.notifyCtrlAck(glxCtrlPortRegister, body)
			return
		}
		log.Debugln("[GLX] ctrl rx req ct=1 remote=%s link=%d bodyLen=%d",
			s.remoteAddr, h.dstLinkID, len(body))

	case glxCtrlTimeSync:
		var msg glxCtrlTimeSyncMsg
		if err := msg.decode(body); err != nil {
			atomic.AddUint64(&s.ctrlReqDecodeErr, 1)
			log.Debugln("[GLX] ctrl decode failed ct=2 remote=%s link=%d bodyLen=%d err=%v",
				s.remoteAddr, h.dstLinkID, len(body), err)
			return
		}
		if (msg.VerFlags & glxTimeSyncAckBit) != 0 {
			s.notifyCtrlAck(glxCtrlTimeSync, body)
			return
		}
		atomic.AddUint64(&s.rxCtrlReqCt2, 1)
		rxNow := uint64(time.Now().UnixMilli())
		if msg.ActiveTxTime == 0 {
			msg.ActiveTxTime = rxNow
		}
		msg.ActiveRxTime = rxNow
		if msg.PassiveRxTime == 0 {
			msg.PassiveRxTime = msg.ActiveTxTime
		}
		msg.PassiveTxTime = uint64(time.Now().UnixMilli())
		msg.VerFlags |= glxTimeSyncAckBit
		payload := make([]byte, msg.size())
		if err := msg.encode(payload); err != nil {
			atomic.AddUint64(&s.ctrlReqDecodeErr, 1)
			log.Warnln("[GLX] ctrl encode failed ct=2 remote=%s err=%v", s.remoteAddr, err)
			return
		}
		if err := s.sendControlReply(glxCtrlTimeSync, payload); err != nil {
			log.Warnln("[GLX] ctrl reply failed ct=2 remote=%s err=%v", s.remoteAddr, err)
			return
		}
		atomic.AddUint64(&s.txCtrlReplyCt2, 1)
		log.Debugln("[GLX] ctrl reply sent ct=2 remote=%s bodyLen=%d", s.remoteAddr, len(payload))

	case glxCtrlTimeNotify:
		var msg glxCtrlTimeNotifyMsg
		if err := msg.decode(body); err != nil {
			atomic.AddUint64(&s.ctrlReqDecodeErr, 1)
			log.Debugln("[GLX] ctrl decode failed ct=3 remote=%s link=%d bodyLen=%d err=%v",
				s.remoteAddr, h.dstLinkID, len(body), err)
			return
		}
		if (msg.VerFlags & glxTimeNotifyAckBit) != 0 {
			s.markGLXTimeStable(msg.TimeEpoch>>glxTimeNotifyEpochShift, msg.TimeBase, msg.TimeDiff)
			s.notifyCtrlAck(glxCtrlTimeNotify, body)
			return
		}
		atomic.AddUint64(&s.rxCtrlReqCt3, 1)
		msg.VerFlags |= glxTimeNotifyAckBit
		payload := make([]byte, msg.size())
		if err := msg.encode(payload); err != nil {
			atomic.AddUint64(&s.ctrlReqDecodeErr, 1)
			log.Warnln("[GLX] ctrl encode failed ct=3 remote=%s err=%v", s.remoteAddr, err)
			return
		}
		if err := s.sendControlReply(glxCtrlTimeNotify, payload); err != nil {
			log.Warnln("[GLX] ctrl reply failed ct=3 remote=%s err=%v", s.remoteAddr, err)
			return
		}
		atomic.AddUint64(&s.txCtrlReplyCt3, 1)
		log.Debugln("[GLX] ctrl reply sent ct=3 remote=%s bodyLen=%d", s.remoteAddr, len(payload))

	case glxCtrlLinkQuality:
		var msg glxCtrlLinkQualityMsg
		if err := msg.decode(body); err != nil {
			atomic.AddUint64(&s.ctrlReqDecodeErr, 1)
			log.Debugln("[GLX] ctrl decode failed ct=4 remote=%s link=%d bodyLen=%d err=%v",
				s.remoteAddr, h.dstLinkID, len(body), err)
			return
		}
		atomic.AddUint64(&s.rxCtrlCt4, 1)
		log.Debugln("[GLX] ctrl rx ct=4 remote=%s link=%d epoch=%d ts=%d avgLat=%d maxLat=%d avgJit=%d maxJit=%d loss=%.4f",
			s.remoteAddr, h.dstLinkID, msg.TimeEpoch>>4, msg.Timestamp, msg.AvgLatency, msg.MaxLatency, msg.AvgJitter, msg.MaxJitter, msg.LossRate)

	case glxCtrlLinkConfig:
		var msg glxCtrlLinkCfg
		if err := msg.decode(body); err != nil {
			atomic.AddUint64(&s.ctrlReqDecodeErr, 1)
			log.Debugln("[GLX] ctrl decode failed ct=5 remote=%s link=%d bodyLen=%d err=%v",
				s.remoteAddr, h.dstLinkID, len(body), err)
			return
		}
		if (msg.VerFlags & glxLinkConfigAckBit) != 0 {
			s.notifyCtrlAck(glxCtrlLinkConfig, body)
			return
		}
		atomic.AddUint64(&s.rxCtrlReqCt5, 1)
		msg.VerFlags |= glxLinkConfigAckBit
		payload := make([]byte, msg.size()+int(msg.OptsLength))
		if err := msg.encode(payload); err != nil {
			atomic.AddUint64(&s.ctrlReqDecodeErr, 1)
			log.Warnln("[GLX] ctrl encode failed ct=5 remote=%s err=%v", s.remoteAddr, err)
			return
		}
		if err := s.sendControlReply(glxCtrlLinkConfig, payload); err != nil {
			log.Warnln("[GLX] ctrl reply failed ct=5 remote=%s err=%v", s.remoteAddr, err)
			return
		}
		atomic.AddUint64(&s.txCtrlReplyCt5, 1)
		log.Debugln("[GLX] ctrl reply sent ct=5 remote=%s bodyLen=%d", s.remoteAddr, len(payload))

	default:
		if s.tryReplyLegacyControlBFD(body) {
			atomic.AddUint64(&s.txCtrlReplyCt0, 1)
			return
		}
		cnt := atomic.AddUint64(&s.rxCtrlUnknown, 1)
		if cnt == 1 || cnt%100 == 0 {
			log.Debugln("[GLX] ctrl rx unknown ct=%d remote=%s link=%d bodyLen=%d unknownCnt=%d",
				h.flagsRsvCt, s.remoteAddr, h.dstLinkID, len(body), cnt)
		}
	}
}

func (s *glxSession) sendControlReply(ct uint8, body []byte) error {
	packet := make([]byte, glxFrameHeaderSize+len(body))
	h := glxHeader24{
		magic:      glxMagicValue,
		verFlags:   glxCtrlVerFlags,
		flagsRsvCt: ct,
		dstLinkID:  uint32(s.key.linkID),
		flowID:     glxNoFlowID,
	}
	s.adaptGLXHeaderTimestamp(&h)
	h.encode(packet[:glxFrameHeaderSize])
	copy(packet[glxFrameHeaderSize:], body)

	connID, connSerial, local, peer, err := s.writeDatagram(packet, "control-reply")
	if err != nil {
		log.Warnln("[GLX] ctrl reply write failed remote=%s ct=%d err=%v connId=%d connSerial=%d local=%s peer=%s",
			s.remoteAddr, ct, err, connID, connSerial, local, peer)
		return err
	}
	atomic.AddUint64(&s.txPackets, 1)
	atomic.AddUint64(&s.txBytes, uint64(len(packet)))
	s.markTxAt(time.Now())
	return nil
}

func (s *glxSession) sendControlNoWait(ct uint8, body []byte) error {
	packet := make([]byte, glxFrameHeaderSize+len(body))
	h := glxHeader24{
		magic:      glxMagicValue,
		verFlags:   glxCtrlVerFlags,
		flagsRsvCt: ct,
		dstLinkID:  uint32(s.key.linkID),
		flowID:     glxNoFlowID,
	}
	h.encode(packet[:glxFrameHeaderSize])
	copy(packet[glxFrameHeaderSize:], body)

	connID, connSerial, local, peer, err := s.writeDatagram(packet, "control-no-wait")
	if err != nil {
		log.Warnln("[GLX] ctrl send failed remote=%s ct=%d err=%v connId=%d connSerial=%d local=%s peer=%s",
			s.remoteAddr, ct, err, connID, connSerial, local, peer)
		return err
	}
	atomic.AddUint64(&s.txPackets, 1)
	atomic.AddUint64(&s.txBytes, uint64(len(packet)))
	s.markTxAt(time.Now())
	return nil
}

func normalizeGLXInnerIPPayload(payload []byte) ([]byte, error) {
	if len(payload) == 0 {
		return nil, fmt.Errorf("empty payload")
	}
	ver := payload[0] >> 4
	if ver == 4 || ver == 6 {
		return payload, nil
	}
	// Compatibility: some senders prepend 2-byte legacy marker before inner IP.
	if len(payload) >= 3 && payload[0] == 0x00 && payload[1] == 0xd0 {
		ver2 := payload[2] >> 4
		if ver2 == 4 || ver2 == 6 {
			return payload[2:], nil
		}
	}
	return nil, fmt.Errorf("inner payload is not ipv4/ipv6, first bytes=%02x %02x", payload[0], payload[1])
}

func (s *glxSession) addDrop(reasonCounter *uint64, reason string) {
	atomic.AddUint64(reasonCounter, 1)
	total := atomic.AddUint64(&s.dropRx, 1)
	if total%100 == 0 {
		log.Debugln("[GLX] drop reason every100 remote=%s total=%d latest=%s shortFrame=%d badMagic=%d linkMismatch=%d shortDataHdr=%d nonRawFlow=%d rawInjectFail=%d",
			s.remoteAddr,
			total,
			reason,
			atomic.LoadUint64(&s.dropShortFrame),
			atomic.LoadUint64(&s.dropBadMagic),
			atomic.LoadUint64(&s.dropLinkMismatch),
			atomic.LoadUint64(&s.dropShortDataHdr),
			atomic.LoadUint64(&s.dropNonRawFlow),
			atomic.LoadUint64(&s.rawInjectFail),
		)
	}
}

func (s *glxSession) selectRouteForRawIP(packet []byte, hint glxRouteHint) (uint8, uint32, netip.Addr, string, string, string, string, error) {
	dst, err := parseDstIPFromPacket(packet)
	if err != nil {
		return 0, 0, netip.Addr{}, "", "", "", "", err
	}
	staticRouteExt, staticRouteLabel, staticMatchCIDR, hasStaticMatch := s.selectStaticRouteForRawIP(dst)
	if hint.valid() && s.hostRouteResolver == nil {
		return 0, 0, dst, "", "", "", "", fmt.Errorf("drop_explicit_exit_without_host_resolver exit=%s sn=%s generation=%d", hint.ExitCode, hint.ExitSN, hint.Generation)
	}
	if s.hostRouteResolver != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		routeExt, routeLabel, source, sn, nel, rerr := s.hostRouteResolver.Resolve(ctx, dst, hint)
		cancel()
		if rerr == nil {
			if source == "" {
				source = "mqtt-target-nel"
			}
			return routeExt, routeLabel, dst, source, "dynamic", sn, nel, nil
		}
		if hint.valid() {
			return 0, 0, dst, "", "", "", "", fmt.Errorf("drop_explicit_exit_unresolved exit=%s sn=%s generation=%d dst=%s err=%w", hint.ExitCode, hint.ExitSN, hint.Generation, dst, rerr)
		}
		if hasStaticMatch {
			log.Warnln("[GLX] host route resolve failed, using precomputed static route remote=%s dst=%s cidr=%s err=%v",
				s.remoteAddr, dst.String(), staticMatchCIDR, rerr)
			return staticRouteExt, staticRouteLabel, dst, "static-precomputed", staticMatchCIDR, "", "", nil
		}
		if s.strictTargetRouteLabel {
			return 0, 0, dst, "", "", "", "", fmt.Errorf("drop_target_routelabel_unresolved dst=%s err=%v", dst.String(), rerr)
		}
		log.Warnln("[GLX] target route resolve failed, fallback static remote=%s dst=%s err=%v", s.remoteAddr, dst.String(), rerr)
	}
	if s.localRouteResolver != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		routeExt, routeLabel, source, sn, nel, rerr := s.localRouteResolver.Resolve(ctx, dst)
		cancel()
		if rerr == nil {
			if source == "" {
				source = "mqtt-target-nel"
			}
			return routeExt, routeLabel, dst, source, "dynamic", sn, nel, nil
		}
		if hasStaticMatch {
			log.Warnln("[GLX] local route resolve failed, using precomputed static route remote=%s dst=%s cidr=%s err=%v",
				s.remoteAddr, dst.String(), staticMatchCIDR, rerr)
			return staticRouteExt, staticRouteLabel, dst, "static-precomputed", staticMatchCIDR, "", "", nil
		}
		if s.strictTargetRouteLabel {
			return 0, 0, dst, "", "", "", "", fmt.Errorf("drop_target_routelabel_unresolved dst=%s err=%v", dst.String(), rerr)
		}
		log.Warnln("[GLX] local route resolve failed, fallback static remote=%s dst=%s err=%v", s.remoteAddr, dst.String(), rerr)
	}
	if !hasStaticMatch {
		return 0, 0, dst, "", "", "", "", fmt.Errorf("drop_no_route dst=%s", dst.String())
	}
	return staticRouteExt, staticRouteLabel, dst, "static-fallback", staticMatchCIDR, "", "", nil
}

func (s *glxSession) selectStaticRouteForRawIP(dst netip.Addr) (routeExt uint8, routeLabel uint32, matchCIDR string, ok bool) {
	s.routeConfigMu.RLock()
	defer s.routeConfigMu.RUnlock()
	bestBits := -1
	var best glxRawIPRoute
	for _, r := range s.rawIPRoutes {
		if !r.prefix.Contains(dst) {
			continue
		}
		if r.prefix.Bits() > bestBits {
			bestBits = r.prefix.Bits()
			best = r
		}
	}
	if bestBits < 0 {
		return 0, 0, "", false
	}
	return best.routeExt, best.routeLabel, best.prefix.String(), true
}

func parseDstIPFromPacket(packet []byte) (netip.Addr, error) {
	if len(packet) < 1 {
		return netip.Addr{}, fmt.Errorf("drop_invalid_packet short")
	}
	switch packet[0] >> 4 {
	case 4:
		if len(packet) < 20 {
			return netip.Addr{}, fmt.Errorf("drop_invalid_packet ipv4_short")
		}
		return netip.AddrFrom4([4]byte{packet[16], packet[17], packet[18], packet[19]}), nil
	case 6:
		if len(packet) < 40 {
			return netip.Addr{}, fmt.Errorf("drop_invalid_packet ipv6_short")
		}
		var b [16]byte
		copy(b[:], packet[24:40])
		return netip.AddrFrom16(b), nil
	default:
		return netip.Addr{}, fmt.Errorf("drop_invalid_packet unsupported_ip_version")
	}
}

func buildGLXRawIPRoutes(items []GLXRawIPRouteOption) ([]glxRawIPRoute, error) {
	if len(items) == 0 {
		return nil, nil
	}
	routes := make([]glxRawIPRoute, 0, len(items))
	for i, it := range items {
		pfx, err := netip.ParsePrefix(it.CIDR)
		if err != nil {
			return nil, fmt.Errorf("invalid raw-ip-routes[%d].cidr=%q: %w", i, it.CIDR, err)
		}
		routes = append(routes, glxRawIPRoute{
			prefix:     pfx,
			routeExt:   it.RouteExt,
			routeLabel: it.RouteLabel,
		})
	}
	return routes, nil
}

func (s *glxSession) metricsLoop() {
	tk := time.NewTicker(10 * time.Second)
	defer tk.Stop()
	var prevRxPackets, prevCtrlFrames, prevDbitProbe, prevDbitTunProbe, prevDbitBusiness uint64
	var prevRxCtrlCt0, prevRxCtrlReqCt2, prevRxCtrlReqCt3, prevRxCtrlReqCt5, prevRxCtrlCt4, prevRxCtrlUnknown, prevCtrlReqDecodeErr uint64
	var prevTxCtrlReplyCt0, prevTxCtrlReplyCt2, prevTxCtrlReplyCt3, prevTxCtrlReplyCt5 uint64
	var prevTxDbitProbe, prevTxDbitTunProbeRsp uint64
	var prevRouteMatch, prevRouteMismatch uint64
	var prevRawInjectOK, prevRawInjectFail uint64
	var prevDropRx uint64
	for {
		select {
		case <-s.closed:
			return
		case <-tk.C:
			lastRx := s.lastRxTime()
			lastTx := s.lastTxTime()
			s.mu.RLock()
			lastPortRegAgo := time.Since(s.lastPortRegAt).Milliseconds()
			lastKeepAliveAgo := time.Since(s.lastKeepAliveAt).Milliseconds()
			state := s.state
			s.mu.RUnlock()
			linkBFDLastAgoUS := int64(-1)
			if last := s.bfdLinkLastRecvUS.Load(); last > 0 {
				linkBFDLastAgoUS = time.Now().UnixMicro() - last
			}
			tunBFDLastAgoUS := int64(-1)
			if last := s.bfdTunLastRecvUS.Load(); last > 0 {
				tunBFDLastAgoUS = time.Now().UnixMicro() - last
			}
			log.Debugln("[GLX] session stats remote=%s state=%d activeFlows=%d txPkts=%d rxPkts=%d txBytes=%d rxBytes=%d ooo=%d drop=%d resumes=%d lastRxAgoMs=%d lastTxAgoMs=%d lastPortRegAgoMs=%d lastKeepAliveAgoMs=%d linkBfd=%s tunnelBfd=%s linkBfdLastAgoUs=%d tunnelBfdLastAgoUs=%d",
				s.remoteAddr,
				state,
				0,
				atomic.LoadUint64(&s.txPackets),
				atomic.LoadUint64(&s.rxPackets),
				atomic.LoadUint64(&s.txBytes),
				atomic.LoadUint64(&s.rxBytes),
				atomic.LoadUint64(&s.oooRx),
				atomic.LoadUint64(&s.dropRx),
				atomic.LoadUint64(&s.resumeCount),
				time.Since(lastRx).Milliseconds(),
				time.Since(lastTx).Milliseconds(),
				lastPortRegAgo,
				lastKeepAliveAgo,
				glxBFDStateDesc(uint8(s.bfdLinkState.Load())),
				glxBFDStateDesc(uint8(s.bfdTunnelState.Load())),
				linkBFDLastAgoUS,
				tunBFDLastAgoUS,
			)
			curRxPackets := atomic.LoadUint64(&s.rxPackets)
			curCtrlFrames := atomic.LoadUint64(&s.rxCtrlFrames)
			curRxCtrlCt0 := atomic.LoadUint64(&s.rxCtrlCt0)
			curRxCtrlReqCt2 := atomic.LoadUint64(&s.rxCtrlReqCt2)
			curRxCtrlReqCt3 := atomic.LoadUint64(&s.rxCtrlReqCt3)
			curRxCtrlReqCt5 := atomic.LoadUint64(&s.rxCtrlReqCt5)
			curRxCtrlCt4 := atomic.LoadUint64(&s.rxCtrlCt4)
			curRxCtrlUnknown := atomic.LoadUint64(&s.rxCtrlUnknown)
			curCtrlReqDecodeErr := atomic.LoadUint64(&s.ctrlReqDecodeErr)
			curTxCtrlReplyCt0 := atomic.LoadUint64(&s.txCtrlReplyCt0)
			curTxCtrlReplyCt2 := atomic.LoadUint64(&s.txCtrlReplyCt2)
			curTxCtrlReplyCt3 := atomic.LoadUint64(&s.txCtrlReplyCt3)
			curTxCtrlReplyCt5 := atomic.LoadUint64(&s.txCtrlReplyCt5)
			curDbitProbe := atomic.LoadUint64(&s.rxDbitProbe)
			curDbitTunProbe := atomic.LoadUint64(&s.rxDbitTunProbe)
			curDbitBusiness := atomic.LoadUint64(&s.rxDbitBusiness)
			curTxDbitProbe := atomic.LoadUint64(&s.txDbitProbe)
			curTxDbitTunProbeRsp := atomic.LoadUint64(&s.txDbitTunProbeRsp)
			curRouteMatch := atomic.LoadUint64(&s.routeMatchRx)
			curRouteMismatch := atomic.LoadUint64(&s.routeMismatchRx)
			curRawInjectOK := atomic.LoadUint64(&s.rawInjectOK)
			curRawInjectFail := atomic.LoadUint64(&s.rawInjectFail)
			curDrop := atomic.LoadUint64(&s.dropRx)
			log.Debugln("[GLX] rx decap summary remote=%s winSec=%d rxPkts=%d rx_ctrl_frames=%d rx_ctrl_ct0=%d rx_ctrl_req_ct2=%d rx_ctrl_req_ct3=%d rx_ctrl_req_ct5=%d rx_ctrl_ct4=%d rx_ctrl_unknown=%d ctrl_req_decode_err=%d tx_ctrl_reply_ct0=%d tx_ctrl_reply_ct2=%d tx_ctrl_reply_ct3=%d tx_ctrl_reply_ct5=%d rx_dbit_probe_frames=%d rx_dbit_tunnel_probe_frames=%d rx_dbit_business_frames=%d tx_dbit_probe_frames=%d tx_tunnel_probe_rsp_frames=%d rx_route_match_frames=%d rx_route_mismatch_frames=%d rx_inject_ok=%d rx_inject_fail=%d drops=%d linkBfdState=%s tunnelBfdState=%s linkDetect=%d tunnelDetect=%d linkDesiredMinTxUs=%d tunnelDesiredMinTxUs=%d",
				s.remoteAddr,
				10,
				curRxPackets-prevRxPackets,
				curCtrlFrames-prevCtrlFrames,
				curRxCtrlCt0-prevRxCtrlCt0,
				curRxCtrlReqCt2-prevRxCtrlReqCt2,
				curRxCtrlReqCt3-prevRxCtrlReqCt3,
				curRxCtrlReqCt5-prevRxCtrlReqCt5,
				curRxCtrlCt4-prevRxCtrlCt4,
				curRxCtrlUnknown-prevRxCtrlUnknown,
				curCtrlReqDecodeErr-prevCtrlReqDecodeErr,
				curTxCtrlReplyCt0-prevTxCtrlReplyCt0,
				curTxCtrlReplyCt2-prevTxCtrlReplyCt2,
				curTxCtrlReplyCt3-prevTxCtrlReplyCt3,
				curTxCtrlReplyCt5-prevTxCtrlReplyCt5,
				curDbitProbe-prevDbitProbe,
				curDbitTunProbe-prevDbitTunProbe,
				curDbitBusiness-prevDbitBusiness,
				curTxDbitProbe-prevTxDbitProbe,
				curTxDbitTunProbeRsp-prevTxDbitTunProbeRsp,
				curRouteMatch-prevRouteMatch,
				curRouteMismatch-prevRouteMismatch,
				curRawInjectOK-prevRawInjectOK,
				curRawInjectFail-prevRawInjectFail,
				curDrop-prevDropRx,
				glxBFDStateDesc(uint8(s.bfdLinkState.Load())),
				glxBFDStateDesc(uint8(s.bfdTunnelState.Load())),
				s.bfdLinkDetectMult.Load(),
				s.bfdTunDetectMult.Load(),
				s.bfdLinkDesiredUS.Load(),
				s.bfdTunDesiredUS.Load(),
			)
			log.Debugln("[GLX] route-label match summary remote=%s totalMatch=%d totalMismatch=%d",
				s.remoteAddr,
				curRouteMatch,
				curRouteMismatch,
			)
			prevRxPackets = curRxPackets
			prevCtrlFrames = curCtrlFrames
			prevRxCtrlCt0 = curRxCtrlCt0
			prevRxCtrlReqCt2 = curRxCtrlReqCt2
			prevRxCtrlReqCt3 = curRxCtrlReqCt3
			prevRxCtrlReqCt5 = curRxCtrlReqCt5
			prevRxCtrlCt4 = curRxCtrlCt4
			prevRxCtrlUnknown = curRxCtrlUnknown
			prevCtrlReqDecodeErr = curCtrlReqDecodeErr
			prevTxCtrlReplyCt0 = curTxCtrlReplyCt0
			prevTxCtrlReplyCt2 = curTxCtrlReplyCt2
			prevTxCtrlReplyCt3 = curTxCtrlReplyCt3
			prevTxCtrlReplyCt5 = curTxCtrlReplyCt5
			prevDbitProbe = curDbitProbe
			prevDbitTunProbe = curDbitTunProbe
			prevDbitBusiness = curDbitBusiness
			prevTxDbitProbe = curTxDbitProbe
			prevTxDbitTunProbeRsp = curTxDbitTunProbeRsp
			prevRouteMatch = curRouteMatch
			prevRouteMismatch = curRouteMismatch
			prevRawInjectOK = curRawInjectOK
			prevRawInjectFail = curRawInjectFail
			prevDropRx = curDrop
		}
	}
}

func glxRoute40(routeExt uint8, routeLow uint32) uint64 {
	return (uint64(routeExt) << 32) | uint64(routeLow)
}

func glxRouteExtLow(route40 uint64) (uint8, uint32) {
	return uint8(route40 >> 32), uint32(route40 & 0xffffffff)
}

func (s *glxSession) isProbeRouteLabel(route40 uint64) bool {
	return route40 == glxRouteLabelLinkProbe || route40 == glxRouteLabelTunProbe
}

func (s *glxSession) isBusinessRouteLabel(route40 uint64) bool {
	s.routeConfigMu.RLock()
	defer s.routeConfigMu.RUnlock()
	if s.businessRoutes == nil {
		return false
	}
	_, ok := s.businessRoutes[route40]
	return ok
}

func (s *glxSession) mergeConfiguredOption(option *GLXOption) error {
	if option == nil {
		return nil
	}
	mode := option.PayloadMode
	if mode == "" {
		mode = "raw_ip"
	}
	if (mode != "raw_ip" && mode != "flow_over_l3") || (s.payloadMode != "raw_ip" && s.payloadMode != "flow_over_l3") {
		return fmt.Errorf("GLX shared session has invalid payload modes: active=%s requested=%s", s.payloadMode, mode)
	}
	if mode == "flow_over_l3" {
		s.raiseOwnedInboundReadSize(option.FlowL3MTU)
	}
	routes, err := buildGLXRawIPRoutes(option.RawIPRoutes)
	if err != nil {
		return err
	}
	s.routeConfigMu.Lock()
	defer s.routeConfigMu.Unlock()
	type routeKey struct {
		prefix     netip.Prefix
		routeExt   uint8
		routeLabel uint32
	}
	seenRoutes := make(map[routeKey]struct{}, len(s.rawIPRoutes)+len(routes))
	for _, current := range s.rawIPRoutes {
		seenRoutes[routeKey{prefix: current.prefix, routeExt: current.routeExt, routeLabel: current.routeLabel}] = struct{}{}
	}
	for _, route := range routes {
		key := routeKey{prefix: route.prefix, routeExt: route.routeExt, routeLabel: route.routeLabel}
		if _, found := seenRoutes[key]; !found {
			seenRoutes[key] = struct{}{}
			s.rawIPRoutes = append(s.rawIPRoutes, route)
		}
		route40 := glxRoute40(route.routeExt, route.routeLabel)
		if route40 != glxRouteLabelInvalid && route40 != glxRouteLabelTunProbe {
			s.businessRoutes[route40] = struct{}{}
		}
	}
	for _, target := range option.ConfiguredFlowTargets {
		s.addBusinessTargetLocked(target)
	}
	if target, ok := flowTargetFromGLXOption(*option); ok {
		s.addBusinessTargetLocked(target)
	}
	return nil
}

func (s *glxSession) addBusinessTargetLocked(target flowl3.ExitTarget) {
	route40 := glxRoute40(target.RouteExt, target.RouteLabel)
	if route40 != 0 && route40 != glxRouteLabelInvalid && route40 != glxRouteLabelTunProbe {
		s.businessRoutes[route40] = struct{}{}
	}
}

func (s *glxSession) getLinkBFDState() uint8 {
	return uint8(s.bfdLinkState.Load())
}

func (s *glxSession) setLinkBFDState(state uint8) {
	s.bfdLinkState.Store(uint32(state))
}

func (s *glxSession) getTunnelBFDState() uint8 {
	return uint8(s.bfdTunnelState.Load())
}

func (s *glxSession) setTunnelBFDState(state uint8) {
	s.bfdTunnelState.Store(uint32(state))
}

func (s *glxSession) bfdStateLoop() {
	tk := time.NewTicker(glxBFDCheckInterval)
	defer tk.Stop()
	for {
		select {
		case <-s.closed:
			return
		case <-tk.C:
			s.checkBFDTimeouts()
		}
	}
}

func (s *glxSession) bfdTransmitLoop() {
	tk := time.NewTicker(glxBFDCheckInterval)
	defer tk.Stop()
	for {
		select {
		case <-s.closed:
			return
		case <-tk.C:
			s.checkBFDTimeouts()
			s.mu.RLock()
			st := s.state
			s.mu.RUnlock()
			if st != glxStateActive {
				continue
			}
			if err := s.sendLinkBFDProbe(); err != nil {
				log.Debugln("[GLX] active link-bfd probe skipped remote=%s err=%v", s.remoteAddr, err)
			}
		}
	}
}

func (s *glxSession) checkBFDTimeouts() {
	s.mu.RLock()
	st := s.state
	s.mu.RUnlock()
	if st != glxStateActive {
		return
	}

	nowUS := time.Now().UnixMicro()
	if s.getLinkBFDState() == glxBFDStateUp {
		last := s.bfdLinkLastRecvUS.Load()
		timeoutUS := glxBFDTimeoutUS(uint8(s.bfdLinkDetectMult.Load()), uint32(s.bfdLinkDesiredUS.Load()), glxBFDDesiredMinTxIntervalUS)
		if last > 0 && timeoutUS > 0 && nowUS-last > timeoutUS {
			s.setLinkBFDState(glxBFDStateDown)
			log.Warnln("[GLX] link-bfd timeout remote=%s up->down lastRecvAgoUs=%d detect=%d desiredMinTxUs=%d state=%d recovery=requested",
				s.remoteAddr, nowUS-last, s.bfdLinkDetectMult.Load(), s.bfdLinkDesiredUS.Load(), st)
			s.requestRecovery("link_bfd_timeout", s.networkGeneration.Load())
		}
	}
}

func (s *glxSession) applyPeerBFDState(peer *glxBFDHeader, tunnel bool) (*glxBFDHeader, bool) {
	var (
		prev      uint8
		disc      uint32
		floor     uint32
		detectRef *atomic.Uint32
		txRef     *atomic.Uint32
		lastRef   *atomic.Int64
		setState  func(uint8)
	)
	if tunnel {
		prev = s.getTunnelBFDState()
		disc = s.bfdTunnelDisc
		floor = glxBFDDesiredMinTxIntervalTunUS
		detectRef = &s.bfdTunDetectMult
		txRef = &s.bfdTunDesiredUS
		lastRef = &s.bfdTunLastRecvUS
		setState = s.setTunnelBFDState
		s.bfdTunPeerDisc.Store(peer.MyDiscriminator)
	} else {
		prev = s.getLinkBFDState()
		disc = s.bfdLinkDisc
		floor = glxBFDDesiredMinTxIntervalUS
		detectRef = &s.bfdLinkDetectMult
		txRef = &s.bfdLinkDesiredUS
		lastRef = &s.bfdLinkLastRecvUS
		setState = s.setLinkBFDState
		s.bfdLinkPeerDisc.Store(peer.MyDiscriminator)
	}
	next, ok := glxNextBFDState(prev, peer.State)
	if !ok {
		return nil, false
	}
	if peer.DetectMult != 0 {
		detectRef.Store(uint32(peer.DetectMult))
	} else {
		detectRef.Store(uint32(glxBFDDetectMultDefault))
	}
	txRef.Store(glxClampBFDDesired(peer.DesiredMinTxInterval, floor))
	lastRef.Store(time.Now().UnixMicro())
	setState(next)
	if next != prev {
		log.Infoln("[GLX] %s-bfd state remote=%s prev=%s next=%s peer=%s detect=%d desiredMinTxUs=%d myDisc=%d yourDisc=%d",
			map[bool]string{true: "tunnel", false: "link"}[tunnel],
			s.remoteAddr,
			glxBFDStateDesc(prev),
			glxBFDStateDesc(next),
			glxBFDStateDesc(peer.State),
			peer.DetectMult,
			peer.DesiredMinTxInterval,
			disc,
			peer.MyDiscriminator,
		)
	}
	reply := *peer
	reply.State = next
	reply.YourDiscriminator = peer.MyDiscriminator
	reply.MyDiscriminator = disc
	if tunnel {
		reply.DesiredMinTxInterval = glxBFDDesiredMinTxIntervalTunUS
		reply.RequiredMinRxInterval = glxBFDRequiredMinRxIntervalTunUS
	} else {
		reply.DesiredMinTxInterval = glxBFDDesiredMinTxIntervalUS
		reply.RequiredMinRxInterval = glxBFDRequiredMinRxIntervalUS
	}
	if reply.DetectMult == 0 {
		reply.DetectMult = glxBFDDetectMultDefault
	}
	log.Debugln("[GLX] bfd peer+reply detail remote=%s "+
		"peer{ver=%d diag=%d state=%d poll=%v final=%v cpi=%v auth=%v demand=%v mp=%v mult=%d len=%d myDisc=%d yourDisc=%d desiredTx=%d requiredRx=%d echoRx=%d} "+
		"-> reply{state=%d poll=%v final=%v auth=%v myDisc=%d yourDisc=%d desiredTx=%d requiredRx=%d}",
		s.remoteAddr,
		peer.Version, peer.Diagnostic, peer.State, peer.Poll, peer.Final, peer.ControlPlaneIndep,
		peer.AuthPresent, peer.Demand, peer.Multipoint, peer.DetectMult, peer.Length,
		peer.MyDiscriminator, peer.YourDiscriminator, peer.DesiredMinTxInterval, peer.RequiredMinRxInterval, peer.RequiredMinEchoRxInterval,
		reply.State, reply.Poll, reply.Final, reply.AuthPresent,
		reply.MyDiscriminator, reply.YourDiscriminator, reply.DesiredMinTxInterval, reply.RequiredMinRxInterval)
	return &reply, true
}

func glxIPv4BytesToUint32(data []byte) uint32 {
	if len(data) < 4 {
		return 0
	}
	return binary.BigEndian.Uint32(data[:4])
}

func glxIPv4Uint32String(v uint32) string {
	if v == 0 {
		return "<unset>"
	}
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}).String()
}

func (s *glxSession) learnBFDPeerEndpoint(tunnel bool, srcIPv4 uint32, dstIPv4 uint32) {
	if srcIPv4 == 0 || dstIPv4 == 0 {
		return
	}
	if tunnel {
		s.bfdTunLocalIPv4.Store(dstIPv4)
		s.bfdTunPeerIPv4.Store(srcIPv4)
	} else {
		s.bfdLinkLocalIPv4.Store(dstIPv4)
		s.bfdLinkPeerIPv4.Store(srcIPv4)
	}
}
func (s *glxSession) tryReplyTunnelProbeBFD(payload []byte, dh glxDataHeader8) bool {
	reply, ok := s.buildBFDReplyPacket(payload, true)
	if !ok {
		log.Debugln("[GLX] tunnel-probe ignored (not ipv4/udp-bfd) remote=%s route=%d:%d payloadBytes=%d",
			s.remoteAddr, dh.routeExt, dh.routeLow, len(payload))
		return false
	}
	if err := s.writeFrameWithRouteDH(reply, dh); err != nil {
		log.Warnln("[GLX] tunnel-probe reply failed remote=%s route=%d:%d err=%v",
			s.remoteAddr, dh.routeExt, dh.routeLow, err)
		return false
	}
	log.Debugln("[GLX] tunnel-probe reply sent remote=%s route=%d:%d payloadBytes=%d tunnelBfdState=%s myDisc=%d",
		s.remoteAddr, dh.routeExt, dh.routeLow, len(reply), glxBFDStateDesc(s.getTunnelBFDState()), s.bfdTunnelDisc)
	return true
}

func (s *glxSession) tryReplyLegacyControlBFD(payload []byte) bool {
	reply, ok := s.buildBFDReplyPacket(payload, false)
	if !ok {
		return false
	}
	if err := s.sendControlReply(glxDataCtlType, reply); err != nil {
		log.Warnln("[GLX] ctrl ct=0 bfd reply failed remote=%s err=%v", s.remoteAddr, err)
		return false
	}
	log.Debugln("[GLX] ctrl ct=0 bfd reply sent remote=%s payloadBytes=%d linkBfdState=%s myDisc=%d",
		s.remoteAddr, len(reply), glxBFDStateDesc(s.getLinkBFDState()), s.bfdLinkDisc)
	return true
}

type rawIPPacketInfo struct {
	proto uint8
	src   netip.Addr
	dst   netip.Addr
}

func parseIPv6SrcDst(packet []byte) (netip.Addr, netip.Addr) {
	var src, dst [16]byte
	copy(src[:], packet[8:24])
	copy(dst[:], packet[24:40])
	return netip.AddrFrom16(src), netip.AddrFrom16(dst)
}

func parseRawIPPacketInfo(packet []byte) (rawIPPacketInfo, error) {
	if len(packet) < 1 {
		return rawIPPacketInfo{}, fmt.Errorf("short packet")
	}
	switch packet[0] >> 4 {
	case 4:
		if len(packet) < 20 {
			return rawIPPacketInfo{}, fmt.Errorf("ipv4 short packet")
		}
		ihl := int(packet[0]&0x0f) * 4
		totalLen := int(binary.BigEndian.Uint16(packet[2:4]))
		if ihl < 20 || totalLen < ihl || len(packet) < totalLen {
			return rawIPPacketInfo{}, fmt.Errorf("ipv4 invalid length ihl=%d total=%d bytes=%d", ihl, totalLen, len(packet))
		}
		src := netip.AddrFrom4([4]byte{packet[12], packet[13], packet[14], packet[15]})
		dst := netip.AddrFrom4([4]byte{packet[16], packet[17], packet[18], packet[19]})
		return rawIPPacketInfo{proto: packet[9], src: src, dst: dst}, nil
	case 6:
		if len(packet) < 40 {
			return rawIPPacketInfo{}, fmt.Errorf("ipv6 short packet")
		}
		payloadLen := int(binary.BigEndian.Uint16(packet[4:6]))
		if len(packet) < 40+payloadLen {
			return rawIPPacketInfo{}, fmt.Errorf("ipv6 invalid length payload=%d bytes=%d", payloadLen, len(packet))
		}
		nextHeader := packet[6]
		offset := 40
		for {
			switch nextHeader {
			case 17:
				if len(packet) < offset+8 {
					return rawIPPacketInfo{}, fmt.Errorf("ipv6 udp short packet")
				}
				src, dst := parseIPv6SrcDst(packet)
				return rawIPPacketInfo{proto: 17, src: src, dst: dst}, nil
			case 1, 6, 58:
				src, dst := parseIPv6SrcDst(packet)
				return rawIPPacketInfo{proto: nextHeader, src: src, dst: dst}, nil
			case 0, 43, 60:
				if len(packet) < offset+2 {
					return rawIPPacketInfo{}, fmt.Errorf("ipv6 extension short")
				}
				nextHeader = packet[offset]
				hdrLen := (int(packet[offset+1]) + 1) * 8
				offset += hdrLen
			case 44:
				if len(packet) < offset+8 {
					return rawIPPacketInfo{}, fmt.Errorf("ipv6 fragment short")
				}
				nextHeader = packet[offset]
				offset += 8
			case 51:
				if len(packet) < offset+2 {
					return rawIPPacketInfo{}, fmt.Errorf("ipv6 ah short")
				}
				nextHeader = packet[offset]
				hdrLen := (int(packet[offset+1]) + 2) * 4
				offset += hdrLen
			default:
				src, dst := parseIPv6SrcDst(packet)
				return rawIPPacketInfo{proto: nextHeader, src: src, dst: dst}, nil
			}
			if offset > len(packet) {
				return rawIPPacketInfo{}, fmt.Errorf("ipv6 extension exceeds packet")
			}
		}
	default:
		return rawIPPacketInfo{}, fmt.Errorf("unsupported ip version")
	}
}

func (s *glxSession) buildBFDReplyPacket(packet []byte, tunnel bool) ([]byte, bool) {
	if len(packet) < 28 {
		return nil, false
	}
	if packet[0]>>4 != 4 {
		return nil, false
	}

	parsed := gopacket.NewPacket(packet, layers.LayerTypeIPv4, gopacket.Default)
	if parsed.ErrorLayer() != nil {
		return nil, false
	}

	ipLayer := parsed.Layer(layers.LayerTypeIPv4)
	if ipLayer == nil {
		return nil, false
	}
	iph := ipLayer.(*layers.IPv4)

	if iph.Protocol != layers.IPProtocolUDP {
		return nil, false
	}

	udpLayer := parsed.Layer(layers.LayerTypeUDP)
	if udpLayer == nil {
		return nil, false
	}
	udph := udpLayer.(*layers.UDP)

	if uint16(udph.SrcPort) != glxBFDUDPPort && uint16(udph.DstPort) != glxBFDUDPPort {
		return nil, false
	}

	bfdPayload := udph.Payload
	if len(bfdPayload) < (&glxBFDHeader{}).size() {
		return nil, false
	}

	bfd := &glxBFDHeader{}
	if err := bfd.decode(bfdPayload); err != nil {
		return nil, false
	}
	src4 := iph.SrcIP.To4()
	dst4 := iph.DstIP.To4()
	if len(src4) == 4 && len(dst4) == 4 {
		s.learnBFDPeerEndpoint(tunnel, glxIPv4BytesToUint32(src4), glxIPv4BytesToUint32(dst4))
	}

	replyBFD, ok := s.applyPeerBFDState(bfd, tunnel)
	if !ok {
		return nil, false
	}

	replyPayload := make([]byte, replyBFD.size())
	if err := replyBFD.encode(replyPayload); err != nil {
		return nil, false
	}

	srcIP := iph.SrcIP
	dstIP := iph.DstIP
	iph.SrcIP = dstIP
	iph.DstIP = srcIP

	udph.SetNetworkLayerForChecksum(iph)

	buffer := gopacket.NewSerializeBuffer()
	opts := gopacket.SerializeOptions{
		ComputeChecksums: true,
		FixLengths:       true,
	}
	if err := gopacket.SerializeLayers(buffer, opts, iph, udph, gopacket.Payload(replyPayload)); err != nil {
		return nil, false
	}

	return buffer.Bytes(), true
}

func checksum16(data []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(data); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(data[i : i+2]))
	}
	if len(data)%2 == 1 {
		sum += uint32(data[len(data)-1]) << 8
	}
	for (sum >> 16) != 0 {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}

func udpChecksumIPv4(packet []byte, ihl int) uint16 {
	udpStart := ihl
	if len(packet) < udpStart+8 {
		return 0
	}
	udpLen := int(binary.BigEndian.Uint16(packet[udpStart+4 : udpStart+6]))
	if udpLen < 8 || len(packet) < udpStart+udpLen {
		return 0
	}
	var sum uint32
	for i := 12; i < 20; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(packet[i : i+2]))
	}
	sum += uint32(packet[9])
	sum += uint32(udpLen)
	udp := packet[udpStart : udpStart+udpLen]
	for i := 0; i+1 < len(udp); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(udp[i : i+2]))
	}
	if len(udp)%2 == 1 {
		sum += uint32(udp[len(udp)-1]) << 8
	}
	for (sum >> 16) != 0 {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	cs := ^uint16(sum)
	if cs == 0 {
		return 0xffff
	}
	return cs
}

func (s *glxSession) stateString() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	switch s.state {
	case glxStateInit:
		return "INIT"
	case glxStateRegistering:
		return "REGISTERING"
	case glxStateActive:
		return "ACTIVE"
	case glxStateRecovering:
		return "RECOVERING"
	default:
		return "UNKNOWN"
	}
}

func (s *glxSession) markReady() {
	s.readyOnce.Do(func() {
		s.mu.Lock()
		prev := s.state
		s.state = glxStateActive
		s.lastReadyAt = time.Now()
		s.lastTransitionAt = s.lastReadyAt
		s.lastRuntimeError = ""
		s.mu.Unlock()
		log.Infoln("[GLX] state transition remote=%s from=%d to=%d reason=port_register_ack", s.remoteAddr, prev, glxStateActive)
		log.Infoln("[GLX] session ready remote=%s", s.remoteAddr)
		close(s.ready)
	})
}

func (s *glxSession) waitReady(ctx context.Context) error {
	s.mu.RLock()
	ch := s.ready
	st := s.state
	s.mu.RUnlock()
	if st == glxStateActive {
		return nil
	}
	if ch == nil {
		return nil
	}
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(5 * time.Second):
		return fmt.Errorf("glx session not ready: state=%s remote=%s", s.stateString(), s.remoteAddr)
	}
}

func (s *glxSession) controlLoop() {
	// State-machine style loop aligned with obcSdwan3:
	// INIT -> REGISTERING -> ACTIVE, and fallback to REGISTERING on keepalive/control failures.
	regTk := time.NewTicker(glxRegSendInterval)
	portRegTk := time.NewTicker(glxPortRegInterval)
	defer regTk.Stop()
	defer portRegTk.Stop()

	s.mu.Lock()
	s.state = glxStateInit
	s.lastTransitionAt = time.Now()
	s.mu.Unlock()

	if err := s.runControlHandshakeOnce(); err != nil {
		log.Warnln("[GLX] initial control handshake failed remote=%s err=%v", s.remoteAddr, err)
	}

	for {
		select {
		case <-s.closed:
			return
		case <-portRegTk.C:
			s.mu.RLock()
			st := s.state
			s.mu.RUnlock()
			if st == glxStateActive {
				if err := s.sendPortRegisterNoWait(); err != nil {
					log.Debugln("[GLX] active port-register send failed remote=%s err=%v", s.remoteAddr, err)
				}
			}
		case <-regTk.C:
			s.mu.RLock()
			st := s.state
			s.mu.RUnlock()

			switch st {
			case glxStateInit:
				s.mu.Lock()
				prev := s.state
				s.state = glxStateRegistering
				s.lastTransitionAt = time.Now()
				s.mu.Unlock()
				log.Infoln("[GLX] state transition remote=%s from=%d to=%d reason=loop_tick_init", s.remoteAddr, prev, glxStateRegistering)
			case glxStateRegistering:
				if err := s.runControlHandshakeOnce(); err != nil {
					log.Warnln("[GLX] control handshake failed remote=%s err=%v", s.remoteAddr, err)
				}
			case glxStateRecovering:
				// The singleflight recovery worker owns socket replacement and handshake.
			case glxStateActive:
				if err := s.runKeepAlive(); err != nil {
					log.Warnln("[GLX] keepalive failed remote=%s err=%v, starting recovery", s.remoteAddr, err)
					s.requestRecovery("keepalive-failed:"+err.Error(), s.networkGeneration.Load())
				}
			}
		}
	}
}

func (s *glxSession) runControlHandshakeOnce() error {
	return s.runControlHandshakeOnceContext(context.Background())
}

func (s *glxSession) runControlHandshakeOnceContext(ctx context.Context) error {
	s.handshakeMu.Lock()
	defer s.handshakeMu.Unlock()
	select {
	case <-s.closed:
		return fmt.Errorf("glx session closed before handshake remote=%s", s.remoteAddr)
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	s.mu.Lock()
	prev := s.state
	if s.state != glxStateRecovering {
		s.state = glxStateRegistering
	}
	s.lastTransitionAt = time.Now()
	s.mu.Unlock()
	if prev != glxStateRegistering && prev != glxStateRecovering {
		log.Infoln("[GLX] state transition remote=%s from=%d to=%d reason=run_control_handshake", s.remoteAddr, prev, glxStateRegistering)
	}
	if err := s.sendPortRegisterAndWaitContext(ctx); err != nil {
		s.mu.Lock()
		s.lastRuntimeError = err.Error()
		s.mu.Unlock()
		log.Warnln("[GLX] handshake step failed remote=%s step=port-register err=%v", s.remoteAddr, err)
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	s.markReady()
	s.mu.Lock()
	s.lastPortRegAt = time.Now()
	s.mu.Unlock()
	if err := s.sendLinkConfigAndWaitContext(ctx); err != nil {
		log.Warnln("[GLX] handshake post-active failed remote=%s step=link-config err=%v", s.remoteAddr, err)
		return nil
	}
	if err := s.sendTimeSyncAndWaitContext(ctx); err != nil {
		log.Warnln("[GLX] handshake post-active failed remote=%s step=time-sync err=%v", s.remoteAddr, err)
		return nil
	}
	if err := s.sendTimeNotifyAndWaitContext(ctx); err != nil {
		log.Warnln("[GLX] handshake post-active failed remote=%s step=time-notify err=%v", s.remoteAddr, err)
		return nil
	}
	return nil
}

func (s *glxSession) runKeepAlive() error {
	if false {
		if err := s.sendDataKeepaliveProbe(); err != nil {
			log.Debugln("[GLX] keepalive data-probe failed remote=%s err=%v", s.remoteAddr, err)
			return err
		}
	}
	if err := s.sendTimeSyncNoWait(); err != nil {
		log.Debugln("[GLX] keepalive time-sync send failed remote=%s err=%v", s.remoteAddr, err)
	}
	if err := s.sendTimeNotifyNoWait(); err != nil {
		log.Debugln("[GLX] keepalive time-notify send failed remote=%s err=%v", s.remoteAddr, err)
	}
	s.mu.Lock()
	s.lastKeepAliveAt = time.Now()
	s.mu.Unlock()
	return nil
}

func (s *glxSession) sendDataKeepaliveProbe() error {
	ext, low := glxRouteExtLow(glxRouteLabelLinkProbe)
	if err := s.writeFrameWithRoute(nil, ext, low); err != nil {
		return err
	}
	atomic.AddUint64(&s.txDbitProbe, 1)
	log.Debugln("[GLX] tx dbit keepalive probe remote=%s route=%d:%d", s.remoteAddr, ext, low)
	return nil
}

func (s *glxSession) sendLinkBFDProbe() error {
	peerDisc := s.bfdLinkPeerDisc.Load()
	srcIPv4 := s.bfdLinkLocalIPv4.Load()
	dstIPv4 := s.bfdLinkPeerIPv4.Load()
	bfdPacket := buildBFDProbePacket(
		s.getLinkBFDState(),
		s.bfdLinkDisc,
		peerDisc,
		glxBFDDesiredMinTxIntervalUS,
		glxBFDRequiredMinRxIntervalUS,
		srcIPv4,
		dstIPv4,
	)
	if bfdPacket == nil {
		return fmt.Errorf("build link-bfd packet failed")
	}
	if err := s.sendControlReply(glxDataCtlType, bfdPacket); err != nil {
		return fmt.Errorf("send link-bfd failed: %w", err)
	}
	tx := atomic.AddUint64(&s.txLinkBfdPkts, 1)
	if tx == 1 || tx%20 == 0 {
		log.Debugln("[GLX] tx link-bfd remote=%s state=%s myDisc=%d yourDisc=%d src=%s dst=%s bytes=%d tx=%d",
			s.remoteAddr, glxBFDStateDesc(s.getLinkBFDState()), s.bfdLinkDisc, peerDisc,
			glxIPv4Uint32String(srcIPv4), glxIPv4Uint32String(dstIPv4), len(bfdPacket), tx)
	}
	return nil
}

func (s *glxSession) sendTunnelBFDProbe() error {
	ext, low := glxRouteExtLow(glxRouteLabelTunProbe)
	peerDisc := s.bfdTunPeerDisc.Load()
	srcIPv4 := s.bfdTunLocalIPv4.Load()
	dstIPv4 := s.bfdTunPeerIPv4.Load()
	bfdPacket := buildBFDProbePacket(
		s.getTunnelBFDState(),
		s.bfdTunnelDisc,
		peerDisc,
		glxBFDDesiredMinTxIntervalTunUS,
		glxBFDRequiredMinRxIntervalTunUS,
		srcIPv4,
		dstIPv4,
	)
	if bfdPacket == nil {
		return fmt.Errorf("build tunnel-bfd packet failed")
	}
	if err := s.writeFrameWithRoute(bfdPacket, ext, low); err != nil {
		return fmt.Errorf("send tunnel-bfd failed: %w", err)
	}
	tx := atomic.AddUint64(&s.txTunBfdPkts, 1)
	if tx == 1 || tx%20 == 0 {
		log.Debugln("[GLX] tx tunnel-bfd remote=%s state=%s myDisc=%d yourDisc=%d src=%s dst=%s bytes=%d route=%d:%d tx=%d",
			s.remoteAddr, glxBFDStateDesc(s.getTunnelBFDState()), s.bfdTunnelDisc, peerDisc,
			glxIPv4Uint32String(srcIPv4), glxIPv4Uint32String(dstIPv4), len(bfdPacket), ext, low, tx)
	}
	return nil
}

func (s *glxSession) nextCtrlSeq() uint16 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ctrlSeq++
	return s.ctrlSeq
}

func (s *glxSession) sendPortRegisterAndWait() error {
	return s.sendPortRegisterAndWaitContext(context.Background())
}

func (s *glxSession) sendPortRegisterAndWaitContext(ctx context.Context) error {
	regRouteExt := s.localRouteExt
	regRouteLabel := s.localRouteLabel
	if regRouteExt == 0 && regRouteLabel == 0 {
		regRouteExt = s.routeExt
		regRouteLabel = s.routeLabel
	}
	routeLabel40 := (uint64(regRouteExt) << 32) | uint64(regRouteLabel)
	body := glxCtrlPortReg{
		TunnelID:   uint32(s.key.tunnelID),
		Opaque:     s.opaque,
		RouteLabel: routeLabel40,
		Seq:        0,
	}
	log.Infoln("[GLX] sendPortRegister tunnel=%d opaque=%x routeLabel=%x seq=%d remote=%s",
		body.TunnelID, body.Opaque, body.RouteLabel, body.Seq, s.remoteAddr)
	payload := make([]byte, body.size())
	if err := body.encode(payload); err != nil {
		return err
	}
	return s.sendControlAndWaitContext(ctx, glxCtrlPortRegister, payload, func(body []byte) bool {
		var ack glxCtrlPortReg
		if err := ack.decode(body); err != nil {
			log.Infoln("[GLX] portRegister ACK decode failed: %v", err)
			return false
		}
		log.Infoln("[GLX] portRegister ACK received verFlags=%x ackBit=%d",
			ack.VerFlags, ack.VerFlags&glxPortRegisterAckBit)
		return (ack.VerFlags & glxPortRegisterAckBit) != 0
	})
}

func (s *glxSession) sendPortRegisterNoWait() error {
	regRouteExt := s.localRouteExt
	regRouteLabel := s.localRouteLabel
	if regRouteExt == 0 && regRouteLabel == 0 {
		regRouteExt = s.routeExt
		regRouteLabel = s.routeLabel
	}
	routeLabel40 := (uint64(regRouteExt) << 32) | uint64(regRouteLabel)
	body := glxCtrlPortReg{
		TunnelID:   uint32(s.key.tunnelID),
		Opaque:     s.opaque,
		RouteLabel: routeLabel40,
		Seq:        s.nextCtrlSeq(),
	}
	payload := make([]byte, body.size())
	if err := body.encode(payload); err != nil {
		return err
	}
	if err := s.sendControlNoWait(glxCtrlPortRegister, payload); err != nil {
		return err
	}
	s.mu.Lock()
	s.lastPortRegAt = time.Now()
	s.mu.Unlock()
	return nil
}

func (s *glxSession) sendLinkConfigAndWait() error {
	return s.sendLinkConfigAndWaitContext(context.Background())
}

func (s *glxSession) sendLinkConfigAndWaitContext(ctx context.Context) error {
	opts := []byte{
		0x00, 0x00, 0x01, 0x00, // qos level
		0x01, 0x00, 0x02, 0x00, 0x01, // flags(ignore bfd)
	}
	body := glxCtrlLinkCfg{
		CfgVersion: s.cfgVersion,
		OptsLength: uint16(len(opts)),
		Opts:       opts,
	}
	payload := make([]byte, body.size()+len(opts))
	if err := body.encode(payload); err != nil {
		return err
	}
	return s.sendControlAndWaitContext(ctx, glxCtrlLinkConfig, payload, func(body []byte) bool {
		var ack glxCtrlLinkCfg
		return ack.decode(body) == nil && (ack.VerFlags&glxLinkConfigAckBit) != 0
	})
}

func (s *glxSession) sendTimeSyncAndWait() error {
	return s.sendTimeSyncAndWaitContext(context.Background())
}

func (s *glxSession) sendTimeSyncAndWaitContext(ctx context.Context) error {
	now := uint64(time.Now().UnixMilli())
	body := glxCtrlTimeSyncMsg{
		TimeEpochIndex: 0,
		ActiveTxTime:   now,
	}
	payload := make([]byte, body.size())
	if err := body.encode(payload); err != nil {
		return err
	}
	return s.sendControlAndWaitContext(ctx, glxCtrlTimeSync, payload, func(raw []byte) bool {
		var ack glxCtrlTimeSyncMsg
		if err := ack.decode(raw); err != nil {
			return false
		}
		if ack.VerFlags&glxTimeSyncAckBit == 0 {
			return false
		}
		s.mu.Lock()
		tmp := ack
		s.lastTimeSyncAck = &tmp
		s.mu.Unlock()
		return true
	})
}

func (s *glxSession) sendTimeSyncNoWait() error {
	now := uint64(time.Now().UnixMilli())
	body := glxCtrlTimeSyncMsg{
		TimeEpochIndex: 0,
		ActiveTxTime:   now,
	}
	payload := make([]byte, body.size())
	if err := body.encode(payload); err != nil {
		return err
	}
	return s.sendControlNoWait(glxCtrlTimeSync, payload)
}

func (s *glxSession) sendTimeNotifyAndWait() error {
	return s.sendTimeNotifyAndWaitContext(context.Background())
}

func (s *glxSession) sendTimeNotifyAndWaitContext(ctx context.Context) error {
	body := glxCtrlTimeNotifyMsg{
		TimeBase: uint64(time.Now().UnixMilli()),
		TimeDiff: 0,
	}
	s.mu.RLock()
	if s.lastTimeSyncAck != nil {
		body.TimeBase = s.lastTimeSyncAck.ActiveTxTime
		body.TimeEpoch = glxActiveTimeEpoch << glxTimeNotifyEpochShift
		body.TimeDiff = glxTimeSyncDiff(*s.lastTimeSyncAck)
	}
	s.mu.RUnlock()
	payload := make([]byte, body.size())
	if err := body.encode(payload); err != nil {
		return err
	}
	return s.sendControlAndWaitContext(ctx, glxCtrlTimeNotify, payload, func(raw []byte) bool {
		var ack glxCtrlTimeNotifyMsg
		if ack.decode(raw) != nil || (ack.VerFlags&glxTimeNotifyAckBit) == 0 {
			return false
		}
		s.markGLXTimeStable(body.TimeEpoch>>glxTimeNotifyEpochShift, body.TimeBase, ack.TimeDiff)
		return true
	})
}

func (s *glxSession) sendTimeNotifyNoWait() error {
	body := glxCtrlTimeNotifyMsg{
		TimeBase: uint64(time.Now().UnixMilli()),
		TimeDiff: 0,
	}
	s.mu.RLock()
	if s.lastTimeSyncAck != nil {
		body.TimeBase = s.lastTimeSyncAck.ActiveTxTime
		body.TimeEpoch = glxActiveTimeEpoch << glxTimeNotifyEpochShift
		body.TimeDiff = glxTimeSyncDiff(*s.lastTimeSyncAck)
	}
	s.mu.RUnlock()
	payload := make([]byte, body.size())
	if err := body.encode(payload); err != nil {
		return err
	}
	return s.sendControlNoWait(glxCtrlTimeNotify, payload)
}

func (s *glxSession) sendControlAndWait(ct uint8, body []byte, validate func([]byte) bool) error {
	return s.sendControlAndWaitContext(context.Background(), ct, body, validate)
}

func (s *glxSession) sendControlAndWaitContext(ctx context.Context, ct uint8, body []byte, validate func([]byte) bool) error {
	packet := make([]byte, glxFrameHeaderSize+len(body))
	h := glxHeader24{
		magic:      glxMagicValue,
		verFlags:   glxCtrlVerFlags,
		flagsRsvCt: ct,
		dstLinkID:  uint32(s.key.linkID),
		flowID:     glxNoFlowID,
	}
	h.encode(packet[:glxFrameHeaderSize])
	copy(packet[glxFrameHeaderSize:], body)
	for i := 0; i < 4; i++ {
		ch := make(chan []byte, 4)
		s.registerCtrlWaiter(ct, ch)
		sendPacket := func(burst bool) (uint64, uint64, string, string, error) {
			connID, connSerial, local, peer, writeErr := s.writeDatagram(packet, fmt.Sprintf("control-%d", ct))
			if ct == glxCtrlPortRegister {
				if burst {
					log.Debugln("[GLX] ctrl tx burst ct=1 remote=%s link=%d try=%d bodyLen=%d connId=%d connSerial=%d local=%s peer=%s",
						s.remoteAddr, s.key.linkID, i+1, len(body), connID, connSerial, local, peer)
				} else {
					log.Debugln("[GLX] ctrl tx ct=1 remote=%s link=%d try=%d bodyLen=%d connId=%d connSerial=%d local=%s peer=%s",
						s.remoteAddr, s.key.linkID, i+1, len(body), connID, connSerial, local, peer)
				}
			}
			return connID, connSerial, local, peer, writeErr
		}

		connID, connSerial, local, peer, err := sendPacket(false)
		if err != nil {
			s.unregisterCtrlWaiter(ct, ch)
			log.Warnln("[GLX] ctrl tx write failed remote=%s ct=%d try=%d err=%v connId=%d connSerial=%d local=%s peer=%s",
				s.remoteAddr, ct, i+1, err, connID, connSerial, local, peer)
			return err
		}
		timer := time.NewTimer(1200 * time.Millisecond)
		var burstTimer *time.Timer
		burstSent := false
		if ct == glxCtrlPortRegister && i == 0 {
			burstTimer = time.NewTimer(25 * time.Millisecond)
		}
		ok := false
	WAIT:
		for {
			select {
			case <-ctx.Done():
				s.unregisterCtrlWaiter(ct, ch)
				if burstTimer != nil && !burstTimer.Stop() {
					select {
					case <-burstTimer.C:
					default:
					}
				}
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				return ctx.Err()
			case data := <-ch:
				if validate(data) {
					ok = true
					break WAIT
				}
				if ct == glxCtrlPortRegister {
					var ack glxCtrlPortReg
					if derr := ack.decode(data); derr == nil {
						log.Debugln("[GLX] ctrl rx unmatched ct=1 remote=%s link=%d verFlags=0x%02x ack=%t bodyLen=%d",
							s.remoteAddr, s.key.linkID, ack.VerFlags, (ack.VerFlags&glxPortRegisterAckBit) != 0, len(data))
					} else {
						log.Debugln("[GLX] ctrl rx undecodable ct=1 remote=%s link=%d bodyLen=%d err=%v",
							s.remoteAddr, s.key.linkID, len(data), derr)
					}
				}
			case <-func() <-chan time.Time {
				if burstTimer == nil {
					return nil
				}
				return burstTimer.C
			}():
				burstSent = true
				burstTimer = nil
				burstConnID, burstConnSerial, burstLocal, burstPeer, burstErr := sendPacket(true)
				if burstErr != nil {
					s.unregisterCtrlWaiter(ct, ch)
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					log.Warnln("[GLX] ctrl tx burst write failed remote=%s ct=%d try=%d err=%v connId=%d connSerial=%d local=%s peer=%s",
						s.remoteAddr, ct, i+1, burstErr, burstConnID, burstConnSerial, burstLocal, burstPeer)
					return burstErr
				}
			case <-timer.C:
				break WAIT
			case <-s.closed:
				break WAIT
			}
		}
		if burstTimer != nil {
			if !burstTimer.Stop() {
				select {
				case <-burstTimer.C:
				default:
				}
			}
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		s.unregisterCtrlWaiter(ct, ch)
		if ok {
			return nil
		}
		if ct == glxCtrlPortRegister && i == 0 && burstSent {
			log.Warnln("[GLX] ctrl wait timeout after burst remote=%s ct=%d try=%d connId=%d connSerial=%d local=%s peer=%s",
				s.remoteAddr, ct, i+1, connID, connSerial, local, peer)
			continue
		}
		log.Warnln("[GLX] ctrl wait timeout remote=%s ct=%d try=%d connId=%d connSerial=%d local=%s peer=%s",
			s.remoteAddr, ct, i+1, connID, connSerial, local, peer)
	}
	return fmt.Errorf("wait control ack timeout ct=%d", ct)
}

func (s *glxSession) registerCtrlWaiter(ct uint8, ch chan []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ctrlWaiters[ct] = ch
}

func (s *glxSession) unregisterCtrlWaiter(ct uint8, ch chan []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.ctrlWaiters[ct]
	if ok && cur == ch {
		delete(s.ctrlWaiters, ct)
	}
}

func (s *glxSession) notifyCtrlAck(ct uint8, body []byte) {
	s.mu.RLock()
	ch := s.ctrlWaiters[ct]
	s.mu.RUnlock()
	if ch == nil {
		log.Debugln("[GLX] ctrl ack dropped (no waiter) remote=%s ct=%d bodyLen=%d", s.remoteAddr, ct, len(body))
		return
	}
	select {
	case ch <- append([]byte(nil), body...):
		log.Debugln("[GLX] ctrl ack dispatched remote=%s ct=%d bodyLen=%d", s.remoteAddr, ct, len(body))
	default:
		log.Debugln("[GLX] ctrl ack queue full remote=%s ct=%d bodyLen=%d", s.remoteAddr, ct, len(body))
	}
}

// DialContext implements C.ProxyAdapter.
func (g *GLX) DialContext(ctx context.Context, metadata *C.Metadata) (C.Conn, error) {
	if g.option.PayloadMode != "flow_over_l3" {
		return nil, fmt.Errorf("glx flow path disabled for payload mode %s", g.option.PayloadMode)
	}
	dialMetadata, err := g.resolveFlowDestination(ctx, metadata)
	if err != nil {
		return nil, err
	}
	engine, err := g.ensureFlowEngine()
	if err != nil {
		return nil, err
	}
	conn, err := engine.DialTCP(ctx, dialMetadata.AddrPort(), g.flowRoute(dialMetadata))
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, flowl3.ErrNotReady
	}
	return NewConn(conn, g), nil
}

// ListenPacketContext implements C.ProxyAdapter.
func (g *GLX) ListenPacketContext(ctx context.Context, metadata *C.Metadata) (C.PacketConn, error) {
	if g.option.PayloadMode != "flow_over_l3" {
		return nil, fmt.Errorf("glx packet flow path disabled for payload mode %s", g.option.PayloadMode)
	}
	dialMetadata, err := g.resolveFlowDestination(ctx, metadata)
	if err != nil {
		return nil, err
	}
	engine, err := g.ensureFlowEngine()
	if err != nil {
		return nil, err
	}
	packetConn, err := engine.OpenUDP(ctx, g.flowRoute(dialMetadata))
	if err != nil {
		return nil, err
	}
	if packetConn == nil {
		return nil, flowl3.ErrNotReady
	}
	return newPacketConn(packetConn, g), nil
}

func (g *GLX) ResolveUDP(ctx context.Context, metadata *C.Metadata) error {
	resolved, err := g.resolveFlowDestination(ctx, metadata)
	if err != nil {
		return err
	}
	if resolved != metadata {
		metadata.DstIP = resolved.DstIP
	}
	return nil
}

func (g *GLX) resolveFlowDestination(ctx context.Context, metadata *C.Metadata) (*C.Metadata, error) {
	if metadata == nil || !metadata.Valid() || metadata.DstPort == 0 {
		return nil, fmt.Errorf("%w: invalid metadata", flowl3.ErrTargetUnresolved)
	}
	resolved := metadata.Clone()
	host := strings.TrimSpace(resolved.RuleHost())
	if host != "" && (!resolved.DstIP.IsValid() || resolver.IsFakeIP(resolved.DstIP)) {
		// Reuse mihomo's nameserver-policy and TTL cache. White-domain policy
		// selects whiteDns through the pinned GLX exit; Host keeps no Flow IP pool.
		ip, err := resolveGLXFlowIP(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("%w: resolve %s: %v", flowl3.ErrTargetUnresolved, host, err)
		}
		resolved.DstIP = ip.Unmap()
	}
	if !resolved.DstIP.IsValid() {
		return nil, fmt.Errorf("%w: %s", flowl3.ErrTargetUnresolved, resolved.RemoteAddress())
	}
	if resolver.IsFakeIP(resolved.DstIP) {
		return nil, fmt.Errorf("%w: host=%s ip=%s", flowl3.ErrFakeIPWithoutHost, host, resolved.DstIP)
	}
	if !resolved.DstIP.Is4() {
		return nil, fmt.Errorf("%w: IPv6 target %s is not enabled", flowl3.ErrTargetUnresolved, resolved.DstIP)
	}
	return resolved, nil
}

func (g *GLX) ensureFlowEngine() (flowl3.Engine, error) {
	g.flowEngineMu.Lock()
	defer g.flowEngineMu.Unlock()
	if g.flowEngine != nil {
		return g.flowEngine, nil
	}
	rawAddress := strings.TrimSpace(g.option.FlowL3LocalAddress)
	if rawAddress == "" {
		return nil, fmt.Errorf("flow-l3-local-address is required")
	}
	if !strings.Contains(rawAddress, "/") {
		rawAddress += "/32"
	}
	localAddress, err := netip.ParsePrefix(rawAddress)
	if err != nil {
		return nil, fmt.Errorf("parse flow-l3-local-address: %w", err)
	}
	engine, err := flowl3.Acquire(flowl3.Config{
		LocalIPv4:          localAddress,
		MTU:                g.option.FlowL3MTU,
		PacketQueueSize:    g.option.FlowL3PacketQueueSize,
		EphemeralPortStart: g.option.FlowL3EphemeralPortStart,
		EphemeralPortEnd:   g.option.FlowL3EphemeralPortEnd,
	})
	if err != nil {
		return nil, err
	}
	g.flowEngine = engine
	return engine, nil
}

func (g *GLX) flowRoute(metadata *C.Metadata) flowl3.Route {
	domain := ""
	if metadata != nil {
		domain = strings.TrimSpace(metadata.RuleHost())
	}
	return flowl3.Route{
		Exit: flowl3.ExitTarget{
			Code:       strings.TrimSpace(g.option.TargetExitCode),
			SN:         strings.TrimSpace(g.option.TargetExitSN),
			NEL:        strings.TrimSpace(g.option.TargetNEL),
			RouteExt:   g.option.TargetRouteExt,
			RouteLabel: g.option.TargetRouteLabel,
			Generation: g.option.TargetGeneration,
		},
		PolicyRule:     g.Name(),
		Domain:         domain,
		DomainEvidence: "mihomo-metadata",
		Writer:         g,
	}
}

func (g *GLX) WriteIPPacket(ctx context.Context, metadata *C.Metadata, packet []byte) error {
	if len(packet) == 0 {
		return fmt.Errorf("empty ip packet")
	}
	_ = metadata
	version := packet[0] >> 4
	switch version {
	case 4:
		if len(packet) < 20 {
			return fmt.Errorf("invalid ipv4 packet: length=%d", len(packet))
		}
	case 6:
		if len(packet) < 40 {
			return fmt.Errorf("invalid ipv6 packet: length=%d", len(packet))
		}
	default:
		return fmt.Errorf("invalid ip packet version: %d", version)
	}
	session, err := sharedGLXSessionManager.getOrCreate(g.option)
	if err != nil {
		return err
	}
	if err := session.waitReady(ctx); err != nil {
		log.Warnln("[GLX] write-ip before ready remote=%s err=%v", session.remoteAddr, err)
		return err
	}
	return session.writeRawIPPacket(packet, glxRouteHint{
		ExitCode: strings.TrimSpace(g.option.TargetExitCode), ExitSN: strings.TrimSpace(g.option.TargetExitSN), Generation: g.option.TargetGeneration,
	})
}

func (g *GLX) WriteFlowIPPacket(ctx context.Context, target flowl3.ExitTarget, packet []byte) error {
	return g.writeFlowIPPacketView(ctx, target, flowl3.BytesPacketView(packet))
}

func (g *GLX) WriteFlowIPPacketView(ctx context.Context, target flowl3.ExitTarget, packet flowl3.PacketView) error {
	return g.writeFlowIPPacketView(ctx, target, packet)
}

func (g *GLX) writeFlowIPPacketView(ctx context.Context, target flowl3.ExitTarget, packet flowl3.PacketView) error {
	if g.option.PayloadMode != "flow_over_l3" {
		return fmt.Errorf("flow-l3 packet reached GLX payload mode %s", g.option.PayloadMode)
	}
	if packet == nil || packet.Len() < 20 {
		return fmt.Errorf("flow-l3 requires a complete IPv4 packet")
	}
	var prefix [20]byte
	if copied := packet.CopyTo(prefix[:]); copied != len(prefix) || prefix[0]>>4 != 4 {
		return fmt.Errorf("flow-l3 requires a complete IPv4 packet")
	}
	if target.Code != strings.TrimSpace(g.option.TargetExitCode) ||
		target.SN != strings.TrimSpace(g.option.TargetExitSN) ||
		target.Generation != g.option.TargetGeneration {
		return fmt.Errorf("flow-l3 exit target changed after dial: target=%+v", target)
	}
	session, err := sharedGLXSessionManager.getOrCreate(g.option)
	if err != nil {
		return err
	}
	if err := session.waitReady(ctx); err != nil {
		return err
	}
	route40 := glxRoute40(target.RouteExt, target.RouteLabel)
	if route40 != 0 {
		if !session.isBusinessRouteLabel(route40) {
			return fmt.Errorf("%w: route=%d:%d exit=%s", flowl3.ErrExitRouteMissing, target.RouteExt, target.RouteLabel, target.Code)
		}
		recordGLXRouteEvidence(glxRouteHint{
			ExitCode: target.Code, ExitSN: target.SN, Generation: target.Generation,
		}, glxHostRouteCacheEntry{
			routeExt: target.RouteExt, routeLabel: target.RouteLabel, source: "flow-l3-pinned", sn: target.SN, nel: target.NEL,
		})
		return session.writeFrameViewWithRoute(packet, target.RouteExt, target.RouteLabel)
	}
	materialized := make([]byte, packet.Len())
	if copied := packet.CopyTo(materialized); copied != len(materialized) {
		return fmt.Errorf("copy flow-l3 route fallback: copied=%d want=%d", copied, len(materialized))
	}
	atomic.AddUint64(&session.txPacketViewFallbacks, 1)
	return session.writeRawIPPacket(materialized, glxRouteHint{
		ExitCode:   target.Code,
		ExitSN:     target.SN,
		Generation: target.Generation,
	})
}

func (g *GLX) IsL3Protocol(metadata *C.Metadata) bool {
	return g.option.PayloadMode == "raw_ip"
}

func (g *GLX) ShouldHandleRawIP(metadata *C.Metadata) bool {
	if g.option.PayloadMode == "raw_ip" {
		return true
	}
	return metadata == nil || (metadata.NetWork != C.TCP && metadata.NetWork != C.UDP)
}

func (g *GLX) SupportsFlow() bool {
	return g.option.PayloadMode == "flow_over_l3"
}

func (g *GLX) FlowAdapterInfo() C.FlowAdapterInfo {
	if g == nil || g.option == nil {
		return C.FlowAdapterInfo{}
	}
	return C.FlowAdapterInfo{
		PayloadMode:  g.option.PayloadMode,
		LocalIPv4:    g.option.FlowL3LocalAddress,
		MTU:          g.option.FlowL3MTU,
		Server:       g.option.Server,
		Port:         g.option.Port,
		TunnelID:     g.option.TunnelID,
		LinkID:       g.option.LinkID,
		ExitCode:     g.option.TargetExitCode,
		ExitSN:       g.option.TargetExitSN,
		ExitNEL:      g.option.TargetNEL,
		RouteExt:     g.option.TargetRouteExt,
		RouteLabel:   g.option.TargetRouteLabel,
		Generation:   g.option.TargetGeneration,
		StrictTarget: g.option.StrictTargetRouteLabel,
	}
}

func NewGLX(option GLXOption) (*GLX, error) {
	if option.Name == "" {
		return nil, fmt.Errorf("missing name")
	}
	if option.Server == "" {
		return nil, fmt.Errorf("missing server")
	}
	if option.Port <= 0 {
		return nil, fmt.Errorf("missing port")
	}
	if option.PayloadMode == "" {
		option.PayloadMode = "raw_ip"
	}
	if option.PayloadMode != "raw_ip" && option.PayloadMode != "flow_over_l3" {
		return nil, fmt.Errorf("invalid glx-data-payload-mode %q", option.PayloadMode)
	}
	if option.PayloadMode == "flow_over_l3" {
		if !flowl3.Available() {
			return nil, flowl3.ErrNotAvailable
		}
		if strings.TrimSpace(option.FlowL3LocalAddress) == "" {
			return nil, fmt.Errorf("flow-l3-local-address is required")
		}
	}
	targetFieldCount := 0
	if strings.TrimSpace(option.TargetExitCode) != "" {
		targetFieldCount++
	}
	if strings.TrimSpace(option.TargetExitSN) != "" {
		targetFieldCount++
	}
	if option.TargetGeneration != 0 {
		targetFieldCount++
	}
	if targetFieldCount != 0 && targetFieldCount != 3 {
		return nil, fmt.Errorf("glx explicit exit requires target-exit-code, target-exit-sn and target-generation")
	}
	if option.PayloadMode == "flow_over_l3" && targetFieldCount != 3 {
		return nil, fmt.Errorf("flow_over_l3 requires an explicit exit target")
	}
	if option.PayloadMode == "flow_over_l3" && option.StrictTargetRouteLabel && glxRoute40(option.TargetRouteExt, option.TargetRouteLabel) == 0 {
		return nil, fmt.Errorf("flow_over_l3 strict exit requires target-route-ext/target-route-label")
	}
	if err := registerConfiguredGLXOption(option); err != nil {
		return nil, err
	}
	return &GLX{
		Base: &Base{
			name:   option.Name,
			addr:   fmt.Sprintf("%s:%d", option.Server, option.Port),
			tp:     C.GLX,
			udp:    true,
			tfo:    option.TFO,
			mpTcp:  option.MPTCP,
			iface:  option.Interface,
			rmark:  option.RoutingMark,
			prefer: option.IPVersion,
			pdName: option.ProviderName,
		},
		option:   &option,
		loopBack: loopback.NewDetector(),
	}, nil
}

// GLXRuntimeSnapshot returns current glx session/flow/runtime counters for observability.
func GLXRuntimeSnapshot() map[string]any {
	sharedGLXSessionManager.mu.Lock()
	defer sharedGLXSessionManager.mu.Unlock()

	configured := configuredGLXOptionsSnapshot()
	out := map[string]any{
		"hasDataPlane":      len(configured) > 0,
		"ready":             false,
		"phase":             "not_applicable",
		"configuredCount":   len(configured),
		"sessionCount":      len(sharedGLXSessionManager.sessions),
		"networkGeneration": glxNetworkGeneration.Load(),
		"draining":          glxDraining.Load(),
		"sessions":          make([]map[string]any, 0, len(sharedGLXSessionManager.sessions)),
		"flowL3":            flowl3.SnapshotGlobal(),
	}
	if egress, ok := currentGLXNetworkEgress(); ok {
		addresses := make([]string, 0, len(egress.Addresses))
		for _, address := range egress.Addresses {
			addresses = append(addresses, address.String())
		}
		out["physicalEgress"] = map[string]any{
			"networkGeneration": egress.Generation,
			"interfaceName":     egress.Interface,
			"interfaceIndex":    egress.Index,
			"addresses":         addresses,
			"routePlanState":    egress.RouteState,
			"routePlanVersion":  egress.RouteVersion,
			"observedAt":        egress.ObservedAt.Format(time.RFC3339Nano),
		}
	}
	if len(configured) > 0 {
		out["phase"] = "data_plane_connecting"
	}
	keys := make([]glxSessionKey, 0, len(sharedGLXSessionManager.sessions))
	for key := range sharedGLXSessionManager.sessions {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].tunnelID != keys[j].tunnelID {
			return keys[i].tunnelID < keys[j].tunnelID
		}
		if keys[i].linkID != keys[j].linkID {
			return keys[i].linkID < keys[j].linkID
		}
		if keys[i].server != keys[j].server {
			return keys[i].server < keys[j].server
		}
		return keys[i].port < keys[j].port
	})
	var primary map[string]any
	for _, key := range keys {
		session := sharedGLXSessionManager.sessions[key]
		lastRxAt := session.lastRxTime()
		lastTxAt := session.lastTxTime()
		session.mu.RLock()
		lastReadyAt := session.lastReadyAt
		lastTransitionAt := session.lastTransitionAt
		lastRuntimeError := session.lastRuntimeError
		lastRecoveryReason := session.lastRecoveryReason
		state := session.state
		session.mu.RUnlock()
		session.recoveryMu.Lock()
		recoveryPhase := session.recoveryPhase
		recoveryBlockedReason := session.recoveryBlockedReason
		attemptGeneration := session.recoveryAttemptGeneration
		session.recoveryMu.Unlock()
		phase := "data_plane_connecting"
		switch state {
		case glxStateInit, glxStateRegistering:
			phase = "data_plane_connecting"
		case glxStateActive:
			phase = "session_ready"
		case glxStateRecovering:
			phase = "reconnecting"
		}

		s := map[string]any{
			"server":                   key.server,
			"port":                     key.port,
			"tunnelId":                 key.tunnelID,
			"linkId":                   key.linkID,
			"remoteAddr":               session.remoteAddr,
			"routeExt":                 session.routeExt,
			"routeLabel":               session.routeLabel,
			"payloadMode":              session.payloadMode,
			"ownedInboundReadSize":     session.ownedInboundReadSize.Load(),
			"active":                   state == glxStateActive,
			"sessionReady":             state == glxStateActive,
			"phase":                    phase,
			"txPackets":                atomic.LoadUint64(&session.txPackets),
			"rxPackets":                atomic.LoadUint64(&session.rxPackets),
			"txBytes":                  atomic.LoadUint64(&session.txBytes),
			"rxBytes":                  atomic.LoadUint64(&session.rxBytes),
			"txPacketViewWrites":       atomic.LoadUint64(&session.txPacketViewWrites),
			"txPacketViewFallbacks":    atomic.LoadUint64(&session.txPacketViewFallbacks),
			"txFramePoolHits":          atomic.LoadUint64(&session.txFramePoolHits),
			"txFramePoolMisses":        atomic.LoadUint64(&session.txFramePoolMisses),
			"txFramePoolBypass":        atomic.LoadUint64(&session.txFramePoolBypass),
			"oooRx":                    atomic.LoadUint64(&session.oooRx),
			"dropRx":                   atomic.LoadUint64(&session.dropRx),
			"resumeCount":              atomic.LoadUint64(&session.resumeCount),
			"recoveryFailures":         atomic.LoadUint64(&session.recoveryFailures),
			"recoveryInFlight":         session.recoveryInFlight.Load(),
			"networkGeneration":        session.networkGeneration.Load(),
			"desiredNetworkGeneration": session.networkGeneration.Load(),
			"attemptNetworkGeneration": attemptGeneration,
			"recoveryPhase":            recoveryPhase,
			"recoveryBlockedReason":    recoveryBlockedReason,
			"generationPreemptions":    session.generationPreemptions.Load(),
			"invalidEgressRejects":     session.invalidEgressRejects.Load(),
			"lastRecoveryReason":       lastRecoveryReason,
			"lastRxAt":                 lastRxAt.Format(time.RFC3339),
			"lastTxAt":                 lastTxAt.Format(time.RFC3339),
			"lastError":                lastRuntimeError,
			"activeFlows":              0,
			"flows":                    []map[string]any{},
		}
		if !lastReadyAt.IsZero() {
			s["lastReadyAt"] = lastReadyAt.Format(time.RFC3339Nano)
		}
		if !lastTransitionAt.IsZero() {
			s["lastTransitionAt"] = lastTransitionAt.Format(time.RFC3339Nano)
		}
		out["sessions"] = append(out["sessions"].([]map[string]any), s)
		if state == glxStateActive {
			out["ready"] = true
			out["phase"] = "session_ready"
			if primary == nil {
				primary = s
			}
			continue
		}
		if primary == nil {
			primary = s
			out["phase"] = phase
		}
	}
	if primary != nil {
		out["primarySession"] = primary
	}
	return out
}
