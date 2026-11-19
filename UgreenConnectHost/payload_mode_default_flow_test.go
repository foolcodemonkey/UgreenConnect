//go:build flow_default

package main

import "testing"

func TestDefaultGLXDataPayloadModeFlow(t *testing.T) {
	if defaultGLXDataPayloadMode != "flow_over_l3" {
		t.Fatalf("defaultGLXDataPayloadMode = %q, want flow_over_l3", defaultGLXDataPayloadMode)
	}
}
