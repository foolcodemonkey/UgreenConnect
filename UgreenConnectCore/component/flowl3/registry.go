package flowl3

import (
	"context"
	"fmt"
	"sync"
)

var globalRegistry struct {
	sync.RWMutex
	config Config
	engine Engine
}

func Available() bool {
	return buildAvailable()
}

func Acquire(rawConfig Config) (Engine, error) {
	if !Available() {
		return nil, ErrNotAvailable
	}
	config, err := normalizeConfig(rawConfig)
	if err != nil {
		return nil, err
	}

	globalRegistry.Lock()
	defer globalRegistry.Unlock()
	if globalRegistry.engine != nil {
		snapshot := globalRegistry.engine.Snapshot()
		if snapshot.Draining {
			return nil, ErrNotReady
		}
		if snapshot.Ready {
			if globalRegistry.config != config {
				return nil, fmt.Errorf("%w: active=%+v requested=%+v", ErrEngineConfigChange, globalRegistry.config, config)
			}
			return globalRegistry.engine, nil
		}
		globalRegistry.engine = nil
		globalRegistry.config = Config{}
	}
	engine, err := newBuildEngine(config)
	if err != nil {
		return nil, err
	}
	globalRegistry.config = config
	globalRegistry.engine = engine
	return engine, nil
}

func InjectInboundGlobal(packet []byte) bool {
	globalRegistry.RLock()
	engine := globalRegistry.engine
	globalRegistry.RUnlock()
	return engine != nil && engine.InjectInbound(packet)
}

type ownedInboundEngine interface {
	acquireInboundPacket(size int) OwnedInboundPacket
}

// AcquireInboundPacketGlobal obtains an exclusive inbound frame lease from the
// active engine. A nil result tells the caller to use the copy fallback.
func AcquireInboundPacketGlobal(size int) OwnedInboundPacket {
	globalRegistry.RLock()
	engine := globalRegistry.engine
	globalRegistry.RUnlock()
	allocator, ok := engine.(ownedInboundEngine)
	if !ok {
		return nil
	}
	return allocator.acquireInboundPacket(size)
}

func SnapshotGlobal() Snapshot {
	globalRegistry.RLock()
	engine := globalRegistry.engine
	globalRegistry.RUnlock()
	if engine == nil {
		return Snapshot{Available: Available()}
	}
	return engine.Snapshot()
}

func DrainGlobal(ctx context.Context) error {
	globalRegistry.RLock()
	engine := globalRegistry.engine
	globalRegistry.RUnlock()
	if engine == nil {
		return nil
	}
	if err := engine.Drain(ctx); err != nil {
		return err
	}
	globalRegistry.Lock()
	if globalRegistry.engine == engine {
		globalRegistry.engine = nil
		globalRegistry.config = Config{}
	}
	globalRegistry.Unlock()
	return nil
}

func resetGlobalForTest() {
	globalRegistry.Lock()
	engine := globalRegistry.engine
	globalRegistry.engine = nil
	globalRegistry.config = Config{}
	globalRegistry.Unlock()
	if closer, ok := engine.(interface{ closeNow() }); ok {
		closer.closeNow()
	}
}
