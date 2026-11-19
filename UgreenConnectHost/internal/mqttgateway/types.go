package mqttgateway

import (
	"encoding/json"
	"time"
)

type Config struct {
	ListenAddr            string        `json:"listenAddr"`
	TCPListenAddr         string        `json:"tcpListenAddr"`
	BrokerURL             string        `json:"brokerUrl"`
	Brokers               []string      `json:"brokers"`
	Username              string        `json:"username"`
	Password              string        `json:"password"`
	Topic                 string        `json:"topic"`
	TopicType             string        `json:"topicType"`
	ExitTopic             string        `json:"exitTopic"`
	RequestTimeout        time.Duration `json:"requestTimeout"`
	AutoRefresh           time.Duration `json:"autoRefresh"`
	MQTTKeepAlive         time.Duration `json:"mqttKeepAlive"`
	MQTTPingTimeout       time.Duration `json:"mqttPingTimeout"`
	TLSInsecureSkipVerify bool          `json:"tlsInsecureSkipVerify"`
	RateLimit             struct {
		MaxRequests int `json:"max_requests"`
		TimeWindow  int `json:"time_window"`
	} `json:"rate_limit"`
}

type ConfigWire struct {
	ListenAddr            string          `json:"listenAddr"`
	TCPListenAddr         string          `json:"tcpListenAddr"`
	BrokerURL             string          `json:"brokerUrl"`
	Brokers               []string        `json:"brokers"`
	Username              string          `json:"username"`
	Password              string          `json:"password"`
	Topic                 string          `json:"topic"`
	TopicType             string          `json:"topicType"`
	ExitTopic             string          `json:"exitTopic"`
	RequestTimeout        json.RawMessage `json:"requestTimeout"`
	AutoRefresh           json.RawMessage `json:"autoRefresh"`
	MQTTKeepAlive         json.RawMessage `json:"mqttKeepAlive"`
	MQTTPingTimeout       json.RawMessage `json:"mqttPingTimeout"`
	TLSInsecureSkipVerify *bool           `json:"tlsInsecureSkipVerify"`
	RateLimit             struct {
		MaxRequests int `json:"max_requests"`
		TimeWindow  int `json:"time_window"`
	} `json:"rate_limit"`
}

type HealthSnapshot struct {
	BrokerConnected   bool           `json:"brokerConnected"`
	ProtocolClientID  string         `json:"protocolClientID,omitempty"`
	SessionGeneration uint64         `json:"sessionGeneration,omitempty"`
	Topic             string         `json:"topic"`
	Uptime            string         `json:"uptime"`
	Error             string         `json:"error,omitempty"`
	ActiveDeviceID    string         `json:"activeDeviceID,omitempty"`
	DeviceIDLocked    bool           `json:"deviceIDLocked,omitempty"`
	LastRespErr       string         `json:"lastRespErr,omitempty"`
	LegacyNELFound    bool           `json:"legacyNELFound,omitempty"`
	LegacyNELs        []string       `json:"legacyNELs,omitempty"`
	Snapshot          DeviceSnapshot `json:"snapshot"`
	LastFullSyncAt    time.Time      `json:"lastFullSyncAt,omitempty"`
}

type DeviceSnapshot struct {
	Version   int64               `json:"version"`
	UpdatedAt time.Time           `json:"updatedAt"`
	Devices   map[string][]string `json:"devices"`
}

type QueryDevicesResult struct {
	Devices map[string][]string `json:"devices"`
	Version int64               `json:"version"`
	Error   string              `json:"error,omitempty"`
	Stale   bool                `json:"stale,omitempty"`
	Reason  string              `json:"reason,omitempty"`
	WaitMS  int64               `json:"waitMs,omitempty"`
}

type RegisterNELRequest struct {
	SN        string   `json:"sn"`
	DeviceID  string   `json:"device_id"`
	CloudSN   string   `json:"cloud_sn"`
	NELs      []string `json:"nels"`
	Topic     string   `json:"topic"`
	TopicType string   `json:"topicType"`
	Topictype string   `json:"topictype"`
	ExitTopic string   `json:"exit_topic"`
}

type IdentityRequest struct {
	SN        string `json:"sn"`
	DeviceID  string `json:"device_id"`
	CloudSN   string `json:"cloud_sn"`
	Topic     string `json:"topic"`
	TopicType string `json:"topicType"`
	Topictype string `json:"topictype"`
	ExitTopic string `json:"exit_topic"`
}

type SubscribeDeviceRequest struct {
	SN       string `json:"sn"`
	DeviceID string `json:"device_id"`
}

type ReturnPathRequest struct {
	SN         string `json:"sn"`
	DeviceID   string `json:"device_id"`
	CloudSN    string `json:"cloud_sn"`
	NEL        string `json:"nel"`
	RouteLabel string `json:"routeLabel"`
	TUNPrefix  string `json:"tunPrefix"`
	TunnelID   uint32 `json:"tunnelId"`
	Segment    uint8  `json:"segment"`
	Topic      string `json:"topic"`
	TopicType  string `json:"topicType"`
	Topictype  string `json:"topictype"`
	ExitTopic  string `json:"exit_topic"`
}

type ReturnPathState struct {
	Request         ReturnPathRequest `json:"request"`
	ReceivedAt      time.Time         `json:"receivedAt"`
	LastPublishAt   time.Time         `json:"lastPublishAt"`
	LastSuccessAt   time.Time         `json:"lastSuccessAt"`
	LastReplayAt    time.Time         `json:"lastReplayAt"`
	LastError       string            `json:"lastError"`
	LastTopic       string            `json:"lastTopic"`
	LastSource      string            `json:"lastSource"`
	PublishAttempts int               `json:"publishAttempts"`
	MQTTConnected   bool              `json:"mqttConnected"`
}

type PendingNELUpdate struct {
	DeviceID string
	NELs     []string
}

type PendingEvent struct {
	Action   string
	Payload  map[string]any
	LastSent time.Time
	Attempts int
}

type RouteSnapshot struct {
	Topic     string `json:"topic"`
	TopicType string `json:"topicType"`
	ExitTopic string `json:"exitTopic"`
	Slot      int    `json:"slot"`
}
