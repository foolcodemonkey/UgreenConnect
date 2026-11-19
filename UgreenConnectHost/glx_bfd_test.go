package main

import (
	"encoding/binary"
	"net"
	"testing"
)

func TestNextBFDState(t *testing.T) {
	tests := []struct {
		name    string
		current uint8
		peer    uint8
		want    uint8
		ok      bool
	}{
		{name: "down-to-init", current: BFD_STATE_DOWN, peer: BFD_STATE_DOWN, want: BFD_STATE_INIT, ok: true},
		{name: "down-peer-init", current: BFD_STATE_DOWN, peer: BFD_STATE_INIT, want: BFD_STATE_INIT, ok: true},
		{name: "down-peer-up", current: BFD_STATE_DOWN, peer: BFD_STATE_UP, want: BFD_STATE_INIT, ok: true},
		{name: "init-peer-down", current: BFD_STATE_INIT, peer: BFD_STATE_DOWN, want: BFD_STATE_INIT, ok: true},
		{name: "init-to-up-on-init", current: BFD_STATE_INIT, peer: BFD_STATE_INIT, want: BFD_STATE_UP, ok: true},
		{name: "init-to-up-on-up", current: BFD_STATE_INIT, peer: BFD_STATE_UP, want: BFD_STATE_UP, ok: true},
		{name: "up-stays-up", current: BFD_STATE_UP, peer: BFD_STATE_UP, want: BFD_STATE_UP, ok: true},
		{name: "up-stays-up-on-init", current: BFD_STATE_UP, peer: BFD_STATE_INIT, want: BFD_STATE_UP, ok: true},
		{name: "up-down-on-down", current: BFD_STATE_UP, peer: BFD_STATE_DOWN, want: BFD_STATE_DOWN, ok: true},
		{name: "reject-admin-down", current: BFD_STATE_DOWN, peer: BFD_STATE_ADMIN_DOWN, want: BFD_STATE_DOWN, ok: false},
	}

	for _, tc := range tests {
		got, ok := nextBFDState(tc.current, tc.peer)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("%s: got=(%d,%t) want=(%d,%t)", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

func TestBuildLegacyBfdReplyPacketRewritesState(t *testing.T) {
	session := newGLXLinkSession(ncLinkCandidate{LinkID: 7}, nil)
	session.SetBfdState(BFD_STATE_INIT)

	bfd := &glxBFDHeader{
		Version:               1,
		State:                 BFD_STATE_UP,
		DetectMult:            3,
		Length:                24,
		MyDiscriminator:       0x11223344,
		YourDiscriminator:     0,
		DesiredMinTxInterval:  750000,
		RequiredMinRxInterval: 750000,
	}

	packet := make([]byte, 20+8+24)
	packet[0] = 0x45
	binary.BigEndian.PutUint16(packet[2:4], uint16(len(packet)))
	packet[8] = 64
	packet[9] = 17
	copy(packet[12:16], net.IPv4(10, 0, 0, 1).To4())
	copy(packet[16:20], net.IPv4(10, 0, 0, 2).To4())
	packet[10] = 0
	packet[11] = 0
	binary.BigEndian.PutUint16(packet[10:12], checksum16(packet[:20]))

	udpStart := 20
	binary.BigEndian.PutUint16(packet[udpStart:udpStart+2], 40000)
	binary.BigEndian.PutUint16(packet[udpStart+2:udpStart+4], glxBFDPort)
	binary.BigEndian.PutUint16(packet[udpStart+4:udpStart+6], 8+24)
	if err := bfd.encode(packet[udpStart+8:]); err != nil {
		t.Fatalf("encode bfd: %v", err)
	}
	packet[udpStart+6] = 0
	packet[udpStart+7] = 0
	binary.BigEndian.PutUint16(packet[udpStart+6:udpStart+8], udpChecksumIPv4(packet, 20))

	reply, ok := session.buildLegacyBfdReplyPacket(packet)
	if !ok {
		t.Fatal("expected bfd reply")
	}
	if got := session.GetBfdState(); got != BFD_STATE_UP {
		t.Fatalf("session state = %d, want %d", got, BFD_STATE_UP)
	}
	if got := binary.BigEndian.Uint16(reply[udpStart : udpStart+2]); got != glxBFDPort {
		t.Fatalf("reply src port = %d, want %d", got, glxBFDPort)
	}
	if got := binary.BigEndian.Uint16(reply[udpStart+2 : udpStart+4]); got != 40000 {
		t.Fatalf("reply dst port = %d, want 40000", got)
	}

	var out glxBFDHeader
	if err := out.decode(reply[udpStart+8:]); err != nil {
		t.Fatalf("decode reply bfd: %v", err)
	}
	if out.State != BFD_STATE_UP {
		t.Fatalf("reply state = %d, want %d", out.State, BFD_STATE_UP)
	}
	if out.MyDiscriminator != session.BfdDiscriminator {
		t.Fatalf("reply my disc = 0x%x, want 0x%x", out.MyDiscriminator, session.BfdDiscriminator)
	}
	if out.YourDiscriminator != 0x11223344 {
		t.Fatalf("reply your disc = 0x%x, want 0x11223344", out.YourDiscriminator)
	}
	if out.DesiredMinTxInterval != glxBFDDesiredMinTxIntervalUS {
		t.Fatalf("reply desired min tx = %d, want %d", out.DesiredMinTxInterval, glxBFDDesiredMinTxIntervalUS)
	}
}
