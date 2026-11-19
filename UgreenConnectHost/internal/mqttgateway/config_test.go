package mqttgateway

import (
	"reflect"
	"testing"
)

func TestMQTTConfigHasNoConfiguredRuntimeIdentity(t *testing.T) {
	configType := reflect.TypeOf(Config{})
	for _, field := range []string{"ClientID", "DeviceID"} {
		if _, ok := configType.FieldByName(field); ok {
			t.Fatalf("MQTT runtime identity must not be configurable through Config.%s", field)
		}
	}
}

func TestLoadConfigIgnoresLegacyIdentityFields(t *testing.T) {
	config, err := LoadConfigBytes([]byte(`{
		"brokerUrl": "tcp://127.0.0.1:1883",
		"clientId": "legacy-fixed-id",
		"deviceId": "E123456",
		"topicType": "js"
	}`))
	if err != nil {
		t.Fatalf("legacy config should remain parseable: %v", err)
	}
	if config.BrokerURL != "tcp://127.0.0.1:1883" {
		t.Fatalf("unexpected broker URL: %q", config.BrokerURL)
	}
}
