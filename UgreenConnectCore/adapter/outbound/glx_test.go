package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestClassifyGLXFrameDataBitPrecedesControlBit(t *testing.T) {
	tests := []struct {
		name     string
		verFlags uint8
		want     glxFrameKind
	}{
		{name: "data", verFlags: glxDataVerFlags, want: glxFrameKindData},
		{name: "control", verFlags: glxCtrlVerFlags, want: glxFrameKindControl},
		{name: "data and control", verFlags: glxDataVerFlags | glxCtrlVerFlags, want: glxFrameKindData},
		{name: "neither", verFlags: 0, want: glxFrameKindUnknown},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifyGLXFrame(tt.verFlags); got != tt.want {
				t.Fatalf("classifyGLXFrame(0x%02x) = %d, want %d", tt.verFlags, got, tt.want)
			}
		})
	}
}

func TestGLXLocalRouteResolverResolveFromRuntimeFiles(t *testing.T) {
	runtimeDir := t.TempDir()
	homeDir := t.TempDir()
	confDir := filepath.Join(runtimeDir, "conf.d")
	if err := os.MkdirAll(confDir, 0o755); err != nil {
		t.Fatalf("mkdir conf.d: %v", err)
	}
	if err := os.WriteFile(filepath.Join(confDir, "group-white.txt"), []byte("203.0.113.0/24\n"), 0o644); err != nil {
		t.Fatalf("write white ip: %v", err)
	}
	acc := glxEdgeAccConfig{
		Groups: []glxEdgeAccGroup{{
			Name:       "HK",
			Default:    true,
			ExportList: []string{"sn-001"},
			WhiteIP:    "group-white.txt",
		}},
	}
	raw, err := json.Marshal(acc)
	if err != nil {
		t.Fatalf("marshal acc: %v", err)
	}
	if err := os.WriteFile(filepath.Join(runtimeDir, "edge-acc-config.json"), raw, 0o644); err != nil {
		t.Fatalf("write acc config: %v", err)
	}

	resolver := newGLXLocalRouteResolver(&GLXOption{
		RouteResolverRuntimeDir: runtimeDir,
		RouteResolverHomeDir:    homeDir,
	})
	if resolver == nil {
		t.Fatal("expected local resolver")
	}
	resolver.snNELMu.Lock()
	resolver.snNELCache["sn-001"] = glxSNNELCacheEntry{
		NELs:      []string{"19.7.0"},
		ExpiresAt: time.Now().Add(time.Minute),
	}
	resolver.snNELMu.Unlock()

	routeExt, routeLabel, source, sn, nel, err := resolver.Resolve(context.Background(), netip.MustParseAddr("203.0.113.8"))
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if sn != "sn-001" {
		t.Fatalf("sn=%q want sn-001", sn)
	}
	if nel != "19.7.0" {
		t.Fatalf("nel=%q want 19.7.0", nel)
	}
	if source != "mqtt-cache" {
		t.Fatalf("source=%q want mqtt-cache", source)
	}
	if routeExt != 0 {
		t.Fatalf("routeExt=%d want 0", routeExt)
	}
	wantRoute40, ok := glxNELAddrToRouteLabel("19.7.0")
	if !ok {
		t.Fatal("expected valid nel")
	}
	if routeLabel != uint32(wantRoute40&0xffffffff) {
		t.Fatalf("routeLabel=%d want=%d", routeLabel, uint32(wantRoute40&0xffffffff))
	}
}

func TestGLXControlLoopImmediatePortRegister(t *testing.T) {
	serverConn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		t.Fatalf("listen udp server: %v", err)
	}
	defer serverConn.Close()

	serverDone := make(chan struct{})
	var seenPortRegister atomic.Bool
	go func() {
		defer close(serverDone)
		buf := make([]byte, 2048)
		_ = serverConn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, clientAddr, err := serverConn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n < glxFrameHeaderSize {
			return
		}
		h := decodeGLXHeader24(buf[:glxFrameHeaderSize])
		if h.flagsRsvCt != glxCtrlPortRegister {
			return
		}
		var req glxCtrlPortReg
		if req.decode(buf[glxFrameHeaderSize:n]) != nil {
			return
		}
		seenPortRegister.Store(true)
		req.VerFlags |= glxPortRegisterAckBit
		body := make([]byte, req.size())
		if req.encode(body) != nil {
			return
		}
		reply := make([]byte, glxFrameHeaderSize+len(body))
		replyHdr := glxHeader24{
			magic:      glxMagicValue,
			verFlags:   glxCtrlVerFlags,
			flagsRsvCt: glxCtrlPortRegister,
			dstLinkID:  h.dstLinkID,
			flowID:     glxNoFlowID,
		}
		replyHdr.encode(reply[:glxFrameHeaderSize])
		copy(reply[glxFrameHeaderSize:], body)
		_, _ = serverConn.WriteToUDP(reply, clientAddr)
	}()

	clientConn, err := net.DialUDP("udp", nil, serverConn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatalf("dial udp client: %v", err)
	}

	session := &glxSession{
		remoteAddr:      serverConn.LocalAddr().String(),
		udpConn:         clientConn,
		connID:          1,
		connSerial:      1,
		key:             glxSessionKey{server: "127.0.0.1", port: serverConn.LocalAddr().(*net.UDPAddr).Port, tunnelID: 275, linkID: 12345},
		routeExt:        0,
		routeLabel:      1600350,
		ctrlWaiters:     make(map[uint8]chan []byte),
		closed:          make(chan struct{}),
		ready:           make(chan struct{}),
		opaque:          0x12345678,
		cfgVersion:      1,
		businessRoutes:  make(map[uint64]struct{}),
		localRouteLabel: 1600350,
	}
	session.markRxAt(time.Now())
	session.markTxAt(time.Now())
	defer session.closeSession(context.Canceled)

	go session.readLoop(session.udpConn, 1, 1)
	go session.controlLoop()

	select {
	case <-session.ready:
	case <-time.After(2 * time.Second):
		t.Fatalf("session did not become ready within 2s; state=%s", session.stateString())
	}

	if !seenPortRegister.Load() {
		t.Fatal("expected immediate port-register send before first 5s ticker")
	}

	<-serverDone
}

func TestGLXRedialDoesNotReusePreviousLocalAddress(t *testing.T) {
	serverConn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen udp server: %v", err)
	}
	defer serverConn.Close()

	remoteAddr := serverConn.LocalAddr().(*net.UDPAddr)
	oldConn, err := net.DialUDP("udp", nil, remoteAddr)
	if err != nil {
		t.Fatalf("dial old udp client: %v", err)
	}

	var redialLocalAddr *net.UDPAddr
	session := &glxSession{
		remoteAddr: serverConn.LocalAddr().String(),
		udpConn:    oldConn,
		connID:     1,
		connSerial: 1,
		key: glxSessionKey{
			server: "127.0.0.1",
			port:   remoteAddr.Port,
		},
		closed: make(chan struct{}),
		ready:  make(chan struct{}),
		dialUDP: func(network string, localAddr, remoteAddr *net.UDPAddr) (*net.UDPConn, error) {
			redialLocalAddr = localAddr
			return net.DialUDP(network, localAddr, remoteAddr)
		},
	}
	defer session.closeSession(context.Canceled)

	if err := session.redial(); err != nil {
		t.Fatalf("redial: %v", err)
	}
	if redialLocalAddr != nil {
		t.Fatalf("redial reused stale local address %s; want nil so Windows selects the active interface", redialLocalAddr)
	}
}

func TestGLXRecoveryWaitsForPhysicalEgressBeforeDial(t *testing.T) {
	var (
		egressMu sync.RWMutex
		egress   glxNetworkEgressSnapshot
		ready    bool
	)
	dialed := make(chan *net.UDPAddr, 1)
	session := &glxSession{
		remoteAddr:            "127.0.0.1:9",
		key:                   glxSessionKey{server: "127.0.0.1", port: 9},
		closed:                make(chan struct{}),
		ready:                 make(chan struct{}),
		requirePhysicalEgress: true,
		recoveryEgressProvider: func() (glxNetworkEgressSnapshot, bool) {
			egressMu.RLock()
			defer egressMu.RUnlock()
			return egress, ready
		},
		recoveryEgressValidator: func(glxNetworkEgressSnapshot, netip.Addr) error {
			return nil
		},
		dialUDP: func(_ string, localAddr, _ *net.UDPAddr) (*net.UDPConn, error) {
			dialed <- localAddr
			return nil, errors.New("injected dial failure")
		},
	}
	session.networkGeneration.Store(7)
	defer func() {
		session.closeSession(context.Canceled)
		waitGLXRecoveryStopped(t, session)
	}()

	if !session.requestRecovery("write-data", 7) {
		t.Fatal("recovery request was not accepted")
	}
	select {
	case local := <-dialed:
		t.Fatalf("dial started before physical egress was ready: local=%v", local)
	case <-time.After(75 * time.Millisecond):
	}

	egressMu.Lock()
	egress = glxNetworkEgressSnapshot{
		Generation: 7,
		Interface:  "WLAN",
		Index:      10,
		Addresses:  []netip.Addr{netip.MustParseAddr("192.168.130.66")},
		RouteState: "READY",
	}
	ready = true
	egressMu.Unlock()
	session.signalRecoveryWake()

	select {
	case local := <-dialed:
		if local == nil || !local.IP.Equal(net.ParseIP("192.168.130.66")) {
			t.Fatalf("recovery local=%v want 192.168.130.66", local)
		}
	case <-time.After(time.Second):
		t.Fatal("recovery did not start after physical egress became ready")
	}
}

func TestSelectGLXRecoveryLocalAddressRejectsTunEgress(t *testing.T) {
	snapshot := glxNetworkEgressSnapshot{
		Generation:   3,
		Interface:    "Meta",
		TunInterface: "Meta",
		Index:        50,
		Addresses:    []netip.Addr{netip.MustParseAddr("100.63.1.46")},
		RouteState:   "READY",
	}

	if _, err := selectGLXRecoveryLocalAddress(snapshot, netip.MustParseAddr("61.145.124.80")); err == nil {
		t.Fatal("expected Meta/TUN egress to be rejected")
	}
}

func TestGLXRecoveryNewGenerationPreemptsHandshake(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen UDP: %v", err)
	}
	defer server.Close()
	remote := server.LocalAddr().(*net.UDPAddr)
	dialed := make(chan struct{}, 4)
	session := &glxSession{
		remoteAddr:  remote.String(),
		key:         glxSessionKey{server: "127.0.0.1", port: remote.Port, tunnelID: 1, linkID: 2},
		closed:      make(chan struct{}),
		ready:       make(chan struct{}),
		ctrlWaiters: make(map[uint8]chan []byte),
		dialUDP: func(network string, localAddr, remoteAddr *net.UDPAddr) (*net.UDPConn, error) {
			conn, dialErr := net.DialUDP(network, localAddr, remoteAddr)
			if dialErr == nil {
				dialed <- struct{}{}
			}
			return conn, dialErr
		},
	}
	defer func() {
		session.closeSession(context.Canceled)
		waitGLXRecoveryStopped(t, session)
	}()

	if !session.requestRecovery("interface-generation-1", 1) {
		t.Fatal("generation 1 recovery was not accepted")
	}
	select {
	case <-dialed:
	case <-time.After(time.Second):
		t.Fatal("generation 1 did not start dialing")
	}

	started := time.Now()
	if session.requestRecovery("interface-generation-2", 2) {
		t.Fatal("generation 2 should preempt the existing worker, not start another worker")
	}
	select {
	case <-dialed:
		if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
			t.Fatalf("generation 2 dial took %s; stale handshake was not preempted", elapsed)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("generation 2 did not preempt the stale handshake")
	}
}

func TestGLXRedialResetsStaleBFDState(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen UDP: %v", err)
	}
	defer server.Close()
	remote := server.LocalAddr().(*net.UDPAddr)
	oldConn, err := net.DialUDP("udp4", nil, remote)
	if err != nil {
		t.Fatalf("dial old UDP: %v", err)
	}
	session := &glxSession{
		remoteAddr: remote.String(),
		udpConn:    oldConn,
		connID:     1,
		connSerial: 1,
		key:        glxSessionKey{server: "127.0.0.1", port: remote.Port},
		closed:     make(chan struct{}),
		ready:      make(chan struct{}),
		dialUDP:    net.DialUDP,
	}
	defer session.closeSession(context.Canceled)
	session.bfdLinkState.Store(uint32(glxBFDStateUp))
	session.bfdTunnelState.Store(uint32(glxBFDStateUp))
	session.bfdLinkLastRecvUS.Store(time.Now().Add(-time.Minute).UnixMicro())
	session.bfdTunLastRecvUS.Store(time.Now().Add(-time.Minute).UnixMicro())

	if err := session.redial(); err != nil {
		t.Fatalf("redial: %v", err)
	}
	if got := session.getLinkBFDState(); got != glxBFDStateDown {
		t.Fatalf("link BFD state=%d want down", got)
	}
	if got := session.getTunnelBFDState(); got != glxBFDStateDown {
		t.Fatalf("tunnel BFD state=%d want down", got)
	}
	if got := session.bfdLinkLastRecvUS.Load(); got != 0 {
		t.Fatalf("link BFD timestamp=%d want 0", got)
	}
	if got := session.bfdTunLastRecvUS.Load(); got != 0 {
		t.Fatalf("tunnel BFD timestamp=%d want 0", got)
	}
}

func TestCloseAllGLXSessionsWaitsForReadLoopDrain(t *testing.T) {
	defer glxDraining.Store(false)
	key := glxSessionKey{server: "127.0.0.1", port: 9, tunnelID: 77, linkID: 88}
	session := &glxSession{
		remoteAddr: "127.0.0.1:9",
		key:        key,
		closed:     make(chan struct{}),
		ready:      make(chan struct{}),
	}
	session.readLoopWG.Add(1)
	go func() {
		defer session.readLoopWG.Done()
		<-session.closed
		time.Sleep(75 * time.Millisecond)
	}()
	sharedGLXSessionManager.mu.Lock()
	sharedGLXSessionManager.sessions[key] = session
	sharedGLXSessionManager.mu.Unlock()
	defer func() {
		sharedGLXSessionManager.mu.Lock()
		delete(sharedGLXSessionManager.sessions, key)
		sharedGLXSessionManager.mu.Unlock()
	}()

	started := time.Now()
	if closed := CloseAllGLXSessions("test-drain"); closed != 1 {
		t.Fatalf("closed sessions=%d want 1", closed)
	}
	if elapsed := time.Since(started); elapsed < 75*time.Millisecond {
		t.Fatalf("close returned before read loop drained: %s", elapsed)
	}
}

func TestGLXSessionCreationRejectedWhileDraining(t *testing.T) {
	glxDraining.Store(true)
	defer glxDraining.Store(false)
	manager := &glxSessionManager{sessions: make(map[glxSessionKey]*glxSession)}

	if _, err := manager.getOrCreate(&GLXOption{Server: "127.0.0.1", Port: 9}); err == nil {
		t.Fatal("expected session creation to be rejected while draining")
	}
}

func TestGLXRecoveryRequestsAreSingleflight(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var startedOnce sync.Once
	var dialCalls atomic.Int32
	session := &glxSession{
		remoteAddr: "127.0.0.1:9",
		key: glxSessionKey{
			server: "127.0.0.1",
			port:   9,
		},
		closed: make(chan struct{}),
		ready:  make(chan struct{}),
		dialUDP: func(_ string, _, _ *net.UDPAddr) (*net.UDPConn, error) {
			dialCalls.Add(1)
			startedOnce.Do(func() { close(started) })
			<-release
			return nil, errors.New("injected dial failure")
		},
	}

	if !session.requestRecovery("network-change", 7) {
		t.Fatal("first recovery request was not accepted")
	}
	for i := 0; i < 20; i++ {
		if session.requestRecovery("write-error", 7) {
			t.Fatalf("duplicate recovery request %d started another recovery", i)
		}
	}

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("recovery did not start dialing")
	}
	if got := dialCalls.Load(); got != 1 {
		t.Fatalf("dial calls=%d want=1 while recovery is in flight", got)
	}

	session.closeSession(context.Canceled)
	close(release)
	deadline := time.Now().Add(time.Second)
	for session.recoveryInFlight.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if session.recoveryInFlight.Load() {
		t.Fatal("recovery did not stop after session close")
	}
}

func TestGLXWriteFailureRequestsRecovery(t *testing.T) {
	oldConn, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9})
	if err != nil {
		t.Fatalf("dial old udp client: %v", err)
	}
	if err := oldConn.Close(); err != nil {
		t.Fatalf("close old udp client: %v", err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	var startedOnce sync.Once
	session := &glxSession{
		remoteAddr: "127.0.0.1:9",
		udpConn:    oldConn,
		connID:     1,
		connSerial: 1,
		key: glxSessionKey{
			server: "127.0.0.1",
			port:   9,
		},
		closed: make(chan struct{}),
		ready:  make(chan struct{}),
		dialUDP: func(_ string, _, _ *net.UDPAddr) (*net.UDPConn, error) {
			startedOnce.Do(func() { close(started) })
			<-release
			return nil, errors.New("injected dial failure")
		},
	}

	if _, _, _, _, err := session.writeDatagram([]byte{1}, "test"); err == nil {
		t.Fatal("writeDatagram succeeded on a closed socket")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("write failure did not trigger recovery")
	}

	session.closeSession(context.Canceled)
	close(release)
	waitGLXRecoveryStopped(t, session)
}

func TestGLXBFDTimeoutRequestsSocketRecovery(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var startedOnce sync.Once
	session := &glxSession{
		remoteAddr: "127.0.0.1:9",
		key:        glxSessionKey{server: "127.0.0.1", port: 9},
		closed:     make(chan struct{}),
		ready:      make(chan struct{}),
		state:      glxStateActive,
		dialUDP: func(_ string, _, _ *net.UDPAddr) (*net.UDPConn, error) {
			startedOnce.Do(func() { close(started) })
			<-release
			return nil, errors.New("injected dial failure")
		},
	}
	session.bfdLinkState.Store(uint32(glxBFDStateUp))
	session.bfdLinkDetectMult.Store(1)
	session.bfdLinkDesiredUS.Store(1)
	session.bfdLinkLastRecvUS.Store(time.Now().Add(-time.Second).UnixMicro())

	session.checkBFDTimeouts()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("BFD timeout did not trigger socket recovery")
	}

	session.closeSession(context.Canceled)
	close(release)
	waitGLXRecoveryStopped(t, session)
}

func TestNotifyGLXNetworkChangeRequestsSharedSessionRecovery(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var startedOnce sync.Once
	key := glxSessionKey{server: "127.0.0.1", port: 9, tunnelID: 9001, linkID: 9002}
	session := &glxSession{
		remoteAddr: "127.0.0.1:9",
		key:        key,
		closed:     make(chan struct{}),
		ready:      make(chan struct{}),
		dialUDP: func(_ string, _, _ *net.UDPAddr) (*net.UDPConn, error) {
			startedOnce.Do(func() { close(started) })
			<-release
			return nil, errors.New("injected dial failure")
		},
	}
	sharedGLXSessionManager.mu.Lock()
	sharedGLXSessionManager.sessions[key] = session
	sharedGLXSessionManager.mu.Unlock()
	defer func() {
		session.closeSession(context.Canceled)
		sharedGLXSessionManager.mu.Lock()
		delete(sharedGLXSessionManager.sessions, key)
		sharedGLXSessionManager.mu.Unlock()
	}()

	generation := NotifyGLXNetworkChange("test-interface-change")
	if generation == 0 {
		t.Fatal("network generation was not advanced")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("network change did not trigger shared session recovery")
	}
	if got := session.networkGeneration.Load(); got != generation {
		t.Fatalf("session network generation=%d want=%d", got, generation)
	}

	session.closeSession(context.Canceled)
	close(release)
	waitGLXRecoveryStopped(t, session)
}

func waitGLXRecoveryStopped(t *testing.T, session *glxSession) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for session.recoveryInFlight.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if session.recoveryInFlight.Load() {
		t.Fatal("recovery did not stop after session close")
	}
}
