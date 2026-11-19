package flowl3

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
)

const (
	defaultMTU                 = 1400
	defaultPacketQueueSize     = 1024
	defaultEphemeralPortStart  = 20000
	defaultEphemeralPortEnd    = 29999
	defaultTCPTombstoneSeconds = 120
	defaultUDPIdleSeconds      = 60
)

var (
	ErrNotAvailable       = errors.New("FLOW_L3_NOT_AVAILABLE")
	ErrNotReady           = errors.New("FLOW_L3_NOT_READY")
	ErrFakeIPWithoutHost  = errors.New("FLOW_L3_FAKEIP_WITHOUT_HOST")
	ErrTargetUnresolved   = errors.New("FLOW_L3_TARGET_UNRESOLVED")
	ErrExitRouteMissing   = errors.New("FLOW_L3_EXIT_ROUTE_UNAVAILABLE")
	ErrTupleCollision     = errors.New("FLOW_L3_TUPLE_COLLISION")
	ErrTupleMiss          = errors.New("FLOW_L3_TUPLE_MISS")
	ErrPacketQueueFull    = errors.New("FLOW_L3_QUEUE_FULL")
	ErrEngineConfigChange = errors.New("FLOW_L3_ENGINE_CONFIG_CHANGE")
)

type Config struct {
	LocalIPv4           netip.Prefix
	MTU                 uint32
	PacketQueueSize     int
	EphemeralPortStart  uint16
	EphemeralPortEnd    uint16
	TCPTombstoneSeconds int
	UDPIdleSeconds      int
}

type ExitTarget struct {
	Code       string
	SN         string
	NEL        string
	RouteExt   uint8
	RouteLabel uint32
	Generation uint64
}

type Route struct {
	Exit           ExitTarget
	PolicyRule     string
	Domain         string
	DomainEvidence string
	Writer         PacketWriter
}

type PacketWriter interface {
	WriteFlowIPPacket(ctx context.Context, target ExitTarget, packet []byte) error
}

// PacketView is a synchronous, read-only view over a complete IP packet.
// CopyTo copies at most len(dst) bytes, so a short destination reads a prefix.
// Implementations may release the backing storage as soon as the writer returns.
type PacketView interface {
	Len() int
	CopyTo(dst []byte) int
}

// PacketViewWriter avoids materializing a contiguous IP packet before the
// final transport frame is assembled. Writers must not retain packet.
type PacketViewWriter interface {
	WriteFlowIPPacketView(ctx context.Context, target ExitTarget, packet PacketView) error
}

type BytesPacketView []byte

func (p BytesPacketView) Len() int { return len(p) }

func (p BytesPacketView) CopyTo(dst []byte) int { return copy(dst, p) }

// OwnedInboundPacket is an exclusive lease for one inbound transport frame.
// ReadFrom invokes read once with gVisor-owned writable storage; read must not
// retain that slice. Bytes is borrowed and read-only. Callers must call Release
// on every path, including after CommitFrame, to finalize the lease handle.
type OwnedInboundPacket interface {
	ReadFrom(read func([]byte) (int, error)) (int, error)
	Bytes() []byte
	CommitFrame(frameLength int, payloadOffset int) bool
	Release()
}

type Snapshot struct {
	Available        bool   `json:"available"`
	Ready            bool   `json:"ready"`
	Draining         bool   `json:"draining"`
	LocalIPv4        string `json:"localIPv4,omitempty"`
	MTU              uint32 `json:"mtu,omitempty"`
	ActiveTCP        uint64 `json:"activeTCP"`
	ActiveUDP        uint64 `json:"activeUDP"`
	RouteEntries     int    `json:"routeEntries"`
	OutboundPackets  uint64 `json:"outboundPackets"`
	InboundPackets   uint64 `json:"inboundPackets"`
	OutboundBytes    uint64 `json:"outboundBytes"`
	InboundBytes     uint64 `json:"inboundBytes"`
	TupleMisses      uint64 `json:"tupleMisses"`
	QueueDrops       uint64 `json:"queueDrops"`
	WriteErrors      uint64 `json:"writeErrors"`
	PacketViewWrites uint64 `json:"packetViewWrites"`
	CopyFallbacks    uint64 `json:"copyFallbacks"`
	QueuedBytes      uint64 `json:"queuedBytes"`
	PeakQueuedBytes  uint64 `json:"peakQueuedBytes"`

	InboundOwnedWrites       uint64 `json:"inboundOwnedWrites"`
	InboundCopyFallbacks     uint64 `json:"inboundCopyFallbacks"`
	InboundBufferPoolHits    uint64 `json:"inboundBufferPoolHits"`
	InboundBufferPoolMisses  uint64 `json:"inboundBufferPoolMisses"`
	InboundBufferPoolBypass  uint64 `json:"inboundBufferPoolBypass"`
	InboundBufferReadWaiters uint64 `json:"inboundBufferReadWaiters"`
	InboundBufferOutstanding uint64 `json:"inboundBufferOutstanding"`
}

type Engine interface {
	DialTCP(ctx context.Context, remote netip.AddrPort, route Route) (net.Conn, error)
	OpenUDP(ctx context.Context, route Route) (net.PacketConn, error)
	InjectInbound(packet []byte) bool
	Drain(ctx context.Context) error
	Snapshot() Snapshot
}

func normalizeConfig(cfg Config) (Config, error) {
	if !cfg.LocalIPv4.IsValid() || !cfg.LocalIPv4.Addr().Is4() || cfg.LocalIPv4.Bits() != 32 {
		return Config{}, fmt.Errorf("flow-l3 local IPv4 must be a /32 host prefix: %s", cfg.LocalIPv4)
	}
	cfg.LocalIPv4 = netip.PrefixFrom(cfg.LocalIPv4.Addr().Unmap(), 32)
	if cfg.MTU == 0 {
		cfg.MTU = defaultMTU
	}
	if cfg.MTU < 576 || cfg.MTU > 65535 {
		return Config{}, fmt.Errorf("flow-l3 MTU out of range: %d", cfg.MTU)
	}
	if cfg.PacketQueueSize == 0 {
		cfg.PacketQueueSize = defaultPacketQueueSize
	}
	if cfg.PacketQueueSize < 64 || cfg.PacketQueueSize > 65536 {
		return Config{}, fmt.Errorf("flow-l3 packet queue size out of range: %d", cfg.PacketQueueSize)
	}
	if cfg.EphemeralPortStart == 0 && cfg.EphemeralPortEnd == 0 {
		cfg.EphemeralPortStart = defaultEphemeralPortStart
		cfg.EphemeralPortEnd = defaultEphemeralPortEnd
	}
	if cfg.EphemeralPortStart < 1024 || cfg.EphemeralPortEnd < cfg.EphemeralPortStart {
		return Config{}, fmt.Errorf("flow-l3 invalid ephemeral port range: %d-%d", cfg.EphemeralPortStart, cfg.EphemeralPortEnd)
	}
	if cfg.TCPTombstoneSeconds == 0 {
		cfg.TCPTombstoneSeconds = defaultTCPTombstoneSeconds
	}
	if cfg.TCPTombstoneSeconds < 1 {
		return Config{}, fmt.Errorf("flow-l3 TCP tombstone must be positive: %d", cfg.TCPTombstoneSeconds)
	}
	if cfg.UDPIdleSeconds == 0 {
		cfg.UDPIdleSeconds = defaultUDPIdleSeconds
	}
	if cfg.UDPIdleSeconds < 1 {
		return Config{}, fmt.Errorf("flow-l3 UDP idle timeout must be positive: %d", cfg.UDPIdleSeconds)
	}
	return cfg, nil
}

func NormalizeConfig(cfg Config) (Config, error) {
	return normalizeConfig(cfg)
}
