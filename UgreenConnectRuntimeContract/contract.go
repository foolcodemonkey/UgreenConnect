package runtimecontract

import "time"

const DataplaneSpecFileName = "dataplane-spec.json"

type AndroidBootstrap struct {
	CoreBin            string `json:"coreBin"`
	MqttGatewayBin     string `json:"mqttGatewayBin"`
	HomeDir            string `json:"homeDir"`
	RuntimeDir         string `json:"runtimeDir"`
	LogDir             string `json:"logDir"`
	ConfigPath         string `json:"configPath"`
	MqttGatewayConfig  string `json:"mqttGatewayConfig"`
	HostAPISecret      string `json:"hostApiSecret"`
	BusinessAPIBaseURL string `json:"businessApiBaseUrl"`
	CtrlAPIBaseURL     string `json:"ctrlApiBaseUrl"`
	ControllerType     string `json:"controllerType"`
	Controller         string `json:"controller"`
}

type RuntimeManifest struct {
	HostPID             int       `json:"hostPid"`
	CorePID             int       `json:"corePid"`
	State               string    `json:"state"`
	ControllerType      string    `json:"controllerType"`
	ControllerAddr      string    `json:"controllerAddr"`
	CoreBin             string    `json:"coreBin"`
	ConfigPath          string    `json:"configPath"`
	HomeDir             string    `json:"homeDir"`
	RestartCount        int       `json:"restartCount"`
	LastExitAt          time.Time `json:"lastExitAt,omitempty"`
	LastError           string    `json:"lastError,omitempty"`
	HostAPIReady        bool      `json:"hostApiReady"`
	CoreReady           bool      `json:"coreReady"`
	MQTTReady           bool      `json:"mqttReady"`
	Ready               bool      `json:"ready"`
	BootstrapReady      bool      `json:"bootstrapReady"`
	DataPlaneReady      bool      `json:"dataPlaneReady"`
	ConnectionState     string    `json:"connectionState,omitempty"`
	ConnectionErrorCode string    `json:"connectionErrorCode,omitempty"`
	BootstrapPhase      string    `json:"bootstrapPhase,omitempty"`
	BootstrapError      string    `json:"bootstrapError,omitempty"`
	BootstrapAt         time.Time `json:"bootstrapUpdatedAt,omitempty"`
	LogLevel            string    `json:"logLevel,omitempty"`
	LogLevelSource      string    `json:"logLevelSource,omitempty"`
	UpdatedAt           time.Time `json:"updatedAt"`
}

type HostResponse struct {
	Status  string           `json:"status"`
	Message string           `json:"message,omitempty"`
	Data    *RuntimeManifest `json:"data,omitempty"`
}

type HealthResponse struct {
	Code int            `json:"code"`
	Data map[string]any `json:"data,omitempty"`
}

type ConnectStatusData struct {
	State                       string    `json:"state"`
	Ready                       bool      `json:"ready"`
	BootstrapReady              bool      `json:"bootstrapReady"`
	DataPlaneReady              bool      `json:"dataPlaneReady"`
	ErrorCode                   string    `json:"errorCode,omitempty"`
	ErrorMessage                string    `json:"errorMessage,omitempty"`
	UpdatedAt                   time.Time `json:"updatedAt"`
	Connecting                  bool      `json:"connecting"`
	AndroidTunAttachReady       bool      `json:"androidTunAttachReady"`
	RouteTableReady             bool      `json:"routeTableReady"`
	AndroidTunAttachMode        string    `json:"androidTunAttachMode,omitempty"`
	AndroidTunAttachBlockReason string    `json:"androidTunAttachBlockReason,omitempty"`
	// AccSN is the serial number of the acceleration edge node used for the
	// current (or most recent) connection. Empty before first successful route
	// resolution.
	AccSN string `json:"accSN,omitempty"`
	// AccGroupLabel is the human-readable label for the acceleration group,
	// e.g. "US", "HK". Populated from the ACC group Name/Code. Empty when
	// the SN has not yet been matched to a group.
	AccGroupLabel string `json:"accGroupLabel,omitempty"`
}

type ConnectResponse struct {
	Status  string             `json:"status"`
	Message string             `json:"message,omitempty"`
	Data    *ConnectStatusData `json:"data,omitempty"`
}

type DataplaneSpec struct {
	Version       int64                  `json:"version"`
	Hash          string                 `json:"hash"`
	RuntimeConfig DataplaneRuntimeConfig `json:"runtimeConfig"`
	VpnSpec       DataplaneVPNSpec       `json:"vpnSpec"`
	TunAttachSpec DataplaneTunAttachSpec `json:"tunAttachSpec"`
}

type DataplaneRuntimeConfig struct {
	ControllerMeta     map[string]any `json:"controllerMeta,omitempty"`
	AccelerationReady  bool           `json:"accelerationReady"`
	RouteTableReady    bool           `json:"routeTableReady"`
	LastPushConfigType string         `json:"lastPushConfigType,omitempty"`
	LastNEL            string         `json:"lastNEL,omitempty"`
	ConfigPath         string         `json:"configPath,omitempty"`
	UpstreamDNSServers []string       `json:"upstreamDnsServers,omitempty"`
}

type DataplaneVPNSpec struct {
	SessionName        string               `json:"sessionName"`
	MTU                int                  `json:"mtu"`
	IPv4Address        string               `json:"ipv4Address"`
	IPv4PrefixLength   int                  `json:"ipv4PrefixLength"`
	IPv6Address        string               `json:"ipv6Address,omitempty"`
	IPv6PrefixLength   int                  `json:"ipv6PrefixLength,omitempty"`
	Routes             []DataplaneRouteSpec `json:"routes"`
	DNSServers         []string             `json:"dnsServers"`
	AllowIPv6          bool                 `json:"allowIpv6"`
	AllowBypass        bool                 `json:"allowBypass"`
	AccessControlMode  string               `json:"accessControlMode"`
	AllowedPackages    []string             `json:"allowedPackages,omitempty"`
	DisallowedPackages []string             `json:"disallowedPackages,omitempty"`
	Metered            bool                 `json:"metered"`
	Blocking           bool                 `json:"blocking"`
}

type DataplaneRouteSpec struct {
	Address      string `json:"address"`
	PrefixLength int    `json:"prefixLength"`
}

type DataplaneTunAttachSpec struct {
	FileDescriptor           int      `json:"fd"`
	Stack                    string   `json:"stack"`
	Gateway                  string   `json:"gateway"`
	Portal                   string   `json:"portal,omitempty"`
	DNS                      []string `json:"dns"`
	HijackDNS                []string `json:"hijackDns"`
	AllowIPv6                bool     `json:"allowIpv6"`
	MarkSocketCapability     bool     `json:"markSocketCapability"`
	QuerySocketUIDCapability bool     `json:"querySocketUidCapability"`
	ProtectSocketName        string   `json:"protectSocketName,omitempty"`
	QuerySocketUIDSocketName string   `json:"querySocketUidSocketName,omitempty"`
}

type NativeRuntimeResponse struct {
	Success                 bool   `json:"success"`
	Code                    int    `json:"code"`
	Message                 string `json:"message,omitempty"`
	Data                    any    `json:"data,omitempty"`
	BackendState            string `json:"backendState,omitempty"`
	LoginState              bool   `json:"loginState"`
	ControlPlaneConnected   bool   `json:"controlPlaneConnected"`
	TunAttachReady          bool   `json:"tunAttachReady"`
	DataplaneReady          bool   `json:"dataplaneReady"`
	Summary                 string `json:"summary,omitempty"`
	ErrorCode               string `json:"errorCode,omitempty"`
	ErrorMessage            string `json:"errorMessage,omitempty"`
	BootstrapBytes          int    `json:"bootstrapBytes,omitempty"`
	DataplaneSpecBytes      int    `json:"dataplaneSpecBytes,omitempty"`
	TunFd                   int    `json:"tunFd,omitempty"`
	ProtectCapabilityReady  bool   `json:"protectCapabilityReady"`
	OwnerUIDCapabilityReady bool   `json:"ownerUidCapabilityReady"`
}
