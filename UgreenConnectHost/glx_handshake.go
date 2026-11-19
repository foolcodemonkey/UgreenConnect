package main

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"strings"
	"time"

	"github.com/oceanbluecloud/UgreenConnect/mihomo-host/internal/physicalnet"
)

const (
	glxHeaderMagic               = 0x8587
	glxHeaderVer0                = 0
	glxCtrlLegacyPayload  uint8  = 0
	glxCtrlPortRegister   uint8  = 1
	glxCtrlTimeSync       uint8  = 2
	glxCtrlTimeNotify     uint8  = 3
	glxCtrlLinkQuality    uint8  = 4
	glxCtrlLinkConfig     uint8  = 5
	glxPortRegisterAckBit uint8  = 0x20
	glxTimeSyncAckBit     uint8  = 0x20
	glxTimeNotifyAckBit   uint8  = 0x20
	glxLinkConfigAckBit   uint8  = 0x20
	glxRouteLabelInvalid  uint64 = 0xffffffffff
)

type glxHeader struct {
	Magic       uint16
	VerFlags    uint8
	FlagsRsvCt  uint8
	DstLinkID   uint32
	FlowID      uint32
	GrpID       uint16
	GrpPktInfo  uint8
	GrpIdxEpoch uint8
	Timestamp   uint32
	PktSeq      uint32
}

func (h *glxHeader) size() int { return 24 }

func (h *glxHeader) setMagicVer(v uint8) {
	h.Magic = glxHeaderMagic
	h.VerFlags = v << 5
}

func (h *glxHeader) setCBit(v uint8) {
	if v != 0 {
		h.VerFlags |= 0x08
	} else {
		h.VerFlags &= ^uint8(0x08)
	}
}

func (h *glxHeader) setDBit(v uint8) {
	if v != 0 {
		h.VerFlags |= 0x10
	} else {
		h.VerFlags &= ^uint8(0x10)
	}
}

func (h *glxHeader) cBit() bool { return h.VerFlags&0x08 != 0 }

func (h *glxHeader) dBit() bool { return h.VerFlags&0x10 != 0 }

func (h *glxHeader) magicOK() bool { return h.Magic == glxHeaderMagic }

func (h *glxHeader) encode(buf []byte) error {
	if len(buf) < h.size() {
		return errors.New("glx header encode: short buf")
	}
	binary.BigEndian.PutUint16(buf[0:2], h.Magic)
	buf[2] = h.VerFlags
	buf[3] = h.FlagsRsvCt
	binary.BigEndian.PutUint32(buf[4:8], h.DstLinkID)
	binary.BigEndian.PutUint32(buf[8:12], h.FlowID)
	binary.BigEndian.PutUint16(buf[12:14], h.GrpID)
	buf[14] = h.GrpPktInfo
	buf[15] = h.GrpIdxEpoch
	binary.BigEndian.PutUint32(buf[16:20], h.Timestamp)
	binary.BigEndian.PutUint32(buf[20:24], h.PktSeq)
	return nil
}

func (h *glxHeader) decode(buf []byte) error {
	if len(buf) < h.size() {
		return errors.New("glx header decode: short buf")
	}
	h.Magic = binary.BigEndian.Uint16(buf[0:2])
	h.VerFlags = buf[2]
	h.FlagsRsvCt = buf[3]
	h.DstLinkID = binary.BigEndian.Uint32(buf[4:8])
	h.FlowID = binary.BigEndian.Uint32(buf[8:12])
	h.GrpID = binary.BigEndian.Uint16(buf[12:14])
	h.GrpPktInfo = buf[14]
	h.GrpIdxEpoch = buf[15]
	h.Timestamp = binary.BigEndian.Uint32(buf[16:20])
	h.PktSeq = binary.BigEndian.Uint32(buf[20:24])
	return nil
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

func (m *glxCtrlPortReg) size() int { return 24 }

func (m *glxCtrlPortReg) encode(buf []byte) error {
	if len(buf) < m.size() {
		return errors.New("portreg encode: short buf")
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
		return errors.New("portreg decode: short buf")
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

func (m *glxCtrlPortReg) isAck() bool { return m.VerFlags&glxPortRegisterAckBit != 0 }

type glxCtrlLinkCfg struct {
	VerFlags   uint8
	Rsv1       uint8
	Rsv2       uint16
	CfgVersion uint32
	OptsLength uint16
	Opts       []byte
}

func (m *glxCtrlLinkCfg) size() int { return 10 }

func (m *glxCtrlLinkCfg) encode(buf []byte) error {
	if len(buf) < m.size()+int(m.OptsLength) {
		return errors.New("linkcfg encode: short buf")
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
		return errors.New("linkcfg decode: short buf")
	}
	m.VerFlags = buf[0]
	m.Rsv1 = buf[1]
	m.Rsv2 = binary.BigEndian.Uint16(buf[2:4])
	m.CfgVersion = binary.BigEndian.Uint32(buf[4:8])
	m.OptsLength = binary.BigEndian.Uint16(buf[8:10])
	if len(buf) < m.size()+int(m.OptsLength) {
		return errors.New("linkcfg decode: short opts")
	}
	if int(m.OptsLength) > 0 {
		m.Opts = make([]byte, int(m.OptsLength))
		copy(m.Opts, buf[10:10+int(m.OptsLength)])
	}
	return nil
}

func (m *glxCtrlLinkCfg) isAck() bool { return m.VerFlags&glxLinkConfigAckBit != 0 }

type glxCtrlTimeSyncMsg struct {
	VerFlags       uint8
	TimeEpochIndex uint8
	Rsv            uint16
	ActiveTxTime   uint64
	ActiveRxTime   uint64
	PassiveTxTime  uint64
	PassiveRxTime  uint64
}

func (m *glxCtrlTimeSyncMsg) size() int { return 36 }

func (m *glxCtrlTimeSyncMsg) encode(buf []byte) error {
	if len(buf) < m.size() {
		return errors.New("timesync encode: short buf")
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
		return errors.New("timesync decode: short buf")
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

func (m *glxCtrlTimeSyncMsg) isAck() bool { return m.VerFlags&glxTimeSyncAckBit != 0 }

type glxCtrlTimeNotifyMsg struct {
	VerFlags   uint8
	TimeEpoch  uint8
	Rsv        uint16
	TimeBase   uint64
	TimeDiff   int32
	LegacySync *glxCtrlTimeSyncMsg
}

func (m *glxCtrlTimeNotifyMsg) size() int { return 16 }

func (m *glxCtrlTimeNotifyMsg) setRound(round uint8) {
	m.TimeEpoch = (m.TimeEpoch & 0xf0) | (round & 0x0f)
}

func (m *glxCtrlTimeNotifyMsg) setEpoch(epoch uint8) {
	m.TimeEpoch = (m.TimeEpoch & 0x0f) | ((epoch & 0x0f) << 4)
}

func (m *glxCtrlTimeNotifyMsg) encode(buf []byte) error {
	if len(buf) < m.size() {
		return errors.New("timenotify encode: short buf")
	}
	buf[0] = m.VerFlags
	buf[1] = m.TimeEpoch
	binary.BigEndian.PutUint16(buf[2:4], m.Rsv)
	binary.BigEndian.PutUint64(buf[4:12], m.TimeBase)
	binary.BigEndian.PutUint32(buf[12:16], uint32(m.TimeDiff))
	return nil
}

func (m *glxCtrlTimeNotifyMsg) decode(buf []byte) error {
	if len(buf) < 16 {
		return errors.New("timenotify decode: short buf")
	}
	m.VerFlags = buf[0]
	m.TimeEpoch = buf[1]
	m.Rsv = binary.BigEndian.Uint16(buf[2:4])
	m.TimeBase = binary.BigEndian.Uint64(buf[4:12])
	m.TimeDiff = int32(binary.BigEndian.Uint32(buf[12:16]))
	if len(buf) >= 36 {
		legacy := &glxCtrlTimeSyncMsg{}
		if err := legacy.decode(buf); err == nil {
			m.LegacySync = legacy
		}
	}
	return nil
}

func (m *glxCtrlTimeNotifyMsg) isAck() bool { return m.VerFlags&glxTimeNotifyAckBit != 0 }

type ncLinkCandidate struct {
	RemoteIP     string
	RemotePort   int
	TunnelID     uint32
	LinkID       uint32
	IsTCP        bool
	Name         string
	RouteExt     uint8
	RouteLabel   uint32
	RouteLabel40 uint64
}

type glxDebugStep struct {
	Step         string `json:"step"`
	Try          int    `json:"try"`
	SentAtMs     int64  `json:"sentAtMs,omitempty"`
	RecvAtMs     int64  `json:"recvAtMs,omitempty"`
	RTTMs        int64  `json:"rttMs,omitempty"`
	SentHex      string `json:"sentHex,omitempty"`
	SentType     uint8  `json:"sentType,omitempty"`
	SentLinkID   uint32 `json:"sentLinkId,omitempty"`
	SentFlowID   uint32 `json:"sentFlowId,omitempty"`
	SentTs       uint32 `json:"sentTs,omitempty"`
	SentSeq      uint32 `json:"sentSeq,omitempty"`
	RecvHex      string `json:"recvHex,omitempty"`
	RecvVerFlags uint8  `json:"recvVerFlags,omitempty"`
	RecvType     uint8  `json:"recvType,omitempty"`
	RecvLinkID   uint32 `json:"recvLinkId,omitempty"`
	RecvFlowID   uint32 `json:"recvFlowId,omitempty"`
	RecvTs       uint32 `json:"recvTs,omitempty"`
	RecvSeq      uint32 `json:"recvSeq,omitempty"`
	Matched      bool   `json:"matched"`
	Note         string `json:"note,omitempty"`
}

type glxHandshakeDebug struct {
	GeneratedAt string         `json:"generatedAt"`
	Remote      string         `json:"remote"`
	TunnelID    uint32         `json:"tunnelId"`
	LinkID      uint32         `json:"linkId"`
	UDPTxCount  int            `json:"udpTxCount"`
	UDPRxCount  int            `json:"udpRxCount"`
	AckCount    int            `json:"ackCount"`
	AckRTTAvgMs int64          `json:"ackRttAvgMs"`
	Success     bool           `json:"success"`
	Error       string         `json:"error,omitempty"`
	Steps       []glxDebugStep `json:"steps"`
}

func parseNCLinks(payload map[string]any) []ncLinkCandidate {
	raw, ok := payload["Links"]
	if !ok {
		raw = payload["links"]
	}
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]ncLinkCandidate, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		ip, _ := m["RemoteIp"].(string)
		if strings.TrimSpace(ip) == "" {
			ip, _ = m["remoteIp"].(string)
		}
		port := toInt(m["RemotePort"])
		if port == 0 {
			port = toInt(m["remotePort"])
		}
		if strings.TrimSpace(ip) == "" || port <= 0 {
			continue
		}
		name, _ := m["Name"].(string)
		route40 := uint64(0)
		if rl, ok := parseRouteLabelAny(m["RouteLabel"]); ok {
			route40 = rl
		} else if rl, ok := parseRouteLabelAny(m["routeLabel"]); ok {
			route40 = rl
		}
		routeExt := toInt(m["RouteExt"])
		if routeExt == 0 {
			routeExt = toInt(m["routeExt"])
		}
		// In acceleration payload, Link.RouteLabel may be low32 while RouteExt is provided separately.
		if routeExt > 0 && route40 <= 0xffffffff {
			route40 = ((uint64(routeExt) & 0xff) << 32) | (route40 & 0xffffffff)
		}
		route40 &= 0xffffffffff
		out = append(out, ncLinkCandidate{
			RemoteIP:     strings.TrimSpace(ip),
			RemotePort:   port,
			TunnelID:     uint32(toInt(m["TunnelId"])),
			LinkID:       uint32(toInt(m["LinkId"])),
			IsTCP:        toBool(m["IsTcp"]),
			Name:         name,
			RouteExt:     uint8((route40 >> 32) & 0xff),
			RouteLabel:   uint32(route40 & 0xffffffff),
			RouteLabel40: route40,
		})
	}
	return out
}

func (s *supervisor) handshakeNC(payload map[string]any) error {
	nelRaw := s.lastNELRaw
	derivedNELRoute, ok := deriveRouteLabelFromNELRaw(nelRaw)
	if !ok {
		return fmt.Errorf("nc glx handshake: failed to derive RouteLabel from NEL: %q", nelRaw)
	}

	links := parseNCLinks(payload)
	if len(links) == 0 {
		return errors.New("nc glx handshake: no valid links")
	}

	for i := range links {
		route40 := selectRouteLabelForTunnel(payload, int(links[i].TunnelID), derivedNELRoute)
		route40 &= 0xffffffffff
		links[i].RouteExt = uint8((route40 >> 32) & 0xff)
		links[i].RouteLabel = uint32(route40 & 0xffffffff)
		links[i].RouteLabel40 = route40
	}
	transportMode := s.cfg.glxTransport
	if transportMode == "" {
		transportMode = glxTransportTCP
	}
	// P1 minimal: use first valid link.
	link := links[0]
	if transportMode == glxTransportTCP {
		// Handshake control packets are still sent via UDP in current NC interop.
		// TCP/UDP here controls core data-plane rendering, not ctrl handshake transport.
		link.IsTCP = true
	} else if transportMode == glxTransportUDP {
		link.IsTCP = false
	}
	if link.IsTCP {
		hostInfof("glx transport=tcp requested; handshake ctrl channel remains udp for compatibility link=%d tunnel=%d", link.LinkID, link.TunnelID)
	}
	if link.TunnelID == 0 || link.LinkID == 0 {
		return fmt.Errorf("nc glx handshake: invalid tunnel/link id tunnel=%d link=%d", link.TunnelID, link.LinkID)
	}
	err := s.glxHandshakeUDP(link)
	if err != nil {
		if s.dataPlane != nil {
			s.dataPlane.SetActiveLink(nil)
		}
		return err
	}
	if s.dataPlane != nil {
		s.dataPlane.SetActiveLink(&link)
	}
	return nil
}

func selectRouteLabelForTunnel(payload map[string]any, tunnelID int, fallback uint64) uint64 {
	if tunnelID == 0 {
		return fallback & 0xffffffffff
	}
	// Acceleration-mode primary source: Links[].RouteLabel
	for _, l := range parseNCLinks(payload) {
		if int(l.TunnelID) != tunnelID {
			continue
		}
		route40 := ((uint64(l.RouteExt) << 32) | uint64(l.RouteLabel)) & 0xffffffffff
		if route40 != 0 && route40 != glxRouteLabelInvalid {
			return route40
		}
	}
	fwdItems := extractConfigObjectsByKeys(payload, "EdgeRouteLabelFwdEntry", "edgeRouteLabelFwdEntry", "EdgeRouteLabelFwdEntrys", "edgeRouteLabelFwdEntrys")
	if len(fwdItems) == 0 {
		return fallback & 0xffffffffff
	}

	// Prefer default label for this tunnel.
	if rl, ok := findDefaultLabelForTunnel(fwdItems, tunnelID); ok {
		return rl & 0xffffffffff
	}
	// Fallback: first matched label that references this tunnel.
	for _, item := range fwdItems {
		route40, ok := parseRouteLabelAny(item["RouteLabel"])
		if !ok {
			route40, ok = parseRouteLabelAny(item["routeLabel"])
		}
		if !ok {
			continue
		}
		nh := item["NexthopTunnels"]
		if nh == nil {
			nh = item["nexthopTunnels"]
		}
		arr, ok := nh.([]any)
		if !ok {
			continue
		}
		for _, one := range arr {
			m, ok := one.(map[string]any)
			if !ok {
				continue
			}
			tid := toInt(m["TunnelId"])
			if tid == 0 {
				tid = toInt(m["tunnelId"])
			}
			if tid == tunnelID {
				return route40 & 0xffffffffff
			}
		}
	}
	return fallback & 0xffffffffff
}

func (s *supervisor) glxHandshakeUDP(link ncLinkCandidate) error {
	debug := glxHandshakeDebug{
		GeneratedAt: time.Now().Format(time.RFC3339),
		Remote:      fmt.Sprintf("%s:%d", link.RemoteIP, link.RemotePort),
		TunnelID:    link.TunnelID,
		LinkID:      link.LinkID,
		Steps:       make([]glxDebugStep, 0, 32),
	}
	defer func() {
		summarizeGLXHandshakeDebug(&debug)
	}()

	raddr, err := net.ResolveUDPAddr("udp", fmt.Sprintf("%s:%d", link.RemoteIP, link.RemotePort))
	if err != nil {
		debug.Error = fmt.Sprintf("resolve addr: %v", err)
		return fmt.Errorf("nc glx handshake resolve addr: %w", err)
	}
	rawConn, err := physicalnet.DialContext(context.Background(), "udp", raddr.String(), 3*time.Second, 30*time.Second)
	if err != nil {
		debug.Error = fmt.Sprintf("dial udp: %v", err)
		return fmt.Errorf("nc glx handshake dial udp: %w", err)
	}
	conn, ok := rawConn.(*net.UDPConn)
	if !ok {
		_ = rawConn.Close()
		return fmt.Errorf("nc glx handshake dial udp: unexpected connection type %T", rawConn)
	}
	logPhysicalBypassConn("glx-handshake", conn)
	defer conn.Close()

	opaque := rand.Uint32()
	cfgVersion := uint32(time.Now().Unix())
	seq := uint16(time.Now().UnixNano() & 0xffff)
	baseFlowID := uint32(1)
	hdrSeq := uint32(time.Now().UnixMilli() & 0xffffffff)

	portAck, err := glxSendAndWaitPortRegister(conn, link.LinkID, link.TunnelID, opaque, seq, link.RouteLabel40, baseFlowID, hdrSeq, &debug)
	if err != nil {
		conn.Close()
		debug.Error = fmt.Sprintf("port-register: %v", err)
		return fmt.Errorf("nc glx handshake port-register: %w", err)
	}
	if !portAck {
		conn.Close()
		debug.Error = "port-register: no ack"
		return errors.New("nc glx handshake port-register: no ack")
	}
	hdrSeq++

	cfgAck, err := glxSendAndWaitLinkConfig(conn, link.LinkID, cfgVersion, baseFlowID, hdrSeq, &debug)
	if err != nil {
		conn.Close()
		debug.Error = fmt.Sprintf("link-config: %v", err)
		return fmt.Errorf("nc glx handshake link-config: %w", err)
	}
	if !cfgAck {
		conn.Close()
		debug.Error = "link-config: no ack"
		return errors.New("nc glx handshake link-config: no ack")
	}
	hdrSeq++

	tsAck, tsReply, err := glxSendAndWaitTimeSync(conn, link.LinkID, 0, baseFlowID, hdrSeq, &debug)
	if err != nil {
		conn.Close()
		debug.Error = fmt.Sprintf("time-sync: %v", err)
		return fmt.Errorf("nc glx handshake time-sync: %w", err)
	}
	if !tsAck {
		conn.Close()
		debug.Error = "time-sync: no ack"
		return errors.New("nc glx handshake time-sync: no ack")
	}
	hdrSeq++
	tnAck, err := glxSendAndWaitTimeNotify(conn, link.LinkID, 0, tsReply, baseFlowID, hdrSeq, s.cfg.glxStrictTimeNotifyAck, &debug)
	if err != nil {
		conn.Close()
		debug.Error = fmt.Sprintf("time-notify: %v", err)
		return fmt.Errorf("nc glx handshake time-notify: %w", err)
	}
	if !tnAck {
		conn.Close()
		debug.Error = "time-notify: no ack"
		return errors.New("nc glx handshake time-notify: no ack")
	}
	debug.Success = true

	hostInfof("GLX handshake completed link=%d; closing host probe session so core owns GLX/BFD", link.LinkID)

	return nil
}

func glxSendAndWaitPortRegister(conn *net.UDPConn, linkID, tunnelID, opaque uint32, seq uint16, routeLabel40 uint64, flowID, pktSeq uint32, debug *glxHandshakeDebug) (bool, error) {
	h := glxHeader{FlagsRsvCt: glxCtrlPortRegister, DstLinkID: linkID, FlowID: flowID, Timestamp: uint32(time.Now().UnixMilli()), PktSeq: pktSeq}
	h.setMagicVer(glxHeaderVer0)
	h.setCBit(1)
	msg := glxCtrlPortReg{
		TunnelID:   tunnelID,
		Opaque:     opaque,
		RouteLabel: routeLabel40 & 0xffffffffff,
		Seq:        seq,
	}
	packet := make([]byte, h.size()+msg.size())
	if err := h.encode(packet[:h.size()]); err != nil {
		return false, err
	}
	if err := msg.encode(packet[h.size():]); err != nil {
		return false, err
	}
	return glxWriteAndWait("port-register", conn, packet, h, debug, func(hdr glxHeader, body []byte) bool {
		if !hdr.magicOK() || !hdr.cBit() || hdr.FlagsRsvCt != glxCtrlPortRegister || hdr.DstLinkID != linkID {
			return false
		}
		var ack glxCtrlPortReg
		if err := ack.decode(body); err != nil {
			return false
		}
		return ack.isAck()
	})
}

func glxSendAndWaitLinkConfig(conn *net.UDPConn, linkID, cfgVersion, flowID, pktSeq uint32, debug *glxHandshakeDebug) (bool, error) {
	h := glxHeader{FlagsRsvCt: glxCtrlLinkConfig, DstLinkID: linkID, FlowID: flowID, Timestamp: uint32(time.Now().UnixMilli()), PktSeq: pktSeq}
	h.setMagicVer(glxHeaderVer0)
	h.setCBit(1)
	// Align with obcSdwan3: include qos-level + flags(ignore-bfd) options.
	opts := make([]byte, 0, 9)
	// option 0: qos level (1 byte)
	opts = append(opts, 0x00, 0x00, 0x01, 0x00)
	// option 1: flags (2 bytes)
	opts = append(opts, 0x01, 0x00, 0x02, 0x00, 0x01)
	msg := glxCtrlLinkCfg{CfgVersion: cfgVersion, OptsLength: uint16(len(opts)), Opts: opts}
	packet := make([]byte, h.size()+msg.size()+len(opts))
	if err := h.encode(packet[:h.size()]); err != nil {
		return false, err
	}
	if err := msg.encode(packet[h.size():]); err != nil {
		return false, err
	}
	return glxWriteAndWait("link-config", conn, packet, h, debug, func(hdr glxHeader, body []byte) bool {
		if !hdr.magicOK() || !hdr.cBit() || hdr.FlagsRsvCt != glxCtrlLinkConfig || hdr.DstLinkID != linkID {
			return false
		}
		var ack glxCtrlLinkCfg
		if err := ack.decode(body); err != nil {
			return false
		}
		return ack.isAck()
	})
}

func glxSendAndWaitTimeSync(conn *net.UDPConn, linkID uint32, round uint8, flowID, pktSeq uint32, debug *glxHandshakeDebug) (bool, *glxCtrlTimeSyncMsg, error) {
	h := glxHeader{FlagsRsvCt: glxCtrlTimeSync, DstLinkID: linkID, FlowID: flowID, Timestamp: uint32(time.Now().UnixMilli()), PktSeq: pktSeq}
	h.setMagicVer(glxHeaderVer0)
	h.setCBit(1)
	now := uint64(time.Now().UnixMilli())
	msg := glxCtrlTimeSyncMsg{
		TimeEpochIndex: round & 0x0f,
		ActiveTxTime:   now,
	}
	packet := make([]byte, h.size()+msg.size())
	if err := h.encode(packet[:h.size()]); err != nil {
		return false, nil, err
	}
	if err := msg.encode(packet[h.size():]); err != nil {
		return false, nil, err
	}
	var ackOut *glxCtrlTimeSyncMsg
	ok, err := glxWriteAndWait("time-sync", conn, packet, h, debug, func(hdr glxHeader, body []byte) bool {
		if isNCSessionControlSignal(hdr, linkID) {
			// NC may emit session-control signal while completing timesync stage.
			ackOut = &glxCtrlTimeSyncMsg{VerFlags: glxTimeSyncAckBit}
			return true
		}
		// NC in current env may reply with control-header flags/flow-id values
		// that are not a strict mirror of request. For TimeSync we match by
		// protocol type + link, then verify payload ACK bit.
		if !hdr.magicOK() || hdr.FlagsRsvCt != glxCtrlTimeSync || hdr.DstLinkID != linkID {
			return false
		}
		var ack glxCtrlTimeSyncMsg
		if err := ack.decode(body); err != nil {
			return false
		}
		tmp := ack
		ackOut = &tmp
		return ack.isAck()
	})
	return ok, ackOut, err
}

func glxSendAndWaitTimeNotify(conn *net.UDPConn, linkID uint32, round uint8, syncAck *glxCtrlTimeSyncMsg, flowID, pktSeq uint32, _ bool, debug *glxHandshakeDebug) (bool, error) {
	h := glxHeader{FlagsRsvCt: glxCtrlTimeNotify, DstLinkID: linkID, FlowID: flowID, Timestamp: uint32(time.Now().UnixMilli()), PktSeq: pktSeq}
	h.setMagicVer(glxHeaderVer0)
	h.setCBit(1)
	now := uint64(time.Now().UnixMilli())
	msg := glxCtrlTimeNotifyMsg{
		TimeBase: now,
		TimeDiff: 0,
	}
	msg.setRound(round)
	if syncAck != nil {
		msg.TimeBase = syncAck.ActiveTxTime
		msg.setEpoch((syncAck.TimeEpochIndex >> 4) & 0x0f)
		msg.setRound(syncAck.TimeEpochIndex & 0x0f)
	}
	packet := make([]byte, h.size()+msg.size())
	if err := h.encode(packet[:h.size()]); err != nil {
		return false, err
	}
	if err := msg.encode(packet[h.size():]); err != nil {
		return false, err
	}
	return glxWriteAndWait("time-notify", conn, packet, h, debug, func(hdr glxHeader, body []byte) bool {
		if isNCSessionControlSignal(hdr, linkID) {
			return true
		}
		// Keep strict message-type matching for TimeNotify, but do not require
		// cBit/flow-id mirror because NC may normalize them.
		if !hdr.magicOK() || hdr.FlagsRsvCt != glxCtrlTimeNotify || hdr.DstLinkID != linkID {
			return false
		}
		var ack glxCtrlTimeNotifyMsg
		if err := ack.decode(body); err != nil {
			return false
		}
		return ack.isAck()
	})
}

func isNCSessionControlSignal(hdr glxHeader, linkID uint32) bool {
	// Observed NC signal frame:
	// magic=0x8587, verFlags=0x10, ct=0x00, dstLinkId=<link>, flowId=0xffffffff.
	return hdr.magicOK() &&
		hdr.DstLinkID == linkID &&
		hdr.VerFlags == 0x10 &&
		hdr.FlagsRsvCt == 0x00 &&
		hdr.FlowID == 0xffffffff
}

func glxWriteAndWait(stepName string, conn *net.UDPConn, packet []byte, sentHdr glxHeader, debug *glxHandshakeDebug, matcher func(glxHeader, []byte) bool) (bool, error) {
	tries := 6
	buf := make([]byte, 2048)
	for i := 0; i < tries; i++ {
		if err := conn.SetWriteDeadline(time.Now().Add(1200 * time.Millisecond)); err != nil {
			debug.Steps = append(debug.Steps, glxDebugStep{
				Step: stepName,
				Try:  i + 1,
				Note: "set write deadline failed: " + err.Error(),
			})
			return false, err
		}
		if _, err := conn.Write(packet); err != nil {
			debug.Steps = append(debug.Steps, glxDebugStep{
				Step: stepName,
				Try:  i + 1,
				Note: "udp write failed: " + err.Error(),
			})
			return false, err
		}
		sentAt := time.Now()

		readUntil := time.Now().Add(1200 * time.Millisecond)
		matched := false
		for {
			remain := time.Until(readUntil)
			if remain <= 0 {
				break
			}
			if err := conn.SetReadDeadline(time.Now().Add(remain)); err != nil {
				return false, err
			}
			n, _, err := conn.ReadFromUDP(buf)
			step := glxDebugStep{
				Step:       stepName,
				Try:        i + 1,
				SentAtMs:   sentAt.UnixMilli(),
				SentHex:    hex.EncodeToString(packet),
				SentType:   sentHdr.FlagsRsvCt,
				SentLinkID: sentHdr.DstLinkID,
				SentFlowID: sentHdr.FlowID,
				SentTs:     sentHdr.Timestamp,
				SentSeq:    sentHdr.PktSeq,
			}
			if err != nil {
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					step.Note = "timeout waiting ack"
					debug.Steps = append(debug.Steps, step)
					break
				}
				step.Note = "read failed: " + err.Error()
				debug.Steps = append(debug.Steps, step)
				return false, err
			}
			step.RecvHex = hex.EncodeToString(buf[:n])
			step.RecvAtMs = time.Now().UnixMilli()
			step.RTTMs = step.RecvAtMs - step.SentAtMs
			if n < 24 {
				step.Note = "recv too short"
				debug.Steps = append(debug.Steps, step)
				continue
			}
			var hdr glxHeader
			if err := hdr.decode(buf[:24]); err != nil {
				step.Note = "header decode failed: " + err.Error()
				debug.Steps = append(debug.Steps, step)
				continue
			}
			step.RecvType = hdr.FlagsRsvCt
			step.RecvVerFlags = hdr.VerFlags
			step.RecvLinkID = hdr.DstLinkID
			step.RecvFlowID = hdr.FlowID
			step.RecvTs = hdr.Timestamp
			step.RecvSeq = hdr.PktSeq
			body := buf[24:n]
			if matcher(hdr, body) {
				step.Matched = true
				step.Note = "matched ack"
				debug.Steps = append(debug.Steps, step)
				matched = true
				break
			}
			step.Note = "recv packet not matched"
			debug.Steps = append(debug.Steps, step)
		}
		if matched {
			return true, nil
		}
	}
	return false, nil
}

func summarizeGLXHandshakeDebug(debug *glxHandshakeDebug) {
	if debug == nil {
		return
	}
	var tx, rx, ack int
	var rttSum int64
	for _, st := range debug.Steps {
		if st.SentAtMs > 0 {
			tx++
		}
		if st.RecvAtMs > 0 {
			rx++
		}
		if st.Matched && st.RTTMs > 0 {
			ack++
			rttSum += st.RTTMs
		}
	}
	debug.UDPTxCount = tx
	debug.UDPRxCount = rx
	debug.AckCount = ack
	if ack > 0 {
		debug.AckRTTAvgMs = rttSum / int64(ack)
	}

	if debug.Success {
		hostInfof("GLX handshake SUCCESS remote=%s tunnel=%d link=%d tx=%d rx=%d ack=%d rttAvg=%dms",
			debug.Remote, debug.TunnelID, debug.LinkID, debug.UDPTxCount, debug.UDPRxCount, debug.AckCount, debug.AckRTTAvgMs)
	} else {
		hostWarnf("GLX handshake FAILED remote=%s tunnel=%d link=%d error=%s",
			debug.Remote, debug.TunnelID, debug.LinkID, debug.Error)
	}
}
