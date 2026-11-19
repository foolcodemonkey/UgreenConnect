package main

import (
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	GLX_LINK_STATE_INIT        = 0
	GLX_LINK_STATE_REGISTERING = 1
	GLX_LINK_STATE_ACTIVE      = 2
	GLX_LINK_STATE_DEAD        = 3
)

type glxLinkSession struct {
	LinkID       uint32
	TunnelID     uint32
	RemoteIP     string
	RemotePort   int
	RouteLabel   uint32
	RouteLabel40 uint64

	UDPConn *net.UDPConn
	State   atomic.Int32
	Active  bool

	BfdState_               uint32
	BfdStateMu              sync.Mutex
	BfdStateTun_            uint32
	BfdStateTunMu           sync.Mutex
	BfdDiscriminator        uint32
	BfdDiscriminatorTun     uint32
	LastRecvAny             atomic.Int64
	LastRecvLink            atomic.Int64
	LastRecvTunnel          atomic.Int64
	DetectMult              atomic.Uint32
	DetectMultTun           atomic.Uint32
	DesiredMinTxInterval    atomic.Uint32
	DesiredMinTxIntervalTun atomic.Uint32

	TimeEpoch_    uint32
	TimeEpochMu   sync.Mutex
	TimeDiff      atomic.Int32
	TimeSyncState atomic.Int32
	TimeBase      uint64

	LostPackets atomic.Int64
	LastSeq     atomic.Uint32

	Exit   atomic.Bool
	Wg     sync.WaitGroup
	CfgVer atomic.Uint32

	sndBuf []byte
	rcvBuf []byte
}

func newGLXLinkSession(link ncLinkCandidate, conn *net.UDPConn) *glxLinkSession {
	linkDisc := glxRandomDiscriminator()
	tunnelDisc := glxRandomDiscriminator()
	for tunnelDisc == linkDisc {
		tunnelDisc = glxRandomDiscriminator()
	}
	s := &glxLinkSession{
		LinkID:              link.LinkID,
		TunnelID:            link.TunnelID,
		RemoteIP:            link.RemoteIP,
		RemotePort:          link.RemotePort,
		RouteLabel:          link.RouteLabel,
		RouteLabel40:        link.RouteLabel40,
		UDPConn:             conn,
		Active:              true,
		BfdDiscriminator:    linkDisc,
		BfdDiscriminatorTun: tunnelDisc,
		sndBuf:              make([]byte, 1500),
		rcvBuf:              make([]byte, 1500),
	}
	s.BfdState_ = uint32(BFD_STATE_DOWN)
	s.BfdStateTun_ = uint32(BFD_STATE_DOWN)
	s.DetectMult.Store(uint32(glxBFDDetectMultDefault))
	s.DetectMultTun.Store(uint32(glxBFDDetectMultDefault))
	s.DesiredMinTxInterval.Store(glxBFDDesiredMinTxIntervalUS)
	s.DesiredMinTxIntervalTun.Store(glxBFDDesiredMinTxIntervalTunUS)
	s.State.Store(GLX_LINK_STATE_INIT)
	return s
}

func (s *glxLinkSession) Key() string {
	mode := "P"
	if s.Active {
		mode = "A"
	}
	return fmt.Sprintf("GLX_LINK[%d,%s,%s:%d]", s.LinkID, mode, s.RemoteIP, s.RemotePort)
}

func (s *glxLinkSession) Stop() {
	if s.Exit.Load() {
		return
	}
	s.Exit.Store(true)
	if s.UDPConn != nil {
		s.UDPConn.Close()
	}
	s.Wg.Wait()
}

func (s *glxLinkSession) IsAlive() bool {
	return s.State.Load() == GLX_LINK_STATE_ACTIVE && !s.Exit.Load()
}

func (s *glxLinkSession) SetState(state int) {
	s.State.Store(int32(state))
}

func (s *glxLinkSession) GetState() int {
	return int(s.State.Load())
}

func glxLinkStateDesc(state int) string {
	switch state {
	case GLX_LINK_STATE_INIT:
		return "INIT"
	case GLX_LINK_STATE_REGISTERING:
		return "REGISTERING"
	case GLX_LINK_STATE_ACTIVE:
		return "ACTIVE"
	case GLX_LINK_STATE_DEAD:
		return "DEAD"
	default:
		return fmt.Sprintf("UNKNOWN[%d]", state)
	}
}

func (s *glxLinkSession) NextSeq() uint32 {
	return uint32(time.Now().UnixNano() & 0xffffffff)
}

func (s *glxLinkSession) UpdateLastRecvAny() {
	s.LastRecvAny.Store(time.Now().UnixMilli())
}

func (s *glxLinkSession) UpdateLastRecvLinkBFD() {
	s.LastRecvLink.Store(time.Now().UnixMilli())
}

func (s *glxLinkSession) UpdateLastRecvTunnelBFD() {
	s.LastRecvTunnel.Store(time.Now().UnixMilli())
}

func (s *glxLinkSession) IsBfdDead() bool {
	lastRecv := s.LastRecvLink.Load()
	if lastRecv == 0 {
		return false
	}
	timeout := glxBFDTimeoutMillis(uint8(s.DetectMult.Load()), s.DesiredMinTxInterval.Load())
	return time.Now().UnixMilli()-lastRecv > timeout
}

func (s *glxLinkSession) GetBfdState() uint8 {
	s.BfdStateMu.Lock()
	defer s.BfdStateMu.Unlock()
	return uint8(s.BfdState_)
}

func (s *glxLinkSession) SetBfdState(state uint8) {
	s.BfdStateMu.Lock()
	defer s.BfdStateMu.Unlock()
	s.BfdState_ = uint32(state)
}

func (s *glxLinkSession) GetBfdTunnelState() uint8 {
	s.BfdStateTunMu.Lock()
	defer s.BfdStateTunMu.Unlock()
	return uint8(s.BfdStateTun_)
}

func (s *glxLinkSession) SetBfdTunnelState(state uint8) {
	s.BfdStateTunMu.Lock()
	defer s.BfdStateTunMu.Unlock()
	s.BfdStateTun_ = uint32(state)
}

func (s *glxLinkSession) GetTimeEpoch() uint32 {
	s.TimeEpochMu.Lock()
	defer s.TimeEpochMu.Unlock()
	return s.TimeEpoch_
}

func (s *glxLinkSession) SetTimeEpoch(epoch uint32) {
	s.TimeEpochMu.Lock()
	defer s.TimeEpochMu.Unlock()
	s.TimeEpoch_ = epoch
}
