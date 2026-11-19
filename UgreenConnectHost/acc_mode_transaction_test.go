package main

import (
	"testing"
)

func TestShouldUseAtomicACCUpdateForAllModeTransitions(t *testing.T) {
	modes := []int{accModeFullTunnel, accModeFull, accModeTargeted}
	for _, from := range modes {
		for _, to := range modes {
			if from == to {
				continue
			}
			name := modeTransitionName(from, to)
			t.Run(name, func(t *testing.T) {
				current := edgeAccConfigUpdate{Mode: from, Groups: []edgeAccGroup{{Code: "US", Default: true}}}
				next := edgeAccConfigUpdate{Mode: to, Groups: []edgeAccGroup{{Code: "US", Default: true}}}
				if !shouldUseAtomicACCUpdate("CONNECTED", "active-key", current, next) {
					t.Fatalf("transition %d -> %d was not atomic", from, to)
				}
			})
		}
	}
	if shouldUseAtomicACCUpdate("DISCONNECTED", "active-key", edgeAccConfigUpdate{Mode: 1}, edgeAccConfigUpdate{Mode: 2}) {
		t.Fatal("disconnected update should not start a live data-plane transaction")
	}
	if shouldUseAtomicACCUpdate("CONNECTED", "", edgeAccConfigUpdate{Mode: 1}, edgeAccConfigUpdate{Mode: 2}) {
		t.Fatal("update without an active apply key should not start a live data-plane transaction")
	}
}

func TestRouteResolverACCTransactionKeepsActiveAndPendingGenerations(t *testing.T) {
	dir := t.TempDir()
	s := &supervisor{cfg: config{runtimeDir: dir, homeDir: dir}}
	r := newRouteResolver(s, nil)
	s.routeResolver = r

	r.vnetMu.Lock()
	r.vnetConfig = edgeVNetIPUpdate{ExportEdge: []edgeVNetIPExport{{Serial: "sn-us", Code: "US"}}}
	r.vnetMu.Unlock()
	active := edgeAccConfigUpdate{Mode: accModeFull, Groups: []edgeAccGroup{{Code: "US", Default: true, ExportList: []string{"sn-us"}}}}
	if _, err := r.applyEdgeAccUpdate(active); err != nil {
		t.Fatalf("apply active ACC: %v", err)
	}
	_, activeGeneration, err := r.currentExitTargetsForACC(active)
	if err != nil {
		t.Fatalf("active generation: %v", err)
	}
	pending := edgeAccConfigUpdate{Mode: accModeFullTunnel, Groups: []edgeAccGroup{{Code: "US", Default: true, ExportList: []string{"sn-us"}}}}
	tx, _, err := r.beginEdgeAccUpdateTransaction(pending)
	if err != nil {
		t.Fatalf("begin ACC transaction: %v", err)
	}
	defer tx.Rollback()
	if err := tx.PersistPending(); err != nil {
		t.Fatalf("persist pending ACC: %v", err)
	}
	stagedCache := r.runtimeCacheStore().Snapshot()
	if stagedCache.AccConfig == nil || normalizeAccMode(stagedCache.AccConfig.Mode) != accModeFull {
		t.Fatalf("active cache changed before commit: %+v", stagedCache.AccConfig)
	}
	if stagedCache.PendingAccConfig == nil || normalizeAccMode(stagedCache.PendingAccConfig.Mode) != accModeFullTunnel {
		t.Fatalf("pending cache missing during transaction: %+v", stagedCache.PendingAccConfig)
	}

	if _, _, err := r.exitTargetsForGeneration(activeGeneration); err != nil {
		t.Fatalf("active generation rejected while pending: %v", err)
	}
	if _, _, err := r.exitTargetsForGeneration(tx.PendingGeneration()); err != nil {
		t.Fatalf("pending generation rejected while staging: %v", err)
	}

	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback ACC transaction: %v", err)
	}
	if _, _, err := r.exitTargetsForGeneration(activeGeneration); err != nil {
		t.Fatalf("active generation rejected after rollback: %v", err)
	}
	if _, _, err := r.exitTargetsForGeneration(tx.PendingGeneration()); err == nil {
		t.Fatal("pending generation remained accepted after rollback")
	}
	persisted, err := r.readEdgeAccFromDisk()
	if err != nil {
		t.Fatalf("read ACC after rollback: %v", err)
	}
	if normalizeAccMode(persisted.Mode) != accModeFull {
		t.Fatalf("persisted mode after rollback = %d, want %d", persisted.Mode, accModeFull)
	}
	if cache := r.runtimeCacheStore().Snapshot(); cache.PendingAccConfig != nil || cache.PendingAccGeneration != 0 {
		t.Fatalf("pending cache survived rollback: config=%+v generation=%d", cache.PendingAccConfig, cache.PendingAccGeneration)
	}
}

func TestRouteResolverACCTransactionCommitPromotesPendingGeneration(t *testing.T) {
	dir := t.TempDir()
	s := &supervisor{cfg: config{runtimeDir: dir, homeDir: dir}}
	r := newRouteResolver(s, nil)
	s.routeResolver = r
	r.vnetMu.Lock()
	r.vnetConfig = edgeVNetIPUpdate{ExportEdge: []edgeVNetIPExport{{Serial: "sn-us", Code: "US"}}}
	r.vnetMu.Unlock()

	active := edgeAccConfigUpdate{Mode: accModeFull, Groups: []edgeAccGroup{{Code: "US", Default: true, ExportList: []string{"sn-us"}}}}
	if _, err := r.applyEdgeAccUpdate(active); err != nil {
		t.Fatalf("apply active ACC: %v", err)
	}
	_, activeGeneration, _ := r.currentExitTargetsForACC(active)
	pending := edgeAccConfigUpdate{Mode: accModeTargeted, Groups: []edgeAccGroup{{Code: "US", Default: true, ExportList: []string{"sn-us"}}}}
	tx, _, err := r.beginEdgeAccUpdateTransaction(pending)
	if err != nil {
		t.Fatalf("begin ACC transaction: %v", err)
	}
	if err := tx.PersistPending(); err != nil {
		t.Fatalf("persist pending ACC: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit ACC transaction: %v", err)
	}
	cache := r.runtimeCacheStore().Snapshot()
	if cache.AccConfig == nil || normalizeAccMode(cache.AccConfig.Mode) != accModeTargeted {
		t.Fatalf("pending ACC was not promoted atomically: %+v", cache.AccConfig)
	}
	if cache.PendingAccConfig != nil || cache.PendingAccGeneration != 0 {
		t.Fatalf("pending ACC survived commit: config=%+v generation=%d", cache.PendingAccConfig, cache.PendingAccGeneration)
	}
	if cache.ActiveAccGeneration != tx.PendingGeneration() {
		t.Fatalf("active generation after commit = %d, want %d", cache.ActiveAccGeneration, tx.PendingGeneration())
	}

	if _, _, err := r.exitTargetsForGeneration(tx.PendingGeneration()); err != nil {
		t.Fatalf("pending generation was not promoted: %v", err)
	}
	if _, _, err := r.exitTargetsForGeneration(activeGeneration); err == nil {
		t.Fatal("active generation remained accepted after commit")
	}
}

func modeTransitionName(from, to int) string {
	return string(rune('0'+from)) + "-to-" + string(rune('0'+to))
}
