package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	mqttgateway "github.com/oceanbluecloud/UgreenConnect/mihomo-host/internal/mqttgateway"
	runtimecontract "github.com/oceanbluecloud/UgreenConnect/runtime-contract"
)

type controllerKind string

const (
	controllerAuto controllerKind = "auto"
	controllerTCP  controllerKind = "tcp"
	controllerUnix controllerKind = "unix"
	controllerPipe controllerKind = "pipe"
)

const (
	stateInit       = "INIT"
	stateRunning    = "RUNNING"
	stateDegraded   = "DEGRADED"
	stateRecovering = "RECOVERING"
	stateStopped    = "STOPPED"
)

type glxTransportMode string

const (
	glxTransportAuto glxTransportMode = "auto"
	glxTransportTCP  glxTransportMode = "tcp"
	glxTransportUDP  glxTransportMode = "udp"
)

const (
	connectionWarmupCacheFreshWindow   = 5 * time.Minute
	connectionWarmupRouteCheckTimeout  = 1500 * time.Millisecond
	connectionWarmupSessionReadyDelay  = 250 * time.Millisecond
	connectionWarmupNoExportRetryDelay = 900 * time.Millisecond
	connectionWarmupNoExportRetryMax   = 2
	connectionWarmupEmptyNELRetryDelay = 700 * time.Millisecond
	connectionWarmupEmptyNELRetryMax   = 1
	coreGLXControllerReadyTimeout      = 5 * time.Second
	coreGLXReadyWaitTimeout            = 15 * time.Second
	coreGLXReadyPollInterval           = 200 * time.Millisecond
	initialBlackWhitePolicyWaitTimeout = 30 * time.Second
)

const connectionSnapshotRouteFreshWindow = 5 * time.Minute

type config struct {
	coreBin                 string
	homeDir                 string
	configPath              string
	secret                  string
	runtimeDir              string
	logDir                  string
	launchRequestedAtUnixMs int64
	controller              string
	controllerTyp           controllerKind
	embeddedCore            bool
	once                    bool
	restartDelay            time.Duration
	maxRestarts             int
	restartWindow           time.Duration
	hostAPI                 string
	hostAPISecret           string
	parentPID               int

	serviceCommand     string
	serviceName        string
	serviceDisplayName string
	serviceDescription string

	environmentName   string
	environmentConfig string
	environmentSource string

	businessAPIBaseURL            string
	ctrlAPIBaseURL                string
	businessAPITimeout            time.Duration
	businessPasswordRSAFallback   bool
	businessRSAPublicKey          string
	businessRSAPublicKeyFile      string
	ctrlAuthMode                  ctrlAuthMode
	ctrlDevice                    string
	ctrlSerial                    string
	ctrlSecret                    string
	ctrlSignSalt                  string
	ctrlNodeNELFallback           bool
	ncEcAddrPort                  int
	ncEcAddrBasicUser             string
	ncEcAddrBasicPass             string
	ncEcAddrInsecureSkipVerify    bool
	glxStrictTimeNotifyAck        bool
	hostGLXHandshakeEnabled       bool
	glxEnforceTunnel              bool
	glxTransport                  glxTransportMode
	glxDataPayloadMode            string
	tunStack                      string
	tunDisableICMPForwarding      bool
	tunICMPMode                   string
	tunRejectUDP443               bool
	deferRouteTableUntilConnected bool
	strictTargetRouteLabel        bool
	ipSNCacheTTL                  time.Duration
	snNELCacheTTL                 time.Duration
	routeResolverTimeout          time.Duration
	mqttSNNELQueryURL             string
	mqttSNNELAuthToken            string
	mqttGatewayAutoStart          bool
	mqttGatewayBin                string
	mqttGatewayConfig             string
	mqttGatewayBaseURL            string
	mqttGatewayEmbedded           bool
	mqttReturnPathEnabled         bool
	snNELCtrlFallbackURL          string
	snNELCtrlFallbackToken        string
	runtimeSnapshotEnabled        bool
	runtimeSnapshotAllowlist      string
	persistCoreRuntimeConfig      bool
}

type runtimeManifest = runtimecontract.RuntimeManifest
type hostResponse = runtimecontract.HostResponse
type healthResponse = runtimecontract.HealthResponse
type connectStatusData = runtimecontract.ConnectStatusData
type connectResponse = runtimecontract.ConnectResponse

type controllerHTTPStatusError struct {
	StatusCode int
	Body       string
}

func (e *controllerHTTPStatusError) Error() string {
	return fmt.Sprintf("controller request failed: status %d body=%s", e.StatusCode, strings.TrimSpace(e.Body))
}

type connectStateError struct {
	Code string
	Err  error
}

func (e *connectStateError) Error() string {
	if e == nil || e.Err == nil {
		return ""
	}
	return e.Err.Error()
}

func (e *connectStateError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

type coreGLXPrimarySession struct {
	LastError          string `json:"lastError,omitempty"`
	RecoveryInFlight   bool   `json:"recoveryInFlight"`
	RecoveryFailures   uint64 `json:"recoveryFailures"`
	NetworkGeneration  uint64 `json:"networkGeneration"`
	LastRecoveryReason string `json:"lastRecoveryReason,omitempty"`
}

type coreGLXRuntimeSnapshot struct {
	HasDataPlane      *bool                  `json:"hasDataPlane"`
	Ready             *bool                  `json:"ready"`
	Phase             *string                `json:"phase"`
	ConfiguredCount   int                    `json:"configuredCount"`
	SessionCount      int                    `json:"sessionCount"`
	NetworkGeneration uint64                 `json:"networkGeneration"`
	PrimarySession    *coreGLXPrimarySession `json:"primarySession,omitempty"`
}

type coreGLXActivationResponse struct {
	Status          string   `json:"status"`
	ConfiguredCount int      `json:"configuredCount"`
	ActivatedCount  int      `json:"activatedCount"`
	Errors          []string `json:"errors"`
}

type runtimeDNSOverride struct {
	Master    string    `json:"master,omitempty"`
	Standby   string    `json:"standby,omitempty"`
	Source    string    `json:"source,omitempty"`
	UpdatedAt time.Time `json:"updatedAt,omitempty"`
}

type connectionSnapshot struct {
	Identity connectionSnapshotIdentity `json:"identity"`
	Links    connectionSnapshotLinks    `json:"links"`
	ACC      connectionSnapshotACC      `json:"acc"`
	Route    connectionSnapshotRoute    `json:"route"`
	LocalNEL connectionSnapshotLocalNEL `json:"localNEL"`
	Warmup   connectionSnapshotWarmup   `json:"warmup"`
}

type connectionSnapshotIdentity struct {
	RegisteredSerial string    `json:"registeredSerial,omitempty"`
	LocalSN          string    `json:"localSN,omitempty"`
	CloudSN          string    `json:"cloudSN,omitempty"`
	Fingerprint      string    `json:"fingerprint,omitempty"`
	UpdatedAt        time.Time `json:"updatedAt,omitempty"`
}

type connectionSnapshotLinks struct {
	Payload     map[string]any `json:"payload,omitempty"`
	Source      string         `json:"source,omitempty"`
	Fingerprint string         `json:"fingerprint,omitempty"`
	UpdatedAt   time.Time      `json:"updatedAt,omitempty"`
}

type connectionSnapshotACC struct {
	Payload    map[string]any `json:"payload,omitempty"`
	SelectedSN string         `json:"selectedSN,omitempty"`
	SelectedAt time.Time      `json:"selectedAt,omitempty"`
	UpdatedAt  time.Time      `json:"updatedAt,omitempty"`
}

type connectionSnapshotRoute struct {
	PrimarySN  string    `json:"primarySN,omitempty"`
	PrimaryNEL string    `json:"primaryNEL,omitempty"`
	GroupLabel string    `json:"groupLabel,omitempty"`
	Route40    uint64    `json:"route40,omitempty"`
	RouteExt   uint8     `json:"routeExt,omitempty"`
	RouteLabel uint32    `json:"routeLabel,omitempty"`
	Source     string    `json:"source,omitempty"`
	UpdatedAt  time.Time `json:"updatedAt,omitempty"`
}

type connectionSnapshotLocalNEL struct {
	Value     string    `json:"value,omitempty"`
	UpdatedAt time.Time `json:"updatedAt,omitempty"`
}

type connectionSnapshotWarmup struct {
	UpdatedAt     time.Time `json:"updatedAt,omitempty"`
	PendingReason string    `json:"pendingReason,omitempty"`
	Hint          string    `json:"hint,omitempty"`
}

type bootstrapStatus struct {
	HostAPIReady bool      `json:"hostApiReady"`
	CoreReady    bool      `json:"coreReady"`
	MQTTReady    bool      `json:"mqttReady"`
	Ready        bool      `json:"ready"`
	Phase        string    `json:"bootstrapPhase,omitempty"`
	Error        string    `json:"bootstrapError,omitempty"`
	UpdatedAt    time.Time `json:"bootstrapUpdatedAt,omitempty"`
}

type supervisor struct {
	cfg      config
	manifest string
	kind     controllerKind
	addr     string

	mu                               sync.Mutex
	child                            *exec.Cmd
	embeddedCore                     embeddedCoreRuntime
	coreLogFile                      io.WriteCloser
	desiredRunning                   bool
	shuttingDown                     bool
	state                            string
	restartCount                     int
	restartTimes                     []time.Time
	lastExitAt                       time.Time
	lastError                        string
	authGateway                      *authGateway
	connState                        string
	connErrorCode                    string
	connError                        string
	connUpdatedAt                    time.Time
	connectInProgress                bool
	localNELInProgress               bool
	dataPlane                        *glxDataPlane
	msgPumpCancel                    context.CancelFunc
	coreRecoveryMonitorCancel        context.CancelFunc
	mqttHealthMonitorCancel          context.CancelFunc
	mqttHealthUpdateMu               sync.Mutex
	mqttHealthUpdates                chan mqttgateway.HealthSnapshot
	msgDeferredCancel                context.CancelFunc
	msgDeferredQueue                 chan deferredPulledMessage
	msgDeferredGeneration            uint64
	msgPumpRunning                   bool
	msgPullCount                     int64
	msgConfirmCount                  int64
	msgFailCount                     int64
	msgLastPullAt                    time.Time
	msgLastConfirmAt                 time.Time
	msgLastError                     string
	lastLinksPayload                 map[string]any
	lastLinksPayloadAt               time.Time
	lastLinksPayloadType             string
	lastAccPayload                   map[string]any
	lastAccPayloadAt                 time.Time
	lastAccPayloadType               string
	lastHostnamePayload              map[string]any
	lastHostnamePayloadAt            time.Time
	lastHostnameRules                runtimePolicyRules
	lastBlackWhitePayload            map[string]any
	lastBlackWhitePayloadAt          time.Time
	lastBlackWhiteRules              runtimePolicyRules
	lastIPGroupPayload               map[string]any
	lastIPGroupPayloadAt             time.Time
	lastIPGroupRules                 runtimePolicyRules
	lastPortGroupPayload             map[string]any
	lastPortGroupPayloadAt           time.Time
	lastPortGroupRules               runtimePolicyRules
	runtimeDNSOverride               runtimeDNSOverride
	controlPlaneBypassCIDRs          []string
	controlPlaneBypassAt             time.Time
	controlPlaneExtraURLs            []string
	lastPushConfig                   map[string]any
	lastPushConfigAt                 time.Time
	lastPushConfigType               string
	lastConnectTriggerReason         string
	lastCandidateAt                  time.Time
	lastCandidateType                string
	lastRejectReason                 string
	lastNELRaw                       string
	lastNELRawAt                     time.Time
	dataPlaneApplyRunning            bool
	dataPlaneApplyPending            bool
	dataPlaneApplyPendingSource      string
	modeSwitchMu                     sync.Mutex
	modeSwitchInProgress             bool
	scheduledDataPlaneTimer          *time.Timer
	scheduledDataPlaneGeneration     uint64
	scheduledDataPlaneSource         string
	scheduledDataPlaneAt             time.Time
	lastAppliedDataPlaneKey          string
	lastDataPlaneApplyAt             time.Time
	lastDataPlaneApplySource         string
	whiteDomainRefreshCoordinator    *WhiteDomainRefreshCoordinator
	whiteDomainSnapshotMu            sync.Mutex
	lastDisconnectAt                 time.Time
	lastDisconnectSource             string
	lastMQTTIdentityFingerprint      string
	lastMQTTIdentitySyncedAt         time.Time
	sessionGeneration                uint64
	connectionGeneration             uint64
	lastWhiteDNSRecoveryGeneration   uint64
	activeSessionFingerprint         string
	backgroundLocalNELRefreshRunning bool
	connectWaitCh                    chan struct{}
	connectStatusWaitCh              chan struct{}
	accDeviceWaitCh                  chan struct{}
	registeredSerial                 string
	registeredDevice                 string
	localSN                          string
	cloudSN                          string
	routeFinalizeRunning             bool
	routeFinalizePending             bool
	routeFinalizePayload             map[string]any
	routeFinalizeNELRaw              string
	connectionWarmupRunning          bool
	connectionWarmupPending          bool
	scheduledWarmupTimer             *time.Timer
	scheduledWarmupReason            string
	scheduledWarmupAt                time.Time
	lastConnectionWarmupAt           time.Time
	lastConnectionWarmupHint         string
	lastWarmupPendingReason          string
	lastWarmupPendingAt              time.Time
	lastWarmupPendingAttempts        int
	warmupPendingAttempts            map[string]int
	connectionSnapshot               connectionSnapshot
	routeResolver                    *routeResolver
	runtimeCache                     *runtimeCacheStore
	linkManager                      *glxLinkManager
	mqttGateway                      MqttGateway
	outboundHTTP                     *http.Client
	tunAllowed                       bool
	snapshotAllowlist                map[string]struct{}
	androidTunFD                     int
	androidTunHold                   *os.File
	// lastAttachedDataplaneSpec is the most recent spec written when nativeBridgeAttached=true
	// and routeReady=true. It is used to preserve VpnSpec/TunAttachSpec when the bridge is
	// still physically attached but Host control-plane is in an intermediate state (e.g.
	// FETCHING_LINKS after MQTT reconnect), so VpnService can reconnect with correct params.
	lastAttachedDataplaneSpec *dataplaneSpec
	// routeFinalizeWakeCh is the wake channel for the currently active deferred route finalize
	// loop. When ACC config or local NEL data arrives, wakeRouteFinalize() sends to this channel
	// so the finalize loop can retry immediately instead of waiting for the backoff timer.
	// Each finalize loop creates its own channel; the supervisor only holds a reference to the
	// active one. Buffered size 1 ensures non-blocking wake semantics.
	routeFinalizeWakeCh chan struct{}
	apiServer           *http.Server
	parentWatchdogStop  chan struct{}
	bootstrap           bootstrapStatus
}

func main() {
	earlyArgs := parseEarlyBootstrapArgs(os.Args[1:])
	appendEarlyHostTrace(earlyArgs, "main_enter")

	cfg, err := parseConfig()
	if err != nil {
		fatalf("parse flags: %v", err)
	}
	appendEarlyHostTrace(earlyArgs, "flags_parsed")

	handled, err := handleServiceCommand(cfg)
	if err != nil {
		fatalf("service command failed: %v", err)
	}
	if handled {
		return
	}

	if err := initUnifiedLoggingConfig(cfg.homeDir); err != nil {
		fatalf("init unified logging config: %v", err)
	}

	if err := prepareRuntimeDir(cfg); err != nil {
		fatalf("prepare runtime dir: %v", err)
	}
	closeHostLog, err := setupHostLogging(cfg)
	if err != nil {
		fatalf("setup host log: %v", err)
	}
	defer closeHostLog()
	hostInfof("host early timing: pid=%d ppid=%d launchRequestedAtUnixMs=%d launchToMainMs=%d", os.Getpid(), os.Getppid(), cfg.launchRequestedAtUnixMs, launchDelayMs(cfg.launchRequestedAtUnixMs, time.Now()))

	release, err := acquireHostSingleInstance(cfg)
	if err != nil {
		fatalf("single instance: %v", err)
	}
	defer release()

	s, apiServer, err := startHostRuntime(cfg)
	if err != nil {
		fatalf("start host runtime: %v", err)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	<-sigCh

	_ = shutdownHostRuntime(s, apiServer)
}

func prepareRuntimeDir(cfg config) error {
	return os.MkdirAll(cfg.runtimeDir, 0o755)
}

func setupHostLogging(cfg config) (func(), error) {
	logsDir := cfg.logDir
	if logsDir == "" {
		logsDir = filepath.Join(cfg.runtimeDir, "logs")
	}
	logPath := filepath.Join(logsDir, "host.log")
	return initHostLogger(logPath)
}

type earlyBootstrapArgs struct {
	logDir                  string
	runtimeDir              string
	launchRequestedAtUnixMs int64
}

func parseEarlyBootstrapArgs(args []string) earlyBootstrapArgs {
	var parsed earlyBootstrapArgs
	for i := 0; i < len(args); i++ {
		key, value, hasValue := splitFlagArg(args[i])
		if !hasValue && i+1 < len(args) {
			value = args[i+1]
		}
		switch key {
		case "-log-dir":
			if hasValue || i+1 < len(args) {
				parsed.logDir = trimOuterQuotes(value)
				if !hasValue {
					i++
				}
			}
		case "-runtime-dir":
			if hasValue || i+1 < len(args) {
				parsed.runtimeDir = trimOuterQuotes(value)
				if !hasValue {
					i++
				}
			}
		case "-launch-requested-at-unix-ms":
			if hasValue || i+1 < len(args) {
				raw := trimOuterQuotes(value)
				if !hasValue {
					i++
				}
				if ms, err := strconv.ParseInt(raw, 10, 64); err == nil {
					parsed.launchRequestedAtUnixMs = ms
				}
			}
		}
	}
	return parsed
}

func splitFlagArg(arg string) (string, string, bool) {
	if idx := strings.IndexByte(arg, '='); idx >= 0 {
		return arg[:idx], arg[idx+1:], true
	}
	return arg, "", false
}

func trimOuterQuotes(v string) string {
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		return v[1 : len(v)-1]
	}
	return v
}

func appendEarlyHostTrace(args earlyBootstrapArgs, stage string) {
	logPath := earlyHostLogPath(args)
	if logPath == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()

	now := time.Now()
	msg := fmt.Sprintf(
		"host bootstrap trace stage=%s pid=%d ppid=%d launchRequestedAtUnixMs=%d launchToStageMs=%d",
		stage,
		os.Getpid(),
		os.Getppid(),
		args.launchRequestedAtUnixMs,
		launchDelayMs(args.launchRequestedAtUnixMs, now),
	)
	_, _ = fmt.Fprintf(f, "time=%s level=INFO msg=%q role=host\n", now.Format(time.RFC3339Nano), msg)
}

func earlyHostLogPath(args earlyBootstrapArgs) string {
	logsDir := args.logDir
	if logsDir == "" && args.runtimeDir != "" {
		logsDir = filepath.Join(args.runtimeDir, "logs")
	}
	if logsDir == "" {
		return ""
	}
	return filepath.Join(logsDir, "host.log")
}

func launchDelayMs(launchRequestedAtUnixMs int64, now time.Time) int64 {
	if launchRequestedAtUnixMs <= 0 {
		return -1
	}
	return now.UnixMilli() - launchRequestedAtUnixMs
}

func acquireHostSingleInstance(cfg config) (func(), error) {
	lockPath := filepath.Join(cfg.runtimeDir, "host.lock")
	pid := os.Getpid()
	payload := fmt.Sprintf("%d\n%s\n%s\n", pid, cfg.homeDir, cfg.coreBin)

	// Fast path: create lock file exclusively.
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err == nil {
		if _, werr := f.WriteString(payload); werr != nil {
			_ = f.Close()
			_ = os.Remove(lockPath)
			return nil, werr
		}
		_ = f.Close()
		return func() { _ = os.Remove(lockPath) }, nil
	}
	if !errors.Is(err, os.ErrExist) {
		return nil, err
	}

	// Existing lock: verify whether owner is still alive.
	raw, rerr := os.ReadFile(lockPath)
	if rerr != nil {
		return nil, fmt.Errorf("read lock file: %w", rerr)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) == "" {
		_ = os.Remove(lockPath)
		return acquireHostSingleInstance(cfg)
	}
	ownerPID, perr := strconv.Atoi(strings.TrimSpace(lines[0]))
	if perr != nil || ownerPID <= 0 {
		_ = os.Remove(lockPath)
		return acquireHostSingleInstance(cfg)
	}
	alive := processAlive(ownerPID)
	if !alive {
		_ = os.Remove(lockPath)
		return acquireHostSingleInstance(cfg)
	}
	return nil, fmt.Errorf("another mihomo-host instance is running (pid=%d)", ownerPID)
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if runtime.GOOS == "windows" {
		// tasklist returns 0 and includes pid when process exists.
		out, err := exec.Command("tasklist", "/FI", "PID eq "+strconv.Itoa(pid), "/FO", "CSV", "/NH").CombinedOutput()
		if err != nil {
			return false
		}
		s := strings.TrimSpace(strings.ToLower(string(out)))
		if s == "" || strings.Contains(s, "no tasks are running") {
			return false
		}
		return strings.Contains(s, ","+strconv.Itoa(pid)+",")
	}
	p, err := os.FindProcess(pid)
	if err != nil || p == nil {
		return false
	}
	return p.Signal(syscall.Signal(0)) == nil
}

func (s *supervisor) coreRunningLocked() bool {
	return s.child != nil || s.embeddedCore != nil
}

func (s *supervisor) coreProcessLocked() *os.Process {
	if s.child == nil {
		return nil
	}
	return s.child.Process
}

func startHostRuntime(cfg config) (*supervisor, *http.Server, error) {
	hostInfof("startHostRuntime enter")
	if err := ensurePreseedGeoIPMetaDB(cfg.homeDir); err != nil {
		return nil, nil, err
	}
	if err := sanitizeGeoIPMetaDB(cfg.homeDir); err != nil {
		return nil, nil, err
	}
	// Always boot with a safe idle config so host/core startup does not hijack system traffic.
	if err := writeIdleCoreConfig(cfg.configPath); err != nil {
		return nil, nil, fmt.Errorf("write idle core config: %w", err)
	}
	kind, addr := resolveController(cfg)
	s := &supervisor{
		cfg:                   cfg,
		manifest:              filepath.Join(cfg.runtimeDir, "host-runtime.json"),
		kind:                  kind,
		addr:                  addr,
		desiredRunning:        true,
		state:                 stateInit,
		restartTimes:          make([]time.Time, 0, cfg.maxRestarts+1),
		connState:             "IDLE",
		connUpdatedAt:         time.Now(),
		connectWaitCh:         make(chan struct{}, 1),
		connectStatusWaitCh:   make(chan struct{}),
		accDeviceWaitCh:       make(chan struct{}),
		mqttHealthUpdates:     make(chan mqttgateway.HealthSnapshot, 1),
		warmupPendingAttempts: make(map[string]int),
		snapshotAllowlist:     parseSnapshotAllowlist(cfg.runtimeSnapshotAllowlist),
		bootstrap: bootstrapStatus{
			Phase:     "BOOTSTRAP_INIT",
			UpdatedAt: time.Now(),
		},
	}
	if err := s.retireFlowL3WhiteDomainIPPool(); err != nil {
		hostWarnf("retire legacy FlowL3 white-domain pool failed: %v", err)
	}
	s.mqttGateway = newHTTPMqttGatewayClient(cfg.mqttGatewayBaseURL, cfg.mqttSNNELAuthToken)
	if cfg.mqttGatewayEmbedded {
		if strings.TrimSpace(cfg.mqttGatewayConfig) == "" {
			hostWarnf("embedded mqtt-gateway enabled but config is empty, fallback to http client")
		} else if mqttCfg, err := mqttgateway.LoadConfig(cfg.mqttGatewayConfig); err != nil {
			hostWarnf("load embedded mqtt-gateway config failed: %v, fallback to http client", err)
		} else if embedded, err := newEmbeddedMqttGateway(mqttCfg); err != nil {
			hostWarnf("init embedded mqtt-gateway failed: %v, fallback to http client", err)
		} else {
			s.controlPlaneExtraURLs = mqttBrokerControlPlaneURLs(mqttCfg)
			s.mqttGateway = embedded
		}
	}
	s.runtimeCache = newRuntimeCacheStore(s.runtimeCacheFilePath())
	if err := s.runtimeCache.Load(); err != nil {
		hostWarnf("runtime cache initial load failed: path=%s err=%v", s.runtimeCache.Path(), err)
	}
	sessionFile := filepath.Join(cfg.runtimeDir, "auth-session.json")
	s.authGateway = newAuthGateway(cfg, sessionFile)
	if s.authGateway.hasValidSession() {
		if err := s.sanitizeRuntimeCacheForSessionRestore("startup-before-route-resolver"); err != nil {
			hostWarnf("startup runtime cache pre-route-resolver sanitize failed: path=%s err=%v", s.runtimeCache.Path(), err)
		}
	}
	s.routeResolver = newRouteResolver(s, s.mqttGateway)
	s.outboundHTTP = newBusinessHTTPClient(cfg.businessAPITimeout)
	s.authGateway.setSessionChangeCallback(func(change authSessionChange) {
		s.handleAuthSessionTransition(change)
	})
	s.ensureRuntimeCacheForStartupSession(sessionFile)
	apiServer := s.newAPIServer()
	var apiListener net.Listener
	if apiServer != nil {
		hostInfof("newAPIServer created")
		listener, err := net.Listen("tcp", apiServer.Addr)
		if err != nil {
			return nil, nil, fmt.Errorf("host api listen: %w", err)
		}
		apiListener = listener
		s.apiServer = apiServer
		hostInfof("apiServer listen start")
		go func() {
			err := apiServer.Serve(listener)
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				s.mu.Lock()
				s.state = stateDegraded
				s.lastError = "host api server: " + err.Error()
				snapshot := s.snapshotLocked()
				s.mu.Unlock()
				_ = s.writeManifest(snapshot)
			}
		}()
	}
	s.setBootstrapStatus(func(bs *bootstrapStatus) {
		bs.HostAPIReady = apiListener != nil
		if apiListener != nil {
			bs.Phase = "HOST_API_READY"
		}
	})
	s.startMQTTHealthMonitor()
	s.syncMessagePumpWithSessionAndConn()
	s.startParentWatchdog()
	go s.bootstrapRuntime()
	return s, apiServer, nil
}

func shutdownHostRuntime(s *supervisor, apiServer *http.Server) error {
	if s != nil {
		s.stopMessagePump()
		if s.linkManager != nil {
			s.linkManager.Close()
		}
	}
	if apiServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = apiServer.Shutdown(ctx)
	}
	if s != nil && s.dataPlane != nil {
		_ = s.dataPlane.Close()
	}
	return s.Shutdown()
}

func (s *supervisor) setBootstrapStatus(update func(*bootstrapStatus)) {
	s.mu.Lock()
	update(&s.bootstrap)
	if s.bootstrap.Ready {
		s.bootstrap.HostAPIReady = true
		s.state = stateRunning
	}
	if s.bootstrap.UpdatedAt.IsZero() {
		s.bootstrap.UpdatedAt = time.Now()
	} else {
		s.bootstrap.UpdatedAt = time.Now()
	}
	snapshot := s.snapshotLocked()
	s.mu.Unlock()
	_ = s.writeManifest(snapshot)
}

func (s *supervisor) failBootstrap(phase string, err error) {
	msg := waitErr(err)
	if strings.TrimSpace(msg) == "" {
		msg = phase
	}
	hostWarnf("bootstrap failed phase=%s err=%s", phase, msg)
	s.setBootstrapStatus(func(bs *bootstrapStatus) {
		bs.Phase = phase
		bs.Error = msg
	})
	s.mu.Lock()
	s.state = stateDegraded
	s.lastError = msg
	snapshot := s.snapshotLocked()
	s.mu.Unlock()
	_ = s.writeManifest(snapshot)
}

func (s *supervisor) bootstrapRuntime() {
	hostInfof("bootstrapRuntime begin")

	s.setBootstrapStatus(func(bs *bootstrapStatus) {
		bs.Phase = "MQTT_STARTING"
		bs.Error = ""
	})
	if s.mqttGateway != nil {
		startCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := s.mqttGateway.Start(startCtx)
		cancel()
		if err != nil {
			s.failBootstrap("MQTT_START_FAILED", err)
		}
	}
	s.refreshMQTTBootstrapState()

	s.setBootstrapStatus(func(bs *bootstrapStatus) {
		bs.Phase = "DATAPLANE_STARTING"
	})
	dp, err := newGLXDataPlane()
	if err != nil {
		s.failBootstrap("DATAPLANE_INIT_FAILED", err)
		return
	}
	s.mu.Lock()
	s.dataPlane = dp
	s.linkManager = newGLXLinkManager(s)
	s.mu.Unlock()
	startAndroidTunFdListener(s)

	s.setBootstrapStatus(func(bs *bootstrapStatus) {
		bs.Phase = "CORE_STARTING"
	})
	if err := s.StartCore(); err != nil {
		s.failBootstrap("CORE_START_FAILED", err)
		return
	}
	s.startCoreGLXRecoveryMonitor()

	s.setBootstrapStatus(func(bs *bootstrapStatus) {
		bs.CoreReady = true
		bs.Ready = true
		bs.Phase = "READY"
	})
	hostInfof("bootstrapRuntime ready")
}

func (s *supervisor) markHealthServed() {
	s.setBootstrapStatus(func(bs *bootstrapStatus) {
		if bs.Phase == "BOOTSTRAP_INIT" {
			bs.Phase = "HOST_API_READY"
		}
	})
}

func (s *supervisor) refreshMQTTBootstrapState() {
	ready := false
	lastErr := ""
	if s.mqttGateway != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
		health, err := s.mqttGateway.Health(ctx)
		cancel()
		if err != nil {
			lastErr = err.Error()
		} else {
			ready = health.BrokerConnected || !s.mqttGateway.IsEmbedded()
			lastErr = strings.TrimSpace(health.Error)
		}
	}
	s.setBootstrapStatus(func(bs *bootstrapStatus) {
		bs.MQTTReady = ready
		if bs.Phase == "MQTT_STARTING" || bs.Phase == "HOST_API_READY" {
			if ready {
				bs.Phase = "MQTT_READY"
			} else {
				bs.Phase = "MQTT_DEGRADED"
			}
		}
		if lastErr != "" && bs.Error == "" {
			bs.Error = lastErr
		}
	})
}

func (s *supervisor) startMQTTHealthMonitor() {
	source, ok := s.mqttGateway.(mqttHealthObserverSource)
	if !ok {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	previousCancel := s.mqttHealthMonitorCancel
	s.mqttHealthMonitorCancel = cancel
	updates := s.mqttHealthUpdates
	if updates == nil {
		updates = make(chan mqttgateway.HealthSnapshot, 1)
		s.mqttHealthUpdates = updates
	}
	s.mu.Unlock()
	if previousCancel != nil {
		previousCancel()
	}

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case snapshot := <-updates:
				s.applyMQTTHealthSnapshot(snapshot)
			}
		}
	}()
	source.SetHealthObserver(s.enqueueMQTTHealthSnapshot)
}

func (s *supervisor) enqueueMQTTHealthSnapshot(snapshot mqttgateway.HealthSnapshot) {
	s.mqttHealthUpdateMu.Lock()
	defer s.mqttHealthUpdateMu.Unlock()

	updates := s.mqttHealthUpdates
	if updates == nil {
		return
	}
	select {
	case updates <- snapshot:
		return
	default:
	}
	select {
	case <-updates:
	default:
	}
	select {
	case updates <- snapshot:
	default:
	}
}

func (s *supervisor) applyMQTTHealthSnapshot(snapshot mqttgateway.HealthSnapshot) {
	s.mu.Lock()
	if s.shuttingDown || s.bootstrap.MQTTReady == snapshot.BrokerConnected {
		s.mu.Unlock()
		return
	}
	s.bootstrap.MQTTReady = snapshot.BrokerConnected
	s.bootstrap.UpdatedAt = time.Now()
	manifest := s.snapshotLocked()
	s.mu.Unlock()

	hostInfof("mqtt diagnostic state changed ready=%t clientID=%s generation=%d", snapshot.BrokerConnected, snapshot.ProtocolClientID, snapshot.SessionGeneration)
	_ = s.writeManifest(manifest)
}

func parseConfig() (config, error) {
	var cfg config
	cwd, err := os.Getwd()
	if err != nil {
		return cfg, err
	}

	defaultCore := "mihomo"
	if runtime.GOOS == "windows" {
		defaultCore = "UgreenConnectCore.exe"
	}

	flag.StringVar(&cfg.coreBin, "core-bin", defaultCore, "path to UgreenConnectCore executable")
	flag.StringVar(&cfg.homeDir, "home-dir", cwd, "core home directory")
	flag.StringVar(&cfg.configPath, "config", "", "core config file path (default: <home-dir>/config.yaml)")
	flag.StringVar(&cfg.secret, "secret", "", "core controller secret")
	flag.StringVar(&cfg.runtimeDir, "runtime-dir", filepath.Join(cwd, "app", "runtime"), "host runtime dir")
	flag.StringVar(&cfg.logDir, "log-dir", "", "log directory (default: <runtime-dir>/logs)")
	flag.Int64Var(&cfg.launchRequestedAtUnixMs, "launch-requested-at-unix-ms", 0, "unix milli timestamp recorded by the launcher before Process.Start")
	flag.StringVar(&cfg.controller, "controller", "", "controller listen address; empty means auto generated")
	flag.StringVar((*string)(&cfg.controllerTyp), "controller-type", string(controllerAuto), "controller type: auto|tcp|unix|pipe")
	flag.BoolVar(&cfg.once, "once", false, "run core once without auto restart")
	flag.DurationVar(&cfg.restartDelay, "restart-delay", 2*time.Second, "restart delay after crash")
	flag.IntVar(&cfg.maxRestarts, "max-restarts", 5, "max restarts in restart-window")
	flag.DurationVar(&cfg.restartWindow, "restart-window", 5*time.Minute, "time window for max-restarts")
	flag.StringVar(&cfg.hostAPI, "host-api", "127.0.0.1:19090", "host management api listen address, empty to disable")
	flag.StringVar(&cfg.hostAPISecret, "host-api-secret", "", "bearer token for host management api")
	flag.IntVar(&cfg.parentPID, "parent-pid", 0, "optional parent process pid; host will self-shutdown when it disappears")
	flag.StringVar(&cfg.serviceCommand, "service", "", "windows service command: install|uninstall|start|stop|status|run")
	flag.StringVar(&cfg.serviceName, "service-name", "UgreenConnectHost", "windows service name")
	flag.StringVar(&cfg.serviceDisplayName, "service-display-name", "UgreenConnect Host", "windows service display name")
	flag.StringVar(&cfg.serviceDescription, "service-description", "UgreenConnect host supervisor service", "windows service description")
	flag.StringVar(&cfg.environmentName, "environment", "", "windows runtime environment: production|test")
	flag.StringVar(&cfg.environmentConfig, "environment-config", "", "path to windows environment profile json")
	flag.StringVar(&cfg.businessAPIBaseURL, "business-api-base-url", "http://app.v4.oceanbluecloud.com", "remote business api base url, e.g. https://api.example.com")
	flag.StringVar(&cfg.ctrlAPIBaseURL, "ctrl-api-base-url", "http://ctrl.v4.oceanbluecloud.com", "remote ctrl api base url, e.g. https://ctrl.example.com")
	flag.DurationVar(&cfg.businessAPITimeout, "business-api-timeout", 10*time.Second, "timeout for business api calls")
	flag.BoolVar(&cfg.businessPasswordRSAFallback, "business-password-rsa-fallback", false, "enable host-side RSA fallback encryption for login/password APIs")
	flag.StringVar(&cfg.businessRSAPublicKey, "business-rsa-public-key", "", "RSA public key PEM content for host-side password encryption")
	flag.StringVar(&cfg.businessRSAPublicKeyFile, "business-rsa-public-key-file", "", "path to RSA public key PEM file for host-side password encryption")
	flag.StringVar((*string)(&cfg.ctrlAuthMode), "ctrl-auth-mode", string(ctrlAuthAuto), "ctrl auth mode: auto|bearer|device-sign")
	flag.StringVar(&cfg.ctrlDevice, "ctrl-device", "edge", "ctrl device header value")
	flag.StringVar(&cfg.ctrlSerial, "ctrl-serial", "", "ctrl serial header value")
	flag.StringVar(&cfg.ctrlSecret, "ctrl-secret", "", "ctrl sign secret when required")
	flag.StringVar(&cfg.ctrlSignSalt, "ctrl-sign-salt", defaultCtrlSignSalt, "ctrl sign salt")
	flag.BoolVar(&cfg.ctrlNodeNELFallback, "ctrl-node-nel-fallback", false, "enable experimental ctrl node NEL fallback (/ctrl/v1/node/nel)")
	flag.IntVar(&cfg.ncEcAddrPort, "nc-ecaddr-port", 18082, "NC ecAddr service port")
	flag.StringVar(&cfg.ncEcAddrBasicUser, "nc-ecaddr-basic-user", "", "basic auth username for NC ecAddr")
	flag.StringVar(&cfg.ncEcAddrBasicPass, "nc-ecaddr-basic-pass", "", "basic auth password for NC ecAddr")
	flag.BoolVar(&cfg.ncEcAddrInsecureSkipVerify, "nc-ecaddr-insecure-skip-verify", true, "skip TLS verification for NC ecAddr HTTPS")
	flag.BoolVar(&cfg.glxStrictTimeNotifyAck, "glx-strict-time-notify-ack", false, "require full TimeNotify ACK payload decode")
	flag.BoolVar(&cfg.hostGLXHandshakeEnabled, "host-glx-handshake-enabled", false, "enable one-shot host-side GLX probe handshake; core owns persistent GLX/BFD")
	flag.BoolVar(&cfg.glxEnforceTunnel, "glx-enforce-tunnel", true, "enforce fail-closed tunnel mode; disable direct fallback for business traffic")
	flag.StringVar((*string)(&cfg.glxTransport), "glx-transport", string(glxTransportUDP), "GLX data transport mode: tcp|udp|auto")
	flag.StringVar(&cfg.glxDataPayloadMode, "glx-data-payload-mode", defaultGLXDataPayloadMode, "GLX payload mode: raw_ip or flow_over_l3")
	flag.StringVar(&cfg.tunStack, "tun-stack", "mixed", "tun stack backend: system|gvisor|mixed")
	flag.BoolVar(&cfg.tunDisableICMPForwarding, "tun-disable-icmp-forwarding", false, "disable ICMP forwarding in tun stack")
	flag.StringVar(&cfg.tunICMPMode, "tun-icmp-mode", "proxy", "tun ICMP mode: direct|proxy|auto|glx")
	flag.BoolVar(&cfg.tunRejectUDP443, "tun-reject-udp-443", false, "reject UDP/443 (QUIC) traffic in rules")
	flag.BoolVar(&cfg.deferRouteTableUntilConnected, "defer-route-table-until-connected", true, "allow control-plane connected first when route tables are not ready, then finalize data-plane in background")
	flag.BoolVar(&cfg.strictTargetRouteLabel, "strict-target-routelabel", true, "require target route label resolve success before sending raw_ip packet")
	flag.DurationVar(&cfg.ipSNCacheTTL, "route-resolver-ip-sn-ttl", 60*time.Second, "ttl for dstIP prefix -> SN cache")
	flag.DurationVar(&cfg.snNELCacheTTL, "route-resolver-sn-nel-ttl", 300*time.Second, "ttl for SN -> NELs cache")
	flag.DurationVar(&cfg.routeResolverTimeout, "route-resolver-timeout", 3*time.Second, "timeout for route resolver upstream calls")
	flag.StringVar(&cfg.mqttSNNELQueryURL, "mqtt-sn-nel-query-url", "", "local query endpoint for SN->NEL mapping, supports {sn} placeholder")
	flag.StringVar(&cfg.mqttSNNELAuthToken, "mqtt-sn-nel-auth-token", "", "bearer token for SN->NEL local query endpoint")
	flag.BoolVar(&cfg.mqttGatewayAutoStart, "mqtt-gateway-autostart", true, "auto start local UgreenConnect MQTT gateway executable if not running")
	flag.StringVar(&cfg.mqttGatewayBin, "mqtt-gateway-bin", "", "path to UgreenConnect MQTT gateway executable")
	flag.StringVar(&cfg.mqttGatewayConfig, "mqtt-gateway-config", "", "path to mqtt-gateway config json")
	flag.StringVar(&cfg.mqttGatewayBaseURL, "mqtt-gateway-base-url", "http://127.0.0.1:18092", "local mqtt-gateway http base url")
	flag.BoolVar(&cfg.mqttGatewayEmbedded, "mqtt-gateway-embedded", true, "enable embedded mqtt-gateway (in-process mode)")
	flag.BoolVar(&cfg.mqttReturnPathEnabled, "mqtt-return-path-enabled", false, "enable experimental MQTT return-path(type=8) publish")
	flag.BoolVar(&cfg.runtimeSnapshotEnabled, "runtime-snapshot-enabled", false, "persist runtime snapshot json files for diagnostics")
	flag.StringVar(&cfg.runtimeSnapshotAllowlist, "runtime-snapshot-allowlist", "", "comma-separated snapshot filenames to persist even when runtime-snapshot-enabled=false")
	flag.BoolVar(&cfg.persistCoreRuntimeConfig, "persist-core-runtime-config", false, "persist core-runtime-config.json sidecar file")
	flag.StringVar(&cfg.snNELCtrlFallbackURL, "sn-nel-ctrl-fallback-url", "", "fallback ctrl API for SN->NEL query, supports {sn} placeholder (e.g. http://ctrl.example.com/ctrl/v1/nel/{sn})")
	flag.StringVar(&cfg.snNELCtrlFallbackToken, "sn-nel-ctrl-fallback-token", "", "bearer token for ctrl SN->NEL fallback")
	flag.Parse()

	if err := applyPlatformBinOverrides(&cfg); err != nil {
		return cfg, err
	}

	if cfg.configPath == "" {
		cfg.configPath = filepath.Join(cfg.homeDir, "config.yaml")
	}

	cfg.coreBin, err = absPath(cfg.coreBin)
	if err != nil {
		return cfg, fmt.Errorf("resolve core-bin: %w", err)
	}
	cfg.homeDir, err = absPath(cfg.homeDir)
	if err != nil {
		return cfg, fmt.Errorf("resolve home-dir: %w", err)
	}
	if strings.TrimSpace(cfg.environmentConfig) == "" {
		cfg.environmentConfig = filepath.Join(cfg.homeDir, "config", windowsEnvironmentConfigName)
	}
	cfg.environmentConfig, err = absPath(cfg.environmentConfig)
	if err != nil {
		return cfg, fmt.Errorf("resolve environment-config: %w", err)
	}
	cfg.configPath, err = absPath(cfg.configPath)
	if err != nil {
		return cfg, fmt.Errorf("resolve config: %w", err)
	}
	cfg.runtimeDir, err = absPath(cfg.runtimeDir)
	if err != nil {
		return cfg, fmt.Errorf("resolve runtime-dir: %w", err)
	}
	if strings.TrimSpace(cfg.mqttGatewayBin) != "" {
		cfg.mqttGatewayBin, err = absPath(cfg.mqttGatewayBin)
		if err != nil {
			return cfg, fmt.Errorf("resolve mqtt-gateway-bin: %w", err)
		}
	}
	if err := applyWindowsEnvironmentProfile(&cfg); err != nil {
		return cfg, err
	}
	if strings.TrimSpace(cfg.mqttGatewayConfig) != "" {
		cfg.mqttGatewayConfig, err = absPath(cfg.mqttGatewayConfig)
		if err != nil {
			return cfg, fmt.Errorf("resolve mqtt-gateway-config: %w", err)
		}
	}

	switch cfg.controllerTyp {
	case controllerAuto, controllerTCP, controllerUnix, controllerPipe:
	default:
		return cfg, fmt.Errorf("invalid controller-type: %s", cfg.controllerTyp)
	}
	switch cfg.ctrlAuthMode {
	case ctrlAuthAuto, ctrlAuthBearer, ctrlAuthDeviceSign:
	default:
		return cfg, fmt.Errorf("invalid ctrl-auth-mode: %s", cfg.ctrlAuthMode)
	}
	cfg.glxTransport = glxTransportMode(strings.ToLower(strings.TrimSpace(string(cfg.glxTransport))))
	if cfg.glxTransport == "" {
		cfg.glxTransport = glxTransportUDP
	}
	switch cfg.glxTransport {
	case glxTransportAuto, glxTransportTCP, glxTransportUDP:
	default:
		return cfg, fmt.Errorf("invalid glx-transport: %s", cfg.glxTransport)
	}
	var payloadModeErr error
	cfg.glxDataPayloadMode, payloadModeErr = normalizeGLXDataPayloadMode(cfg.glxDataPayloadMode)
	if payloadModeErr != nil {
		return cfg, payloadModeErr
	}

	cfg.tunStack = strings.ToLower(strings.TrimSpace(cfg.tunStack))
	if cfg.tunStack == "" {
		cfg.tunStack = "mixed"
	}
	switch cfg.tunStack {
	case "system", "gvisor", "mixed":
	default:
		return cfg, fmt.Errorf("invalid tun-stack: %s", cfg.tunStack)
	}

	cfg.tunICMPMode = strings.ToLower(strings.TrimSpace(cfg.tunICMPMode))
	if cfg.tunICMPMode == "" {
		cfg.tunICMPMode = "proxy"
	}
	if cfg.tunICMPMode == "glx" {
		cfg.tunICMPMode = "proxy"
	}
	switch cfg.tunICMPMode {
	case "direct", "proxy", "auto":
	default:
		return cfg, fmt.Errorf("invalid tun-icmp-mode: %s", cfg.tunICMPMode)
	}
	if cfg.ncEcAddrPort <= 0 || cfg.ncEcAddrPort > 65535 {
		return cfg, fmt.Errorf("invalid nc-ecaddr-port: %d", cfg.ncEcAddrPort)
	}
	if cfg.ipSNCacheTTL <= 0 {
		return cfg, fmt.Errorf("invalid route-resolver-ip-sn-ttl: %s", cfg.ipSNCacheTTL)
	}
	if cfg.snNELCacheTTL <= 0 {
		return cfg, fmt.Errorf("invalid route-resolver-sn-nel-ttl: %s", cfg.snNELCacheTTL)
	}
	if cfg.routeResolverTimeout <= 0 {
		return cfg, fmt.Errorf("invalid route-resolver-timeout: %s", cfg.routeResolverTimeout)
	}
	if strings.TrimSpace(cfg.mqttGatewayBaseURL) == "" {
		cfg.mqttGatewayBaseURL = "http://127.0.0.1:18092"
	}
	cfg.mqttGatewayBaseURL = strings.TrimRight(strings.TrimSpace(cfg.mqttGatewayBaseURL), "/")
	cfg.mqttSNNELQueryURL = strings.TrimSpace(cfg.mqttSNNELQueryURL)

	return cfg, nil
}

func absPath(path string) (string, error) {
	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}
	return filepath.Abs(path)
}

func resolveController(cfg config) (controllerKind, string) {
	if cfg.controller != "" {
		switch cfg.controllerTyp {
		case controllerAuto:
			if runtime.GOOS == "windows" {
				return controllerPipe, cfg.controller
			}
			if filepath.IsAbs(cfg.controller) {
				return controllerUnix, cfg.controller
			}
			return controllerTCP, cfg.controller
		default:
			return cfg.controllerTyp, cfg.controller
		}
	}

	switch cfg.controllerTyp {
	case controllerTCP:
		return controllerTCP, "127.0.0.1:9090"
	case controllerUnix:
		return controllerUnix, filepath.Join(cfg.runtimeDir, "mihomo-controller.sock")
	case controllerPipe:
		return controllerPipe, fmt.Sprintf("\\\\.\\pipe\\mihomo-host-%d", os.Getpid())
	default:
		if runtime.GOOS == "windows" {
			return controllerPipe, fmt.Sprintf("\\\\.\\pipe\\mihomo-host-%d", os.Getpid())
		}
		return controllerUnix, filepath.Join(cfg.runtimeDir, "mihomo-controller.sock")
	}
}

func (s *supervisor) StartCore() error {
	hostInfof("StartCore begin")
	s.mu.Lock()
	if s.shuttingDown {
		s.mu.Unlock()
		return errors.New("host is shutting down")
	}
	s.desiredRunning = true
	if s.coreRunningLocked() {
		s.mu.Unlock()
		s.setBootstrapStatus(func(bs *bootstrapStatus) {
			bs.CoreReady = true
			if bs.HostAPIReady {
				bs.Ready = true
			}
		})
		hostInfof("StartCore skip: already running")
		return nil
	}
	if err := terminateStaleCoreProcesses(s.cfg.coreBin, s.manifest); err != nil {
		s.mu.Unlock()
		return err
	}

	preserveAndroidAttachedConfig := runtime.GOOS == "android" &&
		(s.androidTunHold != nil || androidCoreTunBridgeAttached(s.cfg.runtimeDir))
	if preserveAndroidAttachedConfig {
		hostInfof("StartCore: preserving attached android config before launch")
	} else {
		if err := s.ensureInitialConfigNoTUN(); err != nil {
			s.mu.Unlock()
			return fmt.Errorf("ensure initial config no TUN: %w", err)
		}
	}

	args := []string{
		"-d", s.cfg.homeDir,
		"-f", s.cfg.configPath,
	}
	switch s.kind {
	case controllerTCP:
		args = append(args, "-ext-ctl", s.addr)
	case controllerUnix:
		args = append(args, "-ext-ctl-unix", s.addr)
	case controllerPipe:
		args = append(args, "-ext-ctl-pipe", s.addr)
	}
	if s.cfg.secret != "" {
		args = append(args, "-secret", s.cfg.secret)
	}

	coreLogsDir := s.cfg.logDir
	if coreLogsDir == "" {
		coreLogsDir = filepath.Join(s.cfg.runtimeDir, "logs")
	}
	logPath := filepath.Join(coreLogsDir, "core.log")
	logFile, err := openRollingLogSink(logPath)
	if err != nil {
		s.state = stateDegraded
		s.lastError = "open core log failed: " + err.Error()
		snapshot := s.snapshotLocked()
		s.mu.Unlock()
		_ = s.writeManifest(snapshot)
		return err
	}
	if s.cfg.embeddedCore {
		embedded, err := startEmbeddedCoreRuntime(s.cfg, s.kind, s.addr)
		if err != nil {
			_ = logFile.Close()
			s.state = stateDegraded
			s.lastError = err.Error()
			snapshot := s.snapshotLocked()
			s.mu.Unlock()
			_ = s.writeManifest(snapshot)
			return err
		}
		s.embeddedCore = embedded
		s.coreLogFile = logFile
		s.state = stateRunning
		s.lastError = ""
		snapshot := s.snapshotLocked()
		s.mu.Unlock()
		_ = s.writeManifest(snapshot)
		s.refreshMQTTBootstrapState()
		s.setBootstrapStatus(func(bs *bootstrapStatus) {
			bs.CoreReady = true
			if bs.HostAPIReady {
				bs.Ready = true
			}
			if bs.Phase != "READY" {
				bs.Phase = "CORE_READY"
			}
		})
		hostInfof("StartCore end: embedded core runtime")
		return nil
	}
	cmd := execBin(s.cfg.coreBin, args...)
	if isTruthyEnv(os.Getenv(envHostLogConsole)) {
		writer := io.MultiWriter(logFile, os.Stdout)
		cmd.Stdout = writer
		cmd.Stderr = writer
	} else {
		cmd.Stdout = logFile
		cmd.Stderr = logFile
	}
	cmd.Stdin = os.Stdin
	cmd.Dir = s.cfg.homeDir
	configureChildProcessEnv(cmd, childCore, s.cfg, "", "")
	s.appendAndroidTunExtraFiles(cmd)
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		s.state = stateDegraded
		s.lastError = err.Error()
		snapshot := s.snapshotLocked()
		s.mu.Unlock()
		_ = s.writeManifest(snapshot)
		return err
	}

	s.child = cmd
	s.coreLogFile = logFile
	s.state = stateRunning
	s.lastError = ""
	snapshot := s.snapshotLocked()
	s.mu.Unlock()
	_ = s.writeManifest(snapshot)
	s.refreshMQTTBootstrapState()
	s.setBootstrapStatus(func(bs *bootstrapStatus) {
		bs.CoreReady = true
		if bs.HostAPIReady {
			bs.Ready = true
		}
		if bs.Phase != "READY" {
			bs.Phase = "CORE_READY"
		}
	})
	hostInfof("StartCore end")

	go s.watchChild(cmd)
	return nil
}

func terminateStaleCoreProcesses(coreBin string, manifestPath string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	exeName := strings.ToLower(filepath.Base(coreBin))
	if exeName == "" {
		return nil
	}
	if manifestPath != "" {
		if raw, err := os.ReadFile(manifestPath); err == nil {
			var manifest runtimeManifest
			if jsonErr := json.Unmarshal(raw, &manifest); jsonErr == nil && manifest.CorePID > 0 && manifest.CorePID != os.Getpid() {
				if processAlive(manifest.CorePID) {
					_ = exec.Command("taskkill", "/PID", strconv.Itoa(manifest.CorePID), "/F").Run()
					return nil
				}
			}
		}
	}
	out, err := exec.Command("tasklist", "/FO", "CSV", "/NH").Output()
	if err != nil {
		return nil
	}
	lines := strings.Split(string(out), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts, perr := parseCSVLine(line)
		if perr != nil || len(parts) < 2 {
			continue
		}
		image := strings.ToLower(strings.Trim(parts[0], "\""))
		if image != exeName {
			continue
		}
		pidStr := strings.Trim(parts[1], "\"")
		pid, perr := strconv.Atoi(pidStr)
		if perr != nil || pid <= 0 {
			continue
		}
		_ = exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/F").Run()
	}
	return nil
}

func parseCSVLine(line string) ([]string, error) {
	var (
		res    []string
		cur    strings.Builder
		inQ    bool
		escape bool
	)
	for _, r := range line {
		switch {
		case escape:
			cur.WriteRune(r)
			escape = false
		case r == '\\':
			escape = true
		case r == '"':
			inQ = !inQ
		case r == ',' && !inQ:
			res = append(res, cur.String())
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	res = append(res, cur.String())
	return res, nil
}

func (s *supervisor) StopCore() error {
	s.mu.Lock()
	s.advanceConnectionGenerationLocked()
	s.desiredRunning = false
	nextState := stateRunning
	if s.shuttingDown {
		nextState = stateStopped
	}
	if !s.coreRunningLocked() {
		s.state = nextState
		snapshot := s.snapshotLocked()
		s.mu.Unlock()
		s.setBootstrapStatus(func(bs *bootstrapStatus) {
			bs.CoreReady = false
			bs.Ready = false
		})
		_ = s.writeManifest(snapshot)
		return nil
	}
	embedded := s.embeddedCore
	proc := s.coreProcessLocked()
	s.embeddedCore = nil
	s.state = nextState
	snapshot := s.snapshotLocked()
	s.mu.Unlock()
	s.setBootstrapStatus(func(bs *bootstrapStatus) {
		bs.CoreReady = false
		bs.Ready = false
	})
	_ = s.writeManifest(snapshot)

	if embedded != nil {
		embedded.Stop()
		return nil
	}
	if err := stopProcess(proc); err != nil {
		return err
	}
	if !s.waitCoreExited(5 * time.Second) {
		s.forceKillCoreChild(proc)
	}
	return nil
}

func (s *supervisor) restartCoreKeepingDesired() error {
	s.mu.Lock()
	if s.shuttingDown {
		s.mu.Unlock()
		return errors.New("host is shutting down")
	}
	s.desiredRunning = true
	hadChild := s.coreRunningLocked()
	var proc *os.Process
	var embedded embeddedCoreRuntime
	if hadChild {
		proc = s.coreProcessLocked()
		embedded = s.embeddedCore
		s.embeddedCore = nil
	}
	s.mu.Unlock()

	if hadChild {
		if embedded != nil {
			embedded.Stop()
		} else {
			if err := stopProcess(proc); err != nil {
				return err
			}
			if !s.waitCoreExited(5 * time.Second) {
				s.forceKillCoreChild(proc)
			}
		}
	}
	return s.StartCore()
}

func (s *supervisor) forceKillCoreChild(proc *os.Process) {
	if proc != nil {
		_ = proc.Kill()
		_ = s.waitCoreExited(2 * time.Second)
	}
	s.mu.Lock()
	s.child = nil
	if s.embeddedCore != nil {
		s.embeddedCore.Stop()
		s.embeddedCore = nil
	}
	if s.coreLogFile != nil {
		_ = s.coreLogFile.Close()
		s.coreLogFile = nil
	}
	s.mu.Unlock()
}

func (s *supervisor) waitCoreExited(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		gone := !s.coreRunningLocked()
		s.mu.Unlock()
		if gone {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

func (s *supervisor) RestartCore() error {
	s.mu.Lock()
	if s.shuttingDown {
		s.mu.Unlock()
		return errors.New("host is shutting down")
	}
	hasChild := s.coreRunningLocked()
	var proc *os.Process
	var embedded embeddedCoreRuntime
	if hasChild {
		proc = s.coreProcessLocked()
		embedded = s.embeddedCore
		s.embeddedCore = nil
	}
	s.desiredRunning = true
	s.mu.Unlock()

	if hasChild {
		if embedded != nil {
			embedded.Stop()
			return nil
		}
		return stopProcess(proc)
	}
	return s.StartCore()
}

func (s *supervisor) ReloadCore() error {
	s.mu.Lock()
	if !s.coreRunningLocked() {
		s.mu.Unlock()
		return errors.New("core not running")
	}
	proc := s.coreProcessLocked()
	kind := s.kind
	addr := s.addr
	secret := s.cfg.secret
	s.mu.Unlock()

	if err := reloadCoreProcess(runtime.GOOS, kind, addr, secret, proc); err != nil {
		s.mu.Lock()
		s.state = stateDegraded
		s.lastError = "reload failed: " + err.Error()
		snapshot := s.snapshotLocked()
		s.mu.Unlock()
		_ = s.writeManifest(snapshot)
		return err
	}

	return nil
}

func reloadCoreProcess(goos string, kind controllerKind, addr, secret string, proc *os.Process) error {
	if goos == "android" && proc != nil {
		return proc.Signal(syscall.SIGHUP)
	}
	return reloadCoreByController(kind, addr, secret)
}

func reloadCoreByController(kind controllerKind, addr, secret string) error {
	var client *http.Client
	var baseURL string
	switch kind {
	case controllerTCP:
		baseURL = "http://" + strings.TrimPrefix(addr, "http://")
		client = &http.Client{Timeout: 3 * time.Minute}
	case controllerUnix:
		transport := &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", addr)
			},
		}
		baseURL = "http://unix"
		client = &http.Client{Timeout: 3 * time.Minute, Transport: transport}
	case controllerPipe:
		transport := &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialPipe(ctx, addr)
			},
		}
		baseURL = "http://pipe"
		client = &http.Client{Timeout: 3 * time.Minute, Transport: transport}
	default:
		return fmt.Errorf("unsupported controller type: %s", kind)
	}
	if err := doReloadRequest(client, baseURL+"/configs?force=true", secret); err != nil {
		return err
	}
	flushCoreDNSStateAfterReload(client, baseURL, secret)
	return nil
}

func doReloadRequest(client *http.Client, url, secret string) error {
	payload := []byte(`{}`)
	req, err := http.NewRequest(http.MethodPut, url, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("reload failed: status %d", resp.StatusCode)
	}
	return nil
}

func flushCoreDNSStateAfterReload(client *http.Client, baseURL, secret string) {
	for _, path := range []string{"/cache/fakeip/flush", "/cache/dns/flush"} {
		if err := doNoContentPostRequest(client, baseURL+path, secret); err != nil {
			hostWarnf("core DNS state flush after reload failed: path=%s err=%v", path, err)
		}
	}
}

func doNoContentPostRequest(client *http.Client, url, secret string) error {
	req, err := http.NewRequest(http.MethodPost, url, nil)
	if err != nil {
		return err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("post failed: status %d", resp.StatusCode)
	}
	return nil
}

func (s *supervisor) Shutdown() error {
	s.mu.Lock()
	s.advanceConnectionGenerationLocked()
	s.shuttingDown = true
	s.desiredRunning = false
	coreRecoveryMonitorCancel := s.coreRecoveryMonitorCancel
	s.coreRecoveryMonitorCancel = nil
	mqttHealthMonitorCancel := s.mqttHealthMonitorCancel
	s.mqttHealthMonitorCancel = nil
	mqttGateway := s.mqttGateway
	var proc *os.Process
	var logFile io.WriteCloser
	embedded := s.embeddedCore
	s.embeddedCore = nil
	if s.child != nil {
		proc = s.child.Process
	}
	if s.coreLogFile != nil {
		logFile = s.coreLogFile
		s.coreLogFile = nil
	}
	s.state = stateStopped
	snapshot := s.snapshotLocked()
	s.mu.Unlock()
	if coreRecoveryMonitorCancel != nil {
		coreRecoveryMonitorCancel()
	}
	if source, ok := mqttGateway.(mqttHealthObserverSource); ok {
		source.SetHealthObserver(nil)
	}
	if mqttHealthMonitorCancel != nil {
		mqttHealthMonitorCancel()
	}
	_ = s.writeManifest(snapshot)
	if logFile != nil {
		_ = logFile.Close()
	}

	if embedded != nil {
		embedded.Stop()
		return nil
	}
	if proc == nil {
		return nil
	}
	if err := stopProcess(proc); err != nil {
		return err
	}
	if !s.waitCoreExited(5 * time.Second) {
		s.forceKillCoreChild(proc)
	}
	return nil
}

func stopProcess(proc *os.Process) error {
	if proc == nil {
		return nil
	}
	if runtime.GOOS == "windows" {
		return proc.Kill()
	}
	return proc.Signal(os.Interrupt)
}

func (s *supervisor) watchChild(cmd *exec.Cmd) {
	err := cmd.Wait()
	now := time.Now()

	s.mu.Lock()
	if s.child != cmd {
		s.mu.Unlock()
		return
	}
	s.child = nil
	if s.coreLogFile != nil {
		_ = s.coreLogFile.Close()
		s.coreLogFile = nil
	}
	s.lastExitAt = now
	s.lastError = waitErr(err)

	if s.shuttingDown || !s.desiredRunning {
		s.state = stateStopped
		snapshot := s.snapshotLocked()
		s.mu.Unlock()
		_ = s.writeManifest(snapshot)
		return
	}

	if s.cfg.once {
		s.desiredRunning = false
		s.state = stateStopped
		snapshot := s.snapshotLocked()
		s.mu.Unlock()
		_ = s.writeManifest(snapshot)
		return
	}
	s.mu.Unlock()

	s.scheduleRecovery("core exited unexpectedly")
}

func (s *supervisor) scheduleRecovery(reason string) {
	now := time.Now()

	s.mu.Lock()
	if s.shuttingDown || !s.desiredRunning {
		s.mu.Unlock()
		return
	}

	s.restartTimes = append(s.restartTimes, now)
	cutoff := now.Add(-s.cfg.restartWindow)
	idx := 0
	for _, t := range s.restartTimes {
		if t.After(cutoff) {
			s.restartTimes[idx] = t
			idx++
		}
	}
	s.restartTimes = s.restartTimes[:idx]
	if len(s.restartTimes) > s.cfg.maxRestarts {
		s.desiredRunning = false
		s.state = stateDegraded
		s.lastError = "restart limit exceeded"
		snapshot := s.snapshotLocked()
		s.mu.Unlock()
		_ = s.writeManifest(snapshot)
		return
	}

	s.restartCount++
	s.state = stateRecovering
	if reason != "" {
		s.lastError = reason
	}
	snapshot := s.snapshotLocked()
	s.mu.Unlock()
	_ = s.writeManifest(snapshot)

	time.AfterFunc(s.cfg.restartDelay, func() {
		if err := s.StartCore(); err != nil {
			s.scheduleRecovery("recovery start failed: " + err.Error())
		}
	})
}

func (s *supervisor) Status() runtimeManifest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

func (s *supervisor) snapshotLocked() runtimeManifest {
	corePID := 0
	if s.child != nil && s.child.Process != nil {
		corePID = s.child.Process.Pid
	} else if s.embeddedCore != nil {
		corePID = os.Getpid()
	}
	dataPlaneReady := dataPlaneReadyForConnection(s.connState)
	loggingProfile := currentRuntimeLoggingProfile()
	return runtimeManifest{
		HostPID:             os.Getpid(),
		CorePID:             corePID,
		State:               s.state,
		ControllerType:      string(s.kind),
		ControllerAddr:      s.addr,
		CoreBin:             s.cfg.coreBin,
		ConfigPath:          s.cfg.configPath,
		HomeDir:             s.cfg.homeDir,
		RestartCount:        s.restartCount,
		LastExitAt:          s.lastExitAt,
		LastError:           s.lastError,
		HostAPIReady:        s.bootstrap.HostAPIReady,
		CoreReady:           s.bootstrap.CoreReady,
		MQTTReady:           s.bootstrap.MQTTReady,
		Ready:               runtimeReadyForConnection(s.bootstrap.Ready, s.connState),
		BootstrapReady:      s.bootstrap.Ready,
		DataPlaneReady:      dataPlaneReady,
		ConnectionState:     s.connState,
		ConnectionErrorCode: s.connErrorCode,
		BootstrapPhase:      s.bootstrap.Phase,
		BootstrapError:      s.bootstrap.Error,
		BootstrapAt:         s.bootstrap.UpdatedAt,
		LogLevel:            loggingProfile.Level,
		LogLevelSource:      loggingProfile.Source,
		UpdatedAt:           time.Now(),
	}
}

func (s *supervisor) writeManifest(m runtimeManifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.manifest, b, 0o644)
}

func (s *supervisor) newAPIServer() *http.Server {
	if s.cfg.hostAPI == "" {
		return nil
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/host/status", s.apiStatus)
	mux.HandleFunc("/health", s.apiHealth)
	mux.HandleFunc("/runtime/status", s.apiRuntimeStatus)
	mux.HandleFunc("/host/start", s.apiStart)
	mux.HandleFunc("/host/stop", s.apiStop)
	mux.HandleFunc("/host/shutdown", s.apiShutdown)
	mux.HandleFunc("/host/restart", s.apiRestart)
	mux.HandleFunc("/host/reload", s.apiReload)
	mux.HandleFunc("/api/host/connect", s.apiConnect)
	mux.HandleFunc("/api/host/disconnect", s.apiDisconnect)
	mux.HandleFunc("/api/host/status", s.apiConnectStatus)
	mux.HandleFunc("/api/host/tun/attach", s.apiHostTunAttach)
	mux.HandleFunc("/api/host/tun/detach", s.apiHostTunDetach)
	mux.HandleFunc("/api/host/tun/status", s.apiHostTunStatus)
	mux.HandleFunc("/api/host/dataplane", s.apiDataPlaneStatus)
	mux.HandleFunc("/api/host/probe", s.apiDataPlaneProbe)
	mux.HandleFunc("/api/host/message/status", s.apiMessageStatus)
	mux.HandleFunc("/api/host/route/resolve", s.apiRouteResolve)
	mux.HandleFunc("/api/host/route/resolve-v2", s.apiRouteResolveV2)
	mux.HandleFunc("/api/host/acc/devices", s.apiACCDevices)
	mux.HandleFunc("/api/host/acc/select", s.apiACCSelect)
	mux.HandleFunc("/api/host/acc/select/reset", s.apiACCSelectReset)
	mux.HandleFunc("/edge/vnetip", s.apiEdgeVNetIP)
	mux.HandleFunc("/api/edge/vnetip", s.apiEdgeVNetIP)
	mux.HandleFunc("/api/ctrl/", s.apiCtrlProxy)
	mux.HandleFunc("/api/msg/", s.apiCtrlProxy)
	s.authGateway.RegisterRoutes(mux)

	handler := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			mux.ServeHTTP(w, r)
			return
		}
		if s.cfg.hostAPISecret != "" {
			auth := r.Header.Get("Authorization")
			if auth != "Bearer "+s.cfg.hostAPISecret {
				writeJSON(w, http.StatusUnauthorized, hostResponse{
					Status:  "error",
					Message: "unauthorized",
				})
				return
			}
		}
		mux.ServeHTTP(w, r)
	}))

	return &http.Server{
		Addr:    s.cfg.hostAPI,
		Handler: handler,
	}
}

func (s *supervisor) apiStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, hostResponse{Status: "error", Message: "method not allowed"})
		return
	}
	st := s.Status()
	writeJSON(w, http.StatusOK, hostResponse{Status: "ok", Data: &st})
}

func (s *supervisor) apiHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeRawJSONMap(w, http.StatusMethodNotAllowed, map[string]any{
			"code": 405,
		})
		return
	}
	s.markHealthServed()
	writeRawJSONMap(w, http.StatusOK, map[string]any{
		"code": 0,
		"data": map[string]any{
			"status":       "alive",
			"hostApiReady": true,
		},
	})
}

func (s *supervisor) apiRuntimeStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeRawJSONMap(w, http.StatusMethodNotAllowed, map[string]any{
			"code":    405,
			"message": "method not allowed",
		})
		return
	}

	st := s.Status()
	conn := s.getConnectStatus()
	writeRawJSONMap(w, http.StatusOK, map[string]any{
		"code": 0,
		"data": map[string]any{
			"hostState":           st.State,
			"coreState":           conn.State,
			"loginState":          s.authGateway != nil && s.authGateway.hasValidSession(),
			"lastError":           firstNonEmpty(conn.ErrorMessage, st.BootstrapError, st.LastError),
			"updatedAt":           conn.UpdatedAt,
			"corePid":             st.CorePID,
			"hostPid":             st.HostPID,
			"controller":          st.ControllerAddr,
			"controllerTy":        st.ControllerType,
			"hostApiReady":        st.HostAPIReady,
			"coreReady":           st.CoreReady,
			"mqttReady":           st.MQTTReady,
			"ready":               st.Ready,
			"bootstrapReady":      st.BootstrapReady,
			"dataPlaneReady":      st.DataPlaneReady,
			"connectionState":     st.ConnectionState,
			"connectionErrorCode": st.ConnectionErrorCode,
			"bootstrapPhase":      st.BootstrapPhase,
			"bootstrapError":      st.BootstrapError,
			"logLevel":            st.LogLevel,
			"logLevelSource":      st.LogLevelSource,
		},
	})
}

func (s *supervisor) apiStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, hostResponse{Status: "error", Message: "method not allowed"})
		return
	}
	if err := s.StartCore(); err != nil {
		writeJSON(w, http.StatusBadRequest, hostResponse{Status: "error", Message: err.Error()})
		return
	}
	st := s.Status()
	writeJSON(w, http.StatusOK, hostResponse{Status: "ok", Data: &st})
}

func (s *supervisor) apiStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, hostResponse{Status: "error", Message: "method not allowed"})
		return
	}
	if err := s.StopCore(); err != nil {
		writeJSON(w, http.StatusBadRequest, hostResponse{Status: "error", Message: err.Error()})
		return
	}
	st := s.Status()
	writeJSON(w, http.StatusOK, hostResponse{Status: "ok", Data: &st})
}

func (s *supervisor) apiShutdown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, hostResponse{Status: "error", Message: "method not allowed"})
		return
	}
	if !s.requestSelfShutdown("api") {
		writeJSON(w, http.StatusConflict, hostResponse{Status: "error", Message: "host already shutting down"})
		return
	}
	writeJSON(w, http.StatusOK, hostResponse{Status: "ok", Message: "host shutdown requested"})
}

// hostExitProcess 抽象进程退出，方便测试中注入。
var hostExitProcess = func(code int) { os.Exit(code) }

// startParentWatchdog 仅在 cfg.parentPID 有效时启动；周期性检查父进程是否还存活，
// 一旦父进程消失则主动退出 host（优雅停 core、停 API server、退出进程）。
func (s *supervisor) startParentWatchdog() {
	pid := s.cfg.parentPID
	if pid <= 0 || pid == os.Getpid() {
		return
	}
	if !processAlive(pid) {
		hostWarnf("parent watchdog: parent pid=%d not alive at start, skip", pid)
		return
	}
	stop := make(chan struct{})
	s.parentWatchdogStop = stop
	hostInfof("parent watchdog started: pid=%d", pid)
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if !processAlive(pid) {
					hostWarnf("parent watchdog: parent pid=%d exited, triggering host shutdown", pid)
					s.requestSelfShutdown("parent-watchdog")
					return
				}
			}
		}
	}()
}

// requestSelfShutdown 触发 host 自身优雅退出，返回是否成功抢占（已存在则返回 false）。
func (s *supervisor) requestSelfShutdown(reason string) bool {
	s.mu.Lock()
	if s.shuttingDown {
		s.mu.Unlock()
		return false
	}
	s.shuttingDown = true
	if s.parentWatchdogStop != nil {
		close(s.parentWatchdogStop)
		s.parentWatchdogStop = nil
	}
	apiServer := s.apiServer
	s.apiServer = nil
	s.mu.Unlock()

	hostInfof("host self shutdown requested: reason=%s", reason)
	go s.runSelfShutdown(apiServer)
	return true
}

func (s *supervisor) runSelfShutdown(apiServer *http.Server) {
	if apiServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = apiServer.Shutdown(ctx)
		cancel()
	}
	// 复用现有 shutdown 路径：停 message pump、停 link manager、停 data plane、停 core。
	if err := shutdownHostRuntime(s, nil); err != nil {
		hostWarnf("host self shutdown: shutdownHostRuntime err: %v", err)
	}
	// 退出进程，避免被父进程异常杀掉时的孤儿残留。
	hostExitProcess(0)
}

func (s *supervisor) apiRestart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, hostResponse{Status: "error", Message: "method not allowed"})
		return
	}
	if err := s.RestartCore(); err != nil {
		writeJSON(w, http.StatusBadRequest, hostResponse{Status: "error", Message: err.Error()})
		return
	}
	st := s.Status()
	writeJSON(w, http.StatusOK, hostResponse{Status: "ok", Data: &st})
}

func (s *supervisor) apiReload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, hostResponse{Status: "error", Message: "method not allowed"})
		return
	}
	if err := s.ReloadCore(); err != nil {
		writeJSON(w, http.StatusBadRequest, hostResponse{Status: "error", Message: err.Error()})
		return
	}
	st := s.Status()
	writeJSON(w, http.StatusOK, hostResponse{Status: "ok", Data: &st})
}

func (s *supervisor) setConnectState(state, code, msg string) {
	_ = s.setConnectStateInternal(0, false, state, code, msg)
}

// setConnectStateForGeneration prevents an async data-plane operation from
// publishing a state transition after disconnect/reconnect advanced the
// connection generation.
func (s *supervisor) setConnectStateForGeneration(expected uint64, state, code, msg string) bool {
	return s.setConnectStateInternal(expected, true, state, code, msg)
}

func (s *supervisor) setConnectStateInternal(expected uint64, enforceGeneration bool, state, code, msg string) bool {
	s.mu.Lock()
	if enforceGeneration && s.connectionGeneration != expected {
		current := s.connectionGeneration
		s.mu.Unlock()
		hostInfof("connection state transition discarded: expectedConnectionGeneration=%d currentConnectionGeneration=%d state=%s code=%s", expected, current, state, code)
		return false
	}
	s.connState = state
	s.connErrorCode = code
	s.connError = msg
	s.connUpdatedAt = time.Now()
	st := s.connectStatusLocked()
	manifest := s.snapshotLocked()
	s.notifyConnectStatusWaitersLocked()
	s.mu.Unlock()
	_ = s.writeManifest(manifest)
	s.writeConnectStatusSnapshot(st)
	s.logConnectStatus(st)
	s.syncMessagePumpWithSessionAndConn()
	return true
}

// notifyACCDeviceListChanged wakes any goroutine waiting on the ACC device
// list (e.g. /api/host/acc/devices?wait=true). Called whenever the vnetip
// export list or acc config changes.
func (s *supervisor) notifyACCDeviceListChanged() {
	s.mu.Lock()
	if s.accDeviceWaitCh == nil {
		s.accDeviceWaitCh = make(chan struct{})
	}
	ch := s.accDeviceWaitCh
	s.accDeviceWaitCh = make(chan struct{})
	s.mu.Unlock()
	close(ch)
}

func (s *supervisor) accDeviceWaitChannel() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.accDeviceWaitCh == nil {
		s.accDeviceWaitCh = make(chan struct{})
	}
	return s.accDeviceWaitCh
}

func (s *supervisor) connectStatusWaitChannelLocked() <-chan struct{} {
	if s.connectStatusWaitCh == nil {
		s.connectStatusWaitCh = make(chan struct{})
	}
	return s.connectStatusWaitCh
}

func (s *supervisor) connectStatusWaitChannel() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connectStatusWaitChannelLocked()
}

func (s *supervisor) connectStatusAndWaitChannel() (connectStatusData, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connectStatusLocked(), s.connectStatusWaitChannelLocked()
}

func (s *supervisor) notifyConnectStatusWaitersLocked() {
	if s.connectStatusWaitCh != nil {
		close(s.connectStatusWaitCh)
	}
	s.connectStatusWaitCh = make(chan struct{})
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			return value
		}
	}
	return ""
}

func (s *supervisor) androidTunAttachStatusLocked() (ready bool, routeReady bool, mode string, blockReason string) {
	if runtime.GOOS != "android" {
		return false, false, "", ""
	}
	state := strings.ToUpper(strings.TrimSpace(s.connState))
	code := strings.ToUpper(strings.TrimSpace(s.connErrorCode))
	msg := strings.TrimSpace(s.connError)
	hasTunFD := s.androidTunHold != nil
	if !hasTunFD && runtime.GOOS == "android" {
		hasTunFD = androidCoreTunBridgeAttached(s.cfg.runtimeDir)
	}

	switch state {
	case "CONNECTED":
		routeReady = true
		if hasTunFD {
			return false, true, "attached", ""
		}
		return false, true, "full", "waiting app to establish and send TUN fd"
	case "CONNECTED_CONTROL":
		if hasTunFD {
			return false, true, "attached", ""
		}
		if code == "" && msg == "" {
			return true, true, "full", ""
		}
		if code == "ROUTE_TABLE_PENDING" {
			return false, false, "stub", firstNonEmpty(msg, "route table pending")
		}
		return false, false, "blocked", firstNonEmpty(msg, code, "connected control not attach-ready")
	case "ROUTE_TABLE_SYNCING":
		return false, false, "stub", firstNonEmpty(msg, "route table syncing")
	case "REGISTERING_DEVICE", "FETCHING_LINKS", "RESOLVING_NEL", "USING_CACHED_LOCAL_NEL", "NC_LINK_CONNECTING",
		"NC_LINK_ACTIVE", "BUILDING_CORE_YAML", "APPLYING_CORE_CONFIG", "DATA_PLANE_CONNECTING", "CONNECTED_PENDING_LOCAL_NEL",
		"ROUTE_PLAN_APPLYING", "ROUTE_PLAN_READY",
		"WAITING_PUSH_CONFIG", "WAITING_POLICY_CONFIG":
		if hasTunFD {
			// Core's physical TUN is already attached (native runtime path: VpnService
			// attached TUN directly via JNI before Host finished control-plane work).
			// Report mode=attached so consumers know data is flowing, but keep
			// routeReady=false: Host control-plane is still in progress and the route
			// table is not complete. This preserves the real Host state as a diagnostic
			// signal without blocking UI/Manager from knowing the dataplane is up.
			return false, false, "attached", ""
		}
		return false, false, "blocked", fmt.Sprintf("waiting host state=%s", state)
	case "DISCONNECTING", "STOPPING_CORE", "STOPPING_LINK_MANAGER", "STOPPING_DATA_PLANE",
		"RESETTING_RUNTIME", "APPLYING_IDLE_CORE_CONFIG":
		return false, false, "blocked", fmt.Sprintf("host busy state=%s", state)
	case "DEGRADED", "NC_LINK_FAILED":
		return false, false, "blocked", firstNonEmpty(msg, code, fmt.Sprintf("host state=%s", state))
	default:
		if code == "ROUTE_TABLE_PENDING" {
			return false, false, "stub", firstNonEmpty(msg, "route table pending")
		}
		return false, false, "blocked", firstNonEmpty(msg, fmt.Sprintf("waiting host state=%s", state))
	}
}

func (s *supervisor) connectStatusLocked() connectStatusData {
	attachReady, routeReady, attachMode, blockReason := s.androidTunAttachStatusLocked()
	state := s.connState
	if runtime.GOOS == "android" && strings.EqualFold(strings.TrimSpace(state), "CONNECTED_CONTROL") &&
		androidCoreTunBridgeAttached(s.cfg.runtimeDir) {
		state = "CONNECTED"
	}
	// Do not call routeResolver here: connectStatusLocked is called with s.mu
	// held, while routeResolver route lookup may read supervisor identity.
	// The connection snapshot is refreshed by route updates before status writes.
	accSN := strings.TrimSpace(s.connectionSnapshot.Route.PrimarySN)
	accGroupLabel := strings.TrimSpace(s.connectionSnapshot.Route.GroupLabel)
	return connectStatusData{
		State:                       state,
		Ready:                       dataPlaneReadyForConnection(state),
		BootstrapReady:              s.bootstrap.Ready,
		DataPlaneReady:              dataPlaneReadyForConnection(state),
		ErrorCode:                   s.connErrorCode,
		ErrorMessage:                s.connError,
		UpdatedAt:                   s.connUpdatedAt,
		Connecting:                  s.connectInProgress || s.localNELInProgress,
		AndroidTunAttachReady:       attachReady,
		RouteTableReady:             routeReady,
		AndroidTunAttachMode:        attachMode,
		AndroidTunAttachBlockReason: blockReason,
		AccSN:                       accSN,
		AccGroupLabel:               accGroupLabel,
	}
}

func (s *supervisor) writeConnectStatusSnapshot(st connectStatusData) {
	s.writeJSONSnapshot("host-connect-status.json", map[string]any{
		"status": "ok",
		"data":   st,
	})
	s.writeDataplaneSpecSnapshot()
}

func (s *supervisor) logConnectStatus(st connectStatusData) {
	hostInfof(
		"connect status state=%s code=%s connecting=%t androidTunAttachReady=%t routeTableReady=%t attachMode=%s blockReason=%q",
		strings.TrimSpace(st.State),
		strings.TrimSpace(st.ErrorCode),
		st.Connecting,
		st.AndroidTunAttachReady,
		st.RouteTableReady,
		strings.TrimSpace(st.AndroidTunAttachMode),
		strings.TrimSpace(st.AndroidTunAttachBlockReason),
	)
}

func (s *supervisor) syncMessagePumpWithSessionAndConn() {
	hasSession := s.authGateway != nil && s.authGateway.hasValidSession()
	shouldRun := hasSession
	if shouldRun {
		s.startMessagePump()
		return
	}
	s.stopMessagePump()
}

func (s *supervisor) handleAuthSessionChanged(hasSession bool) {
	s.handleAuthSessionTransition(authSessionChange{HasSession: hasSession})
}

func (s *supervisor) currentSessionGeneration() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionGeneration
}

func (s *supervisor) advanceSessionGenerationLocked(nextFingerprint string) uint64 {
	s.sessionGeneration++
	s.activeSessionFingerprint = strings.TrimSpace(nextFingerprint)
	return s.sessionGeneration
}

func (s *supervisor) advanceSessionGeneration(nextFingerprint string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.advanceSessionGenerationLocked(nextFingerprint)
}

func (s *supervisor) isSessionGenerationCurrent(expected uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionGeneration == expected
}

func (s *supervisor) currentConnectionGeneration() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connectionGeneration
}

func (s *supervisor) advanceConnectionGenerationLocked() uint64 {
	s.connectionGeneration++
	return s.connectionGeneration
}

func (s *supervisor) advanceConnectionGeneration() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.advanceConnectionGenerationLocked()
}

func (s *supervisor) isConnectionGenerationCurrent(expected uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connectionGeneration == expected
}

func (s *supervisor) staleConnectionGeneration(expected uint64) bool {
	return !s.isConnectionGenerationCurrent(expected)
}

func (s *supervisor) handleAuthSessionTransition(change authSessionChange) {
	replacement := change.SessionReplaced || (change.PrevHasSession && change.HasSession && strings.TrimSpace(change.PrevFingerprint) != "" && strings.TrimSpace(change.NextFingerprint) != "" && strings.TrimSpace(change.PrevFingerprint) != strings.TrimSpace(change.NextFingerprint))
	if !change.HasSession {
		s.mu.Lock()
		s.advanceSessionGenerationLocked("")
		s.advanceConnectionGenerationLocked()
		s.mu.Unlock()
		s.syncMessagePumpWithSessionAndConn()
		if err := s.disconnectOrchestrate(); err != nil {
			hostWarnf("disconnect during logout failed: %v", err)
		}
		s.clearConnectionRuntimeCachesOnLogout()
		return
	}
	if replacement {
		s.stopMessagePump()
		s.mu.Lock()
		s.advanceSessionGenerationLocked(change.NextFingerprint)
		s.advanceConnectionGenerationLocked()
		s.mu.Unlock()
		if err := s.disconnectOrchestrate(); err != nil {
			hostWarnf("disconnect during session replacement failed: %v", err)
		}
		s.clearConnectionRuntimeCachesForSessionReplacement()
		s.syncMessagePumpWithSessionAndConn()
		s.hydrateRuntimeCacheAfterLogin()
		s.scheduleConnectionInputsWarmup("session-ready", connectionWarmupSessionReadyDelay)
		hostInfof("auth session replacement applied: prev=%s next=%s", strings.TrimSpace(change.PrevFingerprint), strings.TrimSpace(change.NextFingerprint))
		return
	}
	if !change.PrevHasSession {
		s.advanceSessionGeneration(change.NextFingerprint)
	}
	s.syncMessagePumpWithSessionAndConn()
	s.hydrateRuntimeCacheAfterLogin()
	s.scheduleConnectionInputsWarmup("session-ready", connectionWarmupSessionReadyDelay)
}

func normalizeConnectionWarmupReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "unspecified"
	}
	return reason
}

func isConnectionWarmupRerunReason(reason string) bool {
	return strings.HasPrefix(strings.TrimSpace(reason), "rerun:")
}

func shouldSkipBackgroundWarmupWhileConnecting(reason string) bool {
	return isConnectionWarmupRerunReason(normalizeConnectionWarmupReason(reason))
}

func shouldWarmupQueryDevices(reason string) bool {
	switch normalizeConnectionWarmupReason(reason) {
	case "session-ready", "rerun:no_export_sn_from_acc", "rerun:no_export_sn_from_vnet":
		return false
	default:
		return true
	}
}

func shouldWarmupRecoverControlPlaneMetadata(reason string) bool {
	switch normalizeConnectionWarmupReason(reason) {
	case "session-ready", "mqtt-identity-ready", "rerun:no_export_sn_from_acc", "rerun:no_export_sn_from_vnet":
		return true
	default:
		return false
	}
}

func connectionWarmupRetryPolicy(reason string) (time.Duration, int, bool) {
	switch strings.TrimSpace(reason) {
	case "no_export_sn_from_acc", "no_export_sn_from_vnet":
		return connectionWarmupNoExportRetryDelay, connectionWarmupNoExportRetryMax, true
	case "empty_nels_for_primary_acc_sn":
		return connectionWarmupEmptyNELRetryDelay, connectionWarmupEmptyNELRetryMax, true
	default:
		return 0, 0, false
	}
}

func connectionWarmupPendingReason(err error) string {
	var pendingErr *routePendingError
	if errors.As(err, &pendingErr) {
		return strings.TrimSpace(pendingErr.Reason)
	}
	return strings.TrimSpace(err.Error())
}

func (s *supervisor) clearScheduledConnectionInputsWarmupLocked() {
	if s.scheduledWarmupTimer != nil {
		s.scheduledWarmupTimer.Stop()
	}
	s.scheduledWarmupTimer = nil
	s.scheduledWarmupReason = ""
	s.scheduledWarmupAt = time.Time{}
}

func (s *supervisor) clearScheduledConnectionInputsWarmup() {
	s.mu.Lock()
	s.clearScheduledConnectionInputsWarmupLocked()
	s.connectionWarmupPending = false
	s.lastWarmupPendingReason = ""
	s.lastWarmupPendingAt = time.Time{}
	s.lastWarmupPendingAttempts = 0
	s.warmupPendingAttempts = make(map[string]int)
	s.connectionSnapshot = connectionSnapshot{}
	s.mu.Unlock()
}

func (s *supervisor) launchConnectionInputsWarmup(reason string) {
	s.launchConnectionInputsWarmupWithGeneration(reason, s.currentSessionGeneration())
}

func (s *supervisor) launchConnectionInputsWarmupWithGeneration(reason string, generation uint64) {
	go func(startReason string, expectedGeneration uint64) {
		if !s.isSessionGenerationCurrent(expectedGeneration) {
			hostInfof("connection warmup skipped: stale session generation=%d reason=%s", expectedGeneration, startReason)
			return
		}
		defer func() {
			var rerun bool
			var nextReason string
			s.mu.Lock()
			s.connectionWarmupRunning = false
			s.lastConnectionWarmupAt = time.Now()
			if s.connectionWarmupPending && !(s.connectInProgress && shouldSkipBackgroundWarmupWhileConnecting(s.lastConnectionWarmupHint)) {
				rerun = true
				nextReason = s.lastConnectionWarmupHint
				s.connectionWarmupPending = false
			} else if s.connectionWarmupPending {
				s.connectionWarmupPending = false
			}
			s.mu.Unlock()
			if rerun {
				go s.triggerConnectionInputsWarmupWithGeneration(nextReason, expectedGeneration)
			}
		}()
		if !s.isSessionGenerationCurrent(expectedGeneration) {
			hostInfof("connection warmup discarded before prime: stale session generation=%d reason=%s", expectedGeneration, startReason)
			return
		}
		s.primeConnectionInputs(startReason)
	}(reason, generation)
}

func (s *supervisor) scheduleConnectionInputsWarmup(reason string, delay time.Duration) {
	if s.authGateway == nil || !s.authGateway.hasValidSession() {
		return
	}
	generation := s.currentSessionGeneration()
	reason = normalizeConnectionWarmupReason(reason)
	if delay <= 0 {
		s.mu.Lock()
		s.clearScheduledConnectionInputsWarmupLocked()
		s.mu.Unlock()
		s.triggerConnectionInputsWarmupWithGeneration(reason, generation)
		return
	}

	now := time.Now()
	runAt := now.Add(delay)

	s.mu.Lock()
	if s.scheduledWarmupTimer != nil {
		if !runAt.Before(s.scheduledWarmupAt) {
			s.scheduledWarmupReason = reason
			s.mu.Unlock()
			hostInfof("connection warmup rescheduled: reason=%s delay=%s mode=dedupe-existing", reason, delay)
			return
		}
		s.clearScheduledConnectionInputsWarmupLocked()
	}
	s.scheduledWarmupReason = reason
	s.scheduledWarmupAt = runAt
	s.scheduledWarmupTimer = time.AfterFunc(delay, func() {
		if !s.isSessionGenerationCurrent(generation) {
			s.mu.Lock()
			s.clearScheduledConnectionInputsWarmupLocked()
			s.mu.Unlock()
			hostInfof("connection warmup timer discarded: stale session generation=%d reason=%s", generation, reason)
			return
		}
		if s.authGateway == nil || !s.authGateway.hasValidSession() {
			s.mu.Lock()
			s.clearScheduledConnectionInputsWarmupLocked()
			s.mu.Unlock()
			return
		}
		s.mu.Lock()
		fireReason := normalizeConnectionWarmupReason(s.scheduledWarmupReason)
		if s.connectInProgress && shouldSkipBackgroundWarmupWhileConnecting(fireReason) {
			s.clearScheduledConnectionInputsWarmupLocked()
			s.mu.Unlock()
			hostInfof("connection warmup rerun canceled: reason=%s mode=connect-in-progress", fireReason)
			return
		}
		s.clearScheduledConnectionInputsWarmupLocked()
		if s.connectionWarmupRunning {
			s.lastConnectionWarmupHint = fireReason
			s.connectionWarmupPending = true
			s.mu.Unlock()
			hostInfof("connection warmup rerun due: reason=%s mode=merge-running-after-delay", fireReason)
			return
		}
		s.lastConnectionWarmupHint = fireReason
		s.connectionWarmupRunning = true
		s.connectionWarmupPending = false
		s.mu.Unlock()
		hostInfof("connection warmup rerun start: reason=%s", fireReason)
		s.launchConnectionInputsWarmupWithGeneration(fireReason, generation)
	})
	s.mu.Unlock()

	hostInfof("connection warmup rescheduled: reason=%s delay=%s", reason, delay)
}

func (s *supervisor) triggerConnectionInputsWarmup(reason string) {
	s.triggerConnectionInputsWarmupWithGeneration(reason, s.currentSessionGeneration())
}

func (s *supervisor) triggerConnectionInputsWarmupWithGeneration(reason string, generation uint64) {
	if !s.isSessionGenerationCurrent(generation) {
		hostInfof("connection warmup trigger discarded: stale session generation=%d reason=%s", generation, reason)
		return
	}
	if s.authGateway == nil || !s.authGateway.hasValidSession() {
		return
	}
	reason = normalizeConnectionWarmupReason(reason)
	s.mu.Lock()
	if s.connectInProgress && shouldSkipBackgroundWarmupWhileConnecting(reason) {
		s.mu.Unlock()
		hostInfof("connection warmup skipped: reason=%s mode=connect-in-progress", reason)
		return
	}
	s.lastConnectionWarmupHint = reason
	s.clearScheduledConnectionInputsWarmupLocked()
	if s.connectionWarmupRunning {
		s.connectionWarmupPending = true
		s.mu.Unlock()
		hostDebugf("connection warmup skipped: already running reason=%s", reason)
		return
	}
	s.connectionWarmupRunning = true
	s.connectionWarmupPending = false
	s.mu.Unlock()
	s.launchConnectionInputsWarmupWithGeneration(reason, generation)
}

func (s *supervisor) applyRegisteredCtrlIdentity(serial string) error {
	serial = strings.TrimSpace(serial)
	if serial == "" {
		return errors.New("ugreen-connect register returned empty serial")
	}
	if s.cfg.ctrlSerial != serial || normalizeCtrlDevice(s.cfg.ctrlDevice) != "edge" {
		s.cfg.ctrlSerial = serial
		s.cfg.ctrlDevice = "edge"
		s.cfg.ctrlSecret = ""
	}
	localSN, _ := resolveLocalSN(serial)
	s.mu.Lock()
	s.registeredSerial = serial
	s.registeredDevice = "edge"
	s.cloudSN = serial
	s.localSN = localSN
	s.mu.Unlock()
	if s.runtimeCache != nil {
		if err := s.runtimeCache.Update(func(data *runtimeCacheFile) {
			if strings.TrimSpace(data.RegisteredSerial) != serial {
				data.Links = nil
				data.Routes = nil
				data.SelectedAcc = nil
				data.AccConfig = nil
				data.VNetIP = nil
			}
			data.RegisteredSerial = serial
		}); err != nil {
			hostWarnf("runtime cache serial update failed: serial=%s err=%v", serial, err)
		} else {
			hostInfof("runtime cache serial ready: serial=%s", serial)
		}
	}
	s.refreshConnectionSnapshot()
	return s.assertCtrlIdentityReady()
}

func (s *supervisor) ensureRegisteredCtrlIdentityForWarmup(reason string) error {
	reason = normalizeConnectionWarmupReason(reason)
	s.mu.Lock()
	registeredSerial := strings.TrimSpace(s.registeredSerial)
	ctrlSerial := strings.TrimSpace(s.cfg.ctrlSerial)
	s.mu.Unlock()
	if registeredSerial != "" && ctrlSerial != "" && registeredSerial == ctrlSerial {
		return nil
	}
	reg, err := s.fetchUgreenConnectRegister()
	if err != nil {
		return fmt.Errorf("warmup fetch register failed: %w", err)
	}
	if err := s.applyRegisteredCtrlIdentity(reg.Serial); err != nil {
		return err
	}
	hostInfof("connection warmup register ready: reason=%s serial=%s", reason, strings.TrimSpace(reg.Serial))
	return nil
}

func (s *supervisor) primeConnectionInputs(reason string) {
	reason = normalizeConnectionWarmupReason(reason)
	hostInfof("connection warmup start: reason=%s", reason)
	if err := s.ensureRegisteredCtrlIdentityForWarmup(reason); err != nil {
		hostWarnf("connection warmup register failed: reason=%s err=%v", reason, err)
		return
	}
	if s.mqttGateway != nil {
		if err := s.syncMQTTGatewayIdentity(nil); err != nil {
			hostWarnf("connection warmup mqtt identity sync failed: reason=%s err=%v", reason, err)
		} else {
			hostInfof("connection warmup mqtt identity ready: reason=%s", reason)
		}
	}
	payload, err := s.fetchConnectionPayload()
	if err != nil {
		hostWarnf("connection warmup fetch payload failed: reason=%s err=%v", reason, err)
		return
	}
	if hasSaseLinks(payload) {
		s.setLastLinksPayload(payload, "connect-prewarm")
	}
	if s.routeResolver == nil {
		return
	}
	s.recoverWarmupControlPlaneMetadata(reason, payload)
	if shouldWarmupQueryDevices(reason) {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if err := s.routeResolver.triggerMQTTQueryDevices(ctx); err != nil {
			hostWarnf("connection warmup query devices failed: reason=%s err=%v", reason, err)
			return
		}
	} else {
		hostDebugf("connection warmup query devices skipped: reason=%s mode=lightweight", reason)
	}
	routeCtx, routeCancel := context.WithTimeout(context.Background(), minDuration(3*time.Second, s.cfg.routeResolverTimeout))
	defer routeCancel()
	if target, state, routeErr := s.routeResolver.TryResolvePrimaryACCRemoteRoute(routeCtx); routeErr != nil {
		if state == routeReadyPending {
			pendingReason := connectionWarmupPendingReason(routeErr)
			hostInfof("connection warmup route pending: reason=%s pending=%s err=%v", reason, pendingReason, routeErr)
			if delay, maxAttempts, ok := connectionWarmupRetryPolicy(pendingReason); ok {
				shouldSchedule := false
				attempt := 0
				s.mu.Lock()
				s.lastWarmupPendingReason = pendingReason
				s.lastWarmupPendingAt = time.Now()
				if s.warmupPendingAttempts == nil {
					s.warmupPendingAttempts = make(map[string]int)
				}
				attempt = s.warmupPendingAttempts[pendingReason]
				s.lastWarmupPendingAttempts = attempt
				if !s.connectInProgress && attempt < maxAttempts {
					attempt++
					s.warmupPendingAttempts[pendingReason] = attempt
					s.lastWarmupPendingAttempts = attempt
					shouldSchedule = true
				}
				s.mu.Unlock()
				if shouldSchedule {
					rerunReason := "rerun:" + pendingReason
					hostInfof(
						"connection warmup rescheduled: reason=%s pending=%s attempt=%d/%d delay=%s",
						rerunReason,
						pendingReason,
						attempt,
						maxAttempts,
						delay,
					)
					s.scheduleConnectionInputsWarmup(rerunReason, delay)
				}
			}
			return
		}
		hostWarnf("connection warmup route resolve failed: reason=%s err=%v", reason, routeErr)
		return
	} else if target != nil {
		s.mu.Lock()
		s.lastWarmupPendingReason = ""
		s.lastWarmupPendingAt = time.Time{}
		s.lastWarmupPendingAttempts = 0
		s.mu.Unlock()
		hostInfof(
			"connection warmup route ready: reason=%s sn=%s nel=%s route40=%d source=%s",
			reason,
			target.SN,
			target.NEL,
			target.Route40,
			target.Source,
		)
	}
}

func (s *supervisor) recoverWarmupControlPlaneMetadata(reason string, payload map[string]any) {
	if s == nil || s.routeResolver == nil || payload == nil || !shouldWarmupRecoverControlPlaneMetadata(reason) {
		return
	}

	recoveryReason := normalizeConnectionWarmupReason(reason)
	recoveryCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	if req, raw, ok := extractAccConfigAdvanced(payload); ok {
		if data, err := s.applyEdgeAccConfig(recoveryCtx, req, raw, "warmup-payload"); err != nil {
			hostWarnf("connection warmup control-plane acc apply failed: reason=%s err=%v data=%v", recoveryReason, err, data)
		} else {
			hostInfof("connection warmup control-plane acc applied: reason=%s", recoveryReason)
		}
	}
}

func (s *supervisor) freshWarmupLinksPayload(serial string) (map[string]any, string, bool) {
	if s.routeResolver == nil {
		return nil, "route resolver not initialized", false
	}

	now := time.Now()
	serial = strings.TrimSpace(serial)

	s.mu.Lock()
	cachedSerial := strings.TrimSpace(s.registeredSerial)
	linksAt := s.lastLinksPayloadAt
	accAt := s.lastAccPayloadAt
	warmupAt := s.lastConnectionWarmupAt
	pendingReason := strings.TrimSpace(s.lastWarmupPendingReason)
	linksPayload := cloneMapAny(s.lastLinksPayload)
	s.mu.Unlock()

	if serial == "" || cachedSerial == "" || cachedSerial != serial {
		return nil, "serial mismatch", false
	}
	if linksPayload == nil || !hasSaseLinks(linksPayload) {
		return nil, "links cache unavailable", false
	}
	if now.Sub(linksAt) > connectionWarmupCacheFreshWindow {
		return nil, "links cache stale", false
	}
	if now.Sub(accAt) > connectionWarmupCacheFreshWindow {
		return nil, "acc cache stale", false
	}
	if now.Sub(warmupAt) > connectionWarmupCacheFreshWindow {
		return nil, "warmup cache stale", false
	}
	target, ok := s.routeResolver.ExportPrimaryRouteSnapshot()
	if !ok || target == nil || target.Route40 == 0 {
		return nil, "route target empty", false
	}
	hint := fmt.Sprintf("sn=%s nel=%s route40=%d source=%s", target.SN, target.NEL, target.Route40, target.Source)
	if pendingReason != "" {
		hint += " pending=" + pendingReason
	}
	return linksPayload, hint, true
}

func (s *supervisor) setLastPushConfig(cfg map[string]any, typ string) {
	s.mu.Lock()
	s.lastPushConfig = cfg
	s.lastPushConfigAt = time.Now()
	s.lastPushConfigType = typ
	s.lastCandidateAt = s.lastPushConfigAt
	s.lastCandidateType = typ
	s.lastRejectReason = ""
	ch := s.connectWaitCh
	s.mu.Unlock()
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (s *supervisor) setLastLinksPayload(cfg map[string]any, typ string) {
	s.mu.Lock()
	s.lastLinksPayload = cloneMapAny(cfg)
	s.lastLinksPayloadAt = time.Now()
	s.lastLinksPayloadType = typ
	s.lastPushConfig = cloneMapAny(cfg)
	s.lastPushConfigAt = s.lastLinksPayloadAt
	s.lastPushConfigType = typ
	s.lastCandidateAt = s.lastLinksPayloadAt
	s.lastCandidateType = typ
	s.lastRejectReason = ""
	ch := s.connectWaitCh
	serial := strings.TrimSpace(s.registeredSerial)
	s.mu.Unlock()
	s.saveLinksPayloadToRuntimeCache(serial, cfg, typ)
	s.refreshConnectionSnapshot()
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (s *supervisor) setLastAccPayload(cfg map[string]any, typ string) {
	s.mu.Lock()
	s.lastAccPayload = cloneMapAny(cfg)
	s.lastAccPayloadAt = time.Now()
	s.lastAccPayloadType = typ
	s.lastCandidateAt = s.lastAccPayloadAt
	s.lastCandidateType = typ
	s.lastRejectReason = ""
	s.mu.Unlock()
	s.refreshConnectionSnapshot()
}

func buildConnectionIdentityFingerprint(registeredSerial, localSN, cloudSN string) string {
	parts := []string{
		strings.TrimSpace(registeredSerial),
		strings.TrimSpace(localSN),
		strings.TrimSpace(cloudSN),
	}
	sum := sha1.Sum([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(sum[:])
}

func snapshotAgeString(ts time.Time) string {
	if ts.IsZero() {
		return "n/a"
	}
	return time.Since(ts).Round(time.Millisecond).String()
}

func (s *supervisor) freshCachedLocalNEL(serial string, freshWindow time.Duration) (string, time.Time, bool) {
	if s == nil {
		return "", time.Time{}, false
	}
	serial = strings.TrimSpace(serial)
	if serial == "" {
		return "", time.Time{}, false
	}
	s.mu.Lock()
	registeredSerial := strings.TrimSpace(s.registeredSerial)
	nelRaw := strings.TrimSpace(s.lastNELRaw)
	nelAt := s.lastNELRawAt
	s.mu.Unlock()
	if registeredSerial == "" || registeredSerial != serial {
		return "", time.Time{}, false
	}
	if nelRaw == "" || nelAt.IsZero() {
		return "", time.Time{}, false
	}
	if freshWindow > 0 && time.Since(nelAt) > freshWindow {
		return "", nelAt, false
	}
	return nelRaw, nelAt, true
}

func (s *supervisor) scheduleLocalNELRefreshIfNeeded(serial, reason string) {
	if s == nil {
		return
	}
	serial = strings.TrimSpace(serial)
	reason = strings.TrimSpace(reason)
	if serial == "" {
		return
	}
	if _, _, ok := s.freshCachedLocalNEL(serial, connectionWarmupCacheFreshWindow); ok {
		return
	}

	s.mu.Lock()
	registeredSerial := strings.TrimSpace(s.registeredSerial)
	nelRaw := strings.TrimSpace(s.lastNELRaw)
	nelAt := s.lastNELRawAt
	if registeredSerial == "" || registeredSerial != serial || nelRaw == "" || nelAt.IsZero() {
		s.mu.Unlock()
		return
	}
	if s.backgroundLocalNELRefreshRunning {
		s.mu.Unlock()
		hostDebugf("background local NEL refresh skipped: already running reason=%s", reason)
		return
	}
	s.backgroundLocalNELRefreshRunning = true
	s.mu.Unlock()

	age := time.Since(nelAt).Round(time.Millisecond)
	hostInfof("schedule background local NEL refresh: serial=%s age=%s reason=%s", serial, age, reason)
	go func() {
		defer func() {
			s.mu.Lock()
			s.backgroundLocalNELRefreshRunning = false
			s.mu.Unlock()
		}()
		s.resolveAndRegisterLocalNELWithMode(true)
	}()
}

func (s *supervisor) refreshConnectionSnapshot() {
	if s == nil {
		return
	}

	var routeTarget *accTargetRoute
	var routeGroupLabel string
	var selectedSN string
	var selectedAt time.Time
	if s.routeResolver != nil {
		routeTarget, _ = s.routeResolver.ExportPrimaryRouteSnapshot()
		if routeTarget != nil {
			routeGroupLabel = s.routeResolver.ExportSNDisplayLabel(routeTarget.SN)
		}
		selectedSN, selectedAt = s.routeResolver.GetSelectedACCSN()
	}

	s.mu.Lock()
	s.connectionSnapshot.Identity = connectionSnapshotIdentity{
		RegisteredSerial: strings.TrimSpace(s.registeredSerial),
		LocalSN:          strings.TrimSpace(s.localSN),
		CloudSN:          strings.TrimSpace(s.cloudSN),
		Fingerprint:      buildConnectionIdentityFingerprint(s.registeredSerial, s.localSN, s.cloudSN),
		UpdatedAt:        time.Now(),
	}
	s.connectionSnapshot.Links = connectionSnapshotLinks{
		Payload:     cloneMapAny(s.lastLinksPayload),
		Source:      strings.TrimSpace(s.lastLinksPayloadType),
		Fingerprint: computeLinksPayloadFingerprint(s.lastLinksPayload),
		UpdatedAt:   s.lastLinksPayloadAt,
	}
	s.connectionSnapshot.ACC = connectionSnapshotACC{
		Payload:    cloneMapAny(s.lastAccPayload),
		SelectedSN: strings.TrimSpace(selectedSN),
		SelectedAt: selectedAt,
		UpdatedAt:  s.lastAccPayloadAt,
	}
	s.connectionSnapshot.LocalNEL = connectionSnapshotLocalNEL{
		Value:     strings.TrimSpace(s.lastNELRaw),
		UpdatedAt: s.lastNELRawAt,
	}
	s.connectionSnapshot.Warmup = connectionSnapshotWarmup{
		UpdatedAt:     s.lastConnectionWarmupAt,
		PendingReason: strings.TrimSpace(s.lastWarmupPendingReason),
		Hint:          strings.TrimSpace(s.lastConnectionWarmupHint),
	}
	if routeTarget != nil {
		updatedAt := routeTarget.UpdatedAt
		if updatedAt.IsZero() {
			updatedAt = time.Now()
		}
		s.connectionSnapshot.Route = connectionSnapshotRoute{
			PrimarySN:  strings.TrimSpace(routeTarget.SN),
			PrimaryNEL: strings.TrimSpace(routeTarget.NEL),
			GroupLabel: strings.TrimSpace(routeGroupLabel),
			Route40:    routeTarget.Route40,
			RouteExt:   routeTarget.RouteExt,
			RouteLabel: routeTarget.RouteLabel,
			Source:     strings.TrimSpace(routeTarget.Source),
			UpdatedAt:  updatedAt,
		}
	} else {
		s.connectionSnapshot.Route = connectionSnapshotRoute{}
	}
	s.mu.Unlock()
}

func (s *supervisor) evaluateConnectionSnapshot(serial string) (map[string]any, string, *accTargetRoute, string, bool) {
	if s == nil {
		return nil, "", nil, "supervisor unavailable", false
	}

	s.refreshConnectionSnapshot()

	var currentRegisteredSerial, currentLocalSN, currentCloudSN string
	var snapshot connectionSnapshot
	s.mu.Lock()
	currentRegisteredSerial = strings.TrimSpace(s.registeredSerial)
	currentLocalSN = strings.TrimSpace(s.localSN)
	currentCloudSN = strings.TrimSpace(s.cloudSN)
	snapshot = s.connectionSnapshot
	snapshot.Links.Payload = cloneMapAny(s.connectionSnapshot.Links.Payload)
	snapshot.ACC.Payload = cloneMapAny(s.connectionSnapshot.ACC.Payload)
	s.mu.Unlock()

	currentSelectedSN := ""
	if s.routeResolver != nil {
		currentSelectedSN, _ = s.routeResolver.GetSelectedACCSN()
	}

	identityFingerprint := buildConnectionIdentityFingerprint(currentRegisteredSerial, currentLocalSN, currentCloudSN)
	identityMatch := serial != "" &&
		serial == snapshot.Identity.RegisteredSerial &&
		snapshot.Identity.Fingerprint != "" &&
		snapshot.Identity.Fingerprint == identityFingerprint

	linksAge := snapshotAgeString(snapshot.Links.UpdatedAt)
	accAge := snapshotAgeString(snapshot.ACC.UpdatedAt)
	localNELAge := snapshotAgeString(snapshot.LocalNEL.UpdatedAt)
	routeAge := snapshotAgeString(snapshot.Route.UpdatedAt)

	linksReady := snapshot.Links.Payload != nil &&
		hasSaseLinks(snapshot.Links.Payload) &&
		!snapshot.Links.UpdatedAt.IsZero() &&
		time.Since(snapshot.Links.UpdatedAt) <= connectionWarmupCacheFreshWindow
	localNELReady := strings.TrimSpace(snapshot.LocalNEL.Value) != "" &&
		!snapshot.LocalNEL.UpdatedAt.IsZero() &&
		time.Since(snapshot.LocalNEL.UpdatedAt) <= connectionWarmupCacheFreshWindow
	routeReady := strings.TrimSpace(snapshot.Route.PrimarySN) != "" &&
		strings.TrimSpace(snapshot.Route.PrimaryNEL) != "" &&
		snapshot.Route.Route40 != 0 &&
		!snapshot.Route.UpdatedAt.IsZero() &&
		time.Since(snapshot.Route.UpdatedAt) <= connectionSnapshotRouteFreshWindow
	selectedAccMatch := true
	if selected := strings.TrimSpace(currentSelectedSN); selected != "" && strings.TrimSpace(snapshot.Route.PrimarySN) != "" {
		selectedAccMatch = selected == strings.TrimSpace(snapshot.Route.PrimarySN)
	}

	decision := "miss"
	missReason := ""
	if !identityMatch {
		missReason = "identity mismatch"
	} else if !linksReady {
		missReason = "links not ready"
	} else if !localNELReady {
		missReason = "local NEL not ready"
	} else if !routeReady {
		missReason = "route not ready"
	} else if !selectedAccMatch {
		missReason = "selected acc mismatch"
	} else {
		decision = "hit"
	}

	hostInfof(
		"connection-snapshot-decision serial=%s identityMatch=%t linksReady=%t localNELReady=%t routeReady=%t selectedAccMatch=%t decision=%s missReason=%s linksAge=%s accAge=%s localNELAge=%s routeAge=%s pendingReason=%s",
		strings.TrimSpace(serial),
		identityMatch,
		linksReady,
		localNELReady,
		routeReady,
		selectedAccMatch,
		decision,
		strings.TrimSpace(missReason),
		linksAge,
		accAge,
		localNELAge,
		routeAge,
		strings.TrimSpace(snapshot.Warmup.PendingReason),
	)

	if decision != "hit" {
		return nil, "", nil, missReason, false
	}
	target := &accTargetRoute{
		SN:         snapshot.Route.PrimarySN,
		NEL:        snapshot.Route.PrimaryNEL,
		Route40:    snapshot.Route.Route40,
		RouteExt:   snapshot.Route.RouteExt,
		RouteLabel: snapshot.Route.RouteLabel,
		Source:     snapshot.Route.Source,
		UpdatedAt:  snapshot.Route.UpdatedAt,
	}
	return cloneMapAny(snapshot.Links.Payload), strings.TrimSpace(snapshot.LocalNEL.Value), target, fmt.Sprintf("source=%s route=%s", strings.TrimSpace(snapshot.Links.Source), strings.TrimSpace(snapshot.Route.Source)), true
}

func (s *supervisor) setHostnamePolicyPayload(payload map[string]any, rules runtimePolicyRules) bool {
	rules = rules.normalized()
	s.mu.Lock()
	defer s.mu.Unlock()
	if samePolicyPayloadAndRules(s.lastHostnamePayload, s.lastHostnameRules, payload, rules) {
		return false
	}
	s.lastHostnamePayload = cloneMapAny(payload)
	s.lastHostnamePayloadAt = time.Now()
	s.lastHostnameRules = rules
	return true
}

func (s *supervisor) setBlackWhitePolicyPayload(payload map[string]any, rules runtimePolicyRules) bool {
	return s.setBlackWhitePolicyPayloadWithWake(payload, rules, true)
}

func (s *supervisor) setBlackWhitePolicyPayloadWithWake(payload map[string]any, rules runtimePolicyRules, wake bool) bool {
	rules = rules.normalized()
	s.mu.Lock()
	if samePolicyPayloadAndRules(s.lastBlackWhitePayload, s.lastBlackWhiteRules, payload, rules) {
		s.mu.Unlock()
		return false
	}
	s.lastBlackWhitePayload = cloneMapAny(payload)
	s.lastBlackWhitePayloadAt = time.Now()
	s.lastBlackWhiteRules = rules
	s.mu.Unlock()
	if !wake {
		return true
	}
	s.notifyBlackWhitePolicyReady()
	return true
}

func (s *supervisor) notifyBlackWhitePolicyReady() {
	s.mu.Lock()
	ch := s.connectWaitCh
	s.mu.Unlock()
	select {
	case ch <- struct{}{}:
	default:
	}
	s.wakeRouteFinalize("blackwhite-ready")
}

func (s *supervisor) setIPGroupPolicyPayload(payload map[string]any, rules runtimePolicyRules) bool {
	rules = rules.normalized()
	s.mu.Lock()
	defer s.mu.Unlock()
	if samePolicyPayloadAndRules(s.lastIPGroupPayload, s.lastIPGroupRules, payload, rules) {
		return false
	}
	s.lastIPGroupPayload = cloneMapAny(payload)
	s.lastIPGroupPayloadAt = time.Now()
	s.lastIPGroupRules = rules
	return true
}

func (s *supervisor) setPortGroupPolicyPayload(payload map[string]any, rules runtimePolicyRules) bool {
	rules = rules.normalized()
	s.mu.Lock()
	defer s.mu.Unlock()
	if samePolicyPayloadAndRules(s.lastPortGroupPayload, s.lastPortGroupRules, payload, rules) {
		return false
	}
	s.lastPortGroupPayload = cloneMapAny(payload)
	s.lastPortGroupPayloadAt = time.Now()
	s.lastPortGroupRules = rules
	return true
}

func samePolicyPayloadAndRules(currentPayload map[string]any, currentRules runtimePolicyRules, nextPayload map[string]any, nextRules runtimePolicyRules) bool {
	type comparePayload struct {
		Payload map[string]any     `json:"payload"`
		Rules   runtimePolicyRules `json:"rules"`
	}
	curRaw, curErr := json.Marshal(comparePayload{
		Payload: cloneMapAny(currentPayload),
		Rules:   currentRules.normalized(),
	})
	nextRaw, nextErr := json.Marshal(comparePayload{
		Payload: cloneMapAny(nextPayload),
		Rules:   nextRules.normalized(),
	})
	if curErr != nil || nextErr != nil {
		return false
	}
	return string(curRaw) == string(nextRaw)
}

func normalizeRuntimeDNSOverride(override runtimeDNSOverride) runtimeDNSOverride {
	override.Master = strings.TrimSpace(override.Master)
	override.Standby = strings.TrimSpace(override.Standby)
	servers := normalizeDataplaneDNSServers([]string{override.Master, override.Standby})
	if len(servers) == 0 {
		return runtimeDNSOverride{}
	}
	override.Master = servers[0]
	if len(servers) > 1 {
		override.Standby = servers[1]
	} else {
		override.Standby = servers[0]
	}
	override.Source = strings.TrimSpace(override.Source)
	return override
}

func sameRuntimeDNSOverride(current, next runtimeDNSOverride) bool {
	current = normalizeRuntimeDNSOverride(current)
	next = normalizeRuntimeDNSOverride(next)
	return current.Master == next.Master &&
		current.Standby == next.Standby &&
		current.Source == next.Source
}

func (s *supervisor) setRuntimeDNSOverride(override runtimeDNSOverride) bool {
	override = normalizeRuntimeDNSOverride(override)
	s.mu.Lock()
	defer s.mu.Unlock()
	if sameRuntimeDNSOverride(s.runtimeDNSOverride, override) {
		return false
	}
	override.UpdatedAt = time.Now()
	s.runtimeDNSOverride = override
	return true
}

func (s *supervisor) currentRuntimePolicyRules() runtimePolicyRules {
	s.mu.Lock()
	hostnameRules := s.lastHostnameRules
	blackWhiteRules := s.lastBlackWhiteRules
	ipGroupRules := s.lastIPGroupRules
	portGroupRules := s.lastPortGroupRules
	s.mu.Unlock()
	return mergeRuntimePolicyRules(hostnameRules, blackWhiteRules, ipGroupRules, portGroupRules)
}

func (s *supervisor) triggerPolicyRuleReRenderIfNeeded(source string) error {
	s.mu.Lock()
	state := strings.TrimSpace(s.connState)
	code := strings.TrimSpace(s.connErrorCode)
	s.mu.Unlock()
	if code == "ROUTE_TABLE_PENDING" || (state != "CONNECTED" && state != "APPLYING_CORE_CONFIG") {
		hostInfof(
			"policy rules defer core config regenerate: source=%s state=%s code=%s",
			strings.TrimSpace(source),
			state,
			code,
		)
		return nil
	}
	if s.currentAccelerationMode() == accModeFullTunnel {
		ctx := s.currentAccelerationPolicyContext()
		s.writeBlackWhitePolicyStatus(ctx, mode0IgnoredAccelerationPolicy(ctx, s.currentRuntimePolicyRules()))
		hostInfof("policy rules cached without core config regenerate: source=%s mode=0 renderReason=%s", strings.TrimSpace(source), mode0PolicyRenderReason)
		return nil
	}
	hostInfof("policy rules schedule core config regenerate: source=%s", strings.TrimSpace(source))
	s.scheduleDataPlaneApply(source, 250*time.Millisecond)
	return nil
}

func (s *supervisor) currentAccelerationMode() int {
	return s.currentAccelerationPolicyContext().Mode
}

func (s *supervisor) currentAccelerationPolicyContext() accRoutingContext {
	ctx := accRoutingContext{
		Mode:        accModeFullTunnel,
		Direction:   accDirectionOutbound,
		DefaultExit: defaultProxyGroupName,
	}
	if s == nil || s.routeResolver == nil {
		return ctx
	}
	s.routeResolver.accMu.RLock()
	accConfig := s.routeResolver.accConfig
	s.routeResolver.accMu.RUnlock()
	ctx.Mode = normalizeAccMode(accConfig.Mode)
	ctx.Direction = normalizeAccDirection(accConfig.Direction)
	ctx.Groups = buildAccRoutingGroups(accConfig.Groups)
	return ctx
}

func (s *supervisor) scheduleDataPlaneApply(source string, delay time.Duration) {
	source = strings.TrimSpace(source)
	s.mu.Lock()
	if s.modeSwitchInProgress {
		s.dataPlaneApplyPending = true
		s.dataPlaneApplyPendingSource = preferDataPlaneApplySource(s.dataPlaneApplyPendingSource, source)
		s.mu.Unlock()
		hostInfof("data-plane apply deferred behind mode switch: source=%s", source)
		return
	}
	s.mu.Unlock()
	generation := s.currentConnectionGeneration()
	if delay <= 0 {
		go func() {
			if !s.isConnectionGenerationCurrent(generation) {
				hostInfof("data-plane apply immediate discarded: stale connection generation=%d source=%s", generation, source)
				return
			}
			_ = s.tryApplyDataPlaneAfterRuntimeUpdate(source)
		}()
		return
	}
	runAt := time.Now().Add(delay)
	s.mu.Lock()
	if s.scheduledDataPlaneTimer != nil {
		if s.scheduledDataPlaneGeneration == generation && !runAt.Before(s.scheduledDataPlaneAt) {
			s.scheduledDataPlaneSource = source
			s.mu.Unlock()
			hostDebugf("data-plane apply schedule deduped: source=%s delay=%s", source, delay)
			return
		}
		s.scheduledDataPlaneTimer.Stop()
		s.scheduledDataPlaneTimer = nil
	}
	s.scheduledDataPlaneGeneration = generation
	s.scheduledDataPlaneSource = source
	s.scheduledDataPlaneAt = runAt
	s.scheduledDataPlaneTimer = time.AfterFunc(delay, func() {
		s.mu.Lock()
		fireSource := strings.TrimSpace(s.scheduledDataPlaneSource)
		s.scheduledDataPlaneGeneration = 0
		s.scheduledDataPlaneSource = ""
		s.scheduledDataPlaneAt = time.Time{}
		s.scheduledDataPlaneTimer = nil
		s.mu.Unlock()
		if !s.isConnectionGenerationCurrent(generation) {
			hostInfof("data-plane apply scheduled discarded: stale connection generation=%d source=%s", generation, firstNonEmpty(fireSource, source))
			return
		}
		hostDebugf("data-plane apply scheduled fire: source=%s", fireSource)
		_ = s.tryApplyDataPlaneAfterRuntimeUpdate(fireSource)
	})
	s.mu.Unlock()
}

func (s *supervisor) waitForPushConfig(timeout time.Duration) (map[string]any, error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		s.mu.Lock()
		cfg := s.lastLinksPayload
		ch := s.connectWaitCh
		s.mu.Unlock()
		if cfg != nil && hasSaseLinks(cfg) {
			return cfg, nil
		}
		select {
		case <-deadline.C:
			return nil, fmt.Errorf("wait push config timeout after %s", timeout.String())
		case <-ch:
		}
	}
}

func (s *supervisor) blackWhitePolicyReadyLocked() bool {
	return s.lastBlackWhitePayload != nil && !s.lastBlackWhitePayloadAt.IsZero()
}

func (s *supervisor) blackWhitePolicyReady() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.blackWhitePolicyReadyLocked()
}

func (s *supervisor) waitForInitialBlackWhitePolicy(timeout time.Duration) error {
	if s.blackWhitePolicyReady() {
		return nil
	}
	if timeout <= 0 {
		return errors.New("blackwhite policy not ready before data-plane connect")
	}
	s.setConnectState("WAITING_POLICY_CONFIG", "", "waiting BLACK_WHITE policy before data plane")
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		s.mu.Lock()
		ready := s.blackWhitePolicyReadyLocked()
		ch := s.connectWaitCh
		lastPullAt := s.msgLastPullAt
		lastConfirmAt := s.msgLastConfirmAt
		lastError := strings.TrimSpace(s.msgLastError)
		s.mu.Unlock()
		if ready {
			hostInfof("initial blackwhite policy ready before data-plane connect")
			return nil
		}
		select {
		case <-deadline.C:
			err := fmt.Errorf("wait BLACK_WHITE policy timeout after %s", timeout)
			s.writeJSONSnapshot("policy-wait-timeout.json", map[string]any{
				"time":          time.Now().Format(time.RFC3339Nano),
				"error":         err.Error(),
				"lastPullAt":    lastPullAt,
				"lastConfirmAt": lastConfirmAt,
				"lastError":     lastError,
			})
			return err
		case <-ch:
		}
	}
}

func (s *supervisor) getConnectStatus() connectStatusData {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connectStatusLocked()
}

func (s *supervisor) setConnectInProgress(v bool) {
	s.mu.Lock()
	s.connectInProgress = v
	if v {
		s.clearScheduledConnectionInputsWarmupLocked()
		s.connectionWarmupPending = false
	}
	st := s.connectStatusLocked()
	s.notifyConnectStatusWaitersLocked()
	s.mu.Unlock()
	s.writeConnectStatusSnapshot(st)
}

func (s *supervisor) markDataPlaneApplyPending(reason string) {
	s.mu.Lock()
	s.dataPlaneApplyPending = true
	if s.dataPlaneApplyPendingSource == "" {
		s.dataPlaneApplyPendingSource = "acc-push"
	}
	s.mu.Unlock()
	hostInfof("data-plane apply marked pending: reason=%s", strings.TrimSpace(reason))
}

func (s *supervisor) beginForegroundDataPlaneApply(reason string) bool {
	s.mu.Lock()
	if s.dataPlaneApplyRunning {
		s.mu.Unlock()
		hostDebugf("foreground data-plane apply reused existing lock: reason=%s", strings.TrimSpace(reason))
		return false
	}
	s.dataPlaneApplyRunning = true
	s.dataPlaneApplyPending = false
	s.dataPlaneApplyPendingSource = ""
	s.mu.Unlock()
	hostDebugf("foreground data-plane apply started: reason=%s", strings.TrimSpace(reason))
	return true
}

func (s *supervisor) endForegroundDataPlaneApply(reason string, owned bool) {
	if !owned {
		return
	}
	var triggerAgain bool
	var pendingSource string
	s.mu.Lock()
	s.dataPlaneApplyRunning = false
	if s.dataPlaneApplyPending {
		s.dataPlaneApplyPending = false
		triggerAgain = true
		pendingSource = strings.TrimSpace(s.dataPlaneApplyPendingSource)
	}
	s.dataPlaneApplyPendingSource = ""
	s.mu.Unlock()
	if !triggerAgain {
		return
	}
	hostInfof("foreground data-plane apply drained pending update: reason=%s", strings.TrimSpace(reason))
	sessionGeneration := s.currentSessionGeneration()
	connectionGeneration := s.currentConnectionGeneration()
	go func() {
		time.Sleep(300 * time.Millisecond)
		if !s.isSessionGenerationCurrent(sessionGeneration) {
			hostInfof("foreground data-plane pending apply discarded: stale session generation=%d", sessionGeneration)
			return
		}
		if !s.isConnectionGenerationCurrent(connectionGeneration) {
			hostInfof("foreground data-plane pending apply discarded: stale connection generation=%d", connectionGeneration)
			return
		}
		_ = s.tryApplyDataPlaneAfterRuntimeUpdate(firstNonEmpty(pendingSource, "acc-push"))
	}()
}

func (s *supervisor) setLocalNELInProgress(v bool) {
	s.mu.Lock()
	s.localNELInProgress = v
	st := s.connectStatusLocked()
	s.notifyConnectStatusWaitersLocked()
	s.mu.Unlock()
	s.writeConnectStatusSnapshot(st)
}

func (s *supervisor) setLastLocalNEL(serial, nel string) {
	nel = strings.TrimSpace(nel)
	if nel == "" {
		return
	}
	s.mu.Lock()
	if strings.TrimSpace(serial) != "" {
		s.registeredSerial = strings.TrimSpace(serial)
	}
	s.lastNELRaw = nel
	s.lastNELRawAt = time.Now()
	st := s.connectStatusLocked()
	s.notifyConnectStatusWaitersLocked()
	s.mu.Unlock()
	s.writeConnectStatusSnapshot(st)
	s.refreshConnectionSnapshot()
	// NEL is now available; wake any pending route finalize loop.
	s.wakeRouteFinalize("local-nel-ready")
}

func (s *supervisor) connectOrchestrate() error {
	hostInfof("connectOrchestrate started at %s", time.Now().Format(time.RFC3339Nano))
	defer func() {
		hostInfof("connectOrchestrate finished at %s", time.Now().Format(time.RFC3339Nano))
	}()

	if err := s.ensureConnectionRuntimeReady(); err != nil {
		hostErrorf("ensureConnectionRuntimeReady failed: %v", err)
		s.setConnectState("DEGRADED", "RUNTIME_INIT", err.Error())
		return err
	}
	hostInfof("ensureConnectionRuntimeReady OK")

	if err := s.disableTUNForConnectionPhase(); err != nil {
		hostWarnf("disableTUNForConnectionPhase warning: %v (continue anyway)", err)
	}
	hostInfof("disableTUNForConnectionPhase done (TUN disabled during MQTT queries)")

	s.mu.Lock()
	s.tunAllowed = false
	s.lastConnectTriggerReason = "manual-click"
	s.lastPushConfig = nil
	s.mu.Unlock()
	hostInfof("tunAllowed=false (TUN blocked until MQTT completes)")
	s.setConnectState("REGISTERING_DEVICE", "", "")

	hostInfof("calling fetchUgreenConnectRegister")
	reg, err := s.fetchUgreenConnectRegister()
	if err != nil {
		hostErrorf("fetchUgreenConnectRegister failed: %v", err)
		code := s.classifyConnectError(err)
		s.setConnectState("DEGRADED", code, err.Error())
		return err
	}
	hostInfof("fetchUgreenConnectRegister OK, serial=%s", reg.Serial)

	s.writeJSONSnapshot("ugreen-connect-register.json", reg)
	serial := strings.TrimSpace(reg.Serial)
	if err := s.applyRegisteredCtrlIdentity(serial); err != nil {
		if strings.TrimSpace(serial) == "" {
			s.setConnectState("DEGRADED", "CONNECT_PRECHECK", err.Error())
		} else {
			s.setConnectState("DEGRADED", "IDENTITY_MISMATCH", err.Error())
		}
		return err
	}
	if err := s.assertCtrlIdentityReady(); err != nil {
		s.setConnectState("DEGRADED", "IDENTITY_MISMATCH", err.Error())
		return err
	}
	if err := s.refreshRuntimeCachesFromDisk(); err != nil {
		hostWarnf("refreshRuntimeCachesFromDisk failed: %v", err)
	}

	identityDone := make(chan error, 1)
	go func() {
		identityDone <- s.syncMQTTGatewayIdentity(nil)
	}()

	select {
	case err := <-identityDone:
		if err != nil {
			hostWarnf("syncMQTTGatewayIdentity failed: %v", err)
			s.writeJSONSnapshot("mqtt-gateway-identity-sync.json", map[string]any{
				"time":   time.Now().Format(time.RFC3339Nano),
				"status": "failed",
				"error":  err.Error(),
			})
		} else {
			hostInfof("syncMQTTGatewayIdentity OK")
			s.scheduleConnectionInputsWarmup("mqtt-identity-ready", 0)
		}
	case <-time.After(15 * time.Second):
		hostWarnf("syncMQTTGatewayIdentity TIMEOUT after 15s (continue anyway)")
	}
	hostInfof("syncMQTTGatewayIdentity completed")

	if s.mqttGateway != nil {
		if err := s.ensureMQTTGatewayRunning(6 * time.Second); err != nil {
			hostWarnf("ensureMQTTGatewayRunning failed: %v (continue in degraded mode)", err)
			s.setConnectState("DEGRADED", "MQTT_GATEWAY_WARN", err.Error())
		} else {
			hostInfof("ensureMQTTGatewayRunning OK")
		}
	} else {
		hostInfof("mqtt-gateway skipped (not configured)")
	}

	// Fast path: if the connection snapshot is still hot, jump straight into
	// the data-plane connect flow after the runtime MQTT identity is prepared.
	s.setConnectState("FETCHING_LINKS", "", "")
	linksPayload, linksType, preResolvedNEL, preResolvedRoute, linksErr, hint, ok := s.resolveConnectionInputs(serial)
	if ok && linksType == "memory-snapshot-links" {
		hostInfof("early connection snapshot hit before mqtt readiness: %s", hint)
		s.writeJSONSnapshot("ctrl-identity-active.json", map[string]any{
			"time":             time.Now().Format(time.RFC3339),
			"device":           s.cfg.ctrlDevice,
			"serial":           s.cfg.ctrlSerial,
			"registeredDevice": "edge",
			"registeredSerial": serial,
			"source":           "memory-snapshot-fast-path",
		})
		return s.finishConnectionWithResolvedInputs(serial, linksPayload, linksType, preResolvedNEL, preResolvedRoute, linksErr)
	}
	s.writeJSONSnapshot("ctrl-identity-active.json", map[string]any{
		"time":             time.Now().Format(time.RFC3339),
		"device":           s.cfg.ctrlDevice,
		"serial":           s.cfg.ctrlSerial,
		"registeredDevice": "edge",
		"registeredSerial": serial,
	})

	return s.finishConnectionWithResolvedInputs(serial, linksPayload, linksType, preResolvedNEL, preResolvedRoute, linksErr)
}

func (s *supervisor) resolveConnectionInputs(serial string) (map[string]any, string, string, *accTargetRoute, error, string, bool) {
	linksSource := "ctrl-api"
	linksType := "ctrl-links"
	preResolvedNEL := ""
	var preResolvedRoute *accTargetRoute
	hostInfof("trying memory-first connection snapshot")
	linksPayload, preResolvedNEL, preResolvedRoute, hint, ok := s.evaluateConnectionSnapshot(serial)
	var linksErr error
	if ok {
		linksSource = "memory-snapshot"
		linksType = "memory-snapshot-links"
		hostInfof("memory connection snapshot hit: %s", hint)
		s.writeJSONSnapshot("connect-payload.json", map[string]any{
			"time":     time.Now().Format(time.RFC3339Nano),
			"endpoint": "/ctrl/v1/edgeNode/acceleration",
			"source":   linksSource,
			"hint":     hint,
			"payload":  linksPayload,
		})
		s.writeJSONSnapshot("connect-dns-fields.json", buildConnectDNSFieldsSnapshot(linksPayload))
		return linksPayload, linksType, preResolvedNEL, preResolvedRoute, nil, hint, true
	}

	hostInfof("memory connection snapshot miss: reason=%s", strings.TrimSpace(hint))
	localPayload, localHint, localOK := s.loadConnectionInputsFromLocal(serial)
	localNEL, localNELHint, localNELOK := s.loadLocalNELFromRuntimeCache(serial)
	if localOK {
		linksPayload = localPayload
		linksSource = "runtime-cache"
		linksType = "runtime-cache-links"
		hostInfof("runtime cache links hit: %s", localHint)
		if localNELOK {
			preResolvedNEL = localNEL
			s.setLastLocalNEL(serial, localNEL)
			if preResolvedRoute == nil && s.routeResolver != nil {
				preResolvedRoute, _ = s.routeResolver.ExportPrimaryRouteSnapshot()
			}
			hostInfof("runtime cache local NEL hit: %s", localNELHint)
		} else {
			hostInfof("runtime cache local NEL miss: reason=%s", localNELHint)
		}
		s.writeJSONSnapshot("connect-payload.json", map[string]any{
			"time":     time.Now().Format(time.RFC3339Nano),
			"endpoint": "/ctrl/v1/edgeNode/acceleration",
			"source":   linksSource,
			"hint":     localHint,
			"payload":  linksPayload,
		})
		s.writeJSONSnapshot("connect-dns-fields.json", buildConnectDNSFieldsSnapshot(linksPayload))
		return linksPayload, linksType, preResolvedNEL, preResolvedRoute, nil, localHint, true
	}

	hostInfof("runtime cache links miss: reason=%s", strings.TrimSpace(localHint))
	hostInfof("calling fetchConnectionPayload")
	linksPayload, linksErr = s.fetchConnectionPayload()
	if linksErr != nil {
		hostWarnf("fetchConnectionPayload failed: %v", linksErr)
		s.writeJSONSnapshot("fetch-links-error.json", map[string]any{
			"time":  time.Now().Format(time.RFC3339Nano),
			"error": linksErr.Error(),
		})
	} else {
		hostInfof("fetchConnectionPayload OK")
		s.writeJSONSnapshot("connect-payload.json", map[string]any{
			"time":     time.Now().Format(time.RFC3339Nano),
			"endpoint": "/ctrl/v1/edgeNode/acceleration",
			"source":   linksSource,
			"payload":  linksPayload,
		})
		s.writeJSONSnapshot("connect-dns-fields.json", buildConnectDNSFieldsSnapshot(linksPayload))
	}
	return linksPayload, linksType, preResolvedNEL, preResolvedRoute, linksErr, localHint, false
}

func (s *supervisor) finishConnectionWithResolvedInputs(serial string, linksPayload map[string]any, linksType string, preResolvedNEL string, preResolvedRoute *accTargetRoute, linksErr error) error {
	hasLinks := linksPayload != nil && hasSaseLinks(linksPayload)
	if hasLinks {
		s.writeJSONSnapshot("fetch-links-success.json", map[string]any{
			"time":  time.Now().Format(time.RFC3339Nano),
			"links": linksPayload,
		})
	} else {
		s.writeJSONSnapshot("fetch-links-empty.json", map[string]any{
			"time": time.Now().Format(time.RFC3339Nano),
			"error": func() string {
				if linksErr != nil {
					return linksErr.Error()
				}
				return "empty links from ctrl api"
			}(),
		})
	}

	s.setLastLinksPayload(linksPayload, linksType)
	if strings.TrimSpace(preResolvedNEL) == "" {
		s.setLocalNELInProgress(true)
		go func() {
			defer s.setLocalNELInProgress(false)
			hostDebugf("resolveAndRegisterLocalNEL async started")
			s.resolveAndRegisterLocalNEL()
			hostDebugf("resolveAndRegisterLocalNEL async finished")
		}()
		hostInfof("resolveAndRegisterLocalNEL started async")
	} else {
		hostInfof("skip async local NEL refresh: using cached local NEL=%s", strings.TrimSpace(preResolvedNEL))
		s.scheduleLocalNELRefreshIfNeeded(serial, "connect-cached-nel")
	}

	setConnectedControlOnly := func(note string) error {
		hostInfof("no links from ctrl payload, staying ACC control-plane connected only")
		s.mu.Lock()
		nelRaw := strings.TrimSpace(s.lastNELRaw)
		s.mu.Unlock()
		s.writeJSONSnapshot("acc-mode-connected.json", map[string]any{
			"time":    time.Now().Format(time.RFC3339Nano),
			"nelRaw":  nelRaw,
			"accMode": true,
			"state":   "CONNECTED",
			"note":    note,
		})
		s.setConnectState("CONNECTED", "", "")
		return nil
	}
	if !hasLinks {
		return setConnectedControlOnly("acc mode: control plane connected, no NC links in ctrl payload")
	}

	if err := s.waitForInitialBlackWhitePolicy(initialBlackWhitePolicyWaitTimeout); err != nil {
		s.setConnectState("DEGRADED", "POLICY_CONFIG", err.Error())
		return err
	}

	if preResolvedRoute == nil {
		if ready, reason, err := s.isPrimaryACCRemoteRouteReady(); err != nil {
			hostWarnf("primary ACC remote route readiness failed: %v", err)
			if isRouteTableDeferredCandidate(err) && (s.cfg.deferRouteTableUntilConnected || strings.EqualFold(strings.TrimSpace(s.cfg.glxDataPayloadMode), "flow_over_l3") || isFlowL3RoutePendingCandidate(err)) {
				s.writeJSONSnapshot("route-table-deferred.json", map[string]any{
					"generatedAt": time.Now().Format(time.RFC3339),
					"stage":       "control_connected_wait_route_table",
					"reason":      err.Error(),
				})
				s.setConnectState("CONNECTED_CONTROL", "ROUTE_TABLE_PENDING", err.Error())
				s.startDeferredRouteTableFinalize(linksPayload, "")
				return nil
			}
			s.setCoreConfigError(err)
			return err
		} else if !ready {
			hostWarnf("primary ACC remote route not ready, switch to CONNECTED_CONTROL and wait for deferred finalize: reason=%s", reason)
			s.writeJSONSnapshot("route-table-deferred.json", map[string]any{
				"generatedAt": time.Now().Format(time.RFC3339),
				"stage":       "control_connected_wait_route_table",
				"reason":      reason,
			})
			s.setConnectState("CONNECTED_CONTROL", "ROUTE_TABLE_PENDING", reason)
			s.startDeferredRouteTableFinalize(linksPayload, "")
			return nil
		}
	} else {
		hostInfof(
			"primary ACC remote route ready from snapshot/cache: sn=%s nel=%s route40=%d source=%s",
			preResolvedRoute.SN,
			preResolvedRoute.NEL,
			preResolvedRoute.Route40,
			preResolvedRoute.Source,
		)
	}

	return s.connectWithLinksPayload(linksPayload, preResolvedNEL)
}

func (s *supervisor) connectWithLinksPayload(activeLinksPayload map[string]any, cachedNEL string) error {
	nelRaw := strings.TrimSpace(cachedNEL)
	if nelRaw == "" {
		hostInfof("has links=%t, resolving local NEL via ecAddr", activeLinksPayload != nil && hasSaseLinks(activeLinksPayload))
		s.setConnectState("RESOLVING_NEL", "", "")
		var err error
		nelRaw, err = s.resolveNELAddress(activeLinksPayload)
		if err != nil {
			hostErrorf("resolveNELAddress failed: %v", err)
			code := s.classifyConnectError(err)
			s.setConnectState("DEGRADED", code, err.Error())
			return err
		}
		hostInfof("resolved local NEL via ecAddr: %s", nelRaw)
	} else {
		s.setConnectState("USING_CACHED_LOCAL_NEL", "", "")
		s.mu.Lock()
		s.lastNELRaw = nelRaw
		s.lastNELRawAt = time.Now()
		s.mu.Unlock()
		s.refreshConnectionSnapshot()
		// NEL now cached; wake any pending route finalize loop.
		s.wakeRouteFinalize("local-nel-ready")
		hostInfof("using cached local NEL fast path: %s", nelRaw)
	}
	s.writeJSONSnapshot("ec-addr.json", map[string]any{
		"raw": nelRaw,
		"source": func() string {
			if strings.TrimSpace(cachedNEL) != "" {
				return "cached"
			}
			return "resolved"
		}(),
	})

	hostInfof("starting GLX handshake")
	s.setConnectState("NC_LINK_CONNECTING", "", "")
	if s.cfg.hostGLXHandshakeEnabled {
		if err := s.handshakeNC(activeLinksPayload); err != nil {
			code := s.classifyConnectError(err)
			hostErrorf("handshakeNC failed: %v", err)
			s.setConnectState("NC_LINK_FAILED", code, err.Error())
			return err
		}
		hostInfof("handshakeNC OK")
	} else {
		hostDebugf("handshakeNC skipped (disabled)")
	}
	s.setConnectState("NC_LINK_ACTIVE", "", "")

	hostInfof("starting renderCoreConfigYAMLFromPayload")
	s.setConnectState("BUILDING_CORE_YAML", "", "")

	var cfg []byte
	renderCtx, renderCancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer renderCancel()

	type renderResult struct {
		cfg []byte
		err error
	}

	renderCh := make(chan renderResult, 1)
	go func() {
		cfg, err := s.renderCoreConfigYAMLFromPayload(activeLinksPayload, activeLinksPayload, nelRaw)
		renderCh <- renderResult{cfg: cfg, err: err}
	}()

	select {
	case <-renderCtx.Done():
		hostErrorf("renderCoreConfigYAMLFromPayload TIMEOUT after 25s")
		return fmt.Errorf("render core config timeout: %w", renderCtx.Err())
	case result := <-renderCh:
		if result.err != nil {
			if isRouteTableDeferredCandidate(result.err) && (s.cfg.deferRouteTableUntilConnected || strings.EqualFold(strings.TrimSpace(s.cfg.glxDataPayloadMode), "flow_over_l3") || isFlowL3RoutePendingCandidate(result.err)) {
				s.writeJSONSnapshot("route-table-deferred.json", map[string]any{
					"generatedAt": time.Now().Format(time.RFC3339),
					"stage":       "control_connected_wait_route_table",
					"reason":      result.err.Error(),
				})
				s.setConnectState("CONNECTED_CONTROL", "ROUTE_TABLE_PENDING", result.err.Error())
				s.startDeferredRouteTableFinalize(activeLinksPayload, nelRaw)
				return nil
			}
			s.setCoreConfigError(result.err)
			return result.err
		}
		cfg = result.cfg
	}

	hostInfof("renderCoreConfigYAMLFromPayload OK (len=%d)", len(cfg))

	s.mu.Lock()
	s.tunAllowed = true
	s.mu.Unlock()
	hostInfof("tunAllowed=true (data-plane fast path ready, TUN now allowed)")

	return s.applyRenderedCoreConfigAndMarkConnected(cfg, activeLinksPayload, nelRaw)
}

func (s *supervisor) connectOrchestrateLegacy() error {
	s.setConnectState("FETCHING_CONNECTION", "", "")
	connectionPayload, err := s.fetchConnectionPayload()
	if err != nil {
		code := s.classifyConnectError(err)
		s.setConnectState("DEGRADED", code, err.Error())
		return err
	}
	s.setConnectState("RESOLVING_NEL", "", "")
	nelRaw, err := s.resolveNELAddress(connectionPayload)
	if err != nil {
		code := s.classifyConnectError(err)
		s.setConnectState("DEGRADED", code, err.Error())
		return err
	}
	s.setConnectState("NC_LINK_CONNECTING", "", "")
	if s.cfg.hostGLXHandshakeEnabled {
		if err := s.handshakeNC(connectionPayload); err != nil {
			code := s.classifyConnectError(err)
			s.setConnectState("NC_LINK_FAILED", code, err.Error())
			return err
		}
	} else {
	}
	s.setConnectState("NC_LINK_ACTIVE", "", "")
	s.setConnectState("APPLYING_CORE_CONFIG", "", "")
	if err := s.persistCoreRuntimeMetadata(connectionPayload); err != nil {
		hostWarnf("persist core runtime metadata failed: %v", err)
	}
	cfg, err := s.renderCoreConfigYAMLFromPayload(connectionPayload, connectionPayload, nelRaw)
	if err != nil {
		s.setCoreConfigError(err)
		return err
	}
	generatedPath := filepath.Join(s.cfg.runtimeDir, "core-config.generated.yaml")
	if err := os.WriteFile(generatedPath, cfg, 0o644); err != nil {
		s.setConnectState("DEGRADED", "CORE_CONFIG", err.Error())
		return err
	}
	if err := s.validateCoreConfig(generatedPath); err != nil {
		s.setConnectState("DEGRADED", "CORE_CONFIG_INVALID", err.Error())
		return err
	}
	if err := s.applyCoreConfigWithRollback(cfg); err != nil {
		s.setConnectState("DEGRADED", "CORE_APPLY", err.Error())
		return err
	}
	s.setConnectState("CONNECTED", "", "")
	return nil
}

// clearConnectingFlagsForDisconnect clears connectInProgress and
// localNELInProgress at the very start of a disconnect/logout sequence so
// that the UI sees Connecting=false from the first DISCONNECTING state
// onward, rather than waiting for the full resetDataPlaneRuntimeState call
// at the end of the sequence.
func (s *supervisor) clearConnectingFlagsForDisconnect() {
	s.mu.Lock()
	s.connectInProgress = false
	s.localNELInProgress = false
	st := s.connectStatusLocked()
	s.notifyConnectStatusWaitersLocked()
	s.mu.Unlock()
	s.writeConnectStatusSnapshot(st)
}

func (s *supervisor) disconnectOrchestrate() error {
	s.advanceConnectionGeneration()
	// Clear connecting flags immediately so that every intermediate state
	// (DISCONNECTING, STOPPING_*, APPLYING_IDLE_CORE_CONFIG …) already
	// carries Connecting=false. resetDataPlaneRuntimeState at the end will
	// clear them again — that second clear is a no-op and harmless.
	s.clearConnectingFlagsForDisconnect()
	s.setConnectState("DISCONNECTING", "", "")
	s.setConnectState("STOPPING_LINK_MANAGER", "", "")
	s.mu.Lock()
	linkManager := s.linkManager
	s.linkManager = nil
	s.mu.Unlock()
	if linkManager != nil {
		linkManager.Close()
	}

	s.setConnectState("STOPPING_DATA_PLANE", "", "")
	s.mu.Lock()
	dataPlane := s.dataPlane
	s.dataPlane = nil
	s.mu.Unlock()
	if dataPlane != nil {
		_ = dataPlane.Close()
	}

	s.clearAndroidTunFD()

	if err := s.parkCoreForDisconnect(); err != nil {
		s.setConnectState("DEGRADED", "IDLE_CORE_APPLY", err.Error())
		return err
	}

	s.setConnectState("RESETTING_RUNTIME", "", "")
	s.resetDataPlaneRuntimeState()

	s.setConnectState("DISCONNECTED", "", "")
	return nil
}

func (s *supervisor) parkCoreForDisconnect() error {
	s.mu.Lock()
	s.tunAllowed = false
	coreRunning := s.coreRunningLocked()
	s.mu.Unlock()

	if !coreRunning {
		hostInfof("parkCoreForDisconnect: core already stopped, skip idle apply")
		return nil
	}

	return runCoreDisconnectSequence(
		func() error {
			if err := s.closeCoreGLXSessions("manual_disconnect"); err != nil {
				return fmt.Errorf("GLX_DRAIN_TIMEOUT: %w", err)
			}
			return nil
		},
		func() error {
			s.setConnectState("APPLYING_IDLE_CORE_CONFIG", "", "")
			return s.applyIdleCoreConfig()
		},
		s.StopCore,
		func(cause error) {
			hostWarnf("parkCoreForDisconnect: drain/idle failed, falling back to stop core: %v", cause)
			s.setConnectState("STOPPING_CORE", "", "")
		},
	)
}

func runCoreDisconnectSequence(drainGLX, applyIdle, stopCore func() error, onFallback func(error)) error {
	if err := drainGLX(); err != nil {
		if onFallback != nil {
			onFallback(err)
		}
		if stopErr := stopCore(); stopErr != nil {
			return fmt.Errorf("drain core GLX sessions: %w; fallback stop core: %v", err, stopErr)
		}
		return nil
	}
	if err := applyIdle(); err != nil {
		if onFallback != nil {
			onFallback(err)
		}
		if stopErr := stopCore(); stopErr != nil {
			return fmt.Errorf("apply idle core config: %w; fallback stop core: %v", err, stopErr)
		}
		return nil
	}
	return nil
}

func (s *supervisor) apiConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeConnectJSON(w, http.StatusMethodNotAllowed, connectResponse{Status: "error", Message: "method not allowed"})
		return
	}
	resp := s.runtimeConnectAsync()
	if !responseOK(resp) {
		writeConnectJSON(w, http.StatusConflict, resp)
		return
	}
	writeConnectJSON(w, http.StatusOK, resp)
}

func (s *supervisor) classifyConnectError(err error) string {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "protocol_not_implemented"):
		return "NC_PROTOCOL_NOT_IMPLEMENTED"
	case strings.Contains(msg, "nc glx handshake"):
		return "NC_GLX_HANDSHAKE_FAILED"
	case strings.Contains(msg, "unauthorized"), strings.Contains(msg, "401"):
		return "AUTH_UNAUTHORIZED"
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline"):
		return "NETWORK_TIMEOUT"
	case strings.Contains(msg, "lookup"), strings.Contains(msg, "no such host"), strings.Contains(msg, "dial"):
		return "NETWORK_UNREACHABLE"
	case strings.Contains(msg, "reload"), strings.Contains(msg, "core_apply"), strings.Contains(msg, "core"):
		return "CORE_APPLY"
	case strings.Contains(msg, "connection payload"), strings.Contains(msg, "edge"):
		return "NC_CONNECTION"
	default:
		return "NC_UNKNOWN"
	}
}

func (s *supervisor) currentLocalNELRaw() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.TrimSpace(s.lastNELRaw)
}

func (s *supervisor) isPrimaryACCRemoteRouteReady() (bool, string, error) {
	if s.routeResolver == nil {
		return false, "route resolver not initialized", errors.New("route resolver not initialized")
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.routeResolverTimeout)
	defer cancel()
	target, state, err := s.routeResolver.TryResolvePrimaryACCRemoteRoute(ctx)
	if err != nil {
		if state == routeReadyPending {
			return false, err.Error(), nil
		}
		return false, "", err
	}
	if target == nil || target.Route40 == 0 {
		return false, "primary acc remote route empty", nil
	}
	return true, "", nil
}

func isRouteTableDeferredCandidate(err error) bool {
	if err == nil {
		return false
	}
	var pendingErr *routePendingError
	if errors.As(err, &pendingErr) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "raw_ip route table preflight failed") ||
		strings.Contains(msg, "raw_ip_routes build failed") ||
		strings.Contains(msg, "raw_ip_routes empty") ||
		strings.Contains(msg, "route pending") ||
		strings.Contains(msg, "route not prewarmed") ||
		strings.Contains(msg, "flow_over_l3 exit") ||
		strings.Contains(msg, "required exit routes pending") ||
		strings.Contains(msg, "required exit set")
}

func isFlowL3RoutePendingCandidate(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	return strings.Contains(msg, "flow_over_l3") ||
		strings.Contains(msg, "required exit")
}

// startRouteDependencyFinalizeIfActive keeps an already-running connection on
// its active generation while a new Flow generation waits for a missing exit.
// It is used by asynchronous ACC updates that discover the missing route
// before the normal render path gets a chance to start the deferred loop.
func (s *supervisor) startRouteDependencyFinalizeIfActive(reason string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	state := strings.TrimSpace(s.connState)
	code := strings.TrimSpace(s.connErrorCode)
	connecting := s.connectInProgress
	payload := cloneMapAny(s.lastLinksPayload)
	nelRaw := strings.TrimSpace(s.lastNELRaw)
	s.mu.Unlock()
	if connecting || payload == nil || !hasSaseLinks(payload) || nelRaw == "" {
		return
	}
	if !isDataPlaneApplyCandidateState(state, code) {
		return
	}
	message := strings.TrimSpace(reason)
	if message == "" {
		message = "required Flow exit route is pending"
	}
	s.setConnectState("ROUTE_TABLE_SYNCING", "ROUTE_TABLE_PENDING", message)
	s.startDeferredRouteTableFinalize(payload, nelRaw)
}

// wakeRouteFinalize signals the currently active deferred route finalize loop (if any)
// that new data (ACC config, local NEL, etc.) has arrived and it should retry immediately
// instead of waiting for the backoff timer. Non-blocking: if no finalize loop is active
// or the wake channel is already full, the signal is silently dropped (the loop will
// retry on the next timer tick anyway).
func (s *supervisor) wakeRouteFinalize(reason string) {
	s.mu.Lock()
	ch := s.routeFinalizeWakeCh
	s.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
		hostDebugf("route finalize woken: reason=%s", reason)
	default:
		// Channel full (wake already pending) or closed; drop this wake signal
	}
}

func (s *supervisor) startDeferredRouteTableFinalize(saseNodePayload map[string]any, nelRaw string) {
	sessionGeneration := s.currentSessionGeneration()
	connectionGeneration := s.currentConnectionGeneration()
	s.mu.Lock()
	s.routeFinalizePayload = cloneMapAny(saseNodePayload)
	s.routeFinalizeNELRaw = strings.TrimSpace(nelRaw)
	if s.routeFinalizeRunning {
		s.routeFinalizePending = true
		s.mu.Unlock()
		hostDebugf("route finalize skipped: already running")
		return
	}
	s.routeFinalizeRunning = true
	s.routeFinalizePending = false
	payload := cloneMapAny(s.routeFinalizePayload)
	storedNELRaw := s.routeFinalizeNELRaw
	// Each round gets its own buffered wake channel; wakeRouteFinalize() will send to
	// whichever channel is currently stored in s.routeFinalizeWakeCh (this one, until
	// this round's defer clears it).
	wakeCh := make(chan struct{}, 1)
	s.routeFinalizeWakeCh = wakeCh
	s.mu.Unlock()

	go func(expectedSessionGeneration uint64, expectedConnectionGeneration uint64) {
		if !s.isSessionGenerationCurrent(expectedSessionGeneration) {
			hostInfof("route finalize skipped: stale session generation=%d", expectedSessionGeneration)
			return
		}
		if !s.isConnectionGenerationCurrent(expectedConnectionGeneration) {
			hostInfof("route finalize skipped: stale connection generation=%d", expectedConnectionGeneration)
			return
		}
		defer func() {
			var nextPayload map[string]any
			var nextNELRaw string
			var rerun bool
			s.mu.Lock()
			s.routeFinalizeRunning = false
			// Clear the wake channel only if it still belongs to this round, so a
			// concurrent startDeferredRouteTableFinalize that already installed a new
			// channel is not accidentally wiped.
			if s.routeFinalizeWakeCh == wakeCh {
				s.routeFinalizeWakeCh = nil
			}
			if s.routeFinalizePending {
				rerun = s.sessionGeneration == expectedSessionGeneration && s.connectionGeneration == expectedConnectionGeneration
				s.routeFinalizePending = false
				nextPayload = cloneMapAny(s.routeFinalizePayload)
				nextNELRaw = s.routeFinalizeNELRaw
			}
			s.mu.Unlock()
			if rerun {
				go s.startDeferredRouteTableFinalize(nextPayload, nextNELRaw)
			}
		}()

		backoff := 3 * time.Second
		for attempt := 1; attempt <= 20; attempt++ {
			if !s.isSessionGenerationCurrent(expectedSessionGeneration) {
				hostInfof("route finalize discarded: stale session generation=%d attempt=%d", expectedSessionGeneration, attempt)
				return
			}
			if !s.isConnectionGenerationCurrent(expectedConnectionGeneration) {
				hostInfof("route finalize discarded: stale connection generation=%d attempt=%d", expectedConnectionGeneration, attempt)
				return
			}
			effectiveNELRaw := strings.TrimSpace(storedNELRaw)
			if effectiveNELRaw == "" {
				effectiveNELRaw = s.currentLocalNELRaw()
			}
			if effectiveNELRaw == "" {
				err := &routePendingError{Reason: "local nel not ready"}
				s.writeJSONSnapshot("route-table-deferred.json", map[string]any{
					"generatedAt":   time.Now().Format(time.RFC3339),
					"stage":         "retrying",
					"attempt":       attempt,
					"error":         err.Error(),
					"nextRetryInMs": backoff.Milliseconds(),
				})
				if !s.isConnectionGenerationCurrent(expectedConnectionGeneration) {
					hostInfof("route finalize pending state skipped: stale connection generation=%d attempt=%d", expectedConnectionGeneration, attempt)
					return
				}
				s.setConnectState("ROUTE_TABLE_SYNCING", "ROUTE_TABLE_PENDING", fmt.Sprintf("attempt=%d err=%s", attempt, err.Error()))
				// Wait for an ACC/NEL wake signal or the backoff timer, whichever
				// comes first. The buffered channel guarantees non-blocking delivery
				// even if the signal arrived before we entered this select.
				select {
				case <-wakeCh:
					hostDebugf("route finalize woken early: reason=nel-arrived attempt=%d", attempt)
				case <-time.After(backoff):
				}
				if backoff < 20*time.Second {
					backoff *= 2
				}
				continue
			}

			s.mu.Lock()
			s.lastLinksPayload = cloneMapAny(payload)
			s.lastLinksPayloadAt = time.Now()
			s.lastLinksPayloadType = "route-table-deferred"
			s.lastNELRaw = effectiveNELRaw
			s.lastNELRawAt = time.Now()
			s.mu.Unlock()
			if !s.isConnectionGenerationCurrent(expectedConnectionGeneration) {
				hostInfof("route finalize apply skipped: stale connection generation=%d attempt=%d", expectedConnectionGeneration, attempt)
				return
			}
			s.refreshConnectionSnapshot()
			err := s.tryApplyDataPlaneAfterRuntimeUpdate("route-table-ready")
			if err == nil {
				s.writeJSONSnapshot("route-table-deferred.json", map[string]any{
					"generatedAt": time.Now().Format(time.RFC3339),
					"stage":       "route_table_ready",
					"attempt":     attempt,
				})
				return
			}

			s.writeJSONSnapshot("route-table-deferred.json", map[string]any{
				"generatedAt":   time.Now().Format(time.RFC3339),
				"stage":         "retrying",
				"attempt":       attempt,
				"error":         err.Error(),
				"nextRetryInMs": backoff.Milliseconds(),
			})
			if !isRouteTableDeferredCandidate(err) {
				if !s.isConnectionGenerationCurrent(expectedConnectionGeneration) {
					hostInfof("route finalize degraded state skipped: stale connection generation=%d attempt=%d", expectedConnectionGeneration, attempt)
					return
				}
				s.setCoreConfigError(err)
				return
			}

			if !s.isConnectionGenerationCurrent(expectedConnectionGeneration) {
				hostInfof("route finalize retry state skipped: stale connection generation=%d attempt=%d", expectedConnectionGeneration, attempt)
				return
			}
			s.setConnectState("ROUTE_TABLE_SYNCING", "ROUTE_TABLE_PENDING", fmt.Sprintf("attempt=%d err=%s", attempt, err.Error()))
			// Wait for an ACC/NEL wake signal or the backoff timer. Same non-blocking
			// semantics as the NEL-wait branch above.
			select {
			case <-wakeCh:
				hostDebugf("route finalize woken early: reason=data-plane-retry attempt=%d", attempt)
			case <-time.After(backoff):
			}
			if backoff < 20*time.Second {
				backoff *= 2
			}
		}

		if !s.isConnectionGenerationCurrent(expectedConnectionGeneration) {
			hostInfof("route finalize exhausted state skipped: stale connection generation=%d", expectedConnectionGeneration)
			return
		}
		s.setConnectState("DEGRADED", "CORE_CONFIG", "route table deferred retries exhausted")
	}(sessionGeneration, connectionGeneration)
}

func (s *supervisor) prepareDeferredDataPlaneApply(reason string) bool {
	s.mu.Lock()
	state := s.connState
	allowApply := state == "CONNECTED_CONTROL" ||
		state == "ROUTE_TABLE_SYNCING" ||
		state == "CONNECTED" ||
		state == "WHITE_DNS_REFRESHING" ||
		state == "APPLYING_CORE_CONFIG" ||
		state == "ROUTE_PLAN_APPLYING" ||
		state == "ROUTE_PLAN_READY" ||
		state == "DATA_PLANE_CONNECTING"
	if !allowApply {
		s.mu.Unlock()
		hostWarnf("deferred data-plane apply skipped: state=%s reason=%s", state, reason)
		return false
	}
	wasAllowed := s.tunAllowed
	s.tunAllowed = true
	s.mu.Unlock()
	if !wasAllowed {
		hostInfof("tunAllowed=true (deferred data-plane apply: %s, state=%s)", reason, state)
	}
	return true
}

func (s *supervisor) applyRenderedCoreConfigAndMarkConnected(cfg []byte, connectionPayload map[string]any, nelRaw string) error {
	hostInfof("applyRenderedCoreConfigAndMarkConnected: starting")
	applyConnectionGeneration := s.currentConnectionGeneration()
	if !s.isConnectionGenerationCurrent(applyConnectionGeneration) {
		return &staleConnectionGenerationError{Expected: applyConnectionGeneration, Current: s.currentConnectionGeneration()}
	}
	applyLockOwned := s.beginForegroundDataPlaneApply("connect-apply")
	defer s.endForegroundDataPlaneApply("connect-apply", applyLockOwned)
	if !s.setConnectStateForGeneration(applyConnectionGeneration, "APPLYING_CORE_CONFIG", "", "") {
		return &staleConnectionGenerationError{Expected: applyConnectionGeneration, Current: s.currentConnectionGeneration()}
	}
	if err := s.persistCoreRuntimeMetadata(connectionPayload); err != nil {
		hostWarnf("persist core runtime metadata failed: %v", err)
	}
	s.writeJSONSnapshot("connect-input.snapshot.json", map[string]any{
		"saseNode": connectionPayload,
		"nel":      nelRaw,
	})
	generatedPath := filepath.Join(s.cfg.runtimeDir, "core-config.generated.yaml")
	if err := os.WriteFile(generatedPath, cfg, 0o644); err != nil {
		return fmt.Errorf("write generated config: %w", err)
	}
	hostInfof("applyRenderedCoreConfigAndMarkConnected: validating config")
	if err := s.validateCoreConfig(generatedPath); err != nil {
		return fmt.Errorf("validate generated config: %w", err)
	}
	hostInfof("applyRenderedCoreConfigAndMarkConnected: applying config with rollback")
	if runtime.GOOS == "android" {
		hasTunFD := s.getAndroidTunFD() >= 0
		bridgeAttached := androidCoreTunBridgeAttached(s.cfg.runtimeDir)
		if hasTunFD {
			if err := s.applyCoreConfigAndroidAttachedPhase(cfg); err != nil {
				return err
			}
			s.refreshConnectionSnapshot()
			if !s.setConnectStateForGeneration(applyConnectionGeneration, "CONNECTED", "", "") {
				return &staleConnectionGenerationError{Expected: applyConnectionGeneration, Current: s.currentConnectionGeneration()}
			}
			hostInfof("applyRenderedCoreConfigAndMarkConnected: CONNECTED (android inherited-fd refreshed config)")
			return nil
		}
		if bridgeAttached {
			if err := s.applyCoreConfigAndroidBridgeAttachedPhase(cfg); err != nil {
				return err
			}
			s.refreshConnectionSnapshot()
			if !s.setConnectStateForGeneration(applyConnectionGeneration, "CONNECTED", "", "") {
				return &staleConnectionGenerationError{Expected: applyConnectionGeneration, Current: s.currentConnectionGeneration()}
			}
			hostInfof("applyRenderedCoreConfigAndMarkConnected: CONNECTED (android core bridge already attached; prepared config persisted without host-side reactivation)")
			return nil
		}
		if err := s.applyCoreConfigAndroidConnectPhase(cfg); err != nil {
			return err
		}
		if !s.setConnectStateForGeneration(applyConnectionGeneration, "CONNECTED_CONTROL", "", "") {
			return &staleConnectionGenerationError{Expected: applyConnectionGeneration, Current: s.currentConnectionGeneration()}
		}
		hostInfof("applyRenderedCoreConfigAndMarkConnected: CONNECTED_CONTROL (await tun attach with prepared config)")
		return nil
	}
	if err := s.applyCoreConfigWithRollback(cfg); err != nil {
		return err
	}
	if !s.setConnectStateForGeneration(applyConnectionGeneration, "DATA_PLANE_CONNECTING", "", "") {
		return &staleConnectionGenerationError{Expected: applyConnectionGeneration, Current: s.currentConnectionGeneration()}
	}
	if err := s.waitForCoreDataPlaneReady(coreGLXReadyWaitTimeout); err != nil {
		code := connectStateErrorCode(err, "DATA_PLANE_NOT_READY")
		if !s.setConnectStateForGeneration(applyConnectionGeneration, "DEGRADED", code, err.Error()) {
			return &staleConnectionGenerationError{Expected: applyConnectionGeneration, Current: s.currentConnectionGeneration()}
		}
		return err
	}
	if s.usesLegacyWhiteDomainIPPool() && bytes.Contains(cfg, []byte("white-dns-bootstrap")) {
		finalCfg, renderErr := s.renderCoreConfigYAMLFromPayload(connectionPayload, connectionPayload, nelRaw)
		if renderErr != nil {
			if isWhiteDomainPoolPendingError(renderErr) || isStaleConnectionGenerationError(renderErr) {
				s.setCoreConfigError(renderErr)
				return renderErr
			}
			if !s.setConnectStateForGeneration(applyConnectionGeneration, "DEGRADED", "WHITE_DNS_FINALIZE_FAILED", renderErr.Error()) {
				return &staleConnectionGenerationError{Expected: applyConnectionGeneration, Current: s.currentConnectionGeneration()}
			}
			return fmt.Errorf("render protected whiteDns final config: %w", renderErr)
		}
		if !bytes.Equal(finalCfg, cfg) {
			hostInfof("whiteDns bootstrap completed; applying final dynamic IP route plan oldLen=%d newLen=%d", len(cfg), len(finalCfg))
			if err := os.WriteFile(generatedPath, finalCfg, 0o644); err != nil {
				return fmt.Errorf("write final whiteDns config: %w", err)
			}
			if err := s.validateCoreConfig(generatedPath); err != nil {
				return fmt.Errorf("validate final whiteDns config: %w", err)
			}
			if err := s.applyCoreConfigWithRollback(finalCfg); err != nil {
				return fmt.Errorf("apply final whiteDns route plan: %w", err)
			}
			if err := s.waitForCoreDataPlaneReady(coreGLXReadyWaitTimeout); err != nil {
				if !s.isConnectionGenerationCurrent(applyConnectionGeneration) {
					return &staleConnectionGenerationError{Expected: applyConnectionGeneration, Current: s.currentConnectionGeneration()}
				}
				return fmt.Errorf("final whiteDns data plane not ready: %w", err)
			}
			cfg = finalCfg
		}
		if required, ready, reason := s.accWhiteDomainIPPoolReadiness(); whiteDomainPoolBlocksGlobalConnect(s.cfg.glxDataPayloadMode, required, ready) {
			if strings.TrimSpace(reason) == "" {
				reason = "protected whiteDns returned no usable dynamic IPs"
			}
			if !s.setConnectStateForGeneration(applyConnectionGeneration, "WHITE_DNS_REFRESHING", "WHITE_DNS_NOT_READY", reason) {
				return &staleConnectionGenerationError{Expected: applyConnectionGeneration, Current: s.currentConnectionGeneration()}
			}
			return &whiteDomainPoolPendingError{
				ConnectionGeneration: applyConnectionGeneration,
				Reason:               fmt.Sprintf("white-domain dynamic IP pool not ready: %s", reason),
			}
		} else if required && !ready {
			hostWarnf("white-domain pool is not globally blocking in flow_over_l3: connectionGeneration=%d reason=%s", applyConnectionGeneration, firstNonEmpty(reason, "pending"))
		}
	}
	if err := s.reconcileWindowsFakeIPRouteForConfig(cfg); err != nil {
		if !s.setConnectStateForGeneration(applyConnectionGeneration, "DEGRADED", "FAKE_IP_ROUTE_NOT_READY", err.Error()) {
			return &staleConnectionGenerationError{Expected: applyConnectionGeneration, Current: s.currentConnectionGeneration()}
		}
		return err
	}
	if !s.isConnectionGenerationCurrent(applyConnectionGeneration) {
		return &staleConnectionGenerationError{Expected: applyConnectionGeneration, Current: s.currentConnectionGeneration()}
	}
	applyMode := s.currentAccelerationMode()
	s.mu.Lock()
	if s.connectionGeneration != applyConnectionGeneration {
		currentConnectionGeneration := s.connectionGeneration
		s.mu.Unlock()
		return &staleConnectionGenerationError{Expected: applyConnectionGeneration, Current: currentConnectionGeneration}
	}
	accPayload := cloneMapAny(s.lastAccPayload)
	policyRules := mergeRuntimePolicyRules(s.lastHostnameRules, s.lastBlackWhiteRules, s.lastIPGroupRules, s.lastPortGroupRules)
	dnsOverride := normalizeRuntimeDNSOverride(s.runtimeDNSOverride)
	applyKey := computeDataPlaneApplyKeyForMode(applyMode, connectionPayload, accPayload, policyRules, dnsOverride, nelRaw)
	s.lastAppliedDataPlaneKey = applyKey
	s.lastDataPlaneApplyAt = time.Now()
	s.lastDataPlaneApplySource = "connect"
	s.mu.Unlock()
	s.refreshConnectionSnapshot()
	if !s.setConnectStateForGeneration(applyConnectionGeneration, "CONNECTED", "", "") {
		return &staleConnectionGenerationError{Expected: applyConnectionGeneration, Current: s.currentConnectionGeneration()}
	}
	hostInfof("applyRenderedCoreConfigAndMarkConnected: CONNECTED")
	return nil
}

func (s *supervisor) writePreparedAndroidCoreConfigFiles(cfg []byte) error {
	generatedPath := filepath.Join(s.cfg.runtimeDir, "core-config.generated.yaml")
	lastGoodPath := filepath.Join(s.cfg.runtimeDir, "core-config.last-good.yaml")
	if err := os.WriteFile(generatedPath, cfg, 0o644); err != nil {
		return fmt.Errorf("write generated config: %w", err)
	}
	if err := os.WriteFile(lastGoodPath, cfg, 0o644); err != nil {
		return fmt.Errorf("write last-good config: %w", err)
	}
	return nil
}

func (s *supervisor) applyCoreConfigAndroidConnectPhase(cfg []byte) error {
	if err := s.writePreparedAndroidCoreConfigFiles(cfg); err != nil {
		return err
	}
	// Android control-plane phase must keep core on idle config until VpnService fd arrives.
	if err := writeIdleCoreConfig(s.cfg.configPath); err != nil {
		return fmt.Errorf("apply idle config to %s: %w", s.cfg.configPath, err)
	}
	s.mu.Lock()
	running := s.coreRunningLocked()
	s.mu.Unlock()
	if !running {
		if err := s.StartCore(); err != nil {
			return fmt.Errorf("start core for control plane: %w", err)
		}
		hostInfof("android connect: core started idle (data plane at tun/attach)")
		return nil
	}
	hostInfof("android connect: keep core idle until tun/attach")
	return nil
}

func (s *supervisor) applyCoreConfigAndroidAttachedPhase(cfg []byte) error {
	if err := s.writeAppliedCoreConfigFiles(cfg); err != nil {
		return fmt.Errorf("write attached android config: %w", err)
	}
	if err := s.restartCoreKeepingDesired(); err != nil {
		return fmt.Errorf("restart core for attached android config: %w", err)
	}
	hostInfof("android connect: refreshed attached core config with inherited tun fd")
	return nil
}

func (s *supervisor) applyCoreConfigAndroidBridgeAttachedPhase(cfg []byte) error {
	if err := s.writePreparedAndroidCoreConfigFiles(cfg); err != nil {
		return err
	}
	spec := s.currentDataplaneSpec()
	desiredHash := strings.TrimSpace(spec.Hash)
	if bridgeStatus, ok := readAndroidCoreTunBridgeStatus(s.cfg.runtimeDir); ok && bridgeStatus.Attached {
		attachedHash := strings.TrimSpace(bridgeStatus.Hash)
		if desiredHash != "" && attachedHash != "" && desiredHash != attachedHash {
			s.writeDataplaneSpecSnapshot()
			return fmt.Errorf(
				"android core bridge attached with stale dataplane spec: attachedHash=%s desiredHash=%s; waiting VpnService re-establish",
				attachedHash,
				desiredHash,
			)
		}
	}
	s.mu.Lock()
	coreRunning := s.coreRunningLocked()
	s.mu.Unlock()
	if !coreRunning {
		return errors.New("android core bridge attached but core is not running")
	}
	// In bridge mode the Core process already consumed the TUN fd and applied the
	// active config during bridge attach. Keep persisting the next full dataplane
	// config for future attaches, but do not trigger any second activation from Host.
	hostInfof("android connect: persisted prepared config on existing core bridge (skip host-side activation)")
	return nil
}

func (s *supervisor) disableTUNForConnectionPhase() error {
	hostInfof("disableTUNForConnectionPhase: generating minimal config without TUN")

	minimalCfg := strings.Join([]string{
		"mixed-port: 0",
		"allow-lan: false",
		"mode: rule",
		"log-level: " + runtimeCoreLogLevelText(),
		"tun:",
		"  enable: false",
		"dns:",
		"  enable: true",
		"  listen: 127.0.0.1:1053",
	}, "\n") + "\n"

	if err := s.applyCoreConfigWithRollback([]byte(minimalCfg)); err != nil {
		return fmt.Errorf("apply minimal TUN-disabled config: %w", err)
	}

	waited, confirmed := s.waitForCoreTUNDisabled(350 * time.Millisecond)
	if confirmed {
		hostInfof("disableTUNForConnectionPhase: TUN disabled OK (controller confirmed, waitMs=%d)", waited.Milliseconds())
	} else {
		hostInfof("disableTUNForConnectionPhase: TUN disabled OK (controller confirm timeout, waitMs=%d)", waited.Milliseconds())
	}
	return nil
}

func (s *supervisor) applyIdleCoreConfig() error {
	hostInfof("applyIdleCoreConfig: applying idle core profile")
	idleCfg := []byte(renderIdleCoreConfigYAML())
	generatedPath := filepath.Join(s.cfg.runtimeDir, "core-config.generated.yaml")
	if err := os.WriteFile(generatedPath, idleCfg, 0o644); err != nil {
		return fmt.Errorf("write idle generated config: %w", err)
	}
	if err := s.validateCoreConfig(generatedPath); err != nil {
		return fmt.Errorf("validate idle generated config: %w", err)
	}
	if err := s.applyCoreConfigWithRollback(idleCfg); err != nil {
		return fmt.Errorf("apply idle core config: %w", err)
	}
	if err := s.reconcileWindowsFakeIPRouteForConfig(idleCfg); err != nil {
		hostWarnf("applyIdleCoreConfig: fake-ip route cleanup failed: %v", err)
	}
	hostInfof("applyIdleCoreConfig: idle core profile applied")
	waited, confirmed := s.waitForCoreTUNDisabled(2 * time.Second)
	if confirmed {
		hostInfof("applyIdleCoreConfig: controller confirmed idle/TUN disabled waitMs=%d", waited.Milliseconds())
	} else {
		hostWarnf("applyIdleCoreConfig: controller confirm idle/TUN disabled timeout waitMs=%d", waited.Milliseconds())
	}
	return nil
}

func hasSaseLinks(payload map[string]any) bool {
	links, ok := payload["Links"]
	if !ok {
		links, ok = payload["links"]
	}
	if !ok {
		return false
	}
	items, ok := links.([]any)
	return ok && len(items) > 0
}

func (s *supervisor) fetchConnectionPayload() (map[string]any, error) {
	// Acceleration mode alignment: use edgeNode/acceleration as control payload source.
	body, status, err := s.callCtrl(http.MethodGet, "/ctrl/v1/edgeNode/acceleration", nil)
	if err != nil {
		return nil, err
	}
	if status >= 300 {
		return nil, fmt.Errorf("acceleration payload status %d: %s", status, string(body))
	}
	var envelope struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("decode acceleration payload: %w", err)
	}
	if envelope.Code != 0 {
		return nil, fmt.Errorf("acceleration payload biz code=%d message=%s", envelope.Code, envelope.Message)
	}
	var payload map[string]any
	if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return map[string]any{}, nil
	}
	if err := json.Unmarshal(envelope.Data, &payload); err != nil {
		return nil, fmt.Errorf("decode acceleration payload data: %w", err)
	}
	return payload, nil
}

func (s *supervisor) refreshRuntimeCachesFromDisk() error {
	if s == nil || s.runtimeCache == nil {
		return nil
	}
	if err := s.runtimeCache.Load(); err != nil {
		return err
	}
	hostInfof("runtime cache refresh from disk: path=%s", s.runtimeCache.Path())
	if s.routeResolver != nil {
		s.routeResolver.reloadRuntimeStateFromDisk()
	}
	return nil
}

func buildConnectDNSFieldsSnapshot(payload map[string]any) map[string]any {
	out := map[string]any{
		"endpoint":                   "/ctrl/v1/edgeNode/acceleration",
		"hasLinks":                   hasSaseLinks(payload),
		"resolvedUpstreamDNSServers": dataplaneUpstreamDNSServersFromPayload(payload),
		"dnsSource":                  "system",
	}
	if payload == nil {
		out["usedDefault"] = true
		return out
	}
	hasExplicitDNS := false
	if cfg, ok := payload["config"].(map[string]any); ok {
		out["configKeys"] = mapKeysOf(cfg)
		if v, ok := cfg["masterDns"].(string); ok && strings.TrimSpace(v) != "" {
			out["configMasterDns"] = strings.TrimSpace(v)
			hasExplicitDNS = true
		}
		if v, ok := cfg["standbyDns"].(string); ok && strings.TrimSpace(v) != "" {
			out["configStandbyDns"] = strings.TrimSpace(v)
			hasExplicitDNS = true
		}
	} else {
		out["configKeys"] = []string{}
	}
	if v, ok := payload["masterDns"].(string); ok && strings.TrimSpace(v) != "" {
		out["topLevelMasterDns"] = strings.TrimSpace(v)
		hasExplicitDNS = true
	}
	if v, ok := payload["standbyDns"].(string); ok && strings.TrimSpace(v) != "" {
		out["topLevelStandbyDns"] = strings.TrimSpace(v)
		hasExplicitDNS = true
	}
	out["serverDNSIgnored"] = hasExplicitDNS
	out["usedDefault"] = true
	return out
}

// resolveAndRegisterLocalNEL 独立获取本机 NEL 并注册到 MQTT Gateway。
// 与 ACC 配置完全解耦：在 UgreenConnect 注册 + MQTT Gateway 就绪后立即执行，
// 不依赖 push config 是否存在 Links。
//
// 获取策略（与 turbo 对齐）：
//  1. 优先通过 NC ecAddr (/v1/ecAddr) 获取（需要 Links 中的 NC IP）
//     请求格式：{"Id": serial}，Basic Auth: obc/obc_1qazxsw2
//  2. 如果当前没有 Links 或 NC ecAddr 失败，立即通过 Ctrl API (/v1/ecAddr) 获取
//     不再等待 resolveNELAddress 的 ACC fallback，实现彻底解耦。
//
// 本机 NEL 获取失败不阻塞连接流程，仅降级记录。
func (s *supervisor) resolveAndRegisterLocalNEL() {
	s.resolveAndRegisterLocalNELWithMode(false)
}

func (s *supervisor) resolveAndRegisterLocalNELWithMode(background bool) {
	serial := strings.TrimSpace(s.cfg.ctrlSerial)
	if serial == "" {
		s.writeJSONSnapshot("local-nel-resolve.json", map[string]any{
			"time":   time.Now().Format(time.RFC3339Nano),
			"status": "skipped",
			"reason": "empty serial",
		})
		return
	}

	if cachedNEL, _, ok := s.freshCachedLocalNEL(serial, connectionWarmupCacheFreshWindow); ok {
		prefix := "resolveAndRegisterLocalNEL"
		if background {
			prefix = "background local NEL refresh"
		}
		hostInfof("%s skipped: cached local NEL still fresh=%s", prefix, cachedNEL)
		return
	}

	restoreState := ""
	restoreCode := ""
	restoreMsg := ""
	if !background {
		s.mu.Lock()
		switch s.connState {
		case "CONNECTED", "CONNECTED_CONTROL":
			restoreState = s.connState
			restoreCode = s.connErrorCode
			restoreMsg = s.connError
		}
		s.mu.Unlock()
	}
	if restoreState != "" {
		s.setConnectState("CONNECTED_PENDING_LOCAL_NEL", "", "")
		defer func() {
			s.mu.Lock()
			currentState := s.connState
			s.mu.Unlock()
			if currentState == "CONNECTED_PENDING_LOCAL_NEL" {
				s.setConnectState(restoreState, restoreCode, restoreMsg)
			}
		}()
	}
	nelAddr := ""
	nelSource := ""

	// 策略 1: 通过 NC ecAddr 获取本机 NEL（与 turbo 对齐）
	// 需要 push config 中的 Links 提供 NC IP。
	s.mu.Lock()
	pushCfg := s.lastLinksPayload
	s.mu.Unlock()

	if pushCfg != nil && hasSaseLinks(pushCfg) {
		hostInfof("resolveAndRegisterLocalNEL: trying NC ecAddr")
		ncNel, ncErr := s.resolveNELFromNCEcAddr(pushCfg, serial)
		if ncErr == nil && strings.TrimSpace(ncNel) != "" {
			hostInfof("resolveAndRegisterLocalNEL: NC ecAddr SUCCESS: %s", ncNel)
			nelAddr = strings.TrimSpace(ncNel)
			nelSource = "nc-ecaddr"
			s.writeJSONSnapshot("local-nel-resolve.json", map[string]any{
				"time":   time.Now().Format(time.RFC3339Nano),
				"status": "resolved",
				"source": nelSource,
				"addr":   nelAddr,
			})
		} else {
			errMsg := ""
			if ncErr != nil {
				errMsg = ncErr.Error()
			} else {
				errMsg = "empty nel from nc ecaddr"
			}
			s.writeJSONSnapshot("local-nel-resolve.json", map[string]any{
				"time":   time.Now().Format(time.RFC3339Nano),
				"status": "nc-ecaddr-failed",
				"error":  errMsg,
			})
		}
	}

	// 策略 2: 如果 NC ecAddr 没拿到（无 Links 或失败），立即通过 Ctrl API 获取
	// ★ 关键改进：不再跳过等待 ACC fallback，立即尝试 Ctrl API
	if nelAddr == "" {
		ctrlNel, ctrlErr := s.resolveNELFromCtrlEcAddr(serial)
		if ctrlErr == nil && strings.TrimSpace(ctrlNel) != "" {
			nelAddr = strings.TrimSpace(ctrlNel)
			nelSource = "ctrl-ecaddr"
			s.writeJSONSnapshot("local-nel-resolve.json", map[string]any{
				"time":   time.Now().Format(time.RFC3339Nano),
				"status": "resolved",
				"source": nelSource,
				"addr":   nelAddr,
			})
		} else {
			errMsg := ""
			if ctrlErr != nil {
				errMsg = ctrlErr.Error()
			} else {
				errMsg = "empty nel from ctrl ecaddr"
			}
			s.writeJSONSnapshot("local-nel-resolve.json", map[string]any{
				"time":   time.Now().Format(time.RFC3339Nano),
				"status": "ctrl-ecaddr-failed",
				"error":  errMsg,
			})
		}
	}

	if nelAddr == "" {
		// 本机 NEL 获取失败，降级处理，不阻塞连接
		s.writeJSONSnapshot("local-nel-resolve.json", map[string]any{
			"time":   time.Now().Format(time.RFC3339Nano),
			"status": "failed",
			"reason": "all local nel resolve methods failed",
		})
		return
	}

	s.saveLocalNELToRuntimeCache(strings.TrimSpace(serial), nelAddr, nelSource)

	// 注册到本地 MQTT Gateway
	// 使用空 map 而非 nil，确保 extractMQTTRouteHints 安全执行
	if regErr := s.reportNELAddressToLocalGateway(nelAddr, map[string]any{}); regErr != nil {
		s.writeJSONSnapshot("local-nel-resolve.json", map[string]any{
			"time":   time.Now().Format(time.RFC3339Nano),
			"status": "register-failed",
			"addr":   nelAddr,
			"source": nelSource,
			"regErr": regErr.Error(),
		})
		return
	}

	if s.cfg.mqttReturnPathEnabled {
		go s.syncReturnPathToRemote(strings.TrimSpace(serial), strings.TrimSpace(nelAddr), cloneMapAny(pushCfg))
	} else {
		s.writeJSONSnapshot("return-path-sync.json", map[string]any{
			"time":     time.Now().Format(time.RFC3339Nano),
			"status":   "disabled",
			"reason":   "mqtt return-path disabled; legacy sn/nel mode enabled",
			"localSN":  strings.TrimSpace(serial),
			"localNEL": strings.TrimSpace(nelAddr),
		})
	}

	s.writeJSONSnapshot("local-nel-resolve.json", map[string]any{
		"time":   time.Now().Format(time.RFC3339Nano),
		"status": "registered",
		"addr":   nelAddr,
		"source": nelSource,
	})
}

func (s *supervisor) resolveNELAddress(payload map[string]any) (string, error) {
	nel, err := s.resolveNELAddressInternal(payload)
	if err == nil {
		s.saveLocalNELToRuntimeCache(strings.TrimSpace(s.cfg.ctrlSerial), nel, "connect-resolve")
	}
	return nel, err
}

func (s *supervisor) resolveNELAddressInternal(payload map[string]any) (string, error) {
	serial := strings.TrimSpace(s.cfg.ctrlSerial)
	if serial == "" {
		return "", errors.New("resolve nel failed: empty serial")
	}
	// Turbo-aligned behavior: only resolve NEL from NC /v1/ecAddr.
	// 1) https://<nc>:18082/v1/ecAddr with basic auth and body {"Id":"..."}.
	// 2) fallback http://<nc>:8082/v1/ecAddr with body {"Id":"..."}.
	hostInfof("resolveNELAddressInternal: starting for serial=%s", serial)
	nelAddr, err := s.resolveNELFromNCEcAddr(payload, serial)
	if err != nil {
		hostErrorf("resolveNELAddressInternal: NC ecAddr failed: %v", err)
		return "", fmt.Errorf("resolve nel failed: nc ecAddr: %w", err)
	}
	hostInfof("resolveNELAddressInternal: NC ecAddr OK=%s, calling reportNELAddress", nelAddr)
	go func() {
		if err := s.reportNELAddress(nelAddr, payload); err != nil {
			hostWarnf("resolveNELAddressInternal: reportNELAddress async failed: %v", err)
		} else {
			hostInfof("resolveNELAddressInternal: reportNELAddress async SUCCESS")
		}
	}()
	hostInfof("resolveNELAddressInternal: ALL DONE (report async), NEL=%s", nelAddr)
	return nelAddr, nil
}

func (s *supervisor) resolveNELFromNCEcAddr(payload map[string]any, serial string) (string, error) {
	links := parseNCLinks(payload)
	if len(links) == 0 {
		return "", errors.New("no nc link candidates")
	}

	hostInfof("resolveNELFromNCEcAddr: %d NC candidates", len(links))

	seen := make(map[string]struct{})
	type ncAttempt struct {
		scheme    string
		ip        string
		port      int
		useID     bool
		basicAuth bool
		insecure  bool
	}

	var attempts []ncAttempt
	for _, l := range links {
		ip := strings.TrimSpace(l.RemoteIP)
		if ip == "" {
			continue
		}
		if _, ok := seen[ip]; ok {
			continue
		}
		seen[ip] = struct{}{}

		attempts = append(attempts,
			ncAttempt{scheme: "https", ip: ip, port: 18082, useID: true, basicAuth: true, insecure: true},
			ncAttempt{scheme: "http", ip: ip, port: 8082, useID: true, basicAuth: false, insecure: false},
		)
	}

	hostDebugf("resolveNELFromNCEcAddr: %d total attempts (parallel)", len(attempts))

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	resultCh := make(chan struct {
		addr string
		err  error
	}, len(attempts))

	for i, attempt := range attempts {
		go func(idx int, a ncAttempt) {
			defer func() {
				if r := recover(); r != nil {
					resultCh <- struct {
						addr string
						err  error
					}{"", fmt.Errorf("panic in attempt %d: %v", idx, r)}
				}
			}()
			hostDebugf("NC attempt %d: %s://%s:%d", idx, a.scheme, a.ip, a.port)
			addr, err := s.resolveNELFromNCEcAddrOnce(ctx, a.scheme, a.ip, serial, a.port, a.useID, a.basicAuth, a.insecure)
			if err != nil {
				hostDebugf("NC attempt %d failed: %v", idx, err)
			} else {
				hostInfof("NC attempt %d SUCCESS: %s", idx, addr)
			}
			resultCh <- struct {
				addr string
				err  error
			}{addr, err}
		}(i, attempt)
	}

	var lastErr error
	for range attempts {
		select {
		case <-ctx.Done():
			hostWarnf("resolveNELFromNCEcAddr: timeout after 8s")
			return "", fmt.Errorf("nc ecAddr timeout: %w", ctx.Err())
		case result := <-resultCh:
			if result.err == nil {
				return result.addr, nil
			}
			lastErr = result.err
		}
	}

	return "", lastErr
}

func (s *supervisor) resolveNELFromNCEcAddrOnce(ctx context.Context, scheme, ip, serial string, port int, useID, basicAuth, insecure bool) (string, error) {
	target := fmt.Sprintf("%s://%s:%d/v1/ecAddr", scheme, ip, port)
	reqBody := map[string]any{"id": serial}
	if useID {
		reqBody = map[string]any{"Id": serial}
	}
	reqBytes, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target, bytes.NewReader(reqBytes))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if basicAuth {
		user := strings.TrimSpace(s.cfg.ncEcAddrBasicUser)
		pass := s.cfg.ncEcAddrBasicPass
		if user == "" {
			user = "obc"
			pass = "obc_1qazxsw2"
		}
		req.SetBasicAuth(user, pass)
	}

	transport := newBusinessHTTPTransport(3 * time.Second)
	if scheme == "https" && insecure {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	client := &http.Client{Timeout: 3 * time.Second, Transport: transport}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("status %d: %s", resp.StatusCode, string(body))
	}
	nelAddr, ok := extractNELAddr(body)
	if !ok {
		return "", fmt.Errorf("empty addr: %s", string(body))
	}
	return nelAddr, nil
}

func (s *supervisor) resolveNELFromCtrlEcAddr(serial string) (string, error) {
	// 使用 callCtrl 替代直接 HTTP 调用，callCtrl 有完善的认证机制和日志
	body := map[string]any{"id": serial}
	respBody, status, err := s.callCtrl(http.MethodPost, "/v1/ecAddr", body)
	if err != nil {
		return "", fmt.Errorf("ctrl ecAddr call failed: %w", err)
	}
	if status >= 300 {
		return "", fmt.Errorf("ctrl ecAddr status %d: %s", status, string(respBody))
	}
	nelAddr, ok := extractNELAddr(respBody)
	if !ok {
		return "", fmt.Errorf("empty addr from ctrl /v1/ecAddr: %s", string(respBody))
	}
	return nelAddr, nil
}

func (s *supervisor) resolveNELFromCtrlNode(payload map[string]any) (string, error) {
	base := strings.TrimRight(s.cfg.ctrlAPIBaseURL, "/")
	nodeURL := base + "/ctrl/v1/node/nel"
	nodeSecret, nodeSecretErr := s.ensureCtrlSecretForDevice("node")
	if nodeSecretErr != nil {
		return "", nodeSecretErr
	}
	nodeModes := []ctrlSignMode{ctrlSignModeSecretTail, ctrlSignModeSecretMid}
	var nodeLastErr error
	for _, mode := range nodeModes {
		ctxNode, cancelNode := context.WithTimeout(context.Background(), s.cfg.businessAPITimeout)
		nodeReq, nodeReqErr := http.NewRequestWithContext(ctxNode, http.MethodGet, nodeURL, nil)
		if nodeReqErr != nil {
			cancelNode()
			return "", nodeReqErr
		}
		s.fillCtrlSignHeadersForDeviceByMode(nodeReq, "node", nodeSecret, mode)
		nodeResp, nodeDoErr := s.outboundHTTPClient().Do(nodeReq)
		if nodeDoErr != nil {
			nodeLastErr = nodeDoErr
			cancelNode()
			continue
		}
		nodeBody, _ := io.ReadAll(nodeResp.Body)
		_ = nodeResp.Body.Close()
		cancelNode()
		if nodeResp.StatusCode < 300 {
			if nelAddr, ok := extractNELAddr(nodeBody); ok {
				return nelAddr, nil
			}
			nodeLastErr = fmt.Errorf("node nel empty addr: %s", string(nodeBody))
		} else {
			nodeLastErr = fmt.Errorf("node nel status %d: %s", nodeResp.StatusCode, string(nodeBody))
		}
	}
	if nodeLastErr == nil {
		nodeLastErr = errors.New("ctrl node nel failed")
	}
	return "", nodeLastErr
}

func (s *supervisor) reportNELAddress(nelAddr string, payload map[string]any) error {
	nelAddr = strings.TrimSpace(nelAddr)
	if nelAddr == "" {
		return errors.New("empty nel address")
	}
	hostInfof("reportNELAddress: starting for NEL=%s", nelAddr)
	reportType := 0
	if links, ok := payload["Links"].([]any); ok {
		for _, li := range links {
			m, ok := li.(map[string]any)
			if !ok {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(fmt.Sprintf("%v", m["Tag1"])), "acc") {
				reportType = 1
				break
			}
		}
	}
	body := []map[string]any{
		{
			"type": reportType,
			"nel":  nelAddr,
		},
	}
	hostInfof("reportNELAddress: calling callCtrl /ctrl/v1/edge/nel")
	respBody, status, err := s.callCtrl(http.MethodPost, "/ctrl/v1/edge/nel", body)
	if err != nil {
		hostErrorf("reportNELAddress: callCtrl failed: %v", err)
		return err
	}
	if status >= 300 {
		errMsg := fmt.Errorf("report nel status %d: %s", status, string(respBody))
		hostErrorf("reportNELAddress: callCtrl bad status: %v", errMsg)
		return errMsg
	}
	hostInfof("reportNELAddress: callCtrl OK, calling reportNELAddressToLocalGateway")
	if err := s.reportNELAddressToLocalGateway(nelAddr, payload); err != nil {
		hostErrorf("reportNELAddress: reportNELAddressToLocalGateway failed: %v", err)
		return err
	}
	hostInfof("reportNELAddress: ALL DONE")
	return nil
}

func (s *supervisor) reportNELAddressToLocalGateway(nelAddr string, payload map[string]any) error {
	localSN := strings.TrimSpace(s.getLocalSNForMQTT())
	cloudSN := s.getCloudSNForAudit()
	mqttSN := strings.TrimSpace(localSN)
	if mqttSN == "" {
		mqttSN = strings.TrimSpace(cloudSN)
	}
	topic, topicType, exitTopic := extractMQTTRouteHints(payload)

	req := mqttgateway.RegisterNELRequest{
		SN:        mqttSN,
		DeviceID:  mqttSN,
		CloudSN:   cloudSN,
		NELs:      []string{nelAddr},
		Topic:     topic,
		TopicType: topicType,
		ExitTopic: exitTopic,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := s.mqttGateway.RegisterNEL(ctx, req); err != nil {
		return fmt.Errorf("register local gateway failed: %w", err)
	}

	s.writeJSONSnapshot("nel-register-local-gateway.json", map[string]any{
		"time":      time.Now().Format(time.RFC3339Nano),
		"device_id": mqttSN,
		"local_sn":  localSN,
		"cloud_sn":  cloudSN,
		"nels":      []string{nelAddr},
		"topic":     topic,
		"topicType": topicType,
		"exitTopic": exitTopic,
		"status":    "ok",
	})

	qctx, qcancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer qcancel()

	go func() {
		var qerr error
		if s.routeResolver != nil {
			qerr = s.routeResolver.triggerMQTTQueryDevices(qctx)
		} else if s.mqttGateway != nil {
			_, qerr = s.mqttGateway.QueryDevices(qctx, true)
		}
		if qerr != nil {
			s.writeJSONSnapshot("mqtt-query-after-register.json", map[string]any{
				"time":      time.Now().Format(time.RFC3339Nano),
				"device_id": mqttSN,
				"local_sn":  localSN,
				"error":     qerr.Error(),
			})
			s.writeLegacyNELSyncSnapshot(mqttSN, []string{nelAddr}, 0, nil, qerr.Error())
		} else {
			s.writeJSONSnapshot("mqtt-query-after-register.json", map[string]any{
				"time":      time.Now().Format(time.RFC3339Nano),
				"device_id": mqttSN,
				"local_sn":  localSN,
				"status":    "ok",
			})
		}
	}()

	return nil
}

func (s *supervisor) syncMQTTGatewayIdentity(payload map[string]any) error {
	localSN := strings.TrimSpace(s.getLocalSNForMQTT())
	cloudSN := strings.TrimSpace(s.getCloudSNForAudit())
	if localSN == "" {
		return errors.New("registered runtime sn not ready for mqtt identity sync")
	}
	mqttSN := localSN
	topic, topicType, exitTopic := extractMQTTRouteHints(payload)

	req := mqttgateway.IdentityRequest{
		SN:        mqttSN,
		DeviceID:  mqttSN,
		CloudSN:   cloudSN,
		Topic:     topic,
		TopicType: topicType,
		ExitTopic: exitTopic,
	}
	fingerprint := computeMQTTIdentityFingerprint(req)

	s.mu.Lock()
	lastFingerprint := strings.TrimSpace(s.lastMQTTIdentityFingerprint)
	s.mu.Unlock()
	if fingerprint != "" && fingerprint == lastFingerprint && s.mqttGateway != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		health, err := s.mqttGateway.Health(ctx)
		cancel()
		if err == nil && health.BrokerConnected && strings.TrimSpace(health.ActiveDeviceID) == mqttSN {
			hostInfof("syncMQTTGatewayIdentity skipped: fingerprint unchanged device=%s topic=%s", mqttSN, topic)
			s.writeJSONSnapshot("mqtt-gateway-identity-sync.json", map[string]any{
				"time":        time.Now().Format(time.RFC3339Nano),
				"local_sn":    localSN,
				"cloud_sn":    cloudSN,
				"device_id":   mqttSN,
				"topic":       topic,
				"status":      "skipped",
				"skipReason":  "fingerprint-unchanged",
				"fingerprint": fingerprint,
			})
			return nil
		}
		if err != nil {
			hostWarnf("syncMQTTGatewayIdentity dedupe health check failed: %v", err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := s.mqttGateway.SetIdentity(ctx, req); err != nil {
		return fmt.Errorf("sync mqtt identity failed: %w", err)
	}
	s.mu.Lock()
	s.lastMQTTIdentityFingerprint = fingerprint
	s.lastMQTTIdentitySyncedAt = time.Now()
	s.mu.Unlock()

	s.writeJSONSnapshot("mqtt-gateway-identity-sync.json", map[string]any{
		"time":        time.Now().Format(time.RFC3339Nano),
		"local_sn":    localSN,
		"cloud_sn":    cloudSN,
		"device_id":   mqttSN,
		"topic":       topic,
		"status":      "ok",
		"fingerprint": fingerprint,
	})
	return nil
}

func extractMQTTRouteHints(payload map[string]any) (topic, topicType, exitTopic string) {
	topic = firstNonEmptyAny(payload, "Topic", "topic")
	topicType = firstNonEmptyAny(payload, "TopicType", "topicType", "Topictype", "topictype")
	exitTopic = firstNonEmptyAny(payload, "ExitTopic", "exitTopic", "exit_topic")
	// Force acceleration context for local mqtt-gateway registration:
	// request topic is jsEC and request body must keep js semantics aligned with ecv3.
	topicType = "js"
	if strings.TrimSpace(exitTopic) == "" {
		exitTopic = "jsExit"
	}
	return
}

func firstNonEmptyAny(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if m == nil {
			return ""
		}
		if v, ok := m[key]; ok {
			s := strings.TrimSpace(fmt.Sprintf("%v", v))
			if s != "" && s != "<nil>" {
				return s
			}
		}
	}
	return ""
}

func isAccelerationPayload(payload map[string]any) bool {
	links, ok := payload["Links"].([]any)
	if !ok {
		return false
	}
	for _, li := range links {
		m, ok := li.(map[string]any)
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(fmt.Sprintf("%v", m["Tag1"])), "acc") {
			return true
		}
	}
	return false
}

type returnPathIntent struct {
	SN         string `json:"sn"`
	DeviceID   string `json:"device_id"`
	CloudSN    string `json:"cloud_sn"`
	NEL        string `json:"nel"`
	RouteLabel string `json:"routeLabel"`
	TUNPrefix  string `json:"tunPrefix"`
	TunnelID   uint32 `json:"tunnelId"`
	Segment    uint8  `json:"segment"`
	Topic      string `json:"topic,omitempty"`
	TopicType  string `json:"topicType,omitempty"`
	ExitTopic  string `json:"exit_topic,omitempty"`
}

func (s *supervisor) syncReturnPathToRemote(localSN, localNEL string, payload map[string]any) {
	const tunPrefix = "198.18.0.0/30"

	route40, ok := deriveRouteLabelFromNELRaw(localNEL)
	if !ok || route40 == 0 {
		s.writeJSONSnapshot("return-path-sync.json", map[string]any{
			"time":     time.Now().Format(time.RFC3339Nano),
			"status":   "skipped",
			"reason":   "local route label unresolved",
			"localSN":  localSN,
			"localNEL": localNEL,
		})
		return
	}

	tunnelID, ok := resolveReturnPathTunnelID(payload)
	if !ok || tunnelID == 0 {
		s.writeJSONSnapshot("return-path-sync.json", map[string]any{
			"time":     time.Now().Format(time.RFC3339Nano),
			"status":   "skipped",
			"reason":   "active tunnel unresolved",
			"localSN":  localSN,
			"localNEL": localNEL,
			"route40":  route40,
			"payload":  payload,
		})
		return
	}

	routeLabelStr := strconv.FormatUint(route40, 10)
	cloudSN := s.getCloudSNForAudit()
	deviceID := strings.TrimSpace(cloudSN)
	if deviceID == "" {
		deviceID = strings.TrimSpace(localSN)
	}
	intent := returnPathIntent{
		SN:         strings.TrimSpace(localSN),
		DeviceID:   deviceID,
		CloudSN:    strings.TrimSpace(cloudSN),
		NEL:        strings.TrimSpace(localNEL),
		RouteLabel: routeLabelStr,
		TUNPrefix:  tunPrefix,
		TunnelID:   tunnelID,
		Segment:    0,
	}
	topic, topicType, exitTopic := extractMQTTRouteHints(payload)
	if topic != "" {
		intent.Topic = topic
	}
	if topicType != "" {
		intent.TopicType = topicType
	}
	if exitTopic != "" {
		intent.ExitTopic = exitTopic
	}
	if err := s.submitReturnPathIntent(intent); err != nil {
		s.writeJSONSnapshot("return-path-sync.json", map[string]any{
			"time":       time.Now().Format(time.RFC3339Nano),
			"status":     "failed",
			"stage":      "submit-intent",
			"error":      err.Error(),
			"localSN":    localSN,
			"localNEL":   localNEL,
			"route40":    route40,
			"routeLabel": routeLabelStr,
			"tunnelId":   tunnelID,
		})
		return
	}

	s.writeJSONSnapshot("return-path-sync.json", map[string]any{
		"time":       time.Now().Format(time.RFC3339Nano),
		"status":     "submitted",
		"localSN":    localSN,
		"localNEL":   localNEL,
		"route40":    route40,
		"routeLabel": routeLabelStr,
		"tunPrefix":  tunPrefix,
		"tunnelId":   tunnelID,
	})
}

func resolveReturnPathTunnelID(payload map[string]any) (uint32, bool) {
	if payload == nil {
		return 0, false
	}
	links := parseNCLinks(payload)
	for _, l := range links {
		if l.TunnelID != 0 {
			return l.TunnelID, true
		}
	}
	return 0, false
}

func (s *supervisor) submitReturnPathIntent(intent returnPathIntent) error {
	req := mqttgateway.ReturnPathRequest{
		SN:         intent.SN,
		DeviceID:   intent.DeviceID,
		CloudSN:    intent.CloudSN,
		NEL:        intent.NEL,
		RouteLabel: intent.RouteLabel,
		TUNPrefix:  intent.TUNPrefix,
		TunnelID:   intent.TunnelID,
		Segment:    intent.Segment,
		Topic:      intent.Topic,
		TopicType:  intent.TopicType,
		ExitTopic:  intent.ExitTopic,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := s.mqttGateway.SubmitReturnPath(ctx, req); err != nil {
		return err
	}

	return nil
}

func (s *supervisor) ensureMQTTGatewayRunning(waitTimeout time.Duration) error {
	if s.mqttGateway == nil {
		return nil
	}
	if _, isEmbedded := s.mqttGateway.(*embeddedMqttGateway); isEmbedded {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		health, err := s.mqttGateway.Health(ctx)
		if err != nil {
			return fmt.Errorf("embedded mqtt-gateway not ready: %w", err)
		}
		if !health.BrokerConnected {
			return fmt.Errorf("embedded mqtt-gateway broker not connected")
		}
		return nil
	}

	if waitTimeout <= 0 {
		waitTimeout = 5 * time.Second
	}
	if err := s.checkMQTTGatewayHealth(1200 * time.Millisecond); err == nil {
		return nil
	}
	return fmt.Errorf("mqtt-gateway not healthy and no embedded mode available, base=%s", s.cfg.mqttGatewayBaseURL)
}

func (s *supervisor) getLocalSNForMQTT() string {
	s.mu.Lock()
	local := strings.TrimSpace(s.localSN)
	registered := strings.TrimSpace(s.registeredSerial)
	s.mu.Unlock()
	if local != "" {
		return local
	}
	return normalizeLocalSN(registered)
}

func (s *supervisor) getCloudSNForAudit() string {
	s.mu.Lock()
	cloud := strings.TrimSpace(s.cloudSN)
	ctrl := strings.TrimSpace(s.cfg.ctrlSerial)
	s.mu.Unlock()
	if cloud != "" {
		return cloud
	}
	return ctrl
}

func (s *supervisor) writeLegacyNELSyncSnapshot(localSN string, expectedNELs []string, status int, raw []byte, errMsg string) {
	type queryDevice struct {
		DeviceID string   `json:"device_id"`
		NELs     []string `json:"nels"`
	}
	type queryResp struct {
		Devices []queryDevice `json:"devices"`
	}
	matched := false
	remoteNELs := []string{}
	parseErr := ""
	if len(raw) > 0 {
		var resp queryResp
		if err := json.Unmarshal(raw, &resp); err != nil {
			parseErr = err.Error()
		} else {
			for _, one := range resp.Devices {
				if strings.EqualFold(strings.TrimSpace(one.DeviceID), strings.TrimSpace(localSN)) {
					remoteNELs = normalizeStringSlice(one.NELs)
					matched = nelListsEqual(remoteNELs, expectedNELs)
					break
				}
			}
		}
	}
	s.writeJSONSnapshot("legacy-nel-sync.json", map[string]any{
		"time":           time.Now().Format(time.RFC3339Nano),
		"localSN":        strings.TrimSpace(localSN),
		"expectedNELs":   normalizeStringSlice(expectedNELs),
		"queryStatus":    status,
		"queryError":     strings.TrimSpace(errMsg),
		"parseError":     strings.TrimSpace(parseErr),
		"remoteNELs":     remoteNELs,
		"legacySynced":   matched,
		"legacyMode":     true,
		"returnPathMode": s.cfg.mqttReturnPathEnabled,
		"raw":            strings.TrimSpace(string(raw)),
	})
}

func normalizeStringSlice(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, one := range in {
		v := strings.TrimSpace(one)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func nelListsEqual(a, b []string) bool {
	left := normalizeStringSlice(a)
	right := normalizeStringSlice(b)
	if len(left) != len(right) {
		return false
	}
	m := make(map[string]struct{}, len(left))
	for _, one := range left {
		m[one] = struct{}{}
	}
	for _, one := range right {
		if _, ok := m[one]; !ok {
			return false
		}
	}
	return true
}

func resolveLocalSN(cloudSN string) (string, string) {
	if v := normalizeLocalSN(cloudSN); v != "" {
		return v, "ugreen-connect-serial"
	}
	return "", "unavailable"
}

func normalizeLocalSN(v string) string {
	s := strings.TrimSpace(strings.ToLower(v))
	s = strings.TrimPrefix(s, "{")
	s = strings.TrimSuffix(s, "}")
	return strings.TrimSpace(s)
}

func (s *supervisor) checkMQTTGatewayHealth(timeout time.Duration) error {
	baseURL := strings.TrimRight(strings.TrimSpace(s.cfg.mqttGatewayBaseURL), "/")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:18092"
	}
	client := newBusinessHTTPClient(timeout)
	resp, err := client.Get(baseURL + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("healthz status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func extractNELAddr(raw []byte) (string, bool) {
	type nelReply struct {
		Addr string `json:"Addr"`
		Nel  string `json:"Nel"`
	}
	var direct nelReply
	if err := json.Unmarshal(raw, &direct); err == nil {
		if addr := strings.TrimSpace(direct.Addr); addr != "" {
			return addr, true
		}
		if nel := strings.TrimSpace(direct.Nel); nel != "" {
			return nel, true
		}
	}
	var env struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err == nil && env.Code == 0 && len(env.Data) > 0 && string(env.Data) != "null" {
		var s string
		if err := json.Unmarshal(env.Data, &s); err == nil {
			if s = strings.TrimSpace(s); s != "" {
				return s, true
			}
		}
		var obj nelReply
		if err := json.Unmarshal(env.Data, &obj); err == nil {
			if addr := strings.TrimSpace(obj.Addr); addr != "" {
				return addr, true
			}
			if nel := strings.TrimSpace(obj.Nel); nel != "" {
				return nel, true
			}
		}
		var arr []nelReply
		if err := json.Unmarshal(env.Data, &arr); err == nil {
			for _, item := range arr {
				if addr := strings.TrimSpace(item.Addr); addr != "" {
					return addr, true
				}
			}
		}
	}
	return "", false
}

func (s *supervisor) persistCoreRuntimeMetadata(connectionPayload map[string]any) error {
	effectivePayload := normalizeConnectionPayloadForTransport(connectionPayload, s.cfg.glxTransport)
	if !s.cfg.persistCoreRuntimeConfig {
		return nil
	}
	runtimeCfgPath := filepath.Join(s.cfg.runtimeDir, "core-runtime-config.json")
	payload := map[string]any{
		"generatedAt": time.Now().Format(time.RFC3339),
		"source":      "mihomo-host",
		"connection":  effectivePayload,
		"transport": map[string]any{
			"glxTransportMode": s.cfg.glxTransport,
		},
		"controller": map[string]any{
			"type": s.kind,
			"addr": s.addr,
		},
	}
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(runtimeCfgPath, b, 0o644)
}

func parseSnapshotAllowlist(raw string) map[string]struct{} {
	out := make(map[string]struct{})
	parts := strings.Split(raw, ",")
	for _, one := range parts {
		name := strings.TrimSpace(one)
		if name == "" {
			continue
		}
		out[strings.ToLower(name)] = struct{}{}
	}
	return out
}

func (s *supervisor) shouldPersistSnapshot(name string) bool {
	if s == nil {
		return false
	}
	normalized := strings.ToLower(strings.TrimSpace(name))
	always := map[string]struct{}{}
	if _, ok := always[normalized]; ok {
		return true
	}
	disabled := map[string]struct{}{
		"acc-message-input.json":            {},
		"acc-package-detect.json":           {},
		"acc-config-detect.json":            {},
		"acc-save-result.json":              {},
		"acc-message-pull-postprocess.json": {},
		"message-pull-hostname.json":        {},
		"message-pull-blackwhite.json":      {},
		"message-pull-ignored.json":         {},
		"hostname-policy-package.json":      {},
		"blackwhite-policy-package.json":    {},
		"policy-package.snapshot.json":      {},
		"runtime-dns-override.json":         {},
		"hostname-policy.json":              {},
		"blackwhite-policy.json":            {},
		"ip-group-policy.json":              {},
		"port-group-policy.json":            {},
		"license-acc-detect.json":           {},
		"edge-vnetip-detect.json":           {},
		"ctrl-request-identity.json":        {},
		"ctrl-identity-active.json":         {},
		"fetch-links-success.json":          {},
		"fetch-links-error.json":            {},
		"fetch-links-empty.json":            {},
		"connect-payload.json":              {},
		"connect-dns-fields.json":           {},
		"acc-mode-connected.json":           {},
		"connect-input.snapshot.json":       {},
		"ec-addr.json":                      {},
		"local-nel-resolve.json":            {},
		"mqtt-gateway-identity-sync.json":   {},
		"mqtt-query-after-register.json":    {},
		"nel-register-local-gateway.json":   {},
		"return-path-sync.json":             {},
		"route-table-deferred.json":         {},
		"ugreen-connect-register.json":       {},
		"legacy-nel-sync.json":              {},
		"host-connect-status.json":          {},
	}
	if _, blocked := disabled[normalized]; blocked {
		return false
	}
	if s.cfg.runtimeSnapshotEnabled {
		return true
	}
	if len(s.snapshotAllowlist) > 0 {
		if _, ok := s.snapshotAllowlist[normalized]; ok {
			return true
		}
		for allowed := range s.snapshotAllowlist {
			ext := filepath.Ext(allowed)
			stem := strings.TrimSuffix(allowed, ext)
			if ext == "" || stem == "" {
				continue
			}
			if strings.HasPrefix(normalized, stem+".") && strings.HasSuffix(normalized, ext) {
				return true
			}
		}
		return false
	}
	return true
}

func (s *supervisor) validateCoreConfig(configPath string) error {
	if runtime.GOOS == "android" {
		hostDebugf("skip core config test on android: %s", configPath)
		return nil
	}
	cmd := execCommandContext(context.Background(), s.cfg.coreBin, "-d", s.cfg.homeDir, "-f", configPath, "-t")
	cmd.Dir = s.cfg.homeDir
	configureChildProcessEnv(cmd, childCore, s.cfg, "", configPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("core config test failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *supervisor) applyCoreConfigWithRollback(generated []byte) error {
	s.mu.Lock()
	tunAllowed := s.tunAllowed
	s.mu.Unlock()

	if !tunAllowed {
		content := string(generated)
		if strings.Contains(content, "tun:") && !strings.Contains(content, "enable: false") {
			hostWarnf("applyCoreConfigWithRollback: tunAllowed=false, forcing TUN disable")
			re := regexp.MustCompile(`(?m)^\s*enable:\s*true\s*$`)
			content = re.ReplaceAllString(content, "  enable: false")
			generated = []byte(content)
			hostInfof("applyCoreConfigWithRollback: TUN forced disabled (len=%d)", len(generated))
		}
	}

	original, readErr := os.ReadFile(s.cfg.configPath)
	if readErr != nil && !os.IsNotExist(readErr) {
		return fmt.Errorf("read original config: %w", readErr)
	}

	generatedPath := filepath.Join(s.cfg.runtimeDir, "core-config.generated.yaml")
	lastGoodPath := filepath.Join(s.cfg.runtimeDir, "core-config.last-good.yaml")
	if err := os.WriteFile(generatedPath, generated, 0o644); err != nil {
		return fmt.Errorf("write generated config: %w", err)
	}
	if err := os.WriteFile(s.cfg.configPath, generated, 0o644); err != nil {
		return fmt.Errorf("apply config to %s: %w", s.cfg.configPath, err)
	}
	if err := ensurePreseedGeoIPMetaDB(s.cfg.homeDir); err != nil {
		return fmt.Errorf("prepare preseed geoip metadb: %w", err)
	}
	if err := sanitizeGeoIPMetaDB(s.cfg.homeDir); err != nil {
		return fmt.Errorf("sanitize geoip metadb: %w", err)
	}

	s.mu.Lock()
	coreRunning := s.coreRunningLocked()
	s.mu.Unlock()

	var applyErr error
	hasWindowsRoutePlan := runtime.GOOS == "windows" && bytes.Contains(generated, []byte("ugreenconnect-route-plan:"))
	if hasWindowsRoutePlan {
		s.setConnectState("ROUTE_PLAN_APPLYING", "", "")
	}
	if coreRunning {
		if hasWindowsRoutePlan && len(original) > 0 {
			if _, patchErr := s.tryPatchCoreDynamicWhiteRoutes(original, generated); patchErr != nil {
				hostWarnf("whiteDns dynamic route PATCH skipped; full route-plan reconcile will run: %v", patchErr)
			}
		}
		applyErr = s.ReloadCore()
	} else {
		applyErr = s.StartCore()
	}
	if applyErr == nil && hasWindowsRoutePlan {
		applyErr = s.verifyCoreRoutePlanReady(generated)
	}
	if applyErr == nil {
		if hasWindowsRoutePlan {
			s.setConnectState("ROUTE_PLAN_READY", "", "")
		}
		_ = os.WriteFile(lastGoodPath, generated, 0o644)
		return nil
	}

	// rollback
	if len(original) > 0 {
		_ = os.WriteFile(s.cfg.configPath, original, 0o644)
		_ = s.ReloadCore()
	}
	return fmt.Errorf("core_apply failed and rolled back: %w", applyErr)
}

func (s *supervisor) ensureInitialConfigNoTUN() error {
	configPath := s.cfg.configPath
	if configPath == "" {
		return nil
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	content := string(raw)
	if strings.Contains(content, "tun:") && !strings.Contains(content, "enable: false") {
		hostWarnf("ensureInitialConfigNoTUN: detected TUN in initial config, forcing disable")
		safeCfg := strings.Join([]string{
			"mixed-port: 0",
			"allow-lan: false",
			"mode: rule",
			"log-level: " + runtimeCoreLogLevelText(),
			"tun:",
			"  enable: false",
			"dns:",
			"  enable: true",
			"  listen: 127.0.0.1:1053",
		}, "\n") + "\n"
		if err := os.WriteFile(configPath, []byte(safeCfg), 0644); err != nil {
			return fmt.Errorf("write safe config: %w", err)
		}
		hostInfof("ensureInitialConfigNoTUN: TUN disabled in initial config OK")
	}
	return nil
}

func (s *supervisor) ensureConnectionRuntimeReady() error {
	s.mu.Lock()
	hasCore := s.coreRunningLocked()
	hasDataPlane := s.dataPlane != nil
	hasLinkManager := s.linkManager != nil
	s.mu.Unlock()

	if !hasCore {
		if err := s.StartCore(); err != nil {
			return fmt.Errorf("start core for connection runtime: %w", err)
		}
		if !s.waitForCoreControllerReady(5 * time.Second) {
			return errors.New("core controller not ready after core restart")
		}
	}

	if hasDataPlane && hasLinkManager {
		return nil
	}
	return s.rebuildConnectionRuntimeComponents()
}

func (s *supervisor) rebuildConnectionRuntimeComponents() error {
	dp, err := newGLXDataPlane()
	if err != nil {
		return fmt.Errorf("create glx data plane: %w", err)
	}
	linkManager := newGLXLinkManager(s)

	var oldDP *glxDataPlane
	s.mu.Lock()
	oldDP = s.dataPlane
	s.dataPlane = dp
	s.linkManager = linkManager
	s.mu.Unlock()

	if oldDP != nil {
		_ = oldDP.Close()
	}
	hostInfof("connection runtime components ready dataPlane=%s", dp.Addr())
	return nil
}

func (s *supervisor) resetDataPlaneRuntimeState() {
	s.mu.Lock()
	whiteDomainCoordinator := s.whiteDomainRefreshCoordinator
	s.whiteDomainRefreshCoordinator = nil
	s.dataPlaneApplyRunning = false
	s.dataPlaneApplyPending = false
	s.dataPlaneApplyPendingSource = ""
	s.lastAppliedDataPlaneKey = ""
	s.lastDataPlaneApplyAt = time.Time{}
	s.lastDataPlaneApplySource = ""
	s.lastWhiteDNSRecoveryGeneration = 0
	if s.scheduledDataPlaneTimer != nil {
		s.scheduledDataPlaneTimer.Stop()
		s.scheduledDataPlaneTimer = nil
	}
	s.scheduledDataPlaneGeneration = 0
	s.scheduledDataPlaneSource = ""
	s.scheduledDataPlaneAt = time.Time{}
	s.routeFinalizeRunning = false
	s.routeFinalizePending = false
	s.routeFinalizePayload = nil
	s.routeFinalizeNELRaw = ""
	s.localNELInProgress = false
	s.tunAllowed = false
	if s.androidTunHold != nil {
		_ = s.androidTunHold.Close()
		s.androidTunHold = nil
	}
	s.androidTunFD = -1
	s.lastAttachedDataplaneSpec = nil
	s.connectInProgress = false
	s.connectWaitCh = make(chan struct{}, 1)
	s.notifyConnectStatusWaitersLocked()
	s.mu.Unlock()
	if whiteDomainCoordinator != nil {
		whiteDomainCoordinator.stop()
	}
}

func (s *supervisor) resetControlPlaneHotStateOnLogout() {
	// Session-bound control-plane and warmup state MUST be cleared here.
	// When adding any new account-scoped cache, warmup retry metadata, or
	// connection snapshot input, wire it into this reset path and add a logout
	// regression test so cross-account residue cannot silently return.
	s.mu.Lock()
	s.lastPushConfig = nil
	s.lastPushConfigAt = time.Time{}
	s.lastPushConfigType = ""
	s.lastLinksPayload = nil
	s.lastLinksPayloadAt = time.Time{}
	s.lastLinksPayloadType = ""
	s.lastAccPayload = nil
	s.lastAccPayloadAt = time.Time{}
	s.lastAccPayloadType = ""
	s.lastHostnamePayload = nil
	s.lastHostnamePayloadAt = time.Time{}
	s.lastHostnameRules = runtimePolicyRules{}
	s.lastBlackWhitePayload = nil
	s.lastBlackWhitePayloadAt = time.Time{}
	s.lastBlackWhiteRules = runtimePolicyRules{}
	s.lastIPGroupPayload = nil
	s.lastIPGroupPayloadAt = time.Time{}
	s.lastIPGroupRules = runtimePolicyRules{}
	s.lastPortGroupPayload = nil
	s.lastPortGroupPayloadAt = time.Time{}
	s.lastPortGroupRules = runtimePolicyRules{}
	s.runtimeDNSOverride = runtimeDNSOverride{}
	s.lastConnectTriggerReason = ""
	s.lastCandidateAt = time.Time{}
	s.lastCandidateType = ""
	s.lastRejectReason = ""
	s.lastNELRaw = ""
	s.lastNELRawAt = time.Time{}
	s.lastMQTTIdentityFingerprint = ""
	s.lastMQTTIdentitySyncedAt = time.Time{}
	s.registeredSerial = ""
	s.registeredDevice = ""
	s.localSN = ""
	s.cloudSN = ""
	s.lastDisconnectAt = time.Time{}
	s.lastDisconnectSource = ""
	s.connectionWarmupRunning = false
	s.connectionWarmupPending = false
	s.clearScheduledConnectionInputsWarmupLocked()
	s.lastConnectionWarmupAt = time.Time{}
	s.lastConnectionWarmupHint = ""
	s.lastWarmupPendingReason = ""
	s.lastWarmupPendingAt = time.Time{}
	s.lastWarmupPendingAttempts = 0
	s.warmupPendingAttempts = make(map[string]int)
	s.mu.Unlock()
}

func computeMQTTIdentityFingerprint(req mqttgateway.IdentityRequest) string {
	raw, err := json.Marshal(struct {
		SN        string `json:"sn"`
		DeviceID  string `json:"deviceId"`
		CloudSN   string `json:"cloudSn"`
		Topic     string `json:"topic"`
		TopicType string `json:"topicType"`
		ExitTopic string `json:"exitTopic"`
	}{
		SN:        strings.TrimSpace(req.SN),
		DeviceID:  strings.TrimSpace(req.DeviceID),
		CloudSN:   strings.TrimSpace(req.CloudSN),
		Topic:     strings.TrimSpace(req.Topic),
		TopicType: strings.TrimSpace(req.TopicType),
		ExitTopic: strings.TrimSpace(req.ExitTopic),
	})
	if err != nil {
		return ""
	}
	sum := sha1.Sum(raw)
	return hex.EncodeToString(sum[:])
}

func computeDataPlaneApplyKey(linksPayload, accPayload map[string]any, policyRules runtimePolicyRules, dnsOverride runtimeDNSOverride, nelRaw string) string {
	type keyPayload struct {
		Links  map[string]any     `json:"links"`
		ACC    map[string]any     `json:"acc"`
		Policy runtimePolicyRules `json:"policy"`
		NEL    string             `json:"nel"`
	}
	raw, err := json.Marshal(keyPayload{
		Links:  linksPayload,
		ACC:    accPayload,
		Policy: policyRules.normalized(),
		NEL:    strings.TrimSpace(nelRaw),
	})
	if err != nil {
		return ""
	}
	sum := sha1.Sum(raw)
	return hex.EncodeToString(sum[:])
}

func computeDataPlaneApplyKeyForMode(mode int, linksPayload, accPayload map[string]any, policyRules runtimePolicyRules, dnsOverride runtimeDNSOverride, nelRaw string) string {
	if normalizeAccMode(mode) == accModeFullTunnel {
		policyRules = runtimePolicyRules{}
		accPayload = mode0DataPlaneACCPayloadForApplyKey(accPayload)
	}
	return computeDataPlaneApplyKey(linksPayload, accPayload, policyRules, dnsOverride, nelRaw)
}

func mode0DataPlaneACCPayloadForApplyKey(accPayload map[string]any) map[string]any {
	if len(accPayload) == 0 {
		return nil
	}
	accConfig, _, found := extractAccConfigAdvanced(accPayload)
	if !found {
		return nil
	}
	canonicalConfig := canonicalMode0ACCDataPlaneConfig(accConfig)
	raw, err := json.Marshal(canonicalConfig)
	if err != nil {
		return nil
	}
	var canonical map[string]any
	if err := json.Unmarshal(raw, &canonical); err != nil {
		return nil
	}
	return canonical
}

func canonicalMode0ACCDataPlaneConfig(accConfig edgeAccConfigUpdate) edgeAccConfigUpdate {
	groups := make([]edgeAccGroup, len(accConfig.Groups))
	for i, group := range accConfig.Groups {
		group.WhiteIP = ""
		group.WhiteDNS = ""
		group.WhiteDomain = ""
		group.WhitePort = ""
		group.BlackIP = ""
		group.BlackDomain = ""
		group.BlackPort = ""
		group.Scope = ""
		group.BlackIPScope = ""
		group.BlackDomainScope = ""
		group.BlackPortScope = ""
		groups[i] = group
	}
	accConfig.Groups = groups
	accConfig.UpdatedAt = ""
	if accConfig.VnetIP != nil {
		vnet := *accConfig.VnetIP
		vnet.UpdatedAt = ""
		accConfig.VnetIP = &vnet
	}
	return accConfig
}

func shouldCacheMode0PolicyOnlyACCUpdate(state, lastAppliedKey string, current, next edgeAccConfigUpdate) bool {
	if strings.TrimSpace(state) != "CONNECTED" || strings.TrimSpace(lastAppliedKey) == "" {
		return false
	}
	if normalizeAccMode(current.Mode) != accModeFullTunnel || normalizeAccMode(next.Mode) != accModeFullTunnel {
		return false
	}
	currentRaw, currentErr := json.Marshal(canonicalMode0ACCDataPlaneConfig(current))
	nextRaw, nextErr := json.Marshal(canonicalMode0ACCDataPlaneConfig(next))
	return currentErr == nil && nextErr == nil && bytes.Equal(currentRaw, nextRaw)
}

func (s *supervisor) closeCoreGLXSessions(reason string) error {
	s.mu.Lock()
	if !s.coreRunningLocked() {
		s.mu.Unlock()
		return nil
	}
	kind := s.kind
	addr := s.addr
	secret := s.cfg.secret
	s.mu.Unlock()

	return closeCoreGLXSessionsByController(kind, addr, secret, reason)
}

func closeCoreGLXSessionsByController(kind controllerKind, addr, secret, reason string) error {
	payload, _ := json.Marshal(map[string]any{
		"reason": reason,
	})
	var (
		client *http.Client
		url    string
	)
	switch kind {
	case controllerTCP:
		url = "http://" + strings.TrimPrefix(addr, "http://") + "/runtime/glx/close"
		client = &http.Client{Timeout: 5 * time.Second}
	case controllerUnix:
		transport := &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", addr)
			},
		}
		client = &http.Client{Timeout: 5 * time.Second, Transport: transport}
		url = "http://unix/runtime/glx/close"
	case controllerPipe:
		transport := &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialPipe(ctx, addr)
			},
		}
		client = &http.Client{Timeout: 5 * time.Second, Transport: transport}
		url = "http://pipe/runtime/glx/close"
	default:
		return fmt.Errorf("unsupported controller type: %s", kind)
	}
	body, err := doControllerJSONRequest(client, http.MethodPost, url, secret, payload)
	if err != nil {
		return err
	}
	var result struct {
		Drained   *bool `json:"drained"`
		Remaining int   `json:"remaining"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return fmt.Errorf("decode core GLX drain response: %w", err)
	}
	if result.Drained == nil || !*result.Drained {
		return fmt.Errorf("core GLX drain incomplete: remaining=%d", result.Remaining)
	}
	return nil
}

func doControllerRequest(client *http.Client, method, url, secret string, payload []byte) error {
	_, err := doControllerJSONRequest(client, method, url, secret, payload)
	return err
}

func doControllerJSONRequest(client *http.Client, method, url, secret string, payload []byte) ([]byte, error) {
	req, err := http.NewRequest(method, url, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, &controllerHTTPStatusError{
			StatusCode: resp.StatusCode,
			Body:       strings.TrimSpace(string(body)),
		}
	}
	return body, nil
}

func controllerHTTPClient(kind controllerKind, addr string, timeout time.Duration) (*http.Client, string, error) {
	switch kind {
	case controllerTCP:
		return &http.Client{Timeout: timeout}, "http://" + strings.TrimPrefix(addr, "http://"), nil
	case controllerUnix:
		transport := &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", addr)
			},
		}
		return &http.Client{Timeout: timeout, Transport: transport}, "http://unix", nil
	case controllerPipe:
		transport := &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialPipe(ctx, addr)
			},
		}
		return &http.Client{Timeout: timeout, Transport: transport}, "http://pipe", nil
	default:
		return nil, "", fmt.Errorf("unsupported controller type: %s", kind)
	}
}

func fetchControllerConfig(kind controllerKind, addr, secret string, timeout time.Duration) (map[string]any, error) {
	client, baseURL, err := controllerHTTPClient(kind, addr, timeout)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodGet, baseURL+"/configs", nil)
	if err != nil {
		return nil, err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("controller configs status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	return payload, nil
}

func activateCoreGLXSessions(kind controllerKind, addr, secret string, timeout time.Duration) (*coreGLXActivationResponse, error) {
	client, baseURL, err := controllerHTTPClient(kind, addr, timeout)
	if err != nil {
		return nil, err
	}
	body, err := doControllerJSONRequest(client, http.MethodPost, baseURL+"/runtime/glx/activate", secret, []byte("{}"))
	if err != nil {
		return nil, err
	}
	var resp coreGLXActivationResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode core glx activation response: %w", err)
	}
	return &resp, nil
}

func fetchCoreGLXRuntime(kind controllerKind, addr, secret string, timeout time.Duration) (*coreGLXRuntimeSnapshot, error) {
	client, baseURL, err := controllerHTTPClient(kind, addr, timeout)
	if err != nil {
		return nil, err
	}
	body, err := doControllerJSONRequest(client, http.MethodGet, baseURL+"/runtime/glx", secret, nil)
	if err != nil {
		return nil, err
	}
	var snapshot coreGLXRuntimeSnapshot
	if err := json.Unmarshal(body, &snapshot); err != nil {
		return nil, fmt.Errorf("decode core glx runtime snapshot: %w", err)
	}
	return &snapshot, nil
}

func newConnectStateError(code string, format string, args ...any) error {
	return &connectStateError{
		Code: code,
		Err:  fmt.Errorf(format, args...),
	}
}

func connectStateErrorCode(err error, fallback string) string {
	var stateErr *connectStateError
	if errors.As(err, &stateErr) {
		if code := strings.TrimSpace(stateErr.Code); code != "" {
			return code
		}
	}
	return fallback
}

func validateCoreGLXReadinessContract(snapshot *coreGLXRuntimeSnapshot) error {
	if snapshot == nil {
		return newConnectStateError("CORE_READINESS_CONTRACT_INVALID", "core /runtime/glx returned empty payload")
	}
	if snapshot.HasDataPlane == nil {
		return newConnectStateError("CORE_READINESS_CONTRACT_INVALID", "core /runtime/glx missing hasDataPlane")
	}
	if snapshot.Ready == nil {
		return newConnectStateError("CORE_READINESS_CONTRACT_INVALID", "core /runtime/glx missing ready")
	}
	if snapshot.Phase == nil || strings.TrimSpace(*snapshot.Phase) == "" {
		return newConnectStateError("CORE_READINESS_CONTRACT_INVALID", "core /runtime/glx missing phase")
	}
	if !*snapshot.HasDataPlane {
		return newConnectStateError("CORE_READINESS_CONTRACT_INVALID", "core /runtime/glx reports hasDataPlane=false for a links-based Windows connection")
	}
	return nil
}

func coreGLXRuntimePhase(snapshot *coreGLXRuntimeSnapshot) string {
	if snapshot == nil || snapshot.Phase == nil {
		return ""
	}
	return strings.TrimSpace(*snapshot.Phase)
}

func coreGLXRuntimeReady(snapshot *coreGLXRuntimeSnapshot) bool {
	return snapshot != nil && snapshot.Ready != nil && *snapshot.Ready
}

func coreGLXRuntimeLastError(snapshot *coreGLXRuntimeSnapshot) string {
	if snapshot == nil || snapshot.PrimarySession == nil {
		return ""
	}
	return strings.TrimSpace(snapshot.PrimarySession.LastError)
}

func (s *supervisor) waitForCoreDataPlaneReady(timeout time.Duration) error {
	if timeout <= 0 {
		timeout = coreGLXReadyWaitTimeout
	}
	if !s.waitForCoreControllerReady(coreGLXControllerReadyTimeout) {
		return newConnectStateError("DATA_PLANE_NOT_READY", "core controller not ready after apply within %s", coreGLXControllerReadyTimeout)
	}

	s.mu.Lock()
	kind := s.kind
	addr := s.addr
	secret := s.cfg.secret
	s.mu.Unlock()

	activation, err := activateCoreGLXSessions(kind, addr, secret, 2*time.Second)
	if err != nil {
		var statusErr *controllerHTTPStatusError
		if errors.As(err, &statusErr) {
			return newConnectStateError("CORE_READINESS_CONTRACT_INVALID", "core readiness activation unavailable: %w", err)
		}
		return newConnectStateError("DATA_PLANE_NOT_READY", "activate core glx sessions: %w", err)
	}
	if len(activation.Errors) > 0 {
		hostWarnf("core glx activation completed with partial errors configured=%d activated=%d errors=%v",
			activation.ConfiguredCount, activation.ActivatedCount, activation.Errors)
	} else {
		hostInfof("core glx activation completed configured=%d activated=%d",
			activation.ConfiguredCount, activation.ActivatedCount)
	}

	deadline := time.Now().Add(timeout)
	lastPhase := ""
	var lastErr error
	var lastSnapshot *coreGLXRuntimeSnapshot
	for {
		snapshot, err := fetchCoreGLXRuntime(kind, addr, secret, 2*time.Second)
		if err != nil {
			var statusErr *controllerHTTPStatusError
			if errors.As(err, &statusErr) {
				return newConnectStateError("CORE_READINESS_CONTRACT_INVALID", "core readiness runtime unavailable: %w", err)
			}
			lastErr = err
		} else {
			lastSnapshot = snapshot
			if err := validateCoreGLXReadinessContract(snapshot); err != nil {
				return err
			}
			phase := coreGLXRuntimePhase(snapshot)
			if phase != lastPhase {
				hostInfof("core glx runtime phase=%s ready=%t configured=%d sessions=%d",
					phase, coreGLXRuntimeReady(snapshot), snapshot.ConfiguredCount, snapshot.SessionCount)
				lastPhase = phase
			}
			if coreGLXRuntimeReady(snapshot) {
				hostInfof("core data-plane ready configured=%d sessions=%d phase=%s",
					snapshot.ConfiguredCount, snapshot.SessionCount, phase)
				return nil
			}
			lastErr = nil
		}

		if time.Now().After(deadline) {
			if lastSnapshot != nil {
				return newConnectStateError("DATA_PLANE_NOT_READY",
					"core data-plane not ready within %s phase=%s configured=%d sessions=%d lastError=%s",
					timeout,
					coreGLXRuntimePhase(lastSnapshot),
					lastSnapshot.ConfiguredCount,
					lastSnapshot.SessionCount,
					firstNonEmpty(coreGLXRuntimeLastError(lastSnapshot), "none"))
			}
			return newConnectStateError("DATA_PLANE_NOT_READY",
				"core data-plane readiness check failed within %s: %v",
				timeout,
				lastErr)
		}
		time.Sleep(coreGLXReadyPollInterval)
	}
}

func controllerConfigTUNDisabled(cfg map[string]any) bool {
	if cfg == nil {
		return false
	}
	tun, ok := cfg["tun"].(map[string]any)
	if !ok {
		return false
	}
	switch v := tun["enable"].(type) {
	case bool:
		return !v
	case string:
		return strings.EqualFold(strings.TrimSpace(v), "false")
	default:
		return false
	}
}

func (s *supervisor) waitForCoreTUNDisabled(timeout time.Duration) (time.Duration, bool) {
	if timeout <= 0 {
		return 0, false
	}
	start := time.Now()
	deadline := start.Add(timeout)
	for {
		s.mu.Lock()
		kind := s.kind
		addr := s.addr
		secret := s.cfg.secret
		coreRunning := s.coreRunningLocked()
		s.mu.Unlock()
		if !coreRunning {
			return time.Since(start), true
		}
		cfg, err := fetchControllerConfig(kind, addr, secret, 150*time.Millisecond)
		if err == nil && controllerConfigTUNDisabled(cfg) {
			return time.Since(start), true
		}
		if time.Now().After(deadline) {
			return time.Since(start), false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (s *supervisor) waitForCoreControllerReady(timeout time.Duration) bool {
	if timeout <= 0 {
		return false
	}
	start := time.Now()
	deadline := start.Add(timeout)
	for {
		s.mu.Lock()
		kind := s.kind
		addr := s.addr
		secret := s.cfg.secret
		coreRunning := s.coreRunningLocked()
		s.mu.Unlock()
		if !coreRunning {
			return false
		}
		if _, err := fetchControllerConfig(kind, addr, secret, 250*time.Millisecond); err == nil {
			hostInfof("core controller ready after restart waitMs=%d", time.Since(start).Milliseconds())
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func sanitizeGeoIPMetaDB(homeDir string) error {
	path := filepath.Join(homeDir, "geoip.metadb")
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	// Guard 1: obviously too small to be a valid metadb.
	if info.Size() < 1024 {
		return quarantineInvalidGeoIP(path, "too-small")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	hs := strings.ToLower(string(head[:n]))
	// Guard 2: corrupted downloads often store HTML/JSON error pages as .metadb.
	if strings.Contains(hs, "<!doctype html") ||
		strings.Contains(hs, "<html") ||
		strings.Contains(hs, "<body") ||
		strings.Contains(hs, "github") ||
		strings.Contains(hs, "error") {
		return quarantineInvalidGeoIP(path, "html-or-error-page")
	}

	// Guard 3: MaxMind DB metadata marker must exist within last 128KiB.
	const marker = "\xab\xcd\xefMaxMind.com"
	const tailWindow = 131072
	size := info.Size()
	offset := int64(0)
	if size > tailWindow {
		offset = size - tailWindow
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	tail := make([]byte, size-offset)
	if _, err := io.ReadFull(f, tail); err != nil {
		return err
	}
	if !bytes.Contains(tail, []byte(marker)) {
		return quarantineInvalidGeoIP(path, "missing-maxmind-marker")
	}
	return nil
}

func quarantineInvalidGeoIP(path, reason string) error {
	backup := fmt.Sprintf("%s.invalid-%s-%d", path, reason, time.Now().Unix())
	if err := os.Rename(path, backup); err != nil {
		// fallback to delete if rename fails (e.g. cross-device or lock race)
		if removeErr := os.Remove(path); removeErr != nil {
			// Do not block host startup when file is locked by another process.
			// Keep running and let next restart/reload retry sanitation.
			hostWarnf("invalid geoip metadb detected but quarantine skipped (file may be in use): renameErr=%v removeErr=%v", err, removeErr)
			return nil
		}
		return nil
	}
	return nil
}

func ensurePreseedGeoIPMetaDB(homeDir string) error {
	target := filepath.Join(homeDir, "geoip.metadb")
	if ok, _, err := geoIPMetaDBHealth(target); err == nil && ok {
		return nil
	}

	candidates := []string{
		filepath.Join(homeDir, "geoip.metadb.local"),
		filepath.Join(homeDir, "runtime", "geoip.metadb.local"),
		os.Getenv("MIHOMO_MMDB_PRESEED_PATH"),
	}
	for _, cand := range candidates {
		cand = strings.TrimSpace(cand)
		if cand == "" {
			continue
		}
		ok, _, err := geoIPMetaDBHealth(cand)
		if err != nil || !ok {
			continue
		}
		src, err := os.Open(cand)
		if err != nil {
			return err
		}
		defer src.Close()
		dst, err := os.Create(target)
		if err != nil {
			return err
		}
		if _, err := io.Copy(dst, src); err != nil {
			_ = dst.Close()
			return err
		}
		if err := dst.Close(); err != nil {
			return err
		}
		hostInfof("loaded preseed geoip metadb from %s", cand)
		return nil
	}
	return nil
}

func geoIPMetaDBHealth(path string) (ok bool, reason string, err error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, "missing", nil
		}
		return false, "stat-error", err
	}
	if info.Size() < 1024 {
		return false, "too-small", nil
	}
	f, err := os.Open(path)
	if err != nil {
		return false, "open-error", err
	}
	defer f.Close()

	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	hs := strings.ToLower(string(head[:n]))
	if strings.Contains(hs, "<!doctype html") ||
		strings.Contains(hs, "<html") ||
		strings.Contains(hs, "<body") ||
		strings.Contains(hs, "github") ||
		strings.Contains(hs, "error") {
		return false, "html-or-error-page", nil
	}

	const marker = "\xab\xcd\xefMaxMind.com"
	const tailWindow = 131072
	size := info.Size()
	offset := int64(0)
	if size > tailWindow {
		offset = size - tailWindow
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return false, "seek-error", err
	}
	tail := make([]byte, size-offset)
	if _, err := io.ReadFull(f, tail); err != nil {
		return false, "read-tail-error", err
	}
	if !bytes.Contains(tail, []byte(marker)) {
		return false, "missing-maxmind-marker", nil
	}
	return true, "ok", nil
}

func writeIdleCoreConfig(path string) error {
	return os.WriteFile(path, []byte(renderIdleCoreConfigYAML()), 0o644)
}

func renderIdleCoreConfigYAML() string {
	// Idle profile: keep core running but do not take over system traffic.
	return strings.TrimSpace(fmt.Sprintf(`
mixed-port: 0
allow-lan: false
mode: rule
log-level: %s
tun:
  enable: false
dns:
  enable: true
  ipv6: false
  listen: 127.0.0.1:1053
  # Keep idle profile aligned with runtime profile to avoid QQ/Weixin fake-ip UDP anomalies.
  enhanced-mode: redir-host
  nameserver:
    - 223.5.5.5
  fallback:
    - 119.29.29.29
  fallback-filter:
    geoip: false
proxies:
rules:
  - MATCH,REJECT
`, runtimeCoreLogLevelText())) + "\n"
}

func (s *supervisor) apiDisconnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeConnectJSON(w, http.StatusMethodNotAllowed, connectResponse{Status: "error", Message: "method not allowed"})
		return
	}
	s.mu.Lock()
	state := s.connState
	s.lastDisconnectAt = time.Now()
	s.lastDisconnectSource = fmt.Sprintf("remote=%s ua=%s state=%s", strings.TrimSpace(r.RemoteAddr), strings.TrimSpace(r.UserAgent()), state)
	s.mu.Unlock()
	hostInfof("api disconnect requested: %s", s.lastDisconnectSource)
	resp := s.runtimeDisconnect()
	if !responseOK(resp) {
		writeConnectJSON(w, http.StatusBadRequest, resp)
		return
	}
	writeConnectJSON(w, http.StatusOK, resp)
}

func isTruthyQuery(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "y", "on":
		return true
	default:
		return false
	}
}

func (s *supervisor) apiConnectStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeConnectJSON(w, http.StatusMethodNotAllowed, connectResponse{Status: "error", Message: "method not allowed"})
		return
	}
	if isTruthyQuery(r.URL.Query().Get("wait")) {
		timeout := 30 * time.Second
		if raw := strings.TrimSpace(r.URL.Query().Get("timeoutMs")); raw != "" {
			if ms, err := strconv.Atoi(raw); err == nil && ms > 0 {
				timeout = time.Duration(ms) * time.Millisecond
				if timeout > time.Minute {
					timeout = time.Minute
				}
			}
		}
		_, ch := s.connectStatusAndWaitChannel()
		select {
		case <-r.Context().Done():
			return
		case <-ch:
		case <-time.After(timeout):
		}
		writeConnectJSON(w, http.StatusOK, s.runtimeConnectStatus())
		return
	}
	writeConnectJSON(w, http.StatusOK, s.runtimeConnectStatus())
}

func (s *supervisor) apiDataPlaneStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeConnectJSON(w, http.StatusMethodNotAllowed, connectResponse{Status: "error", Message: "method not allowed"})
		return
	}
	if s.dataPlane == nil {
		writeRawJSON(w, http.StatusOK, []byte(`{"status":"ok","data":{"enabled":false}}`))
		return
	}
	writeRawJSON(w, http.StatusOK, s.dataPlane.StatusJSON())
}

func (s *supervisor) apiDataPlaneProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		writeConnectJSON(w, http.StatusMethodNotAllowed, connectResponse{Status: "error", Message: "method not allowed"})
		return
	}
	if s.dataPlane == nil {
		writeRawJSON(w, http.StatusBadRequest, []byte(`{"status":"error","message":"data plane disabled"}`))
		return
	}
	resp, code := s.dataPlane.Probe()
	writeRawJSON(w, code, resp)
}

func (s *supervisor) apiMessageStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeConnectJSON(w, http.StatusMethodNotAllowed, connectResponse{Status: "error", Message: "method not allowed"})
		return
	}
	s.mu.Lock()
	payload := map[string]any{
		"running":                   s.msgPumpRunning,
		"pullCount":                 s.msgPullCount,
		"confirmCount":              s.msgConfirmCount,
		"failCount":                 s.msgFailCount,
		"lastPullAt":                s.msgLastPullAt,
		"lastConfirmAt":             s.msgLastConfirmAt,
		"lastError":                 s.msgLastError,
		"lastLinksPayloadAt":        s.lastLinksPayloadAt,
		"lastLinksPayloadType":      s.lastLinksPayloadType,
		"lastAccPayloadAt":          s.lastAccPayloadAt,
		"lastAccPayloadType":        s.lastAccPayloadType,
		"lastHostnamePayloadAt":     s.lastHostnamePayloadAt,
		"lastBlackWhitePayloadAt":   s.lastBlackWhitePayloadAt,
		"lastIPGroupPayloadAt":      s.lastIPGroupPayloadAt,
		"lastPortGroupPayloadAt":    s.lastPortGroupPayloadAt,
		"runtimePolicyRuleCount":    policyRuleCount(mergeRuntimePolicyRules(s.lastHostnameRules, s.lastBlackWhiteRules, s.lastIPGroupRules, s.lastPortGroupRules)),
		"runtimeDNSOverride":        normalizeRuntimeDNSOverride(s.runtimeDNSOverride),
		"lastPushConfigAt":          s.lastPushConfigAt,
		"lastPushConfigType":        s.lastPushConfigType,
		"lastCandidateAt":           s.lastCandidateAt,
		"lastCandidateType":         s.lastCandidateType,
		"lastRejectReason":          s.lastRejectReason,
		"dataPlaneApplyRunning":     s.dataPlaneApplyRunning,
		"dataPlaneApplyPending":     s.dataPlaneApplyPending,
		"lastAppliedDataPlaneKey":   s.lastAppliedDataPlaneKey,
		"lastDataPlaneApplyAt":      s.lastDataPlaneApplyAt,
		"lastDataPlaneApplySource":  s.lastDataPlaneApplySource,
		"lastDisconnectAt":          s.lastDisconnectAt,
		"lastDisconnectSource":      s.lastDisconnectSource,
		"lastConnectTriggerReason":  s.lastConnectTriggerReason,
		"scheduledWarmupReason":     s.scheduledWarmupReason,
		"scheduledWarmupAt":         s.scheduledWarmupAt,
		"lastWarmupPendingReason":   s.lastWarmupPendingReason,
		"lastWarmupPendingAt":       s.lastWarmupPendingAt,
		"lastWarmupPendingAttempts": s.lastWarmupPendingAttempts,
		"updatedAt":                 time.Now(),
	}
	s.mu.Unlock()
	writeRawJSONMap(w, http.StatusOK, map[string]any{
		"status": "ok",
		"data":   payload,
	})
}

func (s *supervisor) apiACCDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeRawJSONMap(w, http.StatusMethodNotAllowed, map[string]any{
			"status":  "error",
			"message": "method not allowed",
		})
		return
	}
	if s.routeResolver == nil {
		writeRawJSONMap(w, http.StatusServiceUnavailable, map[string]any{
			"status":  "error",
			"message": "route resolver not initialized",
		})
		return
	}
	if isTruthyQuery(r.URL.Query().Get("wait")) {
		const timeout = 30 * time.Second
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case <-s.accDeviceWaitChannel():
		case <-timer.C:
		case <-r.Context().Done():
			return
		}
	}
	writeRawJSONMap(w, http.StatusOK, map[string]any{
		"status": "ok",
		"data":   s.routeResolver.ListACCDevices(),
	})
}

func (s *supervisor) apiACCSelect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeRawJSONMap(w, http.StatusMethodNotAllowed, map[string]any{
			"status":  "error",
			"message": "method not allowed",
		})
		return
	}
	if s.routeResolver == nil {
		writeRawJSONMap(w, http.StatusServiceUnavailable, map[string]any{
			"status":  "error",
			"message": "route resolver not initialized",
		})
		return
	}
	var req struct {
		SN string `json:"sn"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeRawJSONMap(w, http.StatusBadRequest, map[string]any{
			"status":  "error",
			"message": "invalid request body",
		})
		return
	}
	hostInfof("ACC select API request sn=%s", strings.TrimSpace(req.SN))
	if err := s.routeResolver.SetSelectedACCSN(req.SN); err != nil {
		hostWarnf("ACC select API failed sn=%s err=%v", strings.TrimSpace(req.SN), err)
		writeRawJSONMap(w, http.StatusBadRequest, map[string]any{
			"status":  "error",
			"message": err.Error(),
		})
		return
	}
	state := "pending"
	if devices := s.routeResolver.ListACCDevices(); devices.SelectedSN != "" {
		for _, device := range devices.Devices {
			if device.SN == devices.SelectedSN && strings.TrimSpace(device.RouteStatus) != "" {
				state = device.RouteStatus
				break
			}
		}
	}
	hostInfof("ACC select API applied sn=%s routeStatus=%s", strings.TrimSpace(req.SN), state)
	writeRawJSONMap(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"message": "selected",
		"data": map[string]any{
			"selectedSN":  strings.TrimSpace(req.SN),
			"routeStatus": state,
		},
	})
}

func (s *supervisor) apiACCSelectReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeRawJSONMap(w, http.StatusMethodNotAllowed, map[string]any{
			"status":  "error",
			"message": "method not allowed",
		})
		return
	}
	if s.routeResolver == nil {
		writeRawJSONMap(w, http.StatusServiceUnavailable, map[string]any{
			"status":  "error",
			"message": "route resolver not initialized",
		})
		return
	}
	hostInfof("ACC select reset API request")
	if err := s.routeResolver.ResetSelectedACCSN(); err != nil {
		hostWarnf("ACC select reset API failed err=%v", err)
		writeRawJSONMap(w, http.StatusInternalServerError, map[string]any{
			"status":  "error",
			"message": err.Error(),
		})
		return
	}
	hostInfof("ACC select reset API applied")
	writeRawJSONMap(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"message": "reset",
		"data": map[string]any{
			"selectedSN": "",
		},
	})
}

func (s *supervisor) apiRouteResolve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeRawJSONMap(w, http.StatusMethodNotAllowed, map[string]any{
			"code":    405,
			"message": "method not allowed",
		})
		return
	}
	if s.routeResolver == nil {
		writeRawJSONMap(w, http.StatusServiceUnavailable, map[string]any{
			"code":    503,
			"message": "route resolver not initialized",
		})
		return
	}
	dst := strings.TrimSpace(r.URL.Query().Get("dst"))
	if dst == "" && r.Method == http.MethodPost {
		var req struct {
			DstIP string `json:"dstIP"`
			Dst   string `json:"dst"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if strings.TrimSpace(req.DstIP) != "" {
			dst = strings.TrimSpace(req.DstIP)
		} else {
			dst = strings.TrimSpace(req.Dst)
		}
	}
	if dst == "" {
		writeRawJSONMap(w, http.StatusBadRequest, map[string]any{
			"code":    400,
			"message": "missing dst or dstIP",
		})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.routeResolverTimeout)
	defer cancel()
	res, err := s.routeResolver.ResolveRouteLabelByDstIP(ctx, dst)
	if err != nil {
		writeRawJSONMap(w, http.StatusNotFound, map[string]any{
			"code":    404,
			"message": err.Error(),
			"data": map[string]any{
				"dstIP": dst,
			},
		})
		return
	}
	writeRawJSONMap(w, http.StatusOK, map[string]any{
		"code": 0,
		"data": res,
	})
}

func (s *supervisor) apiRouteResolveV2(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeRawJSONMap(w, http.StatusMethodNotAllowed, map[string]any{"code": 405, "message": "method not allowed"})
		return
	}
	if s.routeResolver == nil {
		writeRawJSONMap(w, http.StatusServiceUnavailable, map[string]any{"code": 503, "message": "route resolver not initialized"})
		return
	}
	var req routeResolveV2Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeRawJSONMap(w, http.StatusBadRequest, map[string]any{"code": 400, "message": "invalid request: " + err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.routeResolverTimeout)
	defer cancel()
	res, err := s.routeResolver.ResolveRouteLabelForExit(ctx, req)
	if err != nil {
		status := http.StatusNotFound
		code := 404
		switch {
		case errors.Is(err, errStaleExitGeneration):
			status, code = http.StatusConflict, 409
		case errors.Is(err, errExitTargetMismatch):
			status, code = http.StatusBadRequest, 400
		case errors.Is(err, errExitRouteUnavailable):
			status, code = http.StatusServiceUnavailable, 503
		}
		writeRawJSONMap(w, status, map[string]any{
			"code": code, "message": err.Error(), "data": map[string]any{"dstIP": req.DstIP, "exitCode": req.ExitCode},
		})
		return
	}
	writeRawJSONMap(w, http.StatusOK, map[string]any{"code": 0, "data": res})
}

func (s *supervisor) apiEdgeVNetIP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeRawJSONMap(w, http.StatusMethodNotAllowed, map[string]any{
			"code":    405,
			"message": "method not allowed",
		})
		return
	}
	if s.routeResolver == nil {
		writeRawJSONMap(w, http.StatusServiceUnavailable, map[string]any{
			"code":    503,
			"message": "route resolver not initialized",
		})
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeRawJSONMap(w, http.StatusBadRequest, map[string]any{
			"code":    400,
			"message": err.Error(),
		})
		return
	}
	_ = r.Body.Close()

	var req edgeVNetIPUpdate
	if err := json.Unmarshal(body, &req); err != nil || len(req.ExportEdge) == 0 {
		var env struct {
			Code int              `json:"code"`
			Data edgeVNetIPUpdate `json:"data"`
		}
		if err2 := json.Unmarshal(body, &env); err2 != nil || len(env.Data.ExportEdge) == 0 {
			writeRawJSONMap(w, http.StatusBadRequest, map[string]any{
				"code":    400,
				"message": "invalid edge vnetip payload",
			})
			return
		}
		req = env.Data
	}
	prefixCount, err := s.routeResolver.applyEdgeVNetIPUpdate(req)
	if err != nil {
		writeRawJSONMap(w, http.StatusInternalServerError, map[string]any{
			"code":    500,
			"message": err.Error(),
		})
		return
	}
	hostInfof("edge vnetip API applied as SN authority: exports=%d ipMappings=%d", len(req.ExportEdge), prefixCount)
	writeRawJSONMap(w, http.StatusOK, map[string]any{
		"code":    0,
		"message": "applied",
		"data": map[string]any{
			"exportCount": len(req.ExportEdge),
			"prefixCount": prefixCount,
		},
	})
}

type edgeAccResolveItem struct {
	SN         string `json:"sn"`
	NEL        string `json:"nel"`
	RouteLabel uint32 `json:"routeLabel"`
	Route40    uint64 `json:"route40"`
	Group      string `json:"group,omitempty"`
}

type edgeAccUnresolvedItem struct {
	SN     string `json:"sn"`
	Group  string `json:"group,omitempty"`
	Reason string `json:"reason"`
}

func (s *supervisor) applyEdgeAccConfig(ctx context.Context, req edgeAccConfigUpdate, raw map[string]any, source string) (map[string]any, error) {
	groupCount, err := s.routeResolver.applyEdgeAccUpdate(req)
	if err != nil {
		return map[string]any{"groupCount": 0}, err
	}
	_, selectedSNCount, firstSN := summarizeEdgeAcc(req)
	hostInfof(
		"ACC source=%s persisted groups=%d selectedSNs=%d firstSN=%s file=%s",
		source,
		groupCount,
		selectedSNCount,
		firstSN,
		s.routeResolver.accConfigFilePath(),
	)
	if raw != nil {
		s.setLastAccPayload(raw, source)
	}
	// ACC data is now persisted; wake any pending route finalize loop so it can
	// retry immediately instead of waiting for the next backoff tick.
	s.wakeRouteFinalize("acc-config-ready")
	localNEL := firstNonEmptyAny(raw, "localNel", "local_nel", "nel", "ecAddr", "ec_addr")
	localNELSource := "edge-acc-payload"
	if localNEL == "" {
		// ACC payload often does not include local NEL, fallback to latest resolved NEL.
		s.mu.Lock()
		cachedNEL := strings.TrimSpace(s.lastNELRaw)
		s.mu.Unlock()
		if cachedNEL != "" {
			localNEL = cachedNEL
			localNELSource = "last-resolved-nel"
		}
	}
	registerErr := ""
	if localNEL != "" {
		if err := s.reportNELAddressToLocalGateway(localNEL, raw); err != nil {
			registerErr = err.Error()
		}
	}
	exitTargets, exitGeneration, targetErr := s.routeResolver.currentExitTargetsForACC(req)
	if targetErr != nil {
		return map[string]any{"groupCount": groupCount}, fmt.Errorf("resolve ACC exit targets: %w", targetErr)
	}
	snsByGroup := targetSNsByGroup(exitTargets)
	var firstQueryErr string
	if qerr := s.routeResolver.triggerMQTTQueryDevices(ctx); qerr != nil {
		firstQueryErr = qerr.Error()
	}
	resolved, unresolved := resolveACCExitTargetsConcurrently(ctx, snsByGroup, s.resolveEdgeAccTarget)
	deviceCount := len(resolved)
	data := map[string]any{
		"groupCount":     groupCount,
		"exitGeneration": exitGeneration,
		"exitTargets":    exitTargets,
		"selectedSNs":    snsByGroup,
		"resolved":       resolved,
		"unresolved":     unresolved,
		"summary": map[string]any{
			"total":       len(snsByGroup),
			"success":     len(resolved),
			"failed":      len(unresolved),
			"deviceCount": deviceCount,
		},
	}
	if registerErr != "" {
		data["registerNelError"] = registerErr
	}
	if localNEL != "" {
		data["localNEL"] = localNEL
		data["localNELSource"] = localNELSource
	}
	if firstQueryErr != "" {
		data["queryDevicesError"] = firstQueryErr
	}
	if len(unresolved) == 0 {
		s.mu.Lock()
		curState := s.connState
		s.mu.Unlock()
		if curState == "CONNECTED_CONTROL" || curState == "ROUTE_TABLE_SYNCING" {
			s.setConnectState("ROUTE_TABLE_SYNCING", "ROUTE_TABLE_PENDING", fmt.Sprintf("%s ready; applying data plane", source))
		}
		if applyErr := s.tryApplyDataPlaneAfterACCPush(); applyErr != nil {
			hostWarnf("applyEdgeAccConfig: deferred data-plane apply failed source=%s err=%v", source, applyErr)
			data["dataPlaneApplyError"] = applyErr.Error()
			s.handleBackgroundDataPlaneApplyError("acc-push:"+source, applyErr)
		}
	}
	if len(unresolved) > 0 {
		s.startRouteDependencyFinalizeIfActive(fmt.Sprintf("%s: required exit routes pending success=%d failed=%d", source, len(resolved), len(unresolved)))
		return data, fmt.Errorf("acc partially resolved: success=%d failed=%d", len(resolved), len(unresolved))
	}
	return data, nil
}

func (s *supervisor) tryApplyDataPlaneAfterACCPush() error {
	s.mu.Lock()
	state := strings.TrimSpace(s.connState)
	code := strings.TrimSpace(s.connErrorCode)
	connecting := s.connectInProgress
	running := s.dataPlaneApplyRunning
	s.mu.Unlock()
	if !isDataPlaneApplyCandidateState(state, code) {
		hostInfof("acc-push data-plane apply skipped: state=%s code=%s reason=control-plane-only", state, code)
		return nil
	}
	if connecting || running || state == "APPLYING_CORE_CONFIG" || state == "ROUTE_PLAN_APPLYING" || state == "ROUTE_PLAN_READY" || state == "DATA_PLANE_CONNECTING" {
		s.markDataPlaneApplyPending(fmt.Sprintf("acc-push deferred while state=%s code=%s connecting=%t running=%t", state, code, connecting, running))
		return nil
	}
	if code != "ROUTE_TABLE_PENDING" && (state == "CONNECTED" || state == "APPLYING_CORE_CONFIG" || state == "ROUTE_PLAN_READY") {
		hostDebugf("acc-push data-plane apply scheduled: state=%s code=%s", state, code)
		s.scheduleDataPlaneApply("acc-push", 250*time.Millisecond)
		return nil
	}
	return s.tryApplyDataPlaneAfterRuntimeUpdate("acc-push")
}

func (s *supervisor) tryApplyDataPlaneAfterRuntimeUpdate(source string) error {
	generation := s.currentConnectionGeneration()
	source = strings.TrimSpace(source)
	applyMode := s.currentAccelerationMode()
	s.mu.Lock()
	if s.modeSwitchInProgress && source != "acc-mode-switch" {
		s.dataPlaneApplyPending = true
		s.dataPlaneApplyPendingSource = preferDataPlaneApplySource(s.dataPlaneApplyPendingSource, source)
		s.mu.Unlock()
		hostInfof("runtime update data-plane apply deferred behind mode switch: source=%s", source)
		return nil
	}
	payload := cloneMapAny(s.lastLinksPayload)
	accPayload := cloneMapAny(s.lastAccPayload)
	policyRules := mergeRuntimePolicyRules(s.lastHostnameRules, s.lastBlackWhiteRules, s.lastIPGroupRules, s.lastPortGroupRules)
	dnsOverride := normalizeRuntimeDNSOverride(s.runtimeDNSOverride)
	nelRaw := strings.TrimSpace(s.lastNELRaw)
	state := s.connState
	code := s.connErrorCode
	applyKey := computeDataPlaneApplyKeyForMode(applyMode, payload, accPayload, policyRules, dnsOverride, nelRaw)
	forceRuntimeRefresh := isForcedDataPlaneRefreshSource(source)
	if !isDataPlaneApplyCandidateState(strings.TrimSpace(state), strings.TrimSpace(code)) {
		s.mu.Unlock()
		hostInfof("runtime update data-plane apply skipped: source=%s state=%s code=%s reason=control-plane-only", strings.TrimSpace(source), strings.TrimSpace(state), strings.TrimSpace(code))
		return nil
	}
	if s.dataPlaneApplyRunning {
		s.dataPlaneApplyPending = true
		s.dataPlaneApplyPendingSource = preferDataPlaneApplySource(s.dataPlaneApplyPendingSource, source)
		s.mu.Unlock()
		hostDebugf("deferred apply skipped: data-plane apply already running")
		return nil
	}
	if !forceRuntimeRefresh && code != "ROUTE_TABLE_PENDING" && applyKey != "" && applyKey == s.lastAppliedDataPlaneKey && isAppliedDataPlaneState(state) {
		s.mu.Unlock()
		s.refreshConnectionSnapshot()
		if strings.TrimSpace(state) != "CONNECTED" {
			s.setConnectState("CONNECTED", "", "")
		}
		hostDebugf("deferred apply skipped: effective config unchanged key=%s", applyKey)
		return nil
	}
	s.dataPlaneApplyRunning = true
	s.dataPlaneApplyPending = false
	s.dataPlaneApplyPendingSource = ""
	s.mu.Unlock()
	defer func() {
		var triggerAgain bool
		var pendingSource string
		s.mu.Lock()
		s.dataPlaneApplyRunning = false
		if s.dataPlaneApplyPending {
			s.dataPlaneApplyPending = false
			triggerAgain = true
			pendingSource = strings.TrimSpace(s.dataPlaneApplyPendingSource)
		}
		s.dataPlaneApplyPendingSource = ""
		s.mu.Unlock()
		if triggerAgain {
			go func() {
				time.Sleep(300 * time.Millisecond)
				if !s.isConnectionGenerationCurrent(generation) {
					hostInfof("deferred data-plane apply rerun discarded: stale connection generation=%d", generation)
					return
				}
				_ = s.tryApplyDataPlaneAfterRuntimeUpdate(firstNonEmpty(pendingSource, "acc-push"))
			}()
		}
	}()
	if !s.isConnectionGenerationCurrent(generation) {
		hostInfof("runtime update data-plane apply discarded: stale connection generation=%d source=%s", generation, strings.TrimSpace(source))
		return nil
	}
	if payload == nil || !hasSaseLinks(payload) {
		return errors.New("no links payload cached; skip data-plane apply")
	}
	if nelRaw == "" {
		return errors.New("local nel is empty; skip data-plane apply")
	}
	if !s.isConnectionGenerationCurrent(generation) {
		hostInfof("runtime update data-plane render skipped: stale connection generation=%d source=%s", generation, strings.TrimSpace(source))
		return nil
	}
	cfg, err := s.renderCoreConfigYAMLFromPayload(payload, payload, nelRaw)
	if err != nil {
		if isRouteTableDeferredCandidate(err) {
			s.setConnectState("ROUTE_TABLE_SYNCING", "ROUTE_TABLE_PENDING", err.Error())
			s.startDeferredRouteTableFinalize(payload, nelRaw)
		}
		return err
	}
	// Only allow TUN/data-plane activation after rendering has passed the
	// complete RequiredExitSet barrier. Setting this before render could leave
	// tunAllowed=true after a partial generation failed.
	if !s.prepareDeferredDataPlaneApply("acc-push-ready") {
		return nil
	}
	if err := s.applyRenderedCoreConfigAndMarkConnected(cfg, payload, nelRaw); err != nil {
		return err
	}
	s.mu.Lock()
	s.lastAppliedDataPlaneKey = applyKey
	s.lastDataPlaneApplyAt = time.Now()
	s.lastDataPlaneApplySource = source
	s.mu.Unlock()
	return nil
}

func isForcedDataPlaneRefreshSource(source string) bool {
	source = strings.ToLower(strings.TrimSpace(source))
	return strings.HasPrefix(source, "acc-white-domain-refresh")
}

func preferDataPlaneApplySource(current, next string) string {
	current = strings.TrimSpace(current)
	next = strings.TrimSpace(next)
	if isForcedDataPlaneRefreshSource(next) {
		return next
	}
	if current != "" {
		return current
	}
	return next
}

func isAppliedDataPlaneState(state string) bool {
	switch strings.TrimSpace(state) {
	case "CONNECTED", "CONNECTED_CONTROL", "ROUTE_TABLE_SYNCING", "WHITE_DNS_REFRESHING", "APPLYING_CORE_CONFIG", "ROUTE_PLAN_APPLYING", "ROUTE_PLAN_READY", "DATA_PLANE_CONNECTING":
		return true
	default:
		return false
	}
}

// isActiveAndroidDataplane reports whether a physical TUN dataplane is currently
// attached on Android. It is used to guard background apply error paths so that
// transient re-apply failures do not downgrade the connect state while the user's
// traffic is still flowing through an attached TUN.
//
// Safe to call without holding s.mu; acquires the lock internally.
func (s *supervisor) isActiveAndroidDataplane() bool {
	if runtime.GOOS != "android" {
		return false
	}
	s.mu.Lock()
	state := s.connState
	s.mu.Unlock()
	if !strings.EqualFold(strings.TrimSpace(state), "CONNECTED") {
		return false
	}
	return androidCoreTunBridgeAttached(s.cfg.runtimeDir)
}

// setCoreConfigError preserves typed whiteDns and stale-generation errors
// instead of collapsing them into the generic CORE_CONFIG status.
func (s *supervisor) setCoreConfigError(err error) {
	if err == nil {
		return
	}
	if isStaleConnectionGenerationError(err) {
		hostInfof("stale data-plane apply error ignored: %v", err)
		return
	}
	var pending *whiteDomainPoolPendingError
	if errors.As(err, &pending) {
		if !s.setConnectStateForGeneration(pending.ConnectionGeneration, "WHITE_DNS_REFRESHING", "WHITE_DNS_NOT_READY", pending.Error()) {
			hostInfof("stale whiteDns pending error ignored: snapshotConnectionGeneration=%d currentConnectionGeneration=%d", pending.ConnectionGeneration, s.currentConnectionGeneration())
			return
		}
		return
	}
	s.setConnectState("DEGRADED", "CORE_CONFIG", err.Error())
}

// handleBackgroundDataPlaneApplyError is the unified error handler for background
// data-plane re-apply operations (ACC push, message-pull policy updates, etc.).
//
// When the Android TUN is physically attached and active (CONNECTED + bridge
// attached), a transient apply failure must NOT downgrade the state to DEGRADED:
// the user's traffic is still flowing. Instead, schedule a retry with backoff and
// log the error as a warning.
//
// In all other cases (no active dataplane, non-Android, initial connect path)
// the original DEGRADED write is performed so the UI sees the failure.
func (s *supervisor) handleBackgroundDataPlaneApplyError(source string, err error) {
	if err == nil {
		return
	}
	if isStaleConnectionGenerationError(err) {
		hostInfof("background data-plane apply discarded after connection generation change: source=%s err=%v", source, err)
		return
	}
	if isWhiteDomainPoolPendingError(err) {
		// The coordinator owns the retry. This is a per-pool dependency wait,
		// never a generic Core apply failure.
		hostInfof("background data-plane apply waiting for whiteDns pool: source=%s err=%v", source, err)
		return
	}
	if isRouteTableDeferredCandidate(err) {
		// A missing Flow exit is a dependency wait, not a Core apply failure.
		// The deferred route loop owns the retry and promotes the same generation
		// once the missing route arrives.
		hostInfof("background data-plane apply waiting for route dependencies: source=%s err=%v", source, err)
		return
	}
	if s.isActiveAndroidDataplane() {
		hostWarnf("background data-plane apply failed on active dataplane (state preserved): source=%s err=%v", source, err)
		// Retry after a short backoff; if config truly changed the next apply will
		// succeed. If config is unchanged, tryApplyDataPlaneAfterRuntimeUpdate will
		// skip it via the apply-key dedup check.
		s.scheduleDataPlaneApply(source+"-retry", 10*time.Second)
		return
	}
	s.setConnectState("DEGRADED", "CORE_APPLY", err.Error())
}

func isDataPlaneApplyCandidateState(state, code string) bool {
	state = strings.TrimSpace(state)
	code = strings.TrimSpace(code)
	if code == "ROUTE_TABLE_PENDING" {
		switch state {
		case "CONNECTED_CONTROL", "ROUTE_TABLE_SYNCING", "CONNECTED", "APPLYING_CORE_CONFIG", "ROUTE_PLAN_APPLYING", "ROUTE_PLAN_READY", "DATA_PLANE_CONNECTING":
			return true
		default:
			return false
		}
	}
	switch state {
	case "CONNECTED", "WHITE_DNS_REFRESHING", "APPLYING_CORE_CONFIG", "ROUTE_PLAN_APPLYING", "ROUTE_PLAN_READY", "DATA_PLANE_CONNECTING":
		return true
	default:
		return false
	}
}

func (s *supervisor) resolveEdgeAccTarget(ctx context.Context, sn string) (string, uint64, uint8, error) {
	backoff := []time.Duration{
		300 * time.Millisecond,
		500 * time.Millisecond,
		800 * time.Millisecond,
		1200 * time.Millisecond,
		1500 * time.Millisecond,
		2 * time.Second,
	}
	var lastErr error
	for i := 0; i < len(backoff); i++ {
		tryCtx, cancel := context.WithTimeout(ctx, s.cfg.routeResolverTimeout)
		nels, _, err := s.routeResolver.resolveNELBySN(tryCtx, sn)
		cancel()
		if err == nil && len(nels) > 0 {
			dstNEL := strings.TrimSpace(nels[0])
			route40, ok := nelAddrToRouteLabel(dstNEL)
			if !ok || route40 == 0 {
				lastErr = fmt.Errorf("invalid nel for route label: %s", dstNEL)
			} else {
				routeExt := uint8((route40 >> 32) & 0xff)
				s.routeResolver.setACCDeviceRouteState(sn, accRouteState{
					Status: string(routeReadyOK), NEL: dstNEL, Route40: route40,
					RouteExt: routeExt, RouteLabel: uint32(route40 & 0xffffffff), RouteSource: "mqtt-target-nel", UpdatedAt: time.Now(),
				})
				s.routeResolver.rememberLastGoodRoute(&accTargetRoute{
					SN: sn, NEL: dstNEL, Route40: route40, RouteExt: routeExt,
					RouteLabel: uint32(route40 & 0xffffffff), Source: "mqtt-target-nel", UpdatedAt: time.Now(),
				})
				s.wakeRouteFinalize("acc-route-ready:" + strings.TrimSpace(sn))
				return dstNEL, route40, routeExt, nil
			}
		} else if err != nil {
			lastErr = err
		} else {
			lastErr = errors.New("empty nels")
		}
		_ = s.routeResolver.triggerMQTTQueryDevices(ctx)
		time.Sleep(backoff[i])
	}
	if lastErr == nil {
		lastErr = errors.New("TARGET_SN_NOT_IN_DEVICE_MAP")
	}
	if s.routeResolver != nil {
		s.routeResolver.setACCDeviceRouteState(sn, accRouteState{Status: string(routeReadyFailed), Error: lastErr.Error(), UpdatedAt: time.Now()})
	}
	return "", 0, 0, fmt.Errorf("sn=%s %w", sn, lastErr)
}

func writeJSON(w http.ResponseWriter, status int, data hostResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeConnectJSON(w http.ResponseWriter, status int, data connectResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeRawJSONMap(w http.ResponseWriter, status int, data map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func waitErr(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func fatalf(format string, args ...any) {
	_, _ = fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
