package main

import (
	"encoding/binary"
	"net"
	"time"
)

const (
	DATA_KA_INTERVAL   = 1 * time.Second
	PORT_REG_INTERVAL  = 3 * time.Second
	TIME_SYNC_INTERVAL = 200 * time.Millisecond
)

func (s *glxLinkSession) StartKeepAliveLoops() {
	s.Wg.Add(3)
	go s.recvLoop()
	go s.portRegLoop()
	go s.dataKaLoop()
}

func (s *glxLinkSession) portRegLoop() {
	defer s.Wg.Done()
	ticker := time.NewTicker(PORT_REG_INTERVAL)
	defer ticker.Stop()

	seq := uint16(time.Now().UnixNano() & 0xffff)

	for !s.Exit.Load() {
		select {
		case <-ticker.C:
			switch s.GetState() {
			case GLX_LINK_STATE_INIT:
				s.SetState(GLX_LINK_STATE_REGISTERING)
				fallthrough
			case GLX_LINK_STATE_REGISTERING, GLX_LINK_STATE_ACTIVE:
				s.sendPortRegister(seq)
				seq++
			}
		}
	}
}

func (s *glxLinkSession) dataKaLoop() {
	defer s.Wg.Done()
	ticker := time.NewTicker(DATA_KA_INTERVAL)
	defer ticker.Stop()

	for !s.Exit.Load() {
		select {
		case <-ticker.C:
			if s.GetState() == GLX_LINK_STATE_ACTIVE {
				s.sendDataKa()
			}
		}
	}
}

func buildIPv4UDPBFDPacket(srcPort, dstPort uint16, bfdPayload []byte) []byte {
	udpLen := 8 + len(bfdPayload)
	totalLen := 20 + udpLen
	packet := make([]byte, totalLen)

	packet[0] = 0x45
	packet[1] = 0
	binary.BigEndian.PutUint16(packet[2:4], uint16(totalLen))
	packet[8] = 64
	packet[9] = 17

	copy(packet[12:16], []byte{10, 0, 0, 1})
	copy(packet[16:20], []byte{10, 0, 0, 2})

	binary.BigEndian.PutUint16(packet[20:22], srcPort)
	binary.BigEndian.PutUint16(packet[22:24], dstPort)
	binary.BigEndian.PutUint16(packet[24:26], uint16(udpLen))
	copy(packet[28:], bfdPayload)

	binary.BigEndian.PutUint16(packet[10:12], checksum16(packet[:20]))
	binary.BigEndian.PutUint16(packet[26:28], udpChecksumIPv4(packet, 20))

	return packet
}

func (s *glxLinkSession) sendPortRegister(seq uint16) {
	h := glxHeader{}
	h.setMagicVer(glxHeaderVer0)
	h.setCBit(1)
	h.FlagsRsvCt = glxCtrlPortRegister
	h.DstLinkID = s.LinkID
	h.Timestamp = uint32(time.Now().UnixMilli())
	h.PktSeq = uint32(seq)

	msg := glxCtrlPortReg{
		TunnelID:   s.TunnelID,
		Opaque:     s.CfgVer.Load(),
		RouteLabel: s.RouteLabel40 & 0xffffffffff,
		Seq:        seq,
	}

	packet := make([]byte, h.size()+msg.size())
	_ = h.encode(packet[:h.size()])
	_ = msg.encode(packet[h.size():])

	s.UDPConn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	n, err := s.UDPConn.Write(packet)
	if err != nil {
		hostWarnf("glx link=%d portReg send failed: %v", s.LinkID, err)
	} else if n > 0 {
		hostDebugf("glx link=%d sent portReg seq=%d bytes=%d", s.LinkID, seq, n)
	}
}

func (s *glxLinkSession) sendDataKa() {
	h := glxHeader{}
	h.setMagicVer(glxHeaderVer0)
	h.FlagsRsvCt = glxCtrlPortRegister
	h.DstLinkID = s.LinkID
	h.Timestamp = uint32(time.Now().UnixMilli())
	h.PktSeq = s.NextSeq()

	n := h.size()
	if err := h.encode(s.sndBuf[:n]); err != nil {
		return
	}

	s.UDPConn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	written, err := s.UDPConn.Write(s.sndBuf[:n])
	if err != nil {
		return
	}
	if written > 0 {
		hostDebugf("glx link=%d sent dataKa bytes=%d", s.LinkID, written)
	}
}

func (s *glxLinkSession) recvLoop() {
	defer s.Wg.Done()

	for !s.Exit.Load() {
		s.UDPConn.SetReadDeadline(time.Now().Add(1 * time.Second))
		n, err := s.UDPConn.Read(s.rcvBuf)
		if err != nil {
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				continue
			}
			s.SetState(GLX_LINK_STATE_DEAD)
			break
		}

		s.processPacket(s.rcvBuf[:n])
	}
}

func (s *glxLinkSession) processPacket(buf []byte) {
	if len(buf) < 24 {
		return
	}

	h := &glxHeader{}
	if err := h.decode(buf); err != nil {
		return
	}

	if !h.magicOK() {
		return
	}

	s.UpdateLastRecvAny()

	if h.dBit() {
		s.handleDataPacket(h, buf)
		return
	}

	if !h.cBit() {
		return
	}

	if h.FlagsRsvCt == glxCtrlLegacyPayload || h.FlagsRsvCt == glxCtrlPortRegister || h.FlagsRsvCt == glxCtrlLinkConfig || h.FlagsRsvCt == glxCtrlLinkQuality {
	}

	switch h.FlagsRsvCt {
	case glxCtrlLegacyPayload:
		s.handleLegacyCtrlPayload(h, buf[24:])
	case glxCtrlPortRegister:
		s.handlePortRegisterResp(buf[24:])
	case glxCtrlTimeSync:
		s.handleTimeSyncCtrl(h, buf[24:])
	case glxCtrlTimeNotify:
		s.handleTimeNotifyCtrl(h, buf[24:])
	case glxCtrlLinkConfig:
		s.handleLinkConfigCtrl(h, buf[24:])
	case glxCtrlLinkQuality:
		s.handleLinkQualityCtrl(h, buf[24:])
	}
}

func (s *glxLinkSession) handleDataPacket(h *glxHeader, buf []byte) {
	return
}

func (s *glxLinkSession) handleTunnelProbeBFD(payload []byte) {
	return
}

func (s *glxLinkSession) buildTunnelBfdReplyPacket(packet []byte) ([]byte, bool) {
	if len(packet) < 28 || packet[0]>>4 != 4 {
		return nil, false
	}
	ihl := int(packet[0]&0x0f) * 4
	if ihl < 20 || len(packet) < ihl+8 || packet[9] != 17 {
		return nil, false
	}
	udpStart := ihl
	srcPort := binary.BigEndian.Uint16(packet[udpStart : udpStart+2])
	dstPort := binary.BigEndian.Uint16(packet[udpStart+2 : udpStart+4])
	if srcPort != glxBFDPort && dstPort != glxBFDPort {
		return nil, false
	}
	udpLen := int(binary.BigEndian.Uint16(packet[udpStart+4 : udpStart+6]))
	if udpLen < 8+(&glxBFDHeader{}).size() || len(packet) < udpStart+udpLen {
		return nil, false
	}
	bfdStart := udpStart + 8
	bfd := &glxBFDHeader{}
	if err := bfd.decode(packet[bfdStart : bfdStart+(&glxBFDHeader{}).size()]); err != nil {
		return nil, false
	}
	if !s.applyTunnelBFDPeerState(bfd) {
		return nil, false
	}

	out := append([]byte(nil), packet...)
	copy(out[12:16], packet[16:20])
	copy(out[16:20], packet[12:16])
	binary.BigEndian.PutUint16(out[udpStart:udpStart+2], dstPort)
	binary.BigEndian.PutUint16(out[udpStart+2:udpStart+4], srcPort)
	bfd.State = s.GetBfdTunnelState()
	bfd.YourDiscriminator = bfd.MyDiscriminator
	bfd.MyDiscriminator = s.BfdDiscriminatorTun
	bfd.DesiredMinTxInterval = glxBFDDesiredMinTxIntervalTunUS
	bfd.RequiredMinRxInterval = glxBFDRequiredMinRxIntervalTunUS
	if bfd.DetectMult == 0 {
		bfd.DetectMult = glxBFDDetectMultDefault
	}
	if err := bfd.encode(out[bfdStart : bfdStart+int(bfd.Length)]); err != nil {
		return nil, false
	}

	out[10] = 0
	out[11] = 0
	out[udpStart+6] = 0
	out[udpStart+7] = 0
	binary.BigEndian.PutUint16(out[10:12], checksum16(out[:ihl]))
	binary.BigEndian.PutUint16(out[udpStart+6:udpStart+8], udpChecksumIPv4(out, ihl))
	return out, true
}

func (s *glxLinkSession) sendTunnelBfdReply(body []byte) error {
	return nil
}

func (s *glxLinkSession) applyTunnelBFDPeerState(bfd *glxBFDHeader) bool {
	return false
}

func (s *glxLinkSession) handleLegacyCtrlPayload(h *glxHeader, body []byte) {
	return
}

func (s *glxLinkSession) handlePortRegisterResp(body []byte) {
	if len(body) < 24 {
		return
	}

	msg := &glxCtrlPortReg{}
	if err := msg.decode(body); err != nil {
		return
	}

	if msg.isAck() && s.GetState() == GLX_LINK_STATE_REGISTERING {
		s.SetState(GLX_LINK_STATE_ACTIVE)
		hostInfof("glx link=%d registered successfully", s.LinkID)
	}
}

func (s *glxLinkSession) handleTimeSyncCtrl(h *glxHeader, body []byte) {
	msg := &glxCtrlTimeSyncMsg{}
	if err := msg.decode(body); err != nil {
		return
	}
	if msg.isAck() {
		return
	}
	now := uint64(time.Now().UnixMilli())
	if msg.ActiveTxTime == 0 {
		msg.ActiveTxTime = now
	}
	msg.ActiveRxTime = now
	if msg.PassiveRxTime == 0 {
		msg.PassiveRxTime = msg.ActiveTxTime
	}
	msg.PassiveTxTime = uint64(time.Now().UnixMilli())
	msg.VerFlags |= glxTimeSyncAckBit
	reply := make([]byte, msg.size())
	if err := msg.encode(reply); err != nil {
		return
	}
	_ = s.sendCtrlReply(glxCtrlTimeSync, h.FlowID, reply)
}

func (s *glxLinkSession) handleTimeNotifyCtrl(h *glxHeader, body []byte) {
	msg := &glxCtrlTimeNotifyMsg{}
	if err := msg.decode(body); err != nil {
		return
	}
	if msg.isAck() {
		return
	}
	msg.VerFlags |= glxTimeNotifyAckBit
	reply := make([]byte, msg.size())
	if err := msg.encode(reply); err != nil {
		return
	}
	_ = s.sendCtrlReply(glxCtrlTimeNotify, h.FlowID, reply)
}

func (s *glxLinkSession) handleLinkConfigCtrl(h *glxHeader, body []byte) {
	msg := &glxCtrlLinkCfg{}
	if err := msg.decode(body); err != nil {
		return
	}
	if msg.isAck() {
		return
	}
	msg.VerFlags |= glxLinkConfigAckBit
	reply := make([]byte, msg.size()+int(msg.OptsLength))
	if err := msg.encode(reply); err != nil {
		return
	}
	_ = s.sendCtrlReply(glxCtrlLinkConfig, h.FlowID, reply)
}

func (s *glxLinkSession) handleLinkQualityCtrl(_ *glxHeader, body []byte) {
	// ct=4 is notify-only; decode is intentionally minimal for recognition.
	if len(body) < 20 {
		return
	}
	hostDebugf("glx link=%d recv link-quality notify bytes=%d", s.LinkID, len(body))
}

func (s *glxLinkSession) sendCtrlReply(ct uint8, flowID uint32, body []byte) error {
	h := glxHeader{}
	h.setMagicVer(glxHeaderVer0)
	h.setCBit(1)
	h.FlagsRsvCt = ct
	h.DstLinkID = s.LinkID
	h.FlowID = flowID
	h.Timestamp = uint32(time.Now().UnixMilli())
	h.PktSeq = s.NextSeq()

	packet := make([]byte, h.size()+len(body))
	if err := h.encode(packet[:h.size()]); err != nil {
		return err
	}
	copy(packet[h.size():], body)

	s.UDPConn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, err := s.UDPConn.Write(packet)
	return err
}

func (s *glxLinkSession) buildLegacyBfdReplyPacket(packet []byte) ([]byte, bool) {
	if len(packet) < 28 || packet[0]>>4 != 4 {
		return nil, false
	}
	ihl := int(packet[0]&0x0f) * 4
	if ihl < 20 || len(packet) < ihl+8 || packet[9] != 17 {
		return nil, false
	}
	udpStart := ihl
	srcPort := binary.BigEndian.Uint16(packet[udpStart : udpStart+2])
	dstPort := binary.BigEndian.Uint16(packet[udpStart+2 : udpStart+4])
	if srcPort != glxBFDPort && dstPort != glxBFDPort {
		return nil, false
	}
	udpLen := int(binary.BigEndian.Uint16(packet[udpStart+4 : udpStart+6]))
	if udpLen < 8+(&glxBFDHeader{}).size() || len(packet) < udpStart+udpLen {
		return nil, false
	}
	bfdStart := udpStart + 8
	bfd := &glxBFDHeader{}
	if err := bfd.decode(packet[bfdStart : bfdStart+(&glxBFDHeader{}).size()]); err != nil {
		return nil, false
	}
	if !s.applyLinkBFDPeerState(bfd) {
		return nil, false
	}

	out := append([]byte(nil), packet...)
	copy(out[12:16], packet[16:20])
	copy(out[16:20], packet[12:16])
	binary.BigEndian.PutUint16(out[udpStart:udpStart+2], dstPort)
	binary.BigEndian.PutUint16(out[udpStart+2:udpStart+4], srcPort)
	bfd.State = s.GetBfdState()
	bfd.YourDiscriminator = bfd.MyDiscriminator
	bfd.MyDiscriminator = s.BfdDiscriminator
	bfd.DesiredMinTxInterval = glxBFDDesiredMinTxIntervalUS
	bfd.RequiredMinRxInterval = glxBFDRequiredMinRxIntervalUS
	if bfd.DetectMult == 0 {
		bfd.DetectMult = glxBFDDetectMultDefault
	}
	if err := bfd.encode(out[bfdStart : bfdStart+int(bfd.Length)]); err != nil {
		return nil, false
	}

	out[10] = 0
	out[11] = 0
	out[udpStart+6] = 0
	out[udpStart+7] = 0
	binary.BigEndian.PutUint16(out[10:12], checksum16(out[:ihl]))
	binary.BigEndian.PutUint16(out[udpStart+6:udpStart+8], udpChecksumIPv4(out, ihl))
	return out, true
}

func (s *glxLinkSession) applyLinkBFDPeerState(bfd *glxBFDHeader) bool {
	prev := s.GetBfdState()
	next, ok := nextBFDState(prev, bfd.State)
	if !ok {
		return false
	}
	if bfd.DetectMult != 0 {
		s.DetectMult.Store(uint32(bfd.DetectMult))
	}
	if bfd.DesiredMinTxInterval > glxBFDDesiredMinTxIntervalUS {
		s.DesiredMinTxInterval.Store(bfd.DesiredMinTxInterval)
	} else {
		s.DesiredMinTxInterval.Store(glxBFDDesiredMinTxIntervalUS)
	}
	s.UpdateLastRecvLinkBFD()
	s.SetBfdState(next)
	if next != prev {
		hostDebugf("glx link=%d bfd state %s -> %s peer=%s detect=%d minTxUs=%d myDisc=%d yourDisc=%d",
			s.LinkID, glxBFDStateDesc(prev), glxBFDStateDesc(next), glxBFDStateDesc(bfd.State), bfd.DetectMult, bfd.DesiredMinTxInterval, s.BfdDiscriminator, bfd.MyDiscriminator)
	}
	if next == BFD_STATE_UP && s.GetState() != GLX_LINK_STATE_ACTIVE {
		hostDebugf("glx link=%d bfd reached UP while link state=%d", s.LinkID, s.GetState())
	}
	return true
}

func nextBFDState(current uint8, peer uint8) (uint8, bool) {
	switch current {
	case BFD_STATE_DOWN:
		switch peer {
		case BFD_STATE_DOWN, BFD_STATE_INIT, BFD_STATE_UP:
			return BFD_STATE_INIT, true
		default:
			return current, false
		}
	case BFD_STATE_INIT:
		switch peer {
		case BFD_STATE_DOWN:
			return BFD_STATE_INIT, true
		case BFD_STATE_INIT:
			return BFD_STATE_UP, true
		case BFD_STATE_UP:
			return BFD_STATE_UP, true
		default:
			return current, false
		}
	case BFD_STATE_UP:
		if peer == BFD_STATE_DOWN {
			return BFD_STATE_DOWN, true
		}
		return BFD_STATE_UP, true
	default:
		return current, false
	}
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
