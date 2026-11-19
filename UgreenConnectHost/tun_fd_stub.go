//go:build !android

package main

import (
	"fmt"
	"net/http"
	"os/exec"
	"time"
)

const (
	androidInheritedTunFD = 3
)

type coreTunBridgeStatus struct {
	Attached  bool
	Version   int64
	Hash      string
	UpdatedAt time.Time
	Message   string
}

func startAndroidTunFdListener(_ *supervisor) {}

func androidTunFdSocketPath(_ string) string { return "" }

func androidCoreTunBridgeAttached(_ string) bool { return false }

func readAndroidCoreTunBridgeStatus(_ string) (coreTunBridgeStatus, bool) {
	return coreTunBridgeStatus{}, false
}

func (s *supervisor) getAndroidTunFD() int { return -1 }

func (s *supervisor) setAndroidTunFD(_ int) {}

func (s *supervisor) appendAndroidTunExtraFiles(_ *exec.Cmd) {}

func (s *supervisor) clearAndroidTunFD() {}

func (s *supervisor) applyAndroidTunToCore() error {
	return fmt.Errorf("tun attach requires android")
}

func (s *supervisor) detachAndroidTunFromCore() error { return nil }

func patchCoreYAMLForAndroidTUN(raw []byte, _ int, _ dataplaneSpec) ([]byte, error) {
	return nil, fmt.Errorf("android tun patch requires android build")
}

func (s *supervisor) writeAppliedCoreConfigFiles(cfg []byte) error {
	return s.applyCoreConfigWithRollback(cfg)
}

func (s *supervisor) apiHostTunAttach(w http.ResponseWriter, r *http.Request) {
	writeRawJSONMap(w, http.StatusNotImplemented, map[string]any{"code": -1, "message": "tun attach requires android"})
}

func (s *supervisor) apiHostTunDetach(w http.ResponseWriter, r *http.Request) {
	writeRawJSONMap(w, http.StatusNotImplemented, map[string]any{"code": -1, "message": "tun detach requires android"})
}

func (s *supervisor) apiHostTunStatus(w http.ResponseWriter, r *http.Request) {
	writeRawJSONMap(w, http.StatusNotImplemented, map[string]any{"code": -1, "message": "tun status requires android"})
}
