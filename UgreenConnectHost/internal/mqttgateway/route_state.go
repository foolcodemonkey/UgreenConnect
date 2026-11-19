package mqttgateway

import (
	"strings"
)

const (
	accelerationDeviceTopic     = "jsEc"
	accelerationExitDeviceTopic = "jsExit"
	accelerationTopicType       = "js"
	accelerationExitTopic       = "jsExit"
	accelerationServerSlot      = 1
)

type mqttRouteRole string

const (
	routeRoleLocalEC    mqttRouteRole = "local-ec"
	routeRoleRemoteExit mqttRouteRole = "remote-exit"
)

type deviceSubscription struct {
	Role   mqttRouteRole
	Source string
}

func accelerationRouteFor(role mqttRouteRole) RouteSnapshot {
	topic := accelerationDeviceTopic
	if role == routeRoleRemoteExit {
		topic = accelerationExitDeviceTopic
	}
	return RouteSnapshot{
		Topic:     topic,
		TopicType: accelerationTopicType,
		ExitTopic: accelerationExitTopic,
		Slot:      accelerationServerSlot,
	}
}

func canonicalAccelerationRoute() RouteSnapshot {
	return accelerationRouteFor(routeRoleLocalEC)
}

func (s *Service) routeSnapshot() RouteSnapshot {
	s.routeMu.RLock()
	defer s.routeMu.RUnlock()
	return s.normalizedRouteSnapshotLocked()
}

func (s *Service) normalizedRouteSnapshotLocked() RouteSnapshot {
	route := canonicalAccelerationRoute()
	if s.serverSlot != 0 && strings.EqualFold(strings.TrimSpace(s.routeTopic), route.Topic) {
		route.Slot = s.serverSlot
	}
	return route
}

func (s *Service) forceAccelerationContext() bool {
	return true
}

func (s *Service) updateRoute(topic, topicType, exitTopic string) {
	s.routeMu.Lock()
	changed := false
	if s.forceAccelerationContext() {
		topic, topicType, exitTopic = normalizeAccelerationRoute(topic, topicType, exitTopic)
	}
	if v := strings.TrimSpace(topic); v != "" && v != s.routeTopic {
		s.routeTopic = v
		s.serverSlot = calcServerSlot(v)
		changed = true
	}
	if v := strings.TrimSpace(topicType); v != "" && v != s.routeType {
		if s.forceAccelerationContext() && strings.EqualFold(v, "zw") {
			v = "js"
		}
		s.routeType = v
		changed = true
	}
	if strings.TrimSpace(exitTopic) != "" && strings.TrimSpace(s.routeType) == "" {
		s.routeType = accelerationTopicType
		changed = true
	}
	nextExit := strings.TrimSpace(exitTopic)
	if s.forceAccelerationContext() {
		if strings.TrimSpace(s.routeTopic) == "" {
			s.routeTopic = accelerationDeviceTopic
			s.serverSlot = calcServerSlot(s.routeTopic)
			changed = true
		}
		if strings.TrimSpace(s.routeType) == "" || strings.EqualFold(strings.TrimSpace(s.routeType), "zw") {
			s.routeType = accelerationTopicType
			changed = true
		}
		if nextExit == "" {
			nextExit = accelerationExitTopic
		}
	}
	if nextExit != s.exitTopic {
		s.exitTopic = nextExit
		changed = true
	}
	if s.forceAccelerationContext() && !strings.EqualFold(strings.TrimSpace(s.routeType), accelerationTopicType) {
		s.routeType = accelerationTopicType
		changed = true
	}
	s.routeMu.Unlock()
	client := s.currentMQTTClient()
	if changed && connected(client) {
		_ = s.resubscribe(client)
		_ = s.requestAllDevicesWith(true)
	}
}

func (s *Service) currentDeviceID() string {
	s.deviceIDMu.RLock()
	id := strings.TrimSpace(s.activeDeviceID)
	s.deviceIDMu.RUnlock()
	return id
}

func (s *Service) hasActiveDeviceIdentity() bool {
	return strings.TrimSpace(s.currentDeviceID()) != ""
}

func (s *Service) setActiveDeviceID(id string, lock bool) {
	next := strings.TrimSpace(id)
	if next == "" {
		return
	}
	s.deviceIDMu.Lock()
	wasLocked := s.deviceIDLocked
	if s.deviceIDLocked && !strings.EqualFold(s.activeDeviceID, next) {
		if !lock {
			debugf("ignore device_id drift locked=%s incoming=%s", s.activeDeviceID, next)
			s.deviceIDMu.Unlock()
			return
		}
		infof("override locked device_id by explicit identity locked=%s incoming=%s", s.activeDeviceID, next)
	}
	changed := !strings.EqualFold(s.activeDeviceID, next)
	s.activeDeviceID = next
	if lock {
		s.deviceIDLocked = true
	}
	lockedTransition := !wasLocked && s.deviceIDLocked
	s.deviceIDMu.Unlock()
	client := s.currentMQTTClient()
	if (changed || lockedTransition) && connected(client) {
		_ = s.resubscribe(client)
		_ = s.requestAllDevicesWith(true)
	}
}

func (s *Service) isDeviceIDLocked() bool {
	s.deviceIDMu.RLock()
	defer s.deviceIDMu.RUnlock()
	return s.deviceIDLocked
}

func normalizeAccelerationRoute(topic, topicType, exitTopic string) (string, string, string) {
	return accelerationDeviceTopic, accelerationTopicType, accelerationExitTopic
}

func roleFromMQTTTopic(topic string) mqttRouteRole {
	topic = strings.TrimSpace(topic)
	if strings.Contains(topic, "_"+accelerationExitDeviceTopic+"_"+accelerationTopicType+"/") ||
		strings.Contains(topic, "/"+accelerationExitDeviceTopic+":"+accelerationTopicType+"/") ||
		strings.HasSuffix(topic, "/"+accelerationExitDeviceTopic+":"+accelerationTopicType) ||
		strings.HasPrefix(topic, "topics/"+accelerationExitDeviceTopic+":"+accelerationTopicType) {
		return routeRoleRemoteExit
	}
	return routeRoleLocalEC
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
