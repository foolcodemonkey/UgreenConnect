package mqttgateway

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

func (s *Service) refreshLoop() {
	tk := time.NewTicker(s.cfg.AutoRefresh)
	defer tk.Stop()
	for range tk.C {
		_ = s.requestAllDevices()
	}
}

func (s *Service) resubscribe(c mqtt.Client) error {
	if c == nil || s.currentMQTTClient() != c {
		return nil
	}
	s.routeMu.RLock()
	previousTopics := append([]string(nil), s.subscribed...)
	extraDeviceSubs := make(map[string]deviceSubscription, len(s.extraDeviceSubs))
	for id, sub := range s.extraDeviceSubs {
		extraDeviceSubs[id] = sub
	}
	s.routeMu.RUnlock()
	deviceID := s.currentDeviceID()
	hasLockedDevice := s.isDeviceIDLocked() && strings.TrimSpace(deviceID) != ""
	localRoute := accelerationRouteFor(routeRoleLocalEC)
	remoteRoute := accelerationRouteFor(routeRoleRemoteExit)
	for _, tp := range previousTopics {
		token := c.Unsubscribe(tp)
		token.Wait()
	}
	topics := []string{}
	if hasLockedDevice {
		identity, err := BuildMQTTIdentity(deviceID, localRoute)
		if err != nil {
			return err
		}
		topics = append(topics, identity.LocalDeviceTopic)
		topics = append(topics, "topics/"+itoa(localRoute.Slot)+"/"+localRoute.Topic+":"+localRoute.TopicType+"/response")
		topics = append(topics, identity.RemoteExitDeviceTopic)
		topics = append(topics, "topics/"+itoa(remoteRoute.Slot)+"/"+remoteRoute.Topic+":"+remoteRoute.TopicType+"/response")
	} else {
		topics = append(topics, "topics/"+itoa(localRoute.Slot)+"/"+localRoute.Topic+":"+localRoute.TopicType+"/response")
		topics = append(topics, "topics/"+itoa(remoteRoute.Slot)+"/"+remoteRoute.Topic+":"+remoteRoute.TopicType+"/response")
	}
	if hasLockedDevice {
		for extraID, sub := range extraDeviceSubs {
			extraID = strings.TrimSpace(extraID)
			if extraID == "" || strings.EqualFold(extraID, deviceID) {
				continue
			}
			route := accelerationRouteFor(sub.Role)
			topics = append(topics, deviceMessageTopic(extraID, route))
			topics = append(topics, "topics/"+itoa(route.Slot)+"/"+route.Topic+":"+route.TopicType+"/response")
		}
	}
	topics = append(topics, "topics/"+localRoute.Topic+":"+localRoute.TopicType)
	topics = append(topics, "topics/"+remoteRoute.Topic+":"+remoteRoute.TopicType)
	seen := make(map[string]struct{}, len(topics))
	finalTopics := make([]string, 0, len(topics))
	for _, tp := range topics {
		tp = strings.TrimSpace(tp)
		if tp == "" {
			continue
		}
		if _, ok := seen[tp]; ok {
			continue
		}
		seen[tp] = struct{}{}
		finalTopics = append(finalTopics, tp)
	}
	for _, tp := range finalTopics {
		token := c.Subscribe(tp, 1, s.onMessage)
		token.Wait()
		if token.Error() != nil {
			return token.Error()
		}
		debugf("subscribed topic=%s", tp)
	}
	if s.currentMQTTClient() != c {
		return nil
	}
	s.routeMu.Lock()
	s.subscribed = finalTopics
	s.routeMu.Unlock()
	return nil
}

func (s *Service) onMessage(client mqtt.Client, msg mqtt.Message) {
	if client == nil || s.currentMQTTClient() != client {
		debugf("ignore mqtt message from stale client topic=%s", msg.Topic())
		return
	}
	debugf("message received topic=%s bytes=%d", msg.Topic(), len(msg.Payload()))
	role := roleFromMQTTTopic(msg.Topic())
	var wm wireMessage
	if err := json.Unmarshal(msg.Payload(), &wm); err != nil {
		warnf("decode wire message failed topic=%s err=%v", msg.Topic(), err)
		return
	}
	debugf("message decoded topic=%s type=%d", msg.Topic(), wm.Type)
	switch wm.Type {
	case clientsInfoRespType:
		s.handleClientsInfoResp(role, wm.Payload)
	case topicMsgType:
		s.handleTopicMsg(role, wm.Payload)
	case clientInfoUpdateReqTyp:
		s.handleClientInfoUpdateReq(role, wm.Payload)
	case returnPathUpdateReqTyp:
		s.logReturnPathUpdateMsg(role, msg.Topic(), wm.Payload)
	default:
	}
}

func (s *Service) logReturnPathUpdateMsg(role mqttRouteRole, topic string, payloadBase64 string) {
	raw, err := base64.StdEncoding.DecodeString(payloadBase64)
	if err != nil {
		warnf("decode type=8 message base64 failed role=%s topic=%s err=%v payloadLen=%d", role, topic, err, len(payloadBase64))
		return
	}
	debugf("type=8 message payload role=%s topic=%s rawBytes=%d payload=%s", role, topic, len(raw), truncateLogPayload(string(raw), 4096))
}

func truncateLogPayload(s string, limit int) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	return s[:limit] + "...<truncated>"
}

func (s *Service) handleClientsInfoResp(role mqttRouteRole, payloadBase64 string) {
	raw, err := base64.StdEncoding.DecodeString(payloadBase64)
	if err != nil {
		warnf("decode clients response base64 failed: %v", err)
		return
	}
	var resp clientsInfoResp
	if err := json.Unmarshal(raw, &resp); err != nil {
		warnf("decode clients response failed: %v", err)
		return
	}
	if strings.TrimSpace(resp.Err) != "" {
		msg := strings.TrimSpace(resp.Err)
		lowerMsg := strings.ToLower(msg)
		s.mu.Lock()
		s.lastRespErr = msg
		s.updated = time.Now()
		s.mu.Unlock()
		if strings.Contains(lowerMsg, "no rows in result set") || strings.Contains(lowerMsg, "have no change") {
			debugf("clients response no change: %s", msg)
			return
		}
		warnf("clients response err=%s", msg)
		return
	}
	if len(resp.Clients) == 0 {
		s.mu.Lock()
		if resp.Version > 0 {
			if role == routeRoleRemoteExit {
				s.remoteExitVersion = resp.Version
			} else {
				s.version = resp.Version
			}
		}
		s.lastRespErr = ""
		s.updated = time.Now()
		s.mu.Unlock()
		debugf("clients response empty clients ignored role=%s ver=%d", role, resp.Version)
		return
	}
	newMap := make(map[string][]string, len(resp.Clients))
	for _, one := range resp.Clients {
		id := strings.TrimSpace(one.ID)
		if id == "" {
			continue
		}
		newMap[id] = normalizeNELs(one.NELs)
	}
	if role == routeRoleLocalEC && !s.isDeviceIDLocked() && s.hasActiveDeviceIdentity() {
		currentID := s.currentDeviceID()
		if inferred := inferCloudDeviceID(currentID, newMap); inferred != "" && !strings.EqualFold(inferred, currentID) {
			infof("infer cloud device_id from clients map current=%s inferred=%s", currentID, inferred)
			s.setActiveDeviceID(inferred, false)
		}
	}
	now := time.Now()
	s.mu.Lock()
	if role == routeRoleLocalEC {
		s.devices = newMap
		s.confirmedDevices = copyMap(newMap)
		s.version = resp.Version
		s.lastFullSyncAt = now
		s.lastRespErr = ""
		s.updated = now
	} else {
		for id, nels := range newMap {
			s.devices[id] = append([]string(nil), nels...)
			s.confirmedDevices[id] = append([]string(nil), nels...)
		}
		s.remoteExitVersion = resp.Version
		s.updated = now
	}
	snapshot := copyMap(s.devices)
	s.mu.Unlock()
	s.pushAllDevicesUpdate(snapshot)
	s.notify()
	infof("clients map updated role=%s count=%d ver=%d", role, len(newMap), resp.Version)
}

func (s *Service) handleTopicMsg(role mqttRouteRole, payloadBase64 string) {
	raw, err := base64.StdEncoding.DecodeString(payloadBase64)
	if err != nil {
		warnf("decode topic envelope base64 failed: %v", err)
		return
	}
	var env topicEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		warnf("decode topic envelope failed: %v", err)
		return
	}
	updatedCount := 0
	for _, m := range env.Msgs {
		if m.Type != topicMsgType || strings.TrimSpace(m.Data) == "" {
			continue
		}
		dataRaw, err := base64.StdEncoding.DecodeString(m.Data)
		if err != nil {
			continue
		}
		var arr []topicDataEntry
		if err := json.Unmarshal(dataRaw, &arr); err != nil {
			continue
		}
		updates := make(map[string][]string, len(arr))
		s.mu.Lock()
		for _, one := range arr {
			id := strings.TrimSpace(one.ID)
			if id == "" {
				continue
			}
			nels := normalizeNELs(one.NELs)
			s.devices[id] = nels
			s.confirmedDevices[id] = append([]string(nil), nels...)
			updates[id] = nels
			updatedCount++
		}
		s.version = env.Ver
		s.updated = time.Now()
		s.mu.Unlock()
		s.pushDeviceUpdates(updates)
	}
	if updatedCount > 0 {
		s.notify()
		debugf("topic update applied role=%s devices=%d ver=%d", role, updatedCount, env.Ver)
	}
}

func (s *Service) handleClientInfoUpdateReq(role mqttRouteRole, payloadBase64 string) {
	raw, err := base64.StdEncoding.DecodeString(payloadBase64)
	if err != nil {
		warnf("decode client info update req base64 failed: %v", err)
		return
	}
	var inner struct {
		ID       string   `json:"id"`
		Topic    string   `json:"topic"`
		TopicTyp string   `json:"topicType"`
		NELs     []string `json:"nels"`
		Client   struct {
			ID   string   `json:"id"`
			NELs []string `json:"nels"`
		} `json:"client"`
	}
	if err := json.Unmarshal(raw, &inner); err != nil {
		warnf("decode client info update req json failed: %v", err)
		return
	}
	id := strings.TrimSpace(inner.ID)
	if id == "" {
		id = strings.TrimSpace(inner.Client.ID)
	}
	if id == "" {
		debugf("ignore client info update req: empty id topic=%s topicType=%s", strings.TrimSpace(inner.Topic), strings.TrimSpace(inner.TopicTyp))
		return
	}
	nels := normalizeNELs(inner.NELs)
	if len(nels) == 0 {
		nels = normalizeNELs(inner.Client.NELs)
	}
	if len(nels) == 0 {
		debugf("ignore client info update req: empty nels id=%s topic=%s topicType=%s", id, strings.TrimSpace(inner.Topic), strings.TrimSpace(inner.TopicTyp))
		return
	}
	s.mu.Lock()
	s.devices[id] = nels
	s.updated = time.Now()
	s.mu.Unlock()
	s.notify()
	debugf("client info update applied role=%s id=%s nels=%v", role, id, nels)
}
