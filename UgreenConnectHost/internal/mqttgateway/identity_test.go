package mqttgateway

import "testing"

func TestBuildMQTTIdentityUsesRuntimeDeviceAndAccelerationRoute(t *testing.T) {
	identity, err := BuildMQTTIdentity("  registered-device-sn  ", canonicalAccelerationRoute())
	if err != nil {
		t.Fatalf("BuildMQTTIdentity returned error: %v", err)
	}

	if identity.DeviceID != "registered-device-sn" {
		t.Fatalf("expected trimmed runtime device id, got %q", identity.DeviceID)
	}
	if identity.ClientID != "registered-device-sn_jsEc_js" {
		t.Fatalf("unexpected MQTT client id: %q", identity.ClientID)
	}
	if identity.LocalDeviceTopic != "devices/registered-device-sn_jsEc_js/message" {
		t.Fatalf("unexpected local device topic: %q", identity.LocalDeviceTopic)
	}
	if identity.RemoteExitDeviceTopic != "devices/registered-device-sn_jsExit_js/message" {
		t.Fatalf("unexpected remote-exit device topic: %q", identity.RemoteExitDeviceTopic)
	}
}

func TestBuildMQTTIdentityRejectsEmptyRuntimeDevice(t *testing.T) {
	if _, err := BuildMQTTIdentity("  ", canonicalAccelerationRoute()); err == nil {
		t.Fatal("expected empty runtime device id to be rejected")
	}
}
