package mqttgateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

type Service struct {
	cfg Config

	lifecycleMu      sync.Mutex
	mqttMu           sync.RWMutex
	mqtt             mqtt.Client
	mqttClientID     string
	started          bool
	clientFactory    func(*mqtt.ClientOptions) mqtt.Client
	backgroundOnce   sync.Once
	healthObserverMu sync.RWMutex
	healthObserver   func(HealthSnapshot)

	mu                sync.RWMutex
	devices           map[string][]string
	confirmedDevices  map[string][]string
	version           int64
	remoteExitVersion int64
	updated           time.Time
	lastFullSyncAt    time.Time
	lastRespErr       string
	notifyCh          chan struct{}

	routeMu         sync.RWMutex
	routeTopic      string
	routeType       string
	exitTopic       string
	serverSlot      int
	subscribed      []string
	extraDeviceSubs map[string]deviceSubscription

	deviceIDMu     sync.RWMutex
	activeDeviceID string
	deviceIDLocked bool
	sessionGen     uint64

	queryMu         sync.RWMutex
	queryInProgress bool

	pendingNELMu sync.Mutex
	pendingNELs  []PendingNELUpdate

	returnPathMu sync.RWMutex
	returnPaths  map[string]ReturnPathState

	eventMu       sync.Mutex
	pendingEvents map[string]PendingEvent

	rateLimiter *queryRateLimiter
	startedAt   time.Time
}

func New(cfg Config) (*Service, error) {
	cfg.Topic, cfg.TopicType, cfg.ExitTopic = normalizeAccelerationRoute(cfg.Topic, cfg.TopicType, cfg.ExitTopic)
	s := &Service{
		cfg:              cfg,
		devices:          make(map[string][]string),
		confirmedDevices: make(map[string][]string),
		notifyCh:         make(chan struct{}, 1),
		routeTopic:       cfg.Topic,
		routeType:        cfg.TopicType,
		exitTopic:        cfg.ExitTopic,
		serverSlot:       calcServerSlot(cfg.Topic),
		pendingEvents:    make(map[string]PendingEvent),
		returnPaths:      make(map[string]ReturnPathState),
		extraDeviceSubs:  make(map[string]deviceSubscription),
		rateLimiter: &queryRateLimiter{
			max:    cfg.RateLimit.MaxRequests,
			window: time.Duration(cfg.RateLimit.TimeWindow) * time.Second,
		},
		clientFactory: mqtt.NewClient,
	}
	return s, nil
}

func (s *Service) Start(ctx context.Context) error {
	return s.startMQTT(ctx)
}

func (s *Service) Stop(ctx context.Context) error {
	return s.stopMQTT(ctx)
}

// SetHealthObserver registers a lightweight lifecycle observer. Callers must
// hand off any slow work because MQTT invokes connection callbacks inline.
func (s *Service) SetHealthObserver(observer func(HealthSnapshot)) {
	if s == nil {
		return
	}
	s.healthObserverMu.Lock()
	s.healthObserver = observer
	s.healthObserverMu.Unlock()
	if observer != nil {
		s.notifyHealthChanged()
	}
}

func (s *Service) notifyHealthChanged() {
	if s == nil {
		return
	}
	s.healthObserverMu.RLock()
	observer := s.healthObserver
	s.healthObserverMu.RUnlock()
	if observer == nil {
		return
	}
	snapshot, err := s.Health(context.Background())
	if err != nil {
		snapshot.Error = err.Error()
	}
	observer(snapshot)
}

func (s *Service) ResetSessionState(_ context.Context) error {
	if s == nil {
		return nil
	}
	s.lifecycleMu.Lock()
	client := s.detachMQTTClientLocked()

	// Unsubscribe is a best-effort network operation: a failure (e.g. broker
	// disconnect, timeout) must not prevent the in-memory state below from
	// being reset. Collect the first error for the caller to log, but always
	// continue through all topics and always run the memory cleanup below.
	var unsubErr error
	if connected(client) {
		s.routeMu.RLock()
		topics := append([]string(nil), s.subscribed...)
		s.routeMu.RUnlock()
		for _, tp := range topics {
			tp = strings.TrimSpace(tp)
			if tp == "" {
				continue
			}
			token := client.Unsubscribe(tp)
			token.Wait()
			if err := token.Error(); err != nil {
				if unsubErr == nil {
					unsubErr = fmt.Errorf("unsubscribe stale topic %s: %w", tp, err)
				}
				// do not return — memory cleanup must always execute
			}
		}
	}

	s.deviceIDMu.Lock()
	s.sessionGen++
	s.activeDeviceID = ""
	s.deviceIDLocked = false
	s.deviceIDMu.Unlock()

	s.clearSessionBoundRuntimeState()

	disconnectMQTTClient(client)
	s.lifecycleMu.Unlock()
	s.notifyHealthChanged()
	return unsubErr // caller logs this; in-memory state is already clean
}

func (s *Service) Health(_ context.Context) (HealthSnapshot, error) {
	activeID := s.currentDeviceID()
	s.deviceIDMu.RLock()
	locked := s.deviceIDLocked
	s.deviceIDMu.RUnlock()
	s.mu.RLock()
	lastFullSyncAt := s.lastFullSyncAt
	lastRespErr := s.lastRespErr
	startedAt := s.startedAt
	snapshot := s.snapshotLocked()
	s.mu.RUnlock()
	legacyNELs, legacyFound := s.getDeviceNELs(activeID)
	var uptime string
	if !startedAt.IsZero() {
		uptime = time.Since(startedAt).Truncate(time.Second).String()
	}
	return HealthSnapshot{
		BrokerConnected:   connected(s.currentMQTTClient()),
		ProtocolClientID:  s.currentMQTTClientID(),
		SessionGeneration: s.sessionGeneration(),
		Topic:             s.routeSnapshot().Topic,
		Uptime:            uptime,
		ActiveDeviceID:    activeID,
		DeviceIDLocked:    locked,
		LastFullSyncAt:    lastFullSyncAt,
		LastRespErr:       lastRespErr,
		Snapshot:          snapshot,
		LegacyNELFound:    legacyFound,
		LegacyNELs:        legacyNELs,
	}, nil
}

func (s *Service) Snapshot(_ context.Context) (DeviceSnapshot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshotLocked(), nil
}

func (s *Service) QueryNEL(ctx context.Context, sn string) ([]string, error) {
	sn = strings.TrimSpace(sn)
	if sn == "" {
		return nil, fmt.Errorf("missing sn")
	}
	nels, ok := s.getDeviceNELs(sn)
	if !ok {
		_ = s.requestAllDevicesWith(true)
		timeout := s.cfg.RequestTimeout
		if deadline, ok := ctx.Deadline(); ok {
			remaining := time.Until(deadline)
			if remaining > 0 && (timeout <= 0 || remaining < timeout) {
				timeout = remaining
			}
		}
		nels, ok = s.waitDevice(sn, timeout)
	}
	if !ok {
		return nil, fmt.Errorf("device not found: %s", sn)
	}
	return nels, nil
}

func (s *Service) QueryDevices(_ context.Context, force bool) (QueryDevicesResult, error) {
	prevVer, prevUpdated := s.versionAndUpdated()
	if err := s.requestAllDevicesWith(force); err != nil {
		return QueryDevicesResult{}, err
	}
	synced, waitMs := s.waitForFreshSnapshot(prevVer, prevUpdated, 1200*time.Millisecond)
	s.mu.RLock()
	defer s.mu.RUnlock()
	return QueryDevicesResult{
		Devices: copyMap(s.devices),
		Version: s.version,
		Stale:   !synced,
		Reason:  "timeout_wait_mqtt_resp",
		WaitMS:  waitMs,
	}, nil
}

func (s *Service) RegisterNEL(ctx context.Context, req RegisterNELRequest) error {
	reqSN := strings.TrimSpace(req.SN)
	reqDeviceID := strings.TrimSpace(req.DeviceID)
	sn := reqSN
	if sn == "" {
		sn = reqDeviceID
	}
	if sn == "" || len(req.NELs) == 0 {
		return fmt.Errorf("device_id/sn and nels required")
	}
	mqttID := sn
	if mqttID == "" {
		mqttID = strings.TrimSpace(req.CloudSN)
	}
	nels := normalizeNELs(req.NELs)
	if strings.TrimSpace(req.Topic) != "" || strings.TrimSpace(req.TopicType) != "" || strings.TrimSpace(req.Topictype) != "" || strings.TrimSpace(req.ExitTopic) != "" {
		topic, routeType, exitTopic := normalizeAccelerationRoute(req.Topic, firstNonEmpty(req.TopicType, req.Topictype), req.ExitTopic)
		s.updateRoute(topic, routeType, exitTopic)
	}
	if err := s.setRuntimeIdentity(ctx, mqttID); err != nil {
		return fmt.Errorf("prepare mqtt runtime identity: %w", err)
	}
	if err := s.publishNELUpdate(mqttID, nels); err != nil {
		return err
	}
	go s.verifyAndRetryPublish(mqttID, nels, s.sessionGeneration())
	return nil
}

func (s *Service) SetIdentity(ctx context.Context, req IdentityRequest) error {
	id := strings.TrimSpace(req.SN)
	if id == "" {
		id = strings.TrimSpace(req.DeviceID)
	}
	if id == "" {
		id = strings.TrimSpace(req.CloudSN)
	}
	if id == "" {
		return fmt.Errorf("device_id/sn/cloud_sn required")
	}
	hasRouteInput := strings.TrimSpace(req.Topic) != "" || strings.TrimSpace(req.TopicType) != "" || strings.TrimSpace(req.Topictype) != "" || strings.TrimSpace(req.ExitTopic) != ""
	topic, routeType, exitTopic := normalizeAccelerationRoute(req.Topic, firstNonEmpty(req.TopicType, req.Topictype), req.ExitTopic)
	if hasRouteInput {
		s.updateRoute(topic, routeType, exitTopic)
	}
	return s.setRuntimeIdentity(ctx, id)
}

func (s *Service) SubscribeDevice(_ context.Context, req SubscribeDeviceRequest) error {
	id := strings.TrimSpace(req.DeviceID)
	if id == "" {
		id = strings.TrimSpace(req.SN)
	}
	if id == "" {
		return fmt.Errorf("device_id/sn required")
	}
	s.routeMu.Lock()
	if s.extraDeviceSubs == nil {
		s.extraDeviceSubs = make(map[string]deviceSubscription)
	}
	s.extraDeviceSubs[id] = deviceSubscription{Role: routeRoleRemoteExit, Source: "subscribe-device"}
	s.routeMu.Unlock()
	client := s.currentMQTTClient()
	if connected(client) {
		_ = s.resubscribe(client)
		_ = s.requestAllDevicesWith(true)
	}
	return nil
}

func (s *Service) SubmitReturnPath(ctx context.Context, req ReturnPathRequest) error {
	deviceID := strings.TrimSpace(req.CloudSN)
	if deviceID == "" {
		deviceID = strings.TrimSpace(req.SN)
	}
	if deviceID == "" {
		deviceID = strings.TrimSpace(req.DeviceID)
	}
	if deviceID == "" || strings.TrimSpace(req.NEL) == "" || strings.TrimSpace(req.RouteLabel) == "" || strings.TrimSpace(req.TUNPrefix) == "" || req.TunnelID == 0 {
		return fmt.Errorf("device_id/sn/cloud_sn, nel, routeLabel, tunPrefix and tunnelId required")
	}
	if strings.TrimSpace(req.Topic) != "" || strings.TrimSpace(req.TopicType) != "" || strings.TrimSpace(req.Topictype) != "" || strings.TrimSpace(req.ExitTopic) != "" {
		topic, routeType, exitTopic := normalizeAccelerationRoute(req.Topic, firstNonEmpty(req.TopicType, req.Topictype), req.ExitTopic)
		s.updateRoute(topic, routeType, exitTopic)
	}
	if err := s.setRuntimeIdentity(ctx, deviceID); err != nil {
		return fmt.Errorf("prepare mqtt runtime identity: %w", err)
	}
	return s.publishReturnPathUpdate(req, "host_submit")
}

func (s *Service) publishNELUpdate(deviceID string, nels []string) error {
	route := canonicalAccelerationRoute()
	client := s.currentMQTTClient()
	if !connected(client) {
		warnf("MQTT not connected, queuing NEL update: deviceID=%s nels=%v", deviceID, nels)
		s.pendingNELMu.Lock()
		s.pendingNELs = append(s.pendingNELs, PendingNELUpdate{DeviceID: deviceID, NELs: normalizeNELs(nels)})
		s.pendingNELMu.Unlock()
		return nil
	}
	payload := map[string]any{
		"id":         deviceID,
		"topic":      route.Topic,
		"topicType":  route.TopicType,
		"exit_topic": route.ExitTopic,
		"client": map[string]any{
			"id":   deviceID,
			"nels": normalizeNELs(nels),
		},
	}
	raw, _ := json.Marshal(payload)
	msg := wireMessage{
		Type:    clientInfoUpdateReqTyp,
		Payload: base64.StdEncoding.EncodeToString(raw),
	}
	body, _ := json.Marshal(msg)
	topic := fmt.Sprintf("topics/%d/%s:%s/request", route.Slot, route.Topic, route.TopicType)

	debugf("publishing NEL update topic=%s deviceID=%s nels=%v payload=%s qos=2 retained=true", topic, deviceID, normalizeNELs(nels), string(body))

	token := client.Publish(topic, 2, true, body)
	token.Wait()

	if err := token.Error(); err != nil {
		warnf("failed to publish NEL update: deviceID=%s err=%v", deviceID, err)
		return err
	}

	infof("NEL update broker ack: deviceID=%s topic=%s", deviceID, topic)
	return nil
}

func (s *Service) replayPendingNELUpdates() {
	s.pendingNELMu.Lock()
	pending := make([]PendingNELUpdate, len(s.pendingNELs))
	copy(pending, s.pendingNELs)
	s.pendingNELs = nil
	s.pendingNELMu.Unlock()
	for _, one := range pending {
		_ = s.publishNELUpdate(one.DeviceID, one.NELs)
	}
}

func (s *Service) sessionGeneration() uint64 {
	s.deviceIDMu.RLock()
	defer s.deviceIDMu.RUnlock()
	return s.sessionGen
}

func (s *Service) isSessionGenerationCurrent(expected uint64, deviceID string) bool {
	s.deviceIDMu.RLock()
	defer s.deviceIDMu.RUnlock()
	return expected == s.sessionGen && strings.EqualFold(strings.TrimSpace(s.activeDeviceID), strings.TrimSpace(deviceID))
}

func (s *Service) verifyAndRetryPublish(deviceID string, nels []string, generation uint64) {
	retryIntervals := []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second, 60 * time.Second}
	for i, interval := range retryIntervals {
		time.Sleep(interval)
		if !s.isSessionGenerationCurrent(generation, deviceID) {
			infof("NEL verification discarded: stale generation=%d deviceID=%s", generation, deviceID)
			return
		}
		debugf("NEL verification #%d checking remote visibility deviceID=%s nels=%v", i+1, deviceID, nels)
		remoteNels, found := s.getConfirmedDeviceNELs(deviceID)
		if found && nelListsMatch(remoteNels, nels) {
			infof("NEL remote verification #%d passed: device confirmed in MQTT remote list deviceID=%s", i+1, deviceID)
			return
		}
		if !found {
			warnf("NEL verification #%d failed: device not found in remote list deviceID=%s, retrying publish", i+1, deviceID)
		} else {
			warnf("NEL verification #%d failed: NEL mismatch expected=%v got=%v deviceID=%s, retrying", i+1, nels, remoteNels, deviceID)
		}
		if !s.isSessionGenerationCurrent(generation, deviceID) {
			infof("NEL retry publish skipped: stale generation=%d deviceID=%s", generation, deviceID)
			return
		}
		if err := s.publishNELUpdate(deviceID, nels); err != nil {
			warnf("NEL retry publish #%d failed: deviceID=%s err=%v", i+1, deviceID, err)
		} else {
			infof("NEL retry publish #%d sent successfully deviceID=%s", i+1, deviceID)
		}
	}
	warnf("all NEL verifications failed after %d attempts deviceID=%s; remote may not have received updates", len(retryIntervals), deviceID)
}

func nelListsMatch(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	aMap := make(map[string]bool)
	for _, v := range a {
		aMap[v] = true
	}
	for _, v := range b {
		if !aMap[v] {
			return false
		}
	}
	return true
}

func connected(c mqtt.Client) bool {
	return c != nil && c.IsConnected()
}
