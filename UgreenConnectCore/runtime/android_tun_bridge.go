//go:build android

package coreruntime

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/listener"
	"github.com/metacubex/mihomo/log"
	"github.com/metacubex/mihomo/tunnel"
	"golang.org/x/sys/unix"
)

const (
	coreTunBridgeSocketName = "core-tun.sock"
	coreTunBridgeStatusName = "core-tun-bridge.json"
)

var coreTunBridgeOnce sync.Once

type coreTunBridgeStatus struct {
	Attached  bool      `json:"attached"`
	Version   int64     `json:"version,omitempty"`
	Hash      string    `json:"hash,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
	Message   string    `json:"message,omitempty"`
}

func StartAndroidTunBridge() {
	if runtime.GOOS != "android" {
		return
	}
	coreTunBridgeOnce.Do(func() {
		writeCoreTunBridgeStatus(coreTunBridgeStatus{
			Attached:  false,
			UpdatedAt: time.Now(),
			Message:   "bridge initialized",
		})
		go runAndroidTunBridgeListener()
	})
}

func coreRuntimeDir() string {
	if value := strings.TrimSpace(os.Getenv("UGREENCONNECT_RUNTIME_DIR")); value != "" {
		return value
	}
	if value := strings.TrimSpace(os.Getenv("CLASH_HOME_DIR")); value != "" {
		return value
	}
	return "."
}

func coreTunBridgeSocketPath() string {
	return filepath.Join(coreRuntimeDir(), coreTunBridgeSocketName)
}

func coreTunBridgeStatusPath() string {
	return filepath.Join(coreRuntimeDir(), coreTunBridgeStatusName)
}

func writeCoreTunBridgeStatus(status coreTunBridgeStatus) {
	status.UpdatedAt = time.Now()
	raw, err := json.MarshalIndent(status, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(coreTunBridgeStatusPath(), raw, 0o644)
}

func runAndroidTunBridgeListener() {
	path := coreTunBridgeSocketPath()
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		log.Errorln("[ANDROID-TUN-BRIDGE] listen failed on %s: %v", path, err)
		writeCoreTunBridgeStatus(coreTunBridgeStatus{Attached: false, Message: err.Error()})
		return
	}
	log.Infoln("[ANDROID-TUN-BRIDGE] listening on %s", path)
	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Warnln("[ANDROID-TUN-BRIDGE] accept failed: %v", err)
			time.Sleep(200 * time.Millisecond)
			continue
		}
		go handleAndroidTunBridgeConn(conn)
	}
}

func handleAndroidTunBridgeConn(conn net.Conn) {
	defer conn.Close()
	uconn, ok := conn.(*net.UnixConn)
	if !ok {
		_, _ = conn.Write([]byte{1})
		return
	}
	cmd, fd, err := recvAndroidTunBridgeMessage(uconn)
	if err != nil {
		log.Warnln("[ANDROID-TUN-BRIDGE] recv failed: %v", err)
		writeCoreTunBridgeStatus(coreTunBridgeStatus{Attached: false, Message: err.Error()})
		_, _ = conn.Write([]byte{1})
		return
	}
	switch cmd {
	case 'A':
		if err := ApplyAndroidTunBridgeAttach(fd); err != nil {
			log.Errorln("[ANDROID-TUN-BRIDGE] attach failed: %v", err)
			writeCoreTunBridgeStatus(coreTunBridgeStatus{Attached: false, Message: err.Error()})
			_, _ = conn.Write([]byte{1})
			return
		}
		_, _ = conn.Write([]byte{0})
	case 'D':
		if err := ApplyAndroidTunBridgeDetach(); err != nil {
			log.Errorln("[ANDROID-TUN-BRIDGE] detach failed: %v", err)
			writeCoreTunBridgeStatus(coreTunBridgeStatus{Attached: false, Message: err.Error()})
			_, _ = conn.Write([]byte{1})
			return
		}
		_, _ = conn.Write([]byte{0})
	default:
		log.Warnln("[ANDROID-TUN-BRIDGE] unknown command=%q", cmd)
		_, _ = conn.Write([]byte{1})
	}
}

func recvAndroidTunBridgeMessage(conn *net.UnixConn) (byte, int, error) {
	buf := make([]byte, 32)
	oob := make([]byte, unix.CmsgSpace(4))
	n, oobn, _, _, err := conn.ReadMsgUnix(buf, oob)
	if err != nil {
		return 0, -1, err
	}
	if n == 0 {
		return 0, -1, errors.New("empty bridge payload")
	}
	cmd := buf[0]
	fd := -1
	if oobn > 0 {
		msgs, err := unix.ParseSocketControlMessage(oob[:oobn])
		if err != nil {
			return 0, -1, err
		}
		for _, msg := range msgs {
			fds, err := unix.ParseUnixRights(&msg)
			if err != nil {
				return 0, -1, err
			}
			if len(fds) > 0 {
				fd = fds[0]
				break
			}
		}
	}
	return cmd, fd, nil
}

type androidDataplaneSpec struct {
	Version int64  `json:"version"`
	Hash    string `json:"hash"`
	VpnSpec struct {
		MTU              int      `json:"mtu"`
		IPv4Address      string   `json:"ipv4Address"`
		IPv4PrefixLength int      `json:"ipv4PrefixLength"`
		DNSServers       []string `json:"dnsServers"`
	} `json:"vpnSpec"`
	TunAttachSpec struct {
		Stack     string   `json:"stack"`
		Gateway   string   `json:"gateway"`
		HijackDNS []string `json:"hijackDns"`
	} `json:"tunAttachSpec"`
}

func readAndroidDataplaneSpec() (androidDataplaneSpec, error) {
	var spec androidDataplaneSpec
	path := filepath.Join(coreRuntimeDir(), "dataplane-spec.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return spec, err
	}
	err = json.Unmarshal(raw, &spec)
	return spec, err
}

func candidateAndroidCoreConfigPaths() []string {
	runtimeDir := coreRuntimeDir()
	return []string{
		filepath.Join(runtimeDir, "core-config.last-good.yaml"),
		filepath.Join(runtimeDir, "core-config.generated.yaml"),
		filepath.Join(runtimeDir, "config.yaml"),
	}
}

func readAndroidFullConfig() ([]byte, string, error) {
	for _, path := range candidateAndroidCoreConfigPaths() {
		raw, err := os.ReadFile(path)
		if err != nil || len(raw) == 0 {
			continue
		}
		if bytes.Contains(raw, []byte("type: glx")) || bytes.Contains(raw, []byte("MATCH,PROXY")) {
			return raw, path, nil
		}
	}
	return nil, "", errors.New("android full config not found")
}

func ApplyAndroidTunBridgeAttach(fd int) error {
	if fd < 0 {
		return errors.New("missing tun fd for attach")
	}
	spec, err := readAndroidDataplaneSpec()
	if err != nil {
		return fmt.Errorf("read dataplane spec: %w", err)
	}
	return applyAndroidTunBridgeAttach(spec, fd)
}

func ApplyAndroidTunBridgeAttachSpec(dataplaneSpecJSON string, fd int) error {
	if fd < 0 {
		return errors.New("missing tun fd for attach")
	}
	var spec androidDataplaneSpec
	if err := json.Unmarshal([]byte(strings.TrimSpace(dataplaneSpecJSON)), &spec); err != nil {
		return fmt.Errorf("parse dataplane spec: %w", err)
	}
	return applyAndroidTunBridgeAttach(spec, fd)
}

func applyAndroidTunBridgeAttach(spec androidDataplaneSpec, fd int) error {
	raw, cfgPath, err := readAndroidFullConfig()
	if err != nil {
		return err
	}
	patched, err := patchAndroidTunCoreYAML(raw, spec, fd)
	if err != nil {
		return err
	}
	cfg, err := executor.ParseWithBytes(patched)
	if err != nil {
		return fmt.Errorf("parse patched config: %w", err)
	}
	cfg.General.Tun.Sort()
	if !cfg.General.Tun.Enable {
		err := errors.New("patched config did not enable tun")
		writeCoreTunBridgeStatus(coreTunBridgeStatus{
			Attached: false,
			Version:  spec.Version,
			Hash:     spec.Hash,
			Message:  err.Error(),
		})
		return err
	}
	if cfg.General.Tun.FileDescriptor != fd {
		err := fmt.Errorf("patched config fd mismatch: got=%d want=%d", cfg.General.Tun.FileDescriptor, fd)
		writeCoreTunBridgeStatus(coreTunBridgeStatus{
			Attached: false,
			Version:  spec.Version,
			Hash:     spec.Hash,
			Message:  err.Error(),
		})
		return err
	}
	executor.ApplyConfig(cfg, true)
	if err := listener.ReCreateTunWithError(cfg.General.Tun, tunnel.Tunnel); err != nil {
		wrapped := fmt.Errorf("start android tun listener: %w", err)
		writeCoreTunBridgeStatus(coreTunBridgeStatus{
			Attached: false,
			Version:  spec.Version,
			Hash:     spec.Hash,
			Message:  wrapped.Error(),
		})
		return wrapped
	}
	if err := verifyAndroidTunBridgeAttached(fd); err != nil {
		writeCoreTunBridgeStatus(coreTunBridgeStatus{
			Attached: false,
			Version:  spec.Version,
			Hash:     spec.Hash,
			Message:  err.Error(),
		})
		return err
	}
	stack := normalizeAndroidTunStack(spec.TunAttachSpec.Stack)
	log.Infoln("[ANDROID-TUN-BRIDGE] attached fd=%d stack=%s using %s version=%d hash=%s", fd, stack, cfgPath, spec.Version, spec.Hash)
	writeCoreTunBridgeStatus(coreTunBridgeStatus{
		Attached: true,
		Version:  spec.Version,
		Hash:     spec.Hash,
		Message:  fmt.Sprintf("fd=%d stack=%s", fd, stack),
	})
	return nil
}

func verifyAndroidTunBridgeAttached(expectedFD int) error {
	current := listener.GetTunConf()
	if !current.Enable {
		return errors.New("tun listener is not enabled after attach")
	}
	if current.FileDescriptor != expectedFD {
		return fmt.Errorf("tun listener fd mismatch after attach: got=%d want=%d", current.FileDescriptor, expectedFD)
	}
	return nil
}

func ApplyAndroidTunBridgeDetach() error {
	current := listener.GetTunConf()
	if !current.Enable {
		writeCoreTunBridgeStatus(coreTunBridgeStatus{
			Attached: false,
			Message:  "tun already detached",
		})
		return nil
	}
	current.Enable = false
	current.FileDescriptor = 0
	listener.ReCreateTun(current, tunnel.Tunnel)
	log.Infoln("[ANDROID-TUN-BRIDGE] detached tun listener in-process")
	writeCoreTunBridgeStatus(coreTunBridgeStatus{
		Attached: false,
		Message:  "detached",
	})
	return nil
}

func patchAndroidTunCoreYAML(raw []byte, spec androidDataplaneSpec, fd int) ([]byte, error) {
	lines := strings.Split(string(raw), "\n")
	var out []string
	inTun := false
	for _, line := range lines {
		if isTopLevelYAMLKey(line) {
			key := strings.TrimSuffix(strings.TrimSpace(line), ":")
			if key == "tun" {
				if !inTun {
					inTun = true
					out = append(out, strings.Split(strings.TrimRight(renderAndroidTunSectionYAML(spec, fd), "\n"), "\n")...)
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

func renderAndroidTunSectionYAML(spec androidDataplaneSpec, fd int) string {
	stack := normalizeAndroidTunStack(spec.TunAttachSpec.Stack)
	mtu := spec.VpnSpec.MTU
	if mtu <= 0 {
		mtu = 1400
	}
	gateway := strings.TrimSpace(spec.TunAttachSpec.Gateway)
	if gateway == "" {
		gateway = spec.VpnSpec.IPv4Address
	}
	if gateway == "" {
		gateway = "198.18.0.1"
	}
	prefix := spec.VpnSpec.IPv4PrefixLength
	if prefix <= 0 {
		prefix = 30
	}
	hijack := spec.TunAttachSpec.HijackDNS
	if len(hijack) == 0 {
		hijack = []string{"any:53"}
	}
	var hijackLines strings.Builder
	for _, one := range hijack {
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
`, stack, mtu, fd, gateway, prefix, hijackLines.String())
}

func normalizeAndroidTunStack(stack string) string {
	switch strings.TrimSpace(strings.ToLower(stack)) {
	case "":
		return "system"
	default:
		return strings.TrimSpace(stack)
	}
}
