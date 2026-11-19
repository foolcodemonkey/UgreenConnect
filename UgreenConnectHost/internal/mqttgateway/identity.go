package mqttgateway

import (
	"fmt"
	"strings"
)

// MQTTIdentity is derived from the authenticated runtime device identity.
// Broker credentials authenticate the connection; this identity scopes the
// MQTT protocol session and the device-specific subscriptions.
type MQTTIdentity struct {
	DeviceID              string
	ClientID              string
	LocalDeviceTopic      string
	RemoteExitDeviceTopic string
}

func BuildMQTTIdentity(deviceID string, route RouteSnapshot) (MQTTIdentity, error) {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return MQTTIdentity{}, fmt.Errorf("runtime device id required")
	}

	topic, topicType, _ := normalizeAccelerationRoute(route.Topic, route.TopicType, route.ExitTopic)
	localRoute := accelerationRouteFor(routeRoleLocalEC)
	localRoute.Topic = topic
	localRoute.TopicType = topicType
	remoteRoute := accelerationRouteFor(routeRoleRemoteExit)

	return MQTTIdentity{
		DeviceID:              deviceID,
		ClientID:              fmt.Sprintf("%s_%s_%s", deviceID, topic, topicType),
		LocalDeviceTopic:      deviceMessageTopic(deviceID, localRoute),
		RemoteExitDeviceTopic: deviceMessageTopic(deviceID, remoteRoute),
	}, nil
}

func deviceMessageTopic(deviceID string, route RouteSnapshot) string {
	return fmt.Sprintf("devices/%s_%s_%s/message", strings.TrimSpace(deviceID), route.Topic, route.TopicType)
}
