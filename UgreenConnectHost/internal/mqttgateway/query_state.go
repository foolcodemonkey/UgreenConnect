package mqttgateway

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
)

func (s *Service) requestAllDevices() error {
	return s.requestAllDevicesWith(false)
}

func (s *Service) requestAllDevicesWith(force bool) error {
	if !force && !s.rateLimiter.allow() {
		return fmt.Errorf("rate limited")
	}
	client := s.currentMQTTClient()
	if !connected(client) {
		return fmt.Errorf("mqtt not connected")
	}
	if !s.isDeviceIDLocked() || !s.hasActiveDeviceIdentity() {
		return fmt.Errorf("device identity not locked")
	}
	route := accelerationRouteFor(routeRoleRemoteExit)
	deviceID := s.currentDeviceID()
	req := map[string]any{
		"id":         deviceID,
		"topic":      route.Topic,
		"topicType":  route.TopicType,
		"exit_topic": route.ExitTopic,
		"ver":        s.currentRemoteExitVersion(),
	}
	raw, _ := json.Marshal(req)
	wm := wireMessage{
		Type:    clientsInfoReqType,
		Payload: base64.StdEncoding.EncodeToString(raw),
	}
	body, _ := json.Marshal(wm)

	reqTopic := fmt.Sprintf("topics/%d/%s:%s/request", route.Slot, route.Topic, route.TopicType)
	debugf("query devices sent id=%s topic=%s topicType=%s exitTopic=%s requestTopic=%s force=%t",
		deviceID, route.Topic, route.TopicType, route.ExitTopic, reqTopic, force)
	token := client.Publish(reqTopic, 1, false, body)
	token.Wait()
	if token.Error() != nil {
		return token.Error()
	}
	return nil
}

func (s *Service) setQueryInProgress(v bool) {
	s.queryMu.Lock()
	s.queryInProgress = v
	s.queryMu.Unlock()
}

func (s *Service) isQueryInProgress() bool {
	s.queryMu.RLock()
	defer s.queryMu.RUnlock()
	return s.queryInProgress
}
