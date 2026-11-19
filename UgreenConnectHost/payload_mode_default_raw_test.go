//go:build !flow_default

package main

import "testing"

func TestDefaultGLXDataPayloadModeRaw(t *testing.T) {
	if defaultGLXDataPayloadMode != "raw_ip" {
		t.Fatalf("defaultGLXDataPayloadMode = %q, want raw_ip", defaultGLXDataPayloadMode)
	}
}
