package outbound

import (
	"encoding/binary"
	"net"
	"testing"
	"time"
)

func TestGLXNextBFDState(t *testing.T) {
	tests := []struct {
		name    string
		current uint8
		peer    uint8
		want    uint8
		ok      bool
	}{
		{name: "down_to_init", current: glxBFDStateDown, peer: glxBFDStateDown, want: glxBFDStateInit, ok: true},
		{name: "down_with_peer_up_stays_down", current: glxBFDStateDown, peer: glxBFDStateUp, want: glxBFDStateDown, ok: true},
		{name: "init_with_peer_init_stays_init", current: glxBFDStateInit, peer: glxBFDStateInit, want: glxBFDStateInit, ok: true},
		{name: "init_to_up", current: glxBFDStateInit, peer: glxBFDStateUp, want: glxBFDStateUp, ok: true},
		{name: "up_with_peer_down_back_to_init", current: glxBFDStateUp, peer: glxBFDStateDown, want: glxBFDStateInit, ok: true},
		{name: "up_stays_up", current: glxBFDStateUp, peer: glxBFDStateUp, want: glxBFDStateUp, ok: true},
		{name: "admin_down_rejected", current: glxBFDStateDown, peer: glxBFDStateAdminDown, want: glxBFDStateDown, ok: false},
	}
	for _, tc := range tests {
		got, ok := glxNextBFDState(tc.current, tc.peer)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("%s: got=(%d,%t) want=(%d,%t)", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

func TestBuildBFDReplyPacketRewritesLinkFields(t *testing.T) {
	s := &glxSession{remoteAddr: "test"}
	s.bfdLinkState.Store(uint32(glxBFDStateInit))
	s.bfdLinkDisc = 7
	s.bfdLinkDetectMult.Store(uint32(glxBFDDetectMultDefault))
	s.bfdLinkDesiredUS.Store(glxBFDDesiredMinTxIntervalUS)

	in := make([]byte, 20+8+24)
	in[0] = 0x45
	binary.BigEndian.PutUint16(in[2:4], uint16(len(in)))
	in[8] = 64
	in[9] = 17
	copy(in[12:16], net.IPv4(10, 0, 0, 1).To4())
	copy(in[16:20], net.IPv4(10, 0, 0, 2).To4())
	binary.BigEndian.PutUint16(in[10:12], checksum16(in[:20]))
	udpStart := 20
	binary.BigEndian.PutUint16(in[udpStart:udpStart+2], 40000)
	binary.BigEndian.PutUint16(in[udpStart+2:udpStart+4], glxBFDUDPPort)
	binary.BigEndian.PutUint16(in[udpStart+4:udpStart+6], 8+24)
	bfd := &glxBFDHeader{
		Version:               1,
		State:                 glxBFDStateUp,
		DetectMult:            3,
		Length:                24,
		MyDiscriminator:       0x11223344,
		DesiredMinTxInterval:  750000,
		RequiredMinRxInterval: 750000,
	}
	if err := bfd.encode(in[udpStart+8:]); err != nil {
		t.Fatalf("encode bfd: %v", err)
	}
	binary.BigEndian.PutUint16(in[udpStart+6:udpStart+8], udpChecksumIPv4(in, 20))

	out, ok := s.buildBFDReplyPacket(in, false)
	if !ok {
		t.Fatal("expected bfd reply")
	}
	if got := s.getLinkBFDState(); got != glxBFDStateUp {
		t.Fatalf("link bfd state=%d want=%d", got, glxBFDStateUp)
	}
	if got := binary.BigEndian.Uint16(out[udpStart : udpStart+2]); got != 40000 {
		t.Fatalf("reply src port=%d want=40000", got)
	}
	if got := binary.BigEndian.Uint16(out[udpStart+2 : udpStart+4]); got != glxBFDUDPPort {
		t.Fatalf("reply dst port=%d want=%d", got, glxBFDUDPPort)
	}
	var reply glxBFDHeader
	if err := reply.decode(out[udpStart+8:]); err != nil {
		t.Fatalf("decode reply bfd: %v", err)
	}
	if reply.State != glxBFDStateUp {
		t.Fatalf("reply state=%d want=%d", reply.State, glxBFDStateUp)
	}
	if reply.MyDiscriminator != 7 {
		t.Fatalf("reply my disc=%d want=7", reply.MyDiscriminator)
	}
	if reply.YourDiscriminator != 0x11223344 {
		t.Fatalf("reply your disc=0x%x want=0x11223344", reply.YourDiscriminator)
	}
	if reply.DesiredMinTxInterval != glxBFDDesiredMinTxIntervalUS {
		t.Fatalf("reply desiredMinTx=%d want=%d (fixed 500ms)", reply.DesiredMinTxInterval, glxBFDDesiredMinTxIntervalUS)
	}
	if reply.RequiredMinRxInterval != glxBFDRequiredMinRxIntervalUS {
		t.Fatalf("reply requiredMinRx=%d want=%d (fixed 500ms)", reply.RequiredMinRxInterval, glxBFDRequiredMinRxIntervalUS)
	}
	if got := s.bfdLinkPeerDisc.Load(); got != 0x11223344 {
		t.Fatalf("learned link peer disc=0x%x want=0x11223344", got)
	}
	if got := s.bfdLinkLocalIPv4.Load(); got != binary.BigEndian.Uint32(net.IPv4(10, 0, 0, 2).To4()) {
		t.Fatalf("learned link local ipv4=0x%x", got)
	}
	if got := s.bfdLinkPeerIPv4.Load(); got != binary.BigEndian.Uint32(net.IPv4(10, 0, 0, 1).To4()) {
		t.Fatalf("learned link peer ipv4=0x%x", got)
	}
}

func TestBuildBFDProbePacketUsesLearnedPeerFields(t *testing.T) {
	src := binary.BigEndian.Uint32(net.IPv4(192, 0, 2, 2).To4())
	dst := binary.BigEndian.Uint32(net.IPv4(192, 0, 2, 1).To4())
	packet := buildBFDProbePacket(glxBFDStateInit, 0x01020304, 0x11223344, glxBFDDesiredMinTxIntervalUS, glxBFDRequiredMinRxIntervalUS, src, dst)
	if packet == nil {
		t.Fatal("expected bfd probe packet")
	}
	if got := binary.BigEndian.Uint32(packet[12:16]); got != src {
		t.Fatalf("src ipv4=0x%x want=0x%x", got, src)
	}
	if got := binary.BigEndian.Uint32(packet[16:20]); got != dst {
		t.Fatalf("dst ipv4=0x%x want=0x%x", got, dst)
	}
	var bfd glxBFDHeader
	if err := bfd.decode(packet[28:]); err != nil {
		t.Fatalf("decode bfd: %v", err)
	}
	if bfd.State != glxBFDStateInit {
		t.Fatalf("state=%d want=%d", bfd.State, glxBFDStateInit)
	}
	if bfd.MyDiscriminator != 0x01020304 {
		t.Fatalf("my disc=0x%x want=0x01020304", bfd.MyDiscriminator)
	}
	if bfd.YourDiscriminator != 0x11223344 {
		t.Fatalf("your disc=0x%x want=0x11223344", bfd.YourDiscriminator)
	}
}

func TestBuildBFDProbePacketUsesOldLinkDefaults(t *testing.T) {
	packet := buildBFDProbePacket(glxBFDStateInit, 1, 0, glxBFDDesiredMinTxIntervalUS, glxBFDRequiredMinRxIntervalUS, 0, 0)
	if packet == nil {
		t.Fatal("expected bfd probe packet")
	}
	if got := binary.BigEndian.Uint32(packet[12:16]); got != glxBFDLinkActiveIPv4 {
		t.Fatalf("default src ipv4=0x%x want=0x%x", got, glxBFDLinkActiveIPv4)
	}
	if got := binary.BigEndian.Uint32(packet[16:20]); got != glxBFDLinkPassiveIPv4 {
		t.Fatalf("default dst ipv4=0x%x want=0x%x", got, glxBFDLinkPassiveIPv4)
	}
}

func TestAdaptGLXHeaderTimestampUsesStableTimeEpoch(t *testing.T) {
	s := &glxSession{remoteAddr: "test"}
	base := uint64(time.Now().Add(-1500 * time.Millisecond).UnixMilli())
	s.markGLXTimeStable(1, base, 123)

	var h glxHeader24
	if ok := s.adaptGLXHeaderTimestamp(&h); !ok {
		t.Fatal("expected timestamp adaptation")
	}
	if got := h.grpIdxEp & 0x0f; got != 1 {
		t.Fatalf("header epoch=%d want=1", got)
	}
	if h.timestamp < 1000 || h.timestamp > 2500 {
		t.Fatalf("header timestamp=%d outside expected relative range", h.timestamp)
	}
}

func TestNextPktSeqUsesOldLinkSeqOnly(t *testing.T) {
	s := &glxSession{remoteAddr: "test"}
	if got := s.nextPktSeq(); got != 1<<22 {
		t.Fatalf("first pktSeq=0x%x want=0x%x", got, uint32(1<<22))
	}
	s.pktSeqCounter = 1023
	if got := s.nextPktSeq(); got != 0 {
		t.Fatalf("wrapped pktSeq=0x%x want=0", got)
	}
}

func TestApplyPeerBFDStateTunnelReplyUsesTunnelIntervals(t *testing.T) {
	s := &glxSession{remoteAddr: "test"}
	s.bfdTunnelState.Store(uint32(glxBFDStateDown))
	s.bfdTunnelDisc = 11
	s.bfdTunDetectMult.Store(uint32(glxBFDDetectMultDefault))
	s.bfdTunDesiredUS.Store(glxBFDDesiredMinTxIntervalTunUS)

	peer := &glxBFDHeader{
		Version:               1,
		State:                 glxBFDStateDown,
		DetectMult:            3,
		Length:                24,
		MyDiscriminator:       0x55667788,
		DesiredMinTxInterval:  500000,
		RequiredMinRxInterval: 500000,
	}
	reply, ok := s.applyPeerBFDState(peer, true)
	if !ok {
		t.Fatal("expected tunnel bfd reply")
	}
	if got := s.getTunnelBFDState(); got != glxBFDStateInit {
		t.Fatalf("tunnel bfd state=%d want=%d", got, glxBFDStateInit)
	}
	if reply.MyDiscriminator != 11 {
		t.Fatalf("reply my disc=%d want=11", reply.MyDiscriminator)
	}
	if reply.YourDiscriminator != 0x55667788 {
		t.Fatalf("reply your disc=0x%x want=0x55667788", reply.YourDiscriminator)
	}
	if reply.DesiredMinTxInterval != glxBFDDesiredMinTxIntervalTunUS {
		t.Fatalf("reply desiredMinTx=%d want=%d (fixed 1000ms)", reply.DesiredMinTxInterval, glxBFDDesiredMinTxIntervalTunUS)
	}
	if reply.RequiredMinRxInterval != glxBFDRequiredMinRxIntervalTunUS {
		t.Fatalf("reply requiredMinRx=%d want=%d (fixed 1000ms)", reply.RequiredMinRxInterval, glxBFDRequiredMinRxIntervalTunUS)
	}
}
