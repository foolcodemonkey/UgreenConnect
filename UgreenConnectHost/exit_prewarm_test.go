package main

import (
	"context"
	"testing"
	"time"
)

func TestResolveACCExitTargetsConcurrentlyPrewarmsEveryGroup(t *testing.T) {
	started := time.Now()
	resolved, unresolved := resolveACCExitTargetsConcurrently(
		context.Background(),
		map[string]string{"us-sn": "US", "hk-sn": "HK"},
		func(_ context.Context, sn string) (string, uint64, uint8, error) {
			time.Sleep(80 * time.Millisecond)
			if sn == "hk-sn" {
				return "22.53.0", uint64(1)<<32 | 100, 1, nil
			}
			return "22.54.0", uint64(2)<<32 | 200, 2, nil
		},
	)
	if elapsed := time.Since(started); elapsed >= 150*time.Millisecond {
		t.Fatalf("exit prewarm ran serially: elapsed=%s", elapsed)
	}
	if len(unresolved) != 0 || len(resolved) != 2 {
		t.Fatalf("resolved/unresolved = %+v/%+v", resolved, unresolved)
	}
	if resolved[0].Group != "HK" || resolved[1].Group != "US" {
		t.Fatalf("results are not stable by group/SN: %+v", resolved)
	}
}
