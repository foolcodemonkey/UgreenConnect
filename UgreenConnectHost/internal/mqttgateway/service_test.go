package mqttgateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

type stubMQTTToken struct{}

func (stubMQTTToken) Wait() bool                     { return true }
func (stubMQTTToken) WaitTimeout(time.Duration) bool { return true }
func (stubMQTTToken) Done() <-chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}
func (stubMQTTToken) Error() error { return nil }

type stubMQTTClient struct {
	connected       bool
	connectCount    int
	disconnectCount int
	published       []publishedMessage
	subscribed      []string
}

type publishedMessage struct {
	topic    string
	qos      byte
	retained bool
	payload  []byte
}

func (s *stubMQTTClient) IsConnected() bool      { return s.connected }
func (s *stubMQTTClient) IsConnectionOpen() bool { return s.connected }
func (s *stubMQTTClient) Connect() mqtt.Token {
	s.connectCount++
	s.connected = true
	return stubMQTTToken{}
}
func (s *stubMQTTClient) Disconnect(uint) {
	s.disconnectCount++
	s.connected = false
}
func (s *stubMQTTClient) Publish(topic string, qos byte, retained bool, payload interface{}) mqtt.Token {
	var body []byte
	switch v := payload.(type) {
	case []byte:
		body = append([]byte(nil), v...)
	case string:
		body = []byte(v)
	default:
		body = []byte(fmt.Sprint(v))
	}
	s.published = append(s.published, publishedMessage{
		topic:    topic,
		qos:      qos,
		retained: retained,
		payload:  body,
	})
	return stubMQTTToken{}
}
func (s *stubMQTTClient) Subscribe(topic string, _ byte, _ mqtt.MessageHandler) mqtt.Token {
	s.subscribed = append(s.subscribed, topic)
	return stubMQTTToken{}
}
func (s *stubMQTTClient) SubscribeMultiple(map[string]byte, mqtt.MessageHandler) mqtt.Token {
	return stubMQTTToken{}
}
func (s *stubMQTTClient) Unsubscribe(...string) mqtt.Token     { return stubMQTTToken{} }
func (s *stubMQTTClient) AddRoute(string, mqtt.MessageHandler) {}
func (s *stubMQTTClient) OptionsReader() mqtt.ClientOptionsReader {
	return mqtt.NewOptionsReader(mqtt.NewClientOptions())
}

func newTestService(mqttClient *stubMQTTClient) *Service {
	var client mqtt.Client
	if mqttClient != nil {
		client = mqttClient
	}
	return &Service{
		mqtt:             client,
		devices:          make(map[string][]string),
		confirmedDevices: make(map[string][]string),
		notifyCh:         make(chan struct{}, 1),
		extraDeviceSubs:  make(map[string]deviceSubscription),
		returnPaths:      make(map[string]ReturnPathState),
		pendingEvents:    make(map[string]PendingEvent),
		rateLimiter:      &queryRateLimiter{max: 10, window: time.Second},
	}
}

func TestServiceDefersMQTTClientUntilRuntimeIdentity(t *testing.T) {
	s, err := New(Config{
		BrokerURL:       "tcp://127.0.0.1:1883",
		Topic:           accelerationDeviceTopic,
		TopicType:       accelerationTopicType,
		ExitTopic:       accelerationExitTopic,
		AutoRefresh:     20 * time.Second,
		MQTTKeepAlive:   30 * time.Second,
		MQTTPingTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("New returned error: %v", err)
	}

	var created []*stubMQTTClient
	var clientIDs []string
	s.clientFactory = func(opts *mqtt.ClientOptions) mqtt.Client {
		clientIDs = append(clientIDs, opts.ClientID)
		client := &stubMQTTClient{}
		created = append(created, client)
		return client
	}

	if s.currentMQTTClient() != nil {
		t.Fatal("expected no MQTT client before runtime identity")
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("Start returned error while waiting for identity: %v", err)
	}
	if len(created) != 0 {
		t.Fatalf("expected Start to wait for identity, created=%d", len(created))
	}

	first := IdentityRequest{SN: "device-a"}
	if err := s.SetIdentity(context.Background(), first); err != nil {
		t.Fatalf("SetIdentity(device-a) returned error: %v", err)
	}
	if len(created) != 1 || created[0].connectCount != 1 {
		t.Fatalf("expected one connected MQTT client, created=%d connects=%d", len(created), created[0].connectCount)
	}
	if clientIDs[0] != "device-a_jsEc_js" {
		t.Fatalf("unexpected first MQTT client id: %q", clientIDs[0])
	}

	if err := s.SetIdentity(context.Background(), first); err != nil {
		t.Fatalf("repeated SetIdentity(device-a) returned error: %v", err)
	}
	if len(created) != 1 {
		t.Fatalf("same identity must reuse MQTT client, created=%d", len(created))
	}

	s.devices["old-device"] = []string{"22.53.0"}
	s.confirmedDevices["old-device"] = []string{"22.53.0"}
	s.extraDeviceSubs["old-exit"] = deviceSubscription{Role: routeRoleRemoteExit, Source: "old-session"}
	s.pendingNELs = []PendingNELUpdate{{DeviceID: "device-a", NELs: []string{"22.53.0"}}}
	s.returnPaths["device-a"] = ReturnPathState{Request: ReturnPathRequest{DeviceID: "device-a"}}
	s.pendingEvents["old-event"] = PendingEvent{Action: "query_devices"}

	if err := s.SetIdentity(context.Background(), IdentityRequest{SN: "device-b"}); err != nil {
		t.Fatalf("SetIdentity(device-b) returned error: %v", err)
	}
	if created[0].disconnectCount != 1 {
		t.Fatalf("identity rotation must disconnect old MQTT client, disconnects=%d", created[0].disconnectCount)
	}
	if len(created) != 2 || created[1].connectCount != 1 {
		t.Fatalf("expected a new connected MQTT client after rotation, created=%d", len(created))
	}
	if clientIDs[1] != "device-b_jsEc_js" {
		t.Fatalf("unexpected rotated MQTT client id: %q", clientIDs[1])
	}
	if len(s.devices) != 0 || len(s.confirmedDevices) != 0 || len(s.extraDeviceSubs) != 0 || len(s.pendingNELs) != 0 || len(s.returnPaths) != 0 || len(s.pendingEvents) != 0 {
		t.Fatalf("identity rotation retained stale session state")
	}
	health, err := s.Health(context.Background())
	if err != nil {
		t.Fatalf("Health returned error: %v", err)
	}
	if health.ProtocolClientID != "device-b_jsEc_js" || health.SessionGeneration == 0 {
		t.Fatalf("expected dynamic identity diagnostics, health=%+v", health)
	}
}

func TestResetSessionStateDisconnectsIdentityBoundMQTTClient(t *testing.T) {
	s, err := New(Config{
		BrokerURL:       "tcp://127.0.0.1:1883",
		Topic:           accelerationDeviceTopic,
		TopicType:       accelerationTopicType,
		ExitTopic:       accelerationExitTopic,
		AutoRefresh:     20 * time.Second,
		MQTTKeepAlive:   30 * time.Second,
		MQTTPingTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("New returned error: %v", err)
	}

	client := &stubMQTTClient{}
	s.clientFactory = func(*mqtt.ClientOptions) mqtt.Client { return client }
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("Start returned error: %v", err)
	}
	if err := s.SetIdentity(context.Background(), IdentityRequest{SN: "device-a"}); err != nil {
		t.Fatalf("SetIdentity returned error: %v", err)
	}

	if err := s.ResetSessionState(context.Background()); err != nil {
		t.Fatalf("ResetSessionState returned error: %v", err)
	}
	if client.disconnectCount != 1 {
		t.Fatalf("expected reset to disconnect identity-bound client, disconnects=%d", client.disconnectCount)
	}
	if s.currentMQTTClient() != nil {
		t.Fatal("expected reset to remove identity-bound MQTT client")
	}
	if s.currentDeviceID() != "" || s.isDeviceIDLocked() {
		t.Fatalf("expected neutral identity after reset, id=%q locked=%t", s.currentDeviceID(), s.isDeviceIDLocked())
	}
}

func TestHealthObserverTracksMQTTLifecycle(t *testing.T) {
	s, err := New(Config{
		BrokerURL:       "tcp://127.0.0.1:1883",
		Topic:           accelerationDeviceTopic,
		TopicType:       accelerationTopicType,
		ExitTopic:       accelerationExitTopic,
		AutoRefresh:     20 * time.Second,
		MQTTKeepAlive:   30 * time.Second,
		MQTTPingTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("New returned error: %v", err)
	}

	client := &stubMQTTClient{}
	var options *mqtt.ClientOptions
	s.clientFactory = func(opts *mqtt.ClientOptions) mqtt.Client {
		options = opts
		return client
	}
	var snapshots []HealthSnapshot
	s.SetHealthObserver(func(snapshot HealthSnapshot) {
		snapshots = append(snapshots, snapshot)
	})

	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("Start returned error: %v", err)
	}
	if len(snapshots) == 0 || snapshots[len(snapshots)-1].BrokerConnected {
		t.Fatalf("expected waiting-identity health, snapshots=%+v", snapshots)
	}
	if err := s.SetIdentity(context.Background(), IdentityRequest{SN: "device-a"}); err != nil {
		t.Fatalf("SetIdentity returned error: %v", err)
	}
	if options == nil {
		t.Fatal("expected MQTT client options after identity sync")
	}

	options.OnConnect(client)
	last := snapshots[len(snapshots)-1]
	if !last.BrokerConnected || last.ProtocolClientID != "device-a_jsEc_js" {
		t.Fatalf("expected connected dynamic identity health, got %+v", last)
	}

	client.connected = false
	options.OnConnectionLost(client, errors.New("EOF"))
	last = snapshots[len(snapshots)-1]
	if last.BrokerConnected {
		t.Fatalf("expected connection-lost health, got %+v", last)
	}

	if err := s.ResetSessionState(context.Background()); err != nil {
		t.Fatalf("ResetSessionState returned error: %v", err)
	}
	last = snapshots[len(snapshots)-1]
	if last.BrokerConnected || last.ProtocolClientID != "" || last.ActiveDeviceID != "" {
		t.Fatalf("expected neutral reset health, got %+v", last)
	}
}

func TestResetSessionStateClearsSessionBoundRuntimeState(t *testing.T) {
	s := newTestService(nil)
	s.cfg = Config{
		Topic:     "baseline-topic",
		TopicType: "js",
		ExitTopic: "jsExit",
	}
	s.devices["old-device"] = []string{"22.53.0"}
	s.confirmedDevices["old-device"] = []string{"22.53.0"}
	s.version = 7
	s.remoteExitVersion = 5
	s.updated = time.Now()
	s.lastFullSyncAt = time.Now()
	s.lastRespErr = "old error"
	s.routeTopic = "dynamic-topic"
	s.routeType = "zw"
	s.exitTopic = "dynamic-exit"
	s.serverSlot = 99
	s.subscribed = []string{
		"devices/old-device_dynamic-topic_zw/message",
		"topics/99/dynamic-topic:zw/response",
	}
	s.extraDeviceSubs = map[string]deviceSubscription{
		"old-extra": {Role: routeRoleRemoteExit, Source: "test"},
	}
	s.activeDeviceID = "old-device"
	s.deviceIDLocked = true
	s.pendingNELs = []PendingNELUpdate{
		{DeviceID: "old-device", NELs: []string{"22.53.0"}},
	}
	s.returnPaths = map[string]ReturnPathState{
		"old-device": {Request: ReturnPathRequest{DeviceID: "old-device"}, LastPublishAt: time.Now()},
	}
	s.pendingEvents = map[string]PendingEvent{
		"evt": {Action: "query_devices", LastSent: time.Now(), Attempts: 1},
	}

	if err := s.ResetSessionState(context.Background()); err != nil {
		t.Fatalf("ResetSessionState returned error: %v", err)
	}

	if s.currentDeviceID() != "" {
		t.Fatalf("expected no active device id after reset, got %q", s.currentDeviceID())
	}
	if s.isDeviceIDLocked() {
		t.Fatal("expected device id lock to be cleared")
	}
	if s.routeTopic != accelerationDeviceTopic || s.routeType != accelerationTopicType || s.exitTopic != accelerationExitTopic {
		t.Fatalf("expected route state to reset to baseline, got topic=%q type=%q exit=%q", s.routeTopic, s.routeType, s.exitTopic)
	}
	if s.serverSlot != accelerationServerSlot {
		t.Fatalf("expected server slot to be recalculated, got %d", s.serverSlot)
	}
	if len(s.subscribed) != 0 || len(s.extraDeviceSubs) != 0 {
		t.Fatalf("expected subscriptions to be cleared, got subscribed=%v extra=%v", s.subscribed, s.extraDeviceSubs)
	}
	if len(s.devices) != 0 || len(s.confirmedDevices) != 0 || s.version != 0 || !s.updated.IsZero() || !s.lastFullSyncAt.IsZero() || s.lastRespErr != "" {
		t.Fatalf("expected cached device snapshot state to be cleared")
	}
	if s.remoteExitVersion != 0 {
		t.Fatalf("expected remote exit version to be cleared, got %d", s.remoteExitVersion)
	}
	if len(s.pendingNELs) != 0 || len(s.returnPaths) != 0 || len(s.pendingEvents) != 0 {
		t.Fatalf("expected pending session state to be cleared")
	}
}

func TestAccelerationRoutesUseFixedBusinessServerSlot(t *testing.T) {
	local := accelerationRouteFor(routeRoleLocalEC)
	if local.Slot != 1 {
		t.Fatalf("expected local acceleration route slot 1, got %d", local.Slot)
	}

	remote := accelerationRouteFor(routeRoleRemoteExit)
	if remote.Slot != 1 {
		t.Fatalf("expected remote acceleration route slot 1, got %d", remote.Slot)
	}
}

func TestHandleClientsInfoRespDoesNotInferDeviceIDWithoutActiveIdentity(t *testing.T) {
	s := newTestService(nil)

	payload, err := json.Marshal(clientsInfoResp{
		Version: 3,
		Clients: []struct {
			ID   string   `json:"id"`
			NELs []string `json:"nels"`
		}{
			{ID: "0080ab0e7608e4c2cc1a759ed0569fa7", NELs: []string{"22.53.0"}},
		},
	})
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}

	s.handleClientsInfoResp(routeRoleLocalEC, base64.StdEncoding.EncodeToString(payload))

	if s.currentDeviceID() != "" {
		t.Fatalf("expected no inferred active device id, got %q", s.currentDeviceID())
	}
	if _, ok := s.getDeviceNELs("0080ab0e7608e4c2cc1a759ed0569fa7"); !ok {
		t.Fatal("expected device snapshot to still be updated")
	}
}

func TestRequestAllDevicesWithRequiresLockedIdentity(t *testing.T) {
	s := &Service{}

	if err := s.requestAllDevicesWith(true); err == nil || err.Error() != "mqtt not connected" {
		t.Fatalf("expected mqtt not connected before any query, got %v", err)
	}

	s.mqtt = &stubMQTTClient{connected: true}
	if err := s.requestAllDevicesWith(true); err == nil || err.Error() != "device identity not locked" {
		t.Fatalf("expected locked identity guard, got %v", err)
	}
}

func TestRegisterNELPublishesJsEcWithoutLocalSelfConfirmation(t *testing.T) {
	mqttClient := &stubMQTTClient{connected: true}
	s := newTestService(mqttClient)

	err := s.RegisterNEL(context.Background(), RegisterNELRequest{
		SN:   "cf1bc8608bc640e245980e809f23006a",
		NELs: []string{"22.62.0"},
	})
	if err != nil {
		t.Fatalf("RegisterNEL returned error: %v", err)
	}

	if len(mqttClient.published) == 0 {
		t.Fatal("expected NEL publish")
	}
	pub := mqttClient.published[len(mqttClient.published)-1]
	wantTopic := "topics/1/jsEc:js/request"
	if pub.topic != wantTopic {
		t.Fatalf("expected publish topic %q, got %q", wantTopic, pub.topic)
	}
	if _, ok := s.getDeviceNELs("cf1bc8608bc640e245980e809f23006a"); ok {
		t.Fatal("expected RegisterNEL not to self-confirm in local devices map")
	}
	if _, ok := s.getConfirmedDeviceNELs("cf1bc8608bc640e245980e809f23006a"); ok {
		t.Fatal("expected RegisterNEL not to write confirmed devices before MQTT response")
	}

	var wm wireMessage
	if err := json.Unmarshal(pub.payload, &wm); err != nil {
		t.Fatalf("decode published wire message: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(wm.Payload)
	if err != nil {
		t.Fatalf("decode published payload: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode published body: %v", err)
	}
	if body["topic"] != accelerationDeviceTopic || body["topicType"] != accelerationTopicType || body["exit_topic"] != accelerationExitTopic {
		t.Fatalf("unexpected route payload: %v", body)
	}
}

func TestRequestAllDevicesUsesJsExitRequestTopic(t *testing.T) {
	mqttClient := &stubMQTTClient{connected: true}
	s := newTestService(mqttClient)
	s.activeDeviceID = "cf1bc8608bc640e245980e809f23006a"
	s.deviceIDLocked = true

	if err := s.requestAllDevicesWith(true); err != nil {
		t.Fatalf("requestAllDevicesWith returned error: %v", err)
	}
	if len(mqttClient.published) != 1 {
		t.Fatalf("expected one query publish, got %d", len(mqttClient.published))
	}
	wantTopic := "topics/1/jsExit:js/request"
	if mqttClient.published[0].topic != wantTopic {
		t.Fatalf("expected query topic %q, got %q", wantTopic, mqttClient.published[0].topic)
	}

	var wm wireMessage
	if err := json.Unmarshal(mqttClient.published[0].payload, &wm); err != nil {
		t.Fatalf("decode query wire message: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(wm.Payload)
	if err != nil {
		t.Fatalf("decode query payload: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode query body: %v", err)
	}
	if body["topic"] != accelerationExitDeviceTopic || body["topicType"] != accelerationTopicType || body["exit_topic"] != accelerationExitTopic {
		t.Fatalf("expected query payload to use remote-exit route, got %v", body)
	}
	if body["ver"] != float64(0) {
		t.Fatalf("expected first remote-exit query to use independent version 0, got %v", body["ver"])
	}
}

func TestRequestAllDevicesUsesRemoteExitVersion(t *testing.T) {
	mqttClient := &stubMQTTClient{connected: true}
	s := newTestService(mqttClient)
	s.activeDeviceID = "cf1bc8608bc640e245980e809f23006a"
	s.deviceIDLocked = true
	s.version = 42
	s.remoteExitVersion = 7

	if err := s.requestAllDevicesWith(true); err != nil {
		t.Fatalf("requestAllDevicesWith returned error: %v", err)
	}

	var wm wireMessage
	if err := json.Unmarshal(mqttClient.published[0].payload, &wm); err != nil {
		t.Fatalf("decode query wire message: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(wm.Payload)
	if err != nil {
		t.Fatalf("decode query payload: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode query body: %v", err)
	}
	if body["ver"] != float64(7) {
		t.Fatalf("expected query to use remote-exit version 7 instead of global version 42, got %v", body["ver"])
	}
}

func TestQueryNELForRemoteSNUsesJsExitQuery(t *testing.T) {
	mqttClient := &stubMQTTClient{connected: true}
	s := newTestService(mqttClient)
	s.cfg.RequestTimeout = time.Millisecond
	s.activeDeviceID = "cf1bc8608bc640e245980e809f23006a"
	s.deviceIDLocked = true

	_, err := s.QueryNEL(context.Background(), "0080ab0e7608e4c2cc1a759ed0569fa7")
	if err == nil {
		t.Fatal("expected QueryNEL to time out without a remote response")
	}
	if len(mqttClient.published) == 0 {
		t.Fatal("expected remote-exit query publish")
	}
	wantTopic := "topics/1/jsExit:js/request"
	if mqttClient.published[0].topic != wantTopic {
		t.Fatalf("expected remote-exit QueryNEL topic %q, got %q", wantTopic, mqttClient.published[0].topic)
	}
}

func TestResubscribeIncludesLocalAndRemoteRoleTopics(t *testing.T) {
	mqttClient := &stubMQTTClient{connected: true}
	s := newTestService(mqttClient)
	s.activeDeviceID = "cf1bc8608bc640e245980e809f23006a"
	s.deviceIDLocked = true
	remoteSN := "0080ab0e7608e4c2cc1a759ed0569fa7"
	s.extraDeviceSubs[remoteSN] = deviceSubscription{Role: routeRoleRemoteExit, Source: "test"}

	if err := s.resubscribe(mqttClient); err != nil {
		t.Fatalf("resubscribe returned error: %v", err)
	}

	wantDevice := "devices/cf1bc8608bc640e245980e809f23006a_jsEc_js/message"
	wantResponse := "topics/1/jsEc:js/response"
	wantGlobal := "topics/jsEc:js"
	wantLocalExitDevice := "devices/cf1bc8608bc640e245980e809f23006a_jsExit_js/message"
	wantLocalExitResponse := "topics/1/jsExit:js/response"
	wantRemoteDevice := "devices/" + remoteSN + "_jsExit_js/message"
	wantRemoteResponse := "topics/1/jsExit:js/response"
	wantRemoteGlobal := "topics/jsExit:js"
	for _, want := range []string{wantDevice, wantResponse, wantGlobal, wantLocalExitDevice, wantLocalExitResponse, wantRemoteDevice, wantRemoteResponse, wantRemoteGlobal} {
		found := false
		for _, got := range mqttClient.subscribed {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected subscription %q in %v", want, mqttClient.subscribed)
		}
	}
	for _, got := range mqttClient.subscribed {
		if got == "devices/"+remoteSN+"_jsEc_js/message" {
			t.Fatalf("remote device subscribed on local topic %q in %v", got, mqttClient.subscribed)
		}
	}
}

func TestClientInfoUpdateReqDoesNotConfirmNEL(t *testing.T) {
	s := newTestService(nil)

	raw, err := json.Marshal(map[string]any{
		"id":        "cf1bc8608bc640e245980e809f23006a",
		"topic":     accelerationDeviceTopic,
		"topicType": accelerationTopicType,
		"client": map[string]any{
			"id":   "cf1bc8608bc640e245980e809f23006a",
			"nels": []string{"22.62.0"},
		},
	})
	if err != nil {
		t.Fatalf("marshal client info update: %v", err)
	}

	s.handleClientInfoUpdateReq(routeRoleLocalEC, base64.StdEncoding.EncodeToString(raw))

	if _, ok := s.getDeviceNELs("cf1bc8608bc640e245980e809f23006a"); !ok {
		t.Fatal("expected local devices map to update from client info update")
	}
	if _, ok := s.getConfirmedDeviceNELs("cf1bc8608bc640e245980e809f23006a"); ok {
		t.Fatal("expected client info update not to count as remote confirmation")
	}
}

func TestClientsInfoRespConfirmsNEL(t *testing.T) {
	s := newTestService(nil)

	payload, err := json.Marshal(clientsInfoResp{
		Version: 3,
		Clients: []struct {
			ID   string   `json:"id"`
			NELs []string `json:"nels"`
		}{
			{ID: "cf1bc8608bc640e245980e809f23006a", NELs: []string{"22.62.0"}},
		},
	})
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}

	s.handleClientsInfoResp(routeRoleLocalEC, base64.StdEncoding.EncodeToString(payload))

	nels, ok := s.getConfirmedDeviceNELs("cf1bc8608bc640e245980e809f23006a")
	if !ok || !nelListsMatch(nels, []string{"22.62.0"}) {
		t.Fatalf("expected confirmed NEL from clients response, got nels=%v ok=%t", nels, ok)
	}
}

func TestRemoteExitClientsInfoRespMergesWithoutReplacingCanonicalStore(t *testing.T) {
	s := newTestService(nil)

	localPayload, _ := json.Marshal(clientsInfoResp{
		Version: 1,
		Clients: []struct {
			ID   string   `json:"id"`
			NELs []string `json:"nels"`
		}{
			{ID: "local-device", NELs: []string{"22.53.0"}},
			{ID: "remote-exit", NELs: []string{"19.13.0"}},
		},
	})
	remotePayload, _ := json.Marshal(clientsInfoResp{
		Version: 2,
		Clients: []struct {
			ID   string   `json:"id"`
			NELs []string `json:"nels"`
		}{{ID: "remote-exit", NELs: []string{"19.13.1"}}},
	})

	s.handleClientsInfoResp(routeRoleLocalEC, base64.StdEncoding.EncodeToString(localPayload))
	s.handleClientsInfoResp(routeRoleRemoteExit, base64.StdEncoding.EncodeToString(remotePayload))

	localNELs, localOK := s.getConfirmedDeviceNELs("local-device")
	remoteNELs, remoteOK := s.getConfirmedDeviceNELs("remote-exit")
	if !localOK || !nelListsMatch(localNELs, []string{"22.53.0"}) {
		t.Fatalf("local confirmation was overwritten, got nels=%v ok=%t", localNELs, localOK)
	}
	if !remoteOK || !nelListsMatch(remoteNELs, []string{"19.13.1"}) {
		t.Fatalf("remote confirmation missing, got nels=%v ok=%t", remoteNELs, remoteOK)
	}
}

func TestCanonicalClientsInfoRespReplacesSharedStore(t *testing.T) {
	s := newTestService(nil)

	remotePayload, _ := json.Marshal(clientsInfoResp{
		Version: 1,
		Clients: []struct {
			ID   string   `json:"id"`
			NELs []string `json:"nels"`
		}{{ID: "remote-exit", NELs: []string{"19.13.0"}}},
	})
	localPayload, _ := json.Marshal(clientsInfoResp{
		Version: 2,
		Clients: []struct {
			ID   string   `json:"id"`
			NELs []string `json:"nels"`
		}{{ID: "local-device", NELs: []string{"22.53.0"}}},
	})

	s.handleClientsInfoResp(routeRoleRemoteExit, base64.StdEncoding.EncodeToString(remotePayload))
	s.handleClientsInfoResp(routeRoleLocalEC, base64.StdEncoding.EncodeToString(localPayload))

	if _, remoteOK := s.getDeviceNELs("remote-exit"); remoteOK {
		t.Fatal("canonical full refresh should replace stale remote-only entry")
	}
	localNELs, localOK := s.getDeviceNELs("local-device")
	if !localOK || !nelListsMatch(localNELs, []string{"22.53.0"}) {
		t.Fatalf("local data missing, got nels=%v ok=%t", localNELs, localOK)
	}
}

func TestSessionGenerationGuardRejectsStaleNELVerification(t *testing.T) {
	s := &Service{
		activeDeviceID: "new-device",
		deviceIDLocked: true,
		sessionGen:     2,
	}

	if s.isSessionGenerationCurrent(1, "old-device") {
		t.Fatalf("expected stale generation to be rejected")
	}
	if !s.isSessionGenerationCurrent(2, "new-device") {
		t.Fatalf("expected matching generation and device to be accepted")
	}
}
