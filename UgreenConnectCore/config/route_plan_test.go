package config

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	LC "github.com/metacubex/mihomo/listener/config"
)

func TestParseTunLoadsUgreenConnectRoutePlanGroups(t *testing.T) {
	dir := t.TempDir()
	groupPath := filepath.Join(dir, "geo-cn.cidr")
	content := []byte("10.0.0.0/8\n")
	if err := os.WriteFile(groupPath, content, 0o644); err != nil {
		t.Fatalf("write group: %v", err)
	}
	digestBytes := sha256.Sum256(content)
	digest := hex.EncodeToString(digestBytes[:])

	rawTun := RawTun{
		Enable:    true,
		AutoRoute: true,
		UgreenConnectRoutePlan: LC.UgreenConnectRoutePlan{
			SchemaVersion: 1,
			Version:       "plan-v1",
			CaptureAll:    true,
			IPGroups: []LC.UgreenConnectIPGroup{{
				ID: "geo-cn", Kind: "stable-geo", File: groupPath, Digest: digest, Generation: "geo-v1",
			}},
			PhysicalExcludeGroups: []string{"geo-cn"},
		},
	}
	general := &General{}
	if err := parseTun(rawTun, &DNS{}, general); err != nil {
		t.Fatalf("parseTun: %v", err)
	}
	plan := general.Tun.UgreenConnectRoutePlan
	if len(plan.PhysicalExcludes) != 1 || plan.PhysicalExcludes[0].String() != "10.0.0.0/8" {
		t.Fatalf("PhysicalExcludes = %v", plan.PhysicalExcludes)
	}
}

func TestParseTunRejectsUgreenConnectRoutePlanDigestMismatch(t *testing.T) {
	groupPath := filepath.Join(t.TempDir(), "group.cidr")
	if err := os.WriteFile(groupPath, []byte("10.0.0.0/8\n"), 0o644); err != nil {
		t.Fatalf("write group: %v", err)
	}
	rawTun := RawTun{
		UgreenConnectRoutePlan: LC.UgreenConnectRoutePlan{
			SchemaVersion: 1,
			Version:       "plan-v1",
			IPGroups: []LC.UgreenConnectIPGroup{{
				ID: "geo-cn", File: groupPath, Digest: "deadbeef",
			}},
		},
	}
	if err := parseTun(rawTun, &DNS{}, &General{}); err == nil {
		t.Fatal("parseTun accepted a route group with a mismatched digest")
	}
}
