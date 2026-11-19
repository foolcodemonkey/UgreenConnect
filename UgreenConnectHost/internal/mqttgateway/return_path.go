package mqttgateway

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

func (s *Service) publishReturnPathUpdate(req ReturnPathRequest, source string) error {
	client := s.currentMQTTClient()
	deviceID := resolveReturnPathDeviceID(req)
	if deviceID == "" {
		return errors.New("empty device id for return path update")
	}
	route := accelerationRouteFor(routeRoleLocalEC)
	topic := "topics/" + itoa(route.Slot) + "/" + route.Topic + ":" + route.TopicType + "/request"
	s.rememberReturnPath(req, func(state *ReturnPathState) {
		if state.ReceivedAt.IsZero() {
			state.ReceivedAt = time.Now()
		}
		state.Request = req
		state.LastPublishAt = time.Now()
		state.LastTopic = topic
		state.LastSource = strings.TrimSpace(source)
		state.PublishAttempts++
		state.MQTTConnected = connected(client)
		if source == "replay_on_connect" {
			state.LastReplayAt = state.LastPublishAt
		}
	})
	if !connected(client) {
		msg := "mqtt not connected"
		warnf("MQTT not connected, storing return-path update: deviceID=%s tunPrefix=%s routeLabel=%s tunnelId=%d source=%s",
			deviceID, strings.TrimSpace(req.TUNPrefix), strings.TrimSpace(req.RouteLabel), req.TunnelID, strings.TrimSpace(source))
		s.rememberReturnPath(req, func(state *ReturnPathState) {
			state.LastError = msg
			state.MQTTConnected = false
		})
		return nil
	}
	payload := map[string]any{
		"id":         deviceID,
		"topic":      route.Topic,
		"topicType":  route.TopicType,
		"exit_topic": route.ExitTopic,
		"return_path": map[string]any{
			"deviceId":     deviceID,
			"nel":          strings.TrimSpace(req.NEL),
			"routeLabel":   strings.TrimSpace(req.RouteLabel),
			"tunPrefix":    strings.TrimSpace(req.TUNPrefix),
			"tunnelId":     req.TunnelID,
			"segment":      req.Segment,
			"isAccReverse": true,
		},
	}
	raw, _ := json.Marshal(payload)
	msg := wireMessage{
		Type:    returnPathUpdateReqTyp,
		Payload: base64.StdEncoding.EncodeToString(raw),
	}
	body, _ := json.Marshal(msg)
	debugf("publishing return-path update topic=%s deviceID=%s nel=%s routeLabel=%s tunPrefix=%s tunnelID=%d source=%s payload=%s qos=2 retained=true",
		topic, deviceID, strings.TrimSpace(req.NEL), strings.TrimSpace(req.RouteLabel), strings.TrimSpace(req.TUNPrefix), req.TunnelID, strings.TrimSpace(source), string(body))
	token := client.Publish(topic, 2, true, body)
	token.Wait()
	if err := token.Error(); err != nil {
		s.rememberReturnPath(req, func(state *ReturnPathState) {
			state.LastError = err.Error()
			state.MQTTConnected = connected(s.currentMQTTClient())
		})
		warnf("failed to publish return-path update: deviceID=%s tunnelID=%d err=%v", deviceID, req.TunnelID, err)
		return err
	}
	s.rememberReturnPath(req, func(state *ReturnPathState) {
		state.LastError = ""
		state.LastSuccessAt = time.Now()
		state.MQTTConnected = true
	})
	infof("return-path update published successfully: deviceID=%s tunnelId=%d source=%s attempts=%d",
		deviceID, req.TunnelID, strings.TrimSpace(source), s.returnPathPublishAttempts(deviceID))
	return nil
}

func (s *Service) storeReturnPath(req ReturnPathRequest) {
	s.rememberReturnPath(req, func(state *ReturnPathState) {
		if state.ReceivedAt.IsZero() {
			state.ReceivedAt = time.Now()
		}
		state.Request = req
	})
}

func resolveReturnPathDeviceID(req ReturnPathRequest) string {
	deviceID := strings.TrimSpace(req.CloudSN)
	if deviceID == "" {
		deviceID = strings.TrimSpace(req.SN)
	}
	if deviceID == "" {
		deviceID = strings.TrimSpace(req.DeviceID)
	}
	if deviceID == "" {
		return ""
	}
	return deviceID
}

func (s *Service) rememberReturnPath(req ReturnPathRequest, update func(*ReturnPathState)) {
	deviceID := resolveReturnPathDeviceID(req)
	if deviceID == "" {
		return
	}
	s.returnPathMu.Lock()
	state := s.returnPaths[deviceID]
	if state.ReceivedAt.IsZero() {
		state.ReceivedAt = time.Now()
	}
	if state.Request == (ReturnPathRequest{}) {
		state.Request = req
	}
	update(&state)
	s.returnPaths[deviceID] = state
	s.returnPathMu.Unlock()
}

func (s *Service) returnPathSnapshot(deviceID string) []ReturnPathState {
	filter := strings.TrimSpace(deviceID)
	s.returnPathMu.RLock()
	out := make([]ReturnPathState, 0, len(s.returnPaths))
	for id, state := range s.returnPaths {
		if filter != "" && !strings.EqualFold(filter, id) {
			continue
		}
		out = append(out, state)
	}
	s.returnPathMu.RUnlock()
	return out
}

func (s *Service) returnPathPublishAttempts(deviceID string) int {
	s.returnPathMu.RLock()
	defer s.returnPathMu.RUnlock()
	return s.returnPaths[strings.TrimSpace(deviceID)].PublishAttempts
}

func (s *Service) replayStoredReturnPathUpdates() {
	s.returnPathMu.RLock()
	pending := make([]ReturnPathRequest, 0, len(s.returnPaths))
	for _, one := range s.returnPaths {
		pending = append(pending, one.Request)
	}
	s.returnPathMu.RUnlock()
	for _, one := range pending {
		_ = s.publishReturnPathUpdate(one, "replay_on_connect")
	}
}
