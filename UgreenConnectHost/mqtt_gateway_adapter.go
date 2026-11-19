package main

import (
	"context"

	mqttgateway "github.com/oceanbluecloud/UgreenConnect/mihomo-host/internal/mqttgateway"
)

type MqttGateway interface {
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
	ResetSessionState(ctx context.Context) error
	Health(ctx context.Context) (mqttgateway.HealthSnapshot, error)
	Snapshot(ctx context.Context) (mqttgateway.DeviceSnapshot, error)
	IsEmbedded() bool

	QueryNEL(ctx context.Context, sn string) ([]string, error)
	QueryDevices(ctx context.Context, force bool) (mqttgateway.QueryDevicesResult, error)
	RegisterNEL(ctx context.Context, req mqttgateway.RegisterNELRequest) error
	SetIdentity(ctx context.Context, req mqttgateway.IdentityRequest) error
	SubscribeDevice(ctx context.Context, req mqttgateway.SubscribeDeviceRequest) error
	SubmitReturnPath(ctx context.Context, req mqttgateway.ReturnPathRequest) error
}

type mqttHealthObserverSource interface {
	SetHealthObserver(observer func(mqttgateway.HealthSnapshot))
}
