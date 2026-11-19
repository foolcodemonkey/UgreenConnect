package constant

import "sync"

// RawIPInjectFunc receives a borrowed packet that is valid only for the call.
// An injector that needs to retain it must make its own copy.
type RawIPInjectFunc func(packet []byte)

var (
	rawIPInjectMu sync.RWMutex
	rawIPInjectFn RawIPInjectFunc
)

func RegisterRawIPInjector(fn RawIPInjectFunc) {
	rawIPInjectMu.Lock()
	defer rawIPInjectMu.Unlock()
	rawIPInjectFn = fn
}

func InjectRawIPPacket(packet []byte) bool {
	rawIPInjectMu.RLock()
	fn := rawIPInjectFn
	rawIPInjectMu.RUnlock()
	if fn == nil {
		return false
	}
	fn(packet)
	return true
}
