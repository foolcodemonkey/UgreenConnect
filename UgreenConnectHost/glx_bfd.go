package main

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"time"
)

const (
	BFD_STATE_ADMIN_DOWN = uint8(0)
	BFD_STATE_DOWN       = uint8(1)
	BFD_STATE_INIT       = uint8(2)
	BFD_STATE_UP         = uint8(3)

	glxBFDPort                       = uint16(3784)
	glxBFDDetectMultDefault          = uint8(3)
	glxBFDDesiredMinTxIntervalUS     = uint32(500000)
	glxBFDRequiredMinRxIntervalUS    = uint32(500000)
	glxBFDDesiredMinTxIntervalTunUS  = uint32(1000000)
	glxBFDRequiredMinRxIntervalTunUS = uint32(1000000)

	glxRouteLabelTunProbe = uint64(0xfffffffffe)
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
		return fmt.Errorf("invalid bfd length: %d", h.Length)
	}
	if h.AuthPresent || h.Length > uint8(h.size()) {
		return fmt.Errorf("unsupported bfd auth/extra length: %d", h.Length)
	}
	return nil
}

func (h *glxBFDHeader) encode(data []byte) error {
	if len(data) < int(h.Length) {
		return fmt.Errorf("bfd encode short buffer: %d", len(data))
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
	case BFD_STATE_ADMIN_DOWN:
		return "adminDown"
	case BFD_STATE_DOWN:
		return "down"
	case BFD_STATE_INIT:
		return "init"
	case BFD_STATE_UP:
		return "up"
	default:
		return fmt.Sprintf("unknown[%d]", state)
	}
}

func glxBFDTimeoutMillis(detectMult uint8, desiredMinTx uint32) int64 {
	if detectMult == 0 {
		detectMult = glxBFDDetectMultDefault
	}
	if desiredMinTx == 0 {
		desiredMinTx = glxBFDDesiredMinTxIntervalUS
	}
	return int64(detectMult) * int64(desiredMinTx) / int64(time.Millisecond/time.Microsecond)
}

func glxRandomDiscriminator() uint32 {
	for i := 0; i < 8; i++ {
		var b [4]byte
		if _, err := rand.Read(b[:]); err == nil {
			v := binary.BigEndian.Uint32(b[:])
			if v != 0 && v != 0xffffffff {
				return v
			}
		}
	}
	v := uint32(time.Now().UnixNano())
	if v == 0 || v == 0xffffffff {
		return 0xfffffffe
	}
	return v
}
