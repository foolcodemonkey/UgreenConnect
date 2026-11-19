package outbound

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/metacubex/mihomo/component/flowl3"
	"github.com/metacubex/mihomo/log"
)

const glxPooledDataFrameSize = 2048

type glxDataFrameBuffer struct {
	data [glxPooledDataFrameSize]byte
}

var glxDataFramePool sync.Pool

func borrowGLXDataPayload(body []byte) []byte {
	if len(body) <= glxFrameDataHeaderSize {
		return nil
	}
	return body[glxFrameDataHeaderSize:len(body):len(body)]
}

func (s *glxSession) writeFrameViewWithRoute(payload flowl3.PacketView, routeExt uint8, routeLabel uint32) error {
	atomic.AddUint64(&s.txPacketViewWrites, 1)
	return s.writeDataFrameView(payload, glxDataHeader8{
		verCosNp: 0,
		flagsRsv: 0,
		rsv2Seg:  0,
		routeExt: routeExt,
		routeLow: routeLabel,
	}, "data")
}

func (s *glxSession) writeDataFrameView(payload flowl3.PacketView, dh glxDataHeader8, source string) error {
	if payload == nil || payload.Len() < 0 {
		return fmt.Errorf("invalid GLX packet view")
	}
	frameSize := glxFrameHeaderSize + glxFrameDataHeaderSize + payload.Len()
	packet, pooled := s.acquireDataFrame(frameSize)
	if pooled != nil {
		defer glxDataFramePool.Put(pooled)
	}
	header := glxHeader24{
		magic:      glxMagicValue,
		verFlags:   glxDataVerFlags,
		flagsRsvCt: glxDataCtlType,
		dstLinkID:  uint32(s.key.linkID),
		flowID:     glxNoFlowID,
		grpID:      0,
		grpPktInfo: 0,
		grpIdxEp:   0,
		pktSeq:     s.nextPktSeq(),
	}
	s.adaptGLXHeaderTimestamp(&header)
	header.encode(packet[:glxFrameHeaderSize])
	dh.encode(packet[glxFrameHeaderSize : glxFrameHeaderSize+glxFrameDataHeaderSize])
	payloadStart := glxFrameHeaderSize + glxFrameDataHeaderSize
	if copied := payload.CopyTo(packet[payloadStart:]); copied != payload.Len() {
		return fmt.Errorf("copy GLX packet view: copied=%d want=%d", copied, payload.Len())
	}

	connID, connSerial, local, peer, err := s.writeDatagram(packet, source)
	if sample, ok := shouldSamplePerPacketLog(&glxTXFrameLogCounter); ok {
		log.Debugln("[GLX] tx frame sample=%d remote=%s route=%d:%d payloadBytes=%d connId=%d connSerial=%d local=%s peer=%s",
			sample, s.remoteAddr, dh.routeExt, dh.routeLow, payload.Len(), connID, connSerial, local, peer)
	}
	if err != nil {
		log.Warnln("[GLX] write failed remote=%s err=%v connId=%d connSerial=%d local=%s peer=%s",
			s.remoteAddr, err, connID, connSerial, local, peer)
		return err
	}
	atomic.AddUint64(&s.txPackets, 1)
	atomic.AddUint64(&s.txBytes, uint64(len(packet)))
	s.markTxAt(time.Now())
	return nil
}

func (s *glxSession) acquireDataFrame(size int) ([]byte, *glxDataFrameBuffer) {
	if size > glxPooledDataFrameSize {
		atomic.AddUint64(&s.txFramePoolBypass, 1)
		return make([]byte, size), nil
	}
	pooled, ok := glxDataFramePool.Get().(*glxDataFrameBuffer)
	if !ok {
		atomic.AddUint64(&s.txFramePoolMisses, 1)
		pooled = new(glxDataFrameBuffer)
	} else {
		atomic.AddUint64(&s.txFramePoolHits, 1)
	}
	return pooled.data[:size], pooled
}
