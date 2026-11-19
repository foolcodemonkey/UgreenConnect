//go:build android

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	androidTunFdSocketName   = "tun-fd.sock"
	androidInheritedTunFD    = 3
	envAndroidInheritedTunFD = "UGREENCONNECT_TUN_FD"
	coreTunBridgeStatusName  = "core-tun-bridge.json"
)

var androidTunFdListenerOnce sync.Once

type coreTunBridgeStatus struct {
	Attached  bool      `json:"attached"`
	Version   int64     `json:"version,omitempty"`
	Hash      string    `json:"hash,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
	Message   string    `json:"message,omitempty"`
}

func startAndroidTunFdListener(s *supervisor) {
	if runtime.GOOS != "android" {
		return
	}
	androidTunFdListenerOnce.Do(func() {
		go runAndroidTunFdListener(s)
	})
}

func androidTunFdSocketPath(runtimeDir string) string {
	return filepath.Join(runtimeDir, androidTunFdSocketName)
}

func coreTunBridgeStatusPath(runtimeDir string) string {
	return filepath.Join(runtimeDir, coreTunBridgeStatusName)
}

func readAndroidCoreTunBridgeStatus(runtimeDir string) (coreTunBridgeStatus, bool) {
	raw, err := os.ReadFile(coreTunBridgeStatusPath(runtimeDir))
	if err != nil || len(raw) == 0 {
		return coreTunBridgeStatus{}, false
	}
	var status coreTunBridgeStatus
	if err := json.Unmarshal(raw, &status); err != nil {
		return coreTunBridgeStatus{}, false
	}
	return status, true
}

func androidCoreTunBridgeAttached(runtimeDir string) bool {
	status, ok := readAndroidCoreTunBridgeStatus(runtimeDir)
	if !ok {
		return false
	}
	return status.Attached
}

func runAndroidTunFdListener(s *supervisor) {
	path := androidTunFdSocketPath(s.cfg.runtimeDir)
	_ = os.Remove(path)

	ln, err := net.Listen("unix", path)
	if err != nil {
		hostErrorf("tun-fd listener failed: %v", err)
		return
	}
	hostInfof("tun-fd listener on %s", path)

	for {
		conn, err := ln.Accept()
		if err != nil {
			if s.shuttingDown {
				return
			}
			time.Sleep(200 * time.Millisecond)
			continue
		}
		go handleAndroidTunFdConn(s, conn)
	}
}

func handleAndroidTunFdConn(s *supervisor, conn net.Conn) {
	defer conn.Close()
	uconn, ok := conn.(*net.UnixConn)
	if !ok {
		return
	}
	fd, err := recvTunFD(uconn)
	if err != nil {
		hostWarnf("tun-fd recv failed: %v", err)
		_, _ = conn.Write([]byte{1})
		return
	}
	s.setAndroidTunFD(fd)
	hostInfof("tun-fd received fd=%d", fd)
	_, _ = conn.Write([]byte{0})
}

func recvTunFD(conn *net.UnixConn) (int, error) {
	buf := make([]byte, 32)
	oob := make([]byte, unix.CmsgSpace(4))
	_, oobn, _, _, err := conn.ReadMsgUnix(buf, oob)
	if err != nil {
		return -1, err
	}
	msgs, err := unix.ParseSocketControlMessage(oob[:oobn])
	if err != nil {
		return -1, err
	}
	for _, msg := range msgs {
		fds, err := unix.ParseUnixRights(&msg)
		if err != nil {
			return -1, err
		}
		if len(fds) > 0 {
			return fds[0], nil
		}
	}
	return -1, errors.New("no fd in scm_rights")
}

func (s *supervisor) setAndroidTunFD(fd int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.androidTunHold != nil {
		_ = s.androidTunHold.Close()
		s.androidTunHold = nil
	}
	if fd < 0 {
		s.androidTunFD = -1
		return
	}
	s.androidTunFD = fd
	s.androidTunHold = os.NewFile(uintptr(fd), "android-tun")
}

func (s *supervisor) getAndroidTunFD() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.androidTunHold == nil {
		return -1
	}
	return s.androidTunFD
}

func (s *supervisor) clearAndroidTunFD() {
	s.setAndroidTunFD(-1)
}

func (s *supervisor) applyAndroidTunToCore() error {
	if runtime.GOOS != "android" {
		return errors.New("tun attach only supported on android")
	}
	fd := s.getAndroidTunFD()
	if fd < 0 {
		return errors.New("tun fd not received from app")
	}
	spec := s.currentDataplaneSpec()
	cfg, source, err := s.buildAndroidTunAttachCoreConfig(spec, androidInheritedTunFD)
	if err != nil {
		return err
	}
	if err := s.writeAppliedCoreConfigFiles(cfg); err != nil {
		return err
	}
	hostInfof("apply android tun config source=%s (inheritedFd=%d hostFd=%d)",
		source, androidInheritedTunFD, fd)
	if source == "android-tun-stub" {
		s.logAndroidTunStubDiagnostics()
		s.startAndroidDataPlaneBootstrap(androidInheritedTunFD)
		return fmt.Errorf("android tun attach: no GLX data plane (missing Links/NEL); see host stdout for android tun stub")
	}
	if err := s.restartCoreKeepingDesired(); err != nil {
		return err
	}
	s.rememberAttachedDataplaneSpec(spec)
	s.setConnectState("CONNECTED", "", "")
	return nil
}

// refreshAccelerationLinksCache pulls /ctrl/v1/edgeNode/acceleration again so tun/attach
// can see Links that arrived after the initial CONNECTED (ACC-only) state.
// ensureLocalNELBeforeAndroidTunAttach retries Ctrl/NC ecAddr when connect finished with
// CONNECTED but local NEL resolve had failed (common on ACC-only Android path).
func (s *supervisor) ensureLocalNELBeforeAndroidTunAttach() {
	s.mu.Lock()
	nel := strings.TrimSpace(s.lastNELRaw)
	s.mu.Unlock()
	if nel != "" {
		return
	}
	hostWarnf("android tun: local NEL empty, retry resolveAndRegisterLocalNEL")
	s.resolveAndRegisterLocalNEL()
	s.mu.Lock()
	nel = strings.TrimSpace(s.lastNELRaw)
	s.mu.Unlock()
	if nel == "" {
		hostWarnf("android tun: local NEL still empty after retry (check runtime/local-nel-resolve.json)")
	}
}

func (s *supervisor) refreshAccelerationLinksCache() bool {
	payload, err := s.fetchConnectionPayload()
	if err != nil {
		hostWarnf("android tun: refresh acceleration payload failed: %v", err)
		return false
	}
	if !hasSaseLinks(payload) {
		return false
	}
	s.mu.Lock()
	s.lastPushConfig = payload
	s.mu.Unlock()
	hostInfof("android tun: refreshed acceleration Links into lastPushConfig")
	return true
}

func (s *supervisor) logAndroidTunStubDiagnostics() {
	s.mu.Lock()
	hasLinks := s.lastPushConfig != nil && hasSaseLinks(s.lastPushConfig)
	nelRaw := strings.TrimSpace(s.lastNELRaw)
	s.mu.Unlock()
	state := strings.TrimSpace(s.getConnectStatus().State)
	serial := strings.TrimSpace(s.cfg.ctrlSerial)
	hostWarnf(
		"android tun stub active: connectState=%s serial=%q hasLinks=%t nel=%q (need Ctrl acceleration Links + local NEL; remote GW NEL sync alone is not enough; stub uses MATCH,REJECT for business traffic because embedded DIRECT leaf has no RawIPWriter)",
		state, serial, hasLinks, nelRaw)
}

func (s *supervisor) startAndroidDataPlaneBootstrap(inheritedFD int) {
	go func() {
		for attempt := 1; attempt <= 12; attempt++ {
			time.Sleep(5 * time.Second)
			if s.getAndroidTunFD() < 0 {
				return
			}
			spec := s.currentDataplaneSpec()
			cfg, source, err := s.buildAndroidTunAttachCoreConfig(spec, inheritedFD)
			if err != nil || source == "android-tun-stub" {
				continue
			}
			if err := s.writeAppliedCoreConfigFiles(cfg); err != nil {
				continue
			}
			if err := s.restartCoreKeepingDesired(); err != nil {
				hostWarnf("android data-plane bootstrap restart failed: %v", err)
				continue
			}
			hostInfof("android data-plane bootstrap OK source=%s attempt=%d", source, attempt)
			return
		}
		hostWarnf("android data-plane bootstrap gave up after 60s (still stub)")
	}()
}

// buildAndroidTunAttachCoreConfig prefers a full data-plane YAML (GLX proxies + MATCH,PROXY)
// and only falls back to the DIRECT-only stub when no links / no cached config exist.
func (s *supervisor) buildAndroidTunAttachCoreConfig(spec dataplaneSpec, inheritedFD int) ([]byte, string, error) {
	s.ensureLocalNELBeforeAndroidTunAttach()
	_ = s.refreshAccelerationLinksCache()

	s.mu.Lock()
	payload := cloneMapAny(s.lastPushConfig)
	nelRaw := strings.TrimSpace(s.lastNELRaw)
	s.mu.Unlock()

	if payload != nil && nelRaw != "" && hasSaseLinks(payload) {
		cfg, err := s.renderCoreConfigYAMLFromPayloadOpts(payload, payload, nelRaw, coreRenderOptions{
			androidInheritedTunFD: inheritedFD,
		})
		if err == nil {
			return cfg, "ctrl-links+android-tun", nil
		}
		hostWarnf("render data-plane for android tun attach: %v", err)
	}

	lastGood := filepath.Join(s.cfg.runtimeDir, "core-config.last-good.yaml")
	for _, item := range []struct {
		path  string
		label string
	}{
		{lastGood, "last-good"},
		{s.cfg.configPath, "current"},
	} {
		raw, err := os.ReadFile(item.path)
		if err != nil || !coreYAMLLooksLikeDataPlane(raw) {
			continue
		}
		patched, err := patchCoreYAMLForAndroidTUN(raw, inheritedFD, spec)
		if err != nil {
			hostWarnf("patch %s for android tun: %v", item.label, err)
			continue
		}
		return patched, "patched-" + item.label, nil
	}

	return []byte(renderAndroidTunCoreConfigYAML(spec, inheritedFD)), "android-tun-stub", nil
}

func coreYAMLLooksLikeDataPlane(raw []byte) bool {
	s := string(raw)
	if strings.Contains(s, "type: glx") || strings.Contains(s, "type: \"glx\"") {
		return true
	}
	// Heuristic: PROXY group lists more than DIRECT-only stub.
	if strings.Contains(s, "name: PROXY") && strings.Contains(s, "MATCH,PROXY") {
		return true
	}
	return false
}

func patchCoreYAMLForAndroidTUN(raw []byte, inheritedFD int, spec dataplaneSpec) ([]byte, error) {
	lines := strings.Split(string(raw), "\n")
	var out []string
	inTun := false
	hasIPv6Top := false
	for _, line := range lines {
		if strings.HasPrefix(line, "ipv6:") && !strings.HasPrefix(line, " ") {
			hasIPv6Top = true
		}
	}
	for _, line := range lines {
		if isTopLevelYAMLKey(line) {
			key := strings.TrimSuffix(strings.TrimSpace(line), ":")
			if key == "tun" {
				if !inTun {
					inTun = true
					if !hasIPv6Top {
						out = append(out, "ipv6: false")
						hasIPv6Top = true
					}
					out = append(out, strings.Split(strings.TrimRight(renderAndroidTunSectionYAML(spec, inheritedFD), "\n"), "\n")...)
				}
				continue
			}
			inTun = false
		}
		if inTun {
			continue
		}
		out = append(out, line)
	}
	if !inTun {
		// No tun section: prepend android tun block before dns/proxies if possible.
		var merged []string
		inserted := false
		for _, line := range out {
			if !inserted && isTopLevelYAMLKey(line) {
				key := strings.TrimSuffix(strings.TrimSpace(line), ":")
				if key == "dns" || key == "proxies" || key == "proxy-groups" || key == "rules" {
					if !hasIPv6Top {
						merged = append(merged, "ipv6: false")
						hasIPv6Top = true
					}
					merged = append(merged, strings.Split(strings.TrimRight(renderAndroidTunSectionYAML(spec, inheritedFD), "\n"), "\n")...)
					inserted = true
				}
			}
			merged = append(merged, line)
		}
		out = merged
	}
	return []byte(strings.Join(out, "\n")), nil
}

func isTopLevelYAMLKey(line string) bool {
	if line == "" || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "#") {
		return false
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		if (c >= 'a' && c <= 'z') || c == '-' || c == '_' {
			continue
		}
		if c == ':' {
			return i > 0
		}
		return false
	}
	return false
}

func renderAndroidTunSectionYAML(spec dataplaneSpec, inheritedFD int) string {
	stack := dataplaneTunStack(spec)
	gateway := dataplaneTunIPv4Address(spec)
	hijackDNS := dataplaneTunHijackDNS(spec)
	hijackLines := strings.Builder{}
	for _, one := range hijackDNS {
		value := strings.TrimSpace(one)
		if value == "" {
			continue
		}
		hijackLines.WriteString("    - ")
		hijackLines.WriteString(value)
		hijackLines.WriteByte('\n')
	}
	if hijackLines.Len() == 0 {
		hijackLines.WriteString("    - any:53\n")
	}
	return fmt.Sprintf(`tun:
  enable: true
  stack: %s
  mtu: %d
  file-descriptor: %d
  auto-route: false
  auto-detect-interface: false
  strict-route: false
  inet4-address:
    - %s/%d
  inet6-address: []
  dns-hijack:
%s  disable-icmp-forwarding: false
  icmp-mode: proxy
`, stack, dataplaneTunMTU(spec), inheritedFD, gateway, dataplaneTunIPv4Prefix(spec), hijackLines.String())
}

func (s *supervisor) detachAndroidTunFromCore() error {
	if runtime.GOOS != "android" {
		return nil
	}
	s.clearAndroidTunFD()
	state := strings.TrimSpace(s.getConnectStatus().State)
	if state != "" && state != "DISCONNECTED" && state != "DISCONNECTING" {
		s.setConnectState("CONNECTED_CONTROL", "", "")
	}
	hostInfof("detach android tun: host status downgraded to CONNECTED_CONTROL (core bridge owns data-plane teardown)")
	return nil
}

func writeAndroidTunCoreConfig(path string, inheritedFD int) error {
	body := renderAndroidTunCoreConfigYAML(dataplaneSpec{
		VpnSpec:       defaultAndroidVPNSpec(),
		TunAttachSpec: defaultAndroidTunAttachSpec(),
	}, inheritedFD)
	return os.WriteFile(path, []byte(body), 0o644)
}

func renderAndroidTunCoreConfigYAML(spec dataplaneSpec, inheritedFD int) string {
	// auto-route off: routing is done by Android VpnService; core only reads/writes the TUN fd.
	primaryDNS, fallbackDNS := dataplanePrimaryAndFallbackDNS(spec)
	var sb bytes.Buffer
	sb.WriteString(`mixed-port: 0
allow-lan: false
ipv6: false
mode: rule
log-level: ` + runtimeCoreLogLevelText() + `
`)
	sb.WriteString(renderAndroidTunSectionYAML(spec, inheritedFD))
	sb.WriteString(`dns:
  enable: true
  ipv6: false
  listen: 127.0.0.1:1053
  enhanced-mode: redir-host
  nameserver:
    - ` + primaryDNS + `
  fallback:
    - ` + fallbackDNS + `
  fallback-filter:
    geoip: false
proxies:
proxy-groups:
  - name: PROXY
    type: select
    proxies:
      - DIRECT
rules:
  - DOMAIN,app.v4.oceanbluecloud.com,DIRECT
  - DOMAIN,ctrl.v4.oceanbluecloud.com,DIRECT
  - DOMAIN,bss.v4.oceanbluecloud.com,DIRECT
  - MATCH,REJECT
`)
	return sb.String()
}

func (s *supervisor) writeAppliedCoreConfigFiles(cfg []byte) error {
	generatedPath := filepath.Join(s.cfg.runtimeDir, "core-config.generated.yaml")
	lastGoodPath := filepath.Join(s.cfg.runtimeDir, "core-config.last-good.yaml")
	if err := os.WriteFile(generatedPath, cfg, 0o644); err != nil {
		return fmt.Errorf("write generated config: %w", err)
	}
	if err := os.WriteFile(lastGoodPath, cfg, 0o644); err != nil {
		return fmt.Errorf("write last-good config: %w", err)
	}
	if err := os.WriteFile(s.cfg.configPath, cfg, 0o644); err != nil {
		return fmt.Errorf("apply config to %s: %w", s.cfg.configPath, err)
	}
	return nil
}

func (s *supervisor) appendAndroidTunExtraFiles(cmd *exec.Cmd) {
	if runtime.GOOS != "android" || s.androidTunHold == nil {
		return
	}
	cmd.ExtraFiles = append(cmd.ExtraFiles, s.androidTunHold)
}

func (s *supervisor) apiHostTunAttach(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeRawJSONMap(w, http.StatusMethodNotAllowed, map[string]any{"code": 405, "message": "method not allowed"})
		return
	}
	resp := s.runtimeAttachTunFD(s.getAndroidTunFD())
	if code, _ := resp["code"].(int); code != 0 {
		writeRawJSONMap(w, http.StatusBadRequest, resp)
		return
	}
	writeRawJSONMap(w, http.StatusOK, resp)
}

func (s *supervisor) apiHostTunDetach(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeRawJSONMap(w, http.StatusMethodNotAllowed, map[string]any{"code": 405, "message": "method not allowed"})
		return
	}
	resp := s.runtimeDetachTun()
	if code, _ := resp["code"].(int); code != 0 {
		writeRawJSONMap(w, http.StatusBadRequest, resp)
		return
	}
	writeRawJSONMap(w, http.StatusOK, resp)
}

func (s *supervisor) apiHostTunStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeRawJSONMap(w, http.StatusMethodNotAllowed, map[string]any{"code": 405, "message": "method not allowed"})
		return
	}
	writeRawJSONMap(w, http.StatusOK, s.runtimeTunStatus())
}
