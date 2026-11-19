package outbound

import (
	"sync/atomic"
	"testing"

	"github.com/metacubex/mihomo/component/flowl3"
)

type trackingOwnedInboundPacket struct {
	commitResult bool
	panicCommit  bool
	commitCalls  atomic.Int32
	releaseCalls atomic.Int32
	frameLength  int
	payloadOff   int
}

func (*trackingOwnedInboundPacket) ReadFrom(func([]byte) (int, error)) (int, error) { return 0, nil }

func (*trackingOwnedInboundPacket) Bytes() []byte { return nil }

func (p *trackingOwnedInboundPacket) CommitFrame(frameLength int, payloadOffset int) bool {
	p.commitCalls.Add(1)
	p.frameLength = frameLength
	p.payloadOff = payloadOffset
	if p.panicCommit {
		panic("commit failure")
	}
	return p.commitResult
}

func (p *trackingOwnedInboundPacket) Release() {
	p.releaseCalls.Add(1)
}

func TestGLXReadDatagramReleasesOwnedBufferOnEarlyReturns(t *testing.T) {
	const linkID = 276
	routeLabel := uint32(19923216)
	session := &glxSession{
		key:            glxSessionKey{linkID: linkID},
		closed:         make(chan struct{}),
		businessRoutes: map[uint64]struct{}{glxRoute40(0, routeLabel): {}},
	}

	control := makeGLXTestDatagram(glxHeader24{
		magic:      glxMagicValue,
		verFlags:   glxCtrlVerFlags,
		flagsRsvCt: 0xff,
		dstLinkID:  linkID,
	}, nil, nil)
	probeExt, probeLow := glxRouteExtLow(glxRouteLabelTunProbe)
	probe := makeGLXTestDatagram(glxHeader24{
		magic:     glxMagicValue,
		verFlags:  glxDataVerFlags,
		dstLinkID: linkID,
	}, &glxDataHeader8{routeExt: probeExt, routeLow: probeLow}, []byte{0x01})
	routeMismatch := makeGLXTestDatagram(glxHeader24{
		magic:     glxMagicValue,
		verFlags:  glxDataVerFlags,
		dstLinkID: linkID,
	}, &glxDataHeader8{routeLow: routeLabel + 1}, []byte{0x45})

	tests := []struct {
		name     string
		datagram []byte
	}{
		{name: "short", datagram: []byte{0x01}},
		{name: "control", datagram: control},
		{name: "probe", datagram: probe},
		{name: "route mismatch", datagram: routeMismatch},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			owned := &trackingOwnedInboundPacket{}
			if stop := session.handleReadDatagram(test.datagram, owned, 1, 1); stop {
				t.Fatal("datagram unexpectedly stopped read loop")
			}
			if got := owned.releaseCalls.Load(); got != 1 {
				t.Fatalf("release calls = %d, want 1", got)
			}
			if got := owned.commitCalls.Load(); got != 0 {
				t.Fatalf("commit calls = %d, want 0", got)
			}
		})
	}
}

func TestGLXReadDatagramCommitsBusinessPayloadAndStillReleasesLease(t *testing.T) {
	const linkID = 276
	const routeLabel = 19923216
	session := &glxSession{
		key:            glxSessionKey{linkID: linkID},
		closed:         make(chan struct{}),
		businessRoutes: map[uint64]struct{}{glxRoute40(0, routeLabel): {}},
	}
	datagram := makeGLXTestDatagram(glxHeader24{
		magic:     glxMagicValue,
		verFlags:  glxDataVerFlags,
		dstLinkID: linkID,
	}, &glxDataHeader8{routeLow: routeLabel}, []byte{0x45, 0x00, 0x00, 0x14})
	owned := &trackingOwnedInboundPacket{commitResult: true}

	if stop := session.handleReadDatagram(datagram, owned, 1, 1); stop {
		t.Fatal("business datagram unexpectedly stopped read loop")
	}
	if got := owned.commitCalls.Load(); got != 1 {
		t.Fatalf("commit calls = %d, want 1", got)
	}
	if owned.frameLength != len(datagram) || owned.payloadOff != glxFrameHeaderSize+glxFrameDataHeaderSize {
		t.Fatalf("commit frame=(%d,%d), want (%d,%d)", owned.frameLength, owned.payloadOff, len(datagram), glxFrameHeaderSize+glxFrameDataHeaderSize)
	}
	if got := owned.releaseCalls.Load(); got != 1 {
		t.Fatalf("release calls = %d, want 1", got)
	}
	if got := atomic.LoadUint64(&session.rawInjectOK); got != 1 {
		t.Fatalf("raw inject success = %d, want 1", got)
	}
}

func TestGLXReadDatagramReleasesOwnedBufferWhenCommitPanics(t *testing.T) {
	const routeLabel = 19923216
	session := &glxSession{
		key:            glxSessionKey{linkID: 276},
		closed:         make(chan struct{}),
		businessRoutes: map[uint64]struct{}{glxRoute40(0, routeLabel): {}},
	}
	datagram := makeGLXTestDatagram(glxHeader24{
		magic:     glxMagicValue,
		verFlags:  glxDataVerFlags,
		dstLinkID: 276,
	}, &glxDataHeader8{routeLow: routeLabel}, []byte{0x45})
	owned := &trackingOwnedInboundPacket{panicCommit: true}

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("CommitFrame did not panic")
			}
		}()
		session.handleReadDatagram(datagram, owned, 1, 1)
	}()
	if got := owned.releaseCalls.Load(); got != 1 {
		t.Fatalf("release calls after panic = %d, want 1", got)
	}
}

func makeGLXTestDatagram(header glxHeader24, dataHeader *glxDataHeader8, payload []byte) []byte {
	size := glxFrameHeaderSize + len(payload)
	if dataHeader != nil {
		size += glxFrameDataHeaderSize
	}
	frame := make([]byte, size)
	header.encode(frame[:glxFrameHeaderSize])
	offset := glxFrameHeaderSize
	if dataHeader != nil {
		dataHeader.encode(frame[offset : offset+glxFrameDataHeaderSize])
		offset += glxFrameDataHeaderSize
	}
	copy(frame[offset:], payload)
	return frame
}

var _ flowl3.OwnedInboundPacket = (*trackingOwnedInboundPacket)(nil)

func TestGLXOwnedInboundReadSizeTracksMTUWithoutUsing64KForDefault(t *testing.T) {
	tests := []struct {
		name string
		mtu  uint32
		want int
	}{
		{name: "default", want: glxMinOwnedInboundReadSize},
		{name: "standard", mtu: 1400, want: glxMinOwnedInboundReadSize},
		{name: "jumbo", mtu: 9000, want: 9000 + glxFrameHeaderSize + glxFrameDataHeaderSize},
		{name: "maximum", mtu: 65535, want: glxMaxDatagramSize},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := glxOwnedInboundReadSize(test.mtu); got != test.want {
				t.Fatalf("read size = %d, want %d", got, test.want)
			}
		})
	}

	session := &glxSession{}
	session.raiseOwnedInboundReadSize(9000)
	session.raiseOwnedInboundReadSize(1400)
	if got, want := session.ownedInboundReadSize.Load(), int64(9000+glxFrameHeaderSize+glxFrameDataHeaderSize); got != want {
		t.Fatalf("monotonic read size = %d, want %d", got, want)
	}
}
