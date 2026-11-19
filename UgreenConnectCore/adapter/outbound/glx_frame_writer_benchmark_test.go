//go:build with_gvisor

package outbound

import "testing"

var glxFrameBenchmarkByte byte

func BenchmarkGLXFrameAssembly(b *testing.B) {
	parts := [][]byte{make([]byte, 20), make([]byte, 512), make([]byte, 848)}
	parts[0][0] = 0x45
	view := splitPacketView{parts: parts}
	frameSize := glxFrameHeaderSize + glxFrameDataHeaderSize + view.Len()

	b.Run("legacy-double-copy", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(view.Len()))
		for i := 0; i < b.N; i++ {
			flat := make([]byte, 0, view.Len())
			for _, part := range parts {
				flat = append(flat, part...)
			}
			frame := make([]byte, frameSize)
			copy(frame[glxFrameHeaderSize+glxFrameDataHeaderSize:], flat)
			glxFrameBenchmarkByte = frame[len(frame)-1]
		}
	})

	b.Run("packet-view-pooled", func(b *testing.B) {
		session := &glxSession{}
		warm, pooled := session.acquireDataFrame(frameSize)
		glxFrameBenchmarkByte = warm[len(warm)-1]
		glxDataFramePool.Put(pooled)
		b.ReportAllocs()
		b.SetBytes(int64(view.Len()))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			frame, pooled := session.acquireDataFrame(frameSize)
			view.CopyTo(frame[glxFrameHeaderSize+glxFrameDataHeaderSize:])
			glxFrameBenchmarkByte = frame[len(frame)-1]
			glxDataFramePool.Put(pooled)
		}
	})
}
