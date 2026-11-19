package main

import (
	"context"
	"strings"

	mqttgateway "github.com/oceanbluecloud/UgreenConnect/mihomo-host/internal/mqttgateway"
)

func mqttBrokerControlPlaneURLs(cfg mqttgateway.Config) []string {
	urls := make([]string, 0, len(cfg.Brokers)+1)
	if value := strings.TrimSpace(cfg.BrokerURL); value != "" {
		urls = append(urls, value)
	}
	for _, raw := range cfg.Brokers {
		if value := strings.TrimSpace(raw); value != "" {
			urls = append(urls, value)
		}
	}
	return uniqueStrings(urls)
}

type embeddedMqttGateway struct {
	svc *mqttgateway.Service
}

func newEmbeddedMqttGateway(cfg mqttgateway.Config) (MqttGateway, error) {
	mqttgateway.SetLogLevel(mqttGatewayLogLevel(currentRuntimeLoggingProfile().Level))
	mqttgateway.SetLogger(func(level mqttgateway.LogLevel, msg string) {
		switch level {
		case mqttgateway.LogLevelDebug:
			hostDebugf("mqtt-gateway: %s", msg)
		case mqttgateway.LogLevelWarn:
			hostWarnf("mqtt-gateway: %s", msg)
		case mqttgateway.LogLevelError:
			hostErrorf("mqtt-gateway: %s", msg)
		default:
			hostInfof("mqtt-gateway: %s", msg)
		}
	})
	svc, err := mqttgateway.New(cfg)
	if err != nil {
		return nil, err
	}
	return &embeddedMqttGateway{svc: svc}, nil
}

func mqttGatewayLogLevel(level string) mqttgateway.LogLevel {
	switch level {
	case "info":
		return mqttgateway.LogLevelInfo
	case "warning":
		return mqttgateway.LogLevelWarn
	case "error":
		return mqttgateway.LogLevelError
	case "silent":
		return mqttgateway.LogLevelSilent
	default:
		return mqttgateway.LogLevelDebug
	}
}

func (g *embeddedMqttGateway) Start(ctx context.Context) error {
	return g.svc.Start(ctx)
}

func (g *embeddedMqttGateway) IsEmbedded() bool { return true }

func (g *embeddedMqttGateway) Stop(ctx context.Context) error {
	return g.svc.Stop(ctx)
}

func (g *embeddedMqttGateway) ResetSessionState(ctx context.Context) error {
	return g.svc.ResetSessionState(ctx)
}

func (g *embeddedMqttGateway) Health(ctx context.Context) (mqttgateway.HealthSnapshot, error) {
	return g.svc.Health(ctx)
}

func (g *embeddedMqttGateway) SetHealthObserver(observer func(mqttgateway.HealthSnapshot)) {
	g.svc.SetHealthObserver(observer)
}

func (g *embeddedMqttGateway) Snapshot(ctx context.Context) (mqttgateway.DeviceSnapshot, error) {
	return g.svc.Snapshot(ctx)
}

func (g *embeddedMqttGateway) QueryNEL(ctx context.Context, sn string) ([]string, error) {
	return g.svc.QueryNEL(ctx, sn)
}

func (g *embeddedMqttGateway) QueryDevices(ctx context.Context, force bool) (mqttgateway.QueryDevicesResult, error) {
	return g.svc.QueryDevices(ctx, force)
}

func (g *embeddedMqttGateway) RegisterNEL(ctx context.Context, req mqttgateway.RegisterNELRequest) error {
	return g.svc.RegisterNEL(ctx, req)
}

func (g *embeddedMqttGateway) SetIdentity(ctx context.Context, req mqttgateway.IdentityRequest) error {
	return g.svc.SetIdentity(ctx, req)
}

func (g *embeddedMqttGateway) SubscribeDevice(ctx context.Context, req mqttgateway.SubscribeDeviceRequest) error {
	return g.svc.SubscribeDevice(ctx, req)
}

func (g *embeddedMqttGateway) SubmitReturnPath(ctx context.Context, req mqttgateway.ReturnPathRequest) error {
	return g.svc.SubmitReturnPath(ctx, req)
}
