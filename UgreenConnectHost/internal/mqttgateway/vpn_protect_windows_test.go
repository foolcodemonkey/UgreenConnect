//go:build windows

package mqttgateway

import "testing"

func TestMQTTProtectedDialerUsesPhysicalInterface(t *testing.T) {
	dialer := mqttProtectedDialer()
	if dialer.ControlContext == nil {
		t.Fatal("MQTT dialer has no Windows physical-interface binding")
	}
}
