//go:build with_gvisor

package flowl3

import (
	"context"
	"errors"
	"net/netip"
	"testing"
)

func TestAcquireReusesOneEngineAndRejectsLiveConfigChange(t *testing.T) {
	resetGlobalForTest()
	defer resetGlobalForTest()

	config := Config{LocalIPv4: netip.MustParsePrefix("100.63.1.46/32")}
	first, err := Acquire(config)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	second, err := Acquire(config)
	if err != nil {
		t.Fatalf("second acquire: %v", err)
	}
	if first != second {
		t.Fatal("identical configuration created more than one engine")
	}

	_, err = Acquire(Config{LocalIPv4: netip.MustParsePrefix("100.63.1.47/32")})
	if !errors.Is(err, ErrEngineConfigChange) {
		t.Fatalf("config change error = %v, want %v", err, ErrEngineConfigChange)
	}

	if err := DrainGlobal(context.Background()); err != nil {
		t.Fatalf("drain global: %v", err)
	}
}

func TestAcquireRejectsDrainingEngineWithoutCreatingASecondStack(t *testing.T) {
	resetGlobalForTest()
	defer resetGlobalForTest()

	config := Config{LocalIPv4: netip.MustParsePrefix("100.63.1.46/32")}
	engine, err := Acquire(config)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	pc, err := engine.OpenUDP(context.Background(), Route{Writer: routeTableTestWriter{}})
	if err != nil {
		t.Fatalf("open UDP: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := engine.Drain(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("drain error = %v, want context cancellation", err)
	}
	if snapshot := engine.Snapshot(); snapshot.Ready || !snapshot.Draining {
		t.Fatalf("draining snapshot = %+v", snapshot)
	}
	if _, err := Acquire(config); !errors.Is(err, ErrNotReady) {
		t.Fatalf("acquire while draining = %v, want %v", err, ErrNotReady)
	}
	_ = pc.Close()
	if err := DrainGlobal(context.Background()); err != nil {
		t.Fatalf("finish drain: %v", err)
	}
}
