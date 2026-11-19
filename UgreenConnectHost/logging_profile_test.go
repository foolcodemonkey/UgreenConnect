package main

import "testing"

func TestNormalizeRuntimeLogLevel(t *testing.T) {
	tests := []struct {
		input string
		want  string
		ok    bool
	}{
		{input: "debug", want: "debug", ok: true},
		{input: " INFO ", want: "info", ok: true},
		{input: "WARN", want: "warning", ok: true},
		{input: "warning", want: "warning", ok: true},
		{input: "error", want: "error", ok: true},
		{input: "silent", want: "silent", ok: true},
		{input: "trace", ok: false},
		{input: "", ok: false},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, ok := normalizeRuntimeLogLevel(tt.input)
			if got != tt.want || ok != tt.ok {
				t.Fatalf("normalizeRuntimeLogLevel(%q)=(%q,%t), want (%q,%t)", tt.input, got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestResolveRuntimeLoggingProfileFallsBackToDebug(t *testing.T) {
	profile := resolveRuntimeLoggingProfile("trace", "windows_registry", nil)
	if profile.Level != "debug" {
		t.Fatalf("level=%q want debug", profile.Level)
	}
	if profile.Source != "default_debug" {
		t.Fatalf("source=%q want default_debug", profile.Source)
	}
	if profile.Warning == "" {
		t.Fatal("invalid registry value should produce a warning")
	}
}

func TestApplyRuntimeLoggingProfileControlsCoreLevel(t *testing.T) {
	original := currentRuntimeLoggingProfile()
	t.Cleanup(func() { applyRuntimeLoggingProfile(original) })

	applyRuntimeLoggingProfile(runtimeLoggingProfile{Level: "warning", Source: "test"})
	if got := runtimeCoreLogLevelText(); got != "warning" {
		t.Fatalf("runtimeCoreLogLevelText()=%q want warning", got)
	}
	if runtimeDebugEnabled() {
		t.Fatal("warning profile must not enable debug")
	}
}
