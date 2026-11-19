package outbound

import (
	"sync"
	"testing"
	"time"
)

func TestGLXSessionTelemetryUsesAtomicTimestamps(t *testing.T) {
	session := &glxSession{}
	start := time.Now().Add(-time.Second).Round(0)
	session.markRxAt(start)
	session.markTxAt(start)

	if got := session.lastRxTime(); !got.Equal(start) {
		t.Fatalf("last rx=%s want %s", got, start)
	}
	if got := session.lastTxTime(); !got.Equal(start) {
		t.Fatalf("last tx=%s want %s", got, start)
	}

	var workers sync.WaitGroup
	for i := 0; i < 8; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for j := 0; j < 1000; j++ {
				now := time.Now()
				session.markRxAt(now)
				session.markTxAt(now)
				_ = session.lastRxTime()
				_ = session.lastTxTime()
			}
		}()
	}
	workers.Wait()
}

func TestGLXTimeSnapshotPublishesAtomically(t *testing.T) {
	session := &glxSession{}
	base := uint64(time.Now().Add(-time.Second).UnixMilli())
	session.markGLXTimeStable(3, base, 17)

	header := glxHeader24{}
	if !session.adaptGLXHeaderTimestamp(&header) {
		t.Fatal("stable GLX time snapshot was not applied")
	}
	if got := header.grpIdxEp & 0x0f; got != 3 {
		t.Fatalf("epoch=%d want 3", got)
	}
	if header.timestamp == 0 {
		t.Fatal("timestamp was not populated")
	}
}
