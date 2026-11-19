package outbound

import (
	"encoding/binary"
	"fmt"
	"time"
)

const (
	glxBFDStateAdminDown = uint8(0)
	glxBFDStateDown      = uint8(1)
	glxBFDStateInit      = uint8(2)
	glxBFDStateUp        = uint8(3)

	glxBFDDetectMultDefault          = uint8(3)
	glxBFDDesiredMinTxIntervalUS     = uint32(500000)
	glxBFDRequiredMinRxIntervalUS    = uint32(500000)
	glxBFDDesiredMinTxIntervalTunUS  = uint32(1000000)
	glxBFDRequiredMinRxIntervalTunUS = uint32(1000000)
	glxBFDCheckInterval              = 500 * time.Millisecond

	// obc3 active/passive link BFD endpoints.
	glxBFDLinkActiveIPv4  = uint32(0xa9fe0102) // 169.254.1.2
	glxBFDLinkPassiveIPv4 = uint32(0xa9fe0101) // 169.254.1.1
)

type glxBFDHeader struct {
	Version                   uint8
	Diagnostic                uint8
	State                     uint8
	Poll                      bool
	Final                     bool
	ControlPlaneIndep         bool
	AuthPresent               bool
	Demand                    bool
	Multipoint                bool
	DetectMult                uint8
	Length                    uint8
	MyDiscriminator           uint32
	YourDiscriminator         uint32
	DesiredMinTxInterval      uint32
	RequiredMinRxInterval     uint32
	RequiredMinEchoRxInterval uint32
}

func (h *glxBFDHeader) size() int {
	return 24
}

func (h *glxBFDHeader) decode(data []byte) error {
	if len(data) < h.size() {
		return fmt.Errorf("bfd payload too short: %d", len(data))
	}
	h.Version = data[0] >> 5
	h.Diagnostic = data[0] & 0x1f
	h.State = data[1] >> 6
	h.Poll = (data[1] & 0x20) != 0
	h.Final = (data[1] & 0x10) != 0
	h.ControlPlaneIndep = (data[1] & 0x08) != 0
	h.AuthPresent = (data[1] & 0x04) != 0
	h.Demand = (data[1] & 0x02) != 0
	h.Multipoint = (data[1] & 0x01) != 0
	h.DetectMult = data[2]
	h.Length = data[3]
	h.MyDiscriminator = binary.BigEndian.Uint32(data[4:8])
	h.YourDiscriminator = binary.BigEndian.Uint32(data[8:12])
	h.DesiredMinTxInterval = binary.BigEndian.Uint32(data[12:16])
	h.RequiredMinRxInterval = binary.BigEndian.Uint32(data[16:20])
	h.RequiredMinEchoRxInterval = binary.BigEndian.Uint32(data[20:24])
	if h.Length < uint8(h.size()) {
		return fmt.Errorf("invalid bfd length=%d", h.Length)
	}
	if h.AuthPresent || h.Length > uint8(h.size()) {
		return fmt.Errorf("unsupported bfd auth or extra length=%d", h.Length)
	}
	return nil
}

func (h *glxBFDHeader) encode(data []byte) error {
	if len(data) < int(h.Length) {
		return fmt.Errorf("bfd encode short buffer=%d need=%d", len(data), h.Length)
	}
	data[0] = (h.Version << 5) | (h.Diagnostic & 0x1f)
	data[1] = h.State << 6
	if h.Poll {
		data[1] |= 0x20
	}
	if h.Final {
		data[1] |= 0x10
	}
	if h.ControlPlaneIndep {
		data[1] |= 0x08
	}
	if h.AuthPresent {
		data[1] |= 0x04
	}
	if h.Demand {
		data[1] |= 0x02
	}
	if h.Multipoint {
		data[1] |= 0x01
	}
	data[2] = h.DetectMult
	data[3] = h.Length
	binary.BigEndian.PutUint32(data[4:8], h.MyDiscriminator)
	binary.BigEndian.PutUint32(data[8:12], h.YourDiscriminator)
	binary.BigEndian.PutUint32(data[12:16], h.DesiredMinTxInterval)
	binary.BigEndian.PutUint32(data[16:20], h.RequiredMinRxInterval)
	binary.BigEndian.PutUint32(data[20:24], h.RequiredMinEchoRxInterval)
	return nil
}

func glxBFDStateDesc(state uint8) string {
	switch state {
	case glxBFDStateAdminDown:
		return "adminDown"
	case glxBFDStateDown:
		return "down"
	case glxBFDStateInit:
		return "init"
	case glxBFDStateUp:
		return "up"
	default:
		return fmt.Sprintf("unknown[%d]", state)
	}
}

func glxBFDTimeoutUS(detectMult uint8, desiredMinTx uint32, fallback uint32) int64 {
	if detectMult == 0 {
		detectMult = glxBFDDetectMultDefault
	}
	if desiredMinTx == 0 {
		desiredMinTx = fallback
	}
	return int64(detectMult) * int64(desiredMinTx)
}

func glxNextBFDState(current uint8, peer uint8) (uint8, bool) {
	switch peer {
	case glxBFDStateDown, glxBFDStateInit:
		return glxBFDStateInit, true
	case glxBFDStateUp:
		if current == glxBFDStateInit {
			return glxBFDStateUp, true
		}
		return current, true
	default:
		return current, false
	}
}

func glxClampBFDDesired(peer uint32, floor uint32) uint32 {
	if peer > floor {
		return peer
	}
	return floor
}

func glxBFDDiscriminator(seed uint32) uint32 {
	if seed != 0 {
		return seed
	}
	return 1
}

func buildBFDProbePacket(state uint8, myDisc uint32, yourDisc uint32, desiredMinTxIntervalUS uint32, requiredMinRxIntervalUS uint32, srcIPv4 uint32, dstIPv4 uint32) []byte {
	bfd := &glxBFDHeader{
		Version:                   1,
		State:                     state,
		DetectMult:                glxBFDDetectMultDefault,
		Length:                    24,
		MyDiscriminator:           myDisc,
		YourDiscriminator:         yourDisc,
		DesiredMinTxInterval:      desiredMinTxIntervalUS,
		RequiredMinRxInterval:     requiredMinRxIntervalUS,
		RequiredMinEchoRxInterval: 0,
	}
	payload := make([]byte, bfd.size())
	if err := bfd.encode(payload); err != nil {
		return nil
	}
	udpLen := 8 + len(payload)
	totalLen := 20 + udpLen
	packet := make([]byte, totalLen)

	packet[0] = 0x45
	packet[1] = 0
	binary.BigEndian.PutUint16(packet[2:4], uint16(totalLen))
	packet[8] = 64
	packet[9] = 17

	if srcIPv4 == 0 {
		srcIPv4 = glxBFDLinkActiveIPv4
	}
	if dstIPv4 == 0 {
		dstIPv4 = glxBFDLinkPassiveIPv4
	}
	binary.BigEndian.PutUint32(packet[12:16], srcIPv4)
	binary.BigEndian.PutUint32(packet[16:20], dstIPv4)

	binary.BigEndian.PutUint16(packet[20:22], glxBFDUDPPort)
	binary.BigEndian.PutUint16(packet[22:24], glxBFDUDPPort)
	binary.BigEndian.PutUint16(packet[24:26], uint16(udpLen))
	copy(packet[28:], payload)

	binary.BigEndian.PutUint16(packet[10:12], checksum16(packet[:20]))
	binary.BigEndian.PutUint16(packet[26:28], udpChecksumIPv4(packet, 20))

	return packet
}
