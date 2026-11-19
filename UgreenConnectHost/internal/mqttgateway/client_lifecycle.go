package mqttgateway

import (
	"context"
	"crypto/tls"
	"net"
	"net/url"
	"strings"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/oceanbluecloud/UgreenConnect/mihomo-host/internal/physicalnet"
)

func (s *Service) startMQTT(ctx context.Context) error {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()

	s.started = true
	s.backgroundOnce.Do(func() {
		s.mu.Lock()
		s.startedAt = time.Now()
		s.mu.Unlock()
		go s.refreshLoop()
		go s.eventRetryLoop()
	})

	deviceID := s.currentDeviceID()
	if deviceID == "" || !s.isDeviceIDLocked() {
		infof("mqtt waiting for authenticated runtime identity")
		s.notifyHealthChanged()
		return nil
	}
	identity, err := BuildMQTTIdentity(deviceID, s.routeSnapshot())
	if err != nil {
		s.notifyHealthChanged()
		return err
	}
	err = s.ensureMQTTClientLocked(ctx, identity)
	if err != nil {
		s.notifyHealthChanged()
	}
	return err
}

func (s *Service) stopMQTT(_ context.Context) error {
	s.lifecycleMu.Lock()
	s.started = false
	client := s.detachMQTTClientLocked()
	s.lifecycleMu.Unlock()

	disconnectMQTTClient(client)
	s.notifyHealthChanged()
	return nil
}

func (s *Service) setRuntimeIdentity(ctx context.Context, deviceID string) error {
	identity, err := BuildMQTTIdentity(deviceID, s.routeSnapshot())
	if err != nil {
		return err
	}

	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()

	currentClient := s.currentMQTTClient()
	currentClientID := s.currentMQTTClientID()
	identityChanged := currentClientID != "" && currentClientID != identity.ClientID
	deviceChanged := !strings.EqualFold(s.currentDeviceID(), identity.DeviceID)

	if identityChanged {
		currentClient = s.detachMQTTClientLocked()
	}
	if deviceChanged || identityChanged {
		s.clearSessionBoundRuntimeState()
		s.deviceIDMu.Lock()
		s.sessionGen++
		s.activeDeviceID = identity.DeviceID
		s.deviceIDLocked = true
		s.deviceIDMu.Unlock()
		s.routeMu.Lock()
		s.subscribed = nil
		s.routeMu.Unlock()
	} else {
		s.deviceIDMu.Lock()
		s.activeDeviceID = identity.DeviceID
		s.deviceIDLocked = true
		s.deviceIDMu.Unlock()
	}

	if identityChanged {
		disconnectMQTTClient(currentClient)
		s.notifyHealthChanged()
	}
	if !s.started {
		debugf("mqtt identity prepared while service stopped clientID=%s", identity.ClientID)
		s.notifyHealthChanged()
		return nil
	}
	err = s.ensureMQTTClientLocked(ctx, identity)
	if err != nil {
		s.notifyHealthChanged()
	}
	return err
}

func (s *Service) ensureMQTTClientLocked(ctx context.Context, identity MQTTIdentity) error {
	client := s.currentMQTTClient()
	if client == nil {
		generation := s.sessionGeneration()
		client = s.buildMQTTClient(identity, generation)
		s.mqttMu.Lock()
		s.mqtt = client
		s.mqttClientID = identity.ClientID
		s.mqttMu.Unlock()
		infof("mqtt runtime identity ready clientID=%s generation=%d", identity.ClientID, generation)
		s.notifyHealthChanged()
	}
	if client.IsConnected() {
		return nil
	}
	token := client.Connect()
	select {
	case <-token.Done():
		return token.Error()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) buildMQTTClient(identity MQTTIdentity, generation uint64) mqtt.Client {
	opts := mqtt.NewClientOptions().
		SetClientID(identity.ClientID).
		SetCleanSession(true).
		SetAutoReconnect(true).
		SetKeepAlive(s.cfg.MQTTKeepAlive).
		SetPingTimeout(s.cfg.MQTTPingTimeout).
		SetTLSConfig(&tls.Config{InsecureSkipVerify: s.cfg.TLSInsecureSkipVerify})

	opts.SetConnectionLostHandler(func(c mqtt.Client, err error) {
		if !s.isMQTTClientCurrent(c, generation) {
			debugf("ignore stale mqtt connection-lost callback generation=%d err=%v", generation, err)
			return
		}
		warnf("mqtt connection lost: %v", err)
		s.notifyHealthChanged()
	})
	opts.SetOnConnectHandler(func(c mqtt.Client) {
		if !s.isMQTTClientCurrent(c, generation) {
			debugf("ignore stale mqtt on-connect callback generation=%d", generation)
			return
		}
		infof("mqtt connected clientID=%s generation=%d", identity.ClientID, generation)
		s.notifyHealthChanged()
		if err := s.resubscribe(c); err != nil {
			warnf("subscribe failed: %v", err)
			return
		}
		s.replayPendingNELUpdates()
		s.replayStoredReturnPathUpdates()
		if s.isDeviceIDLocked() && s.hasActiveDeviceIdentity() {
			_ = s.requestAllDevicesWith(true)
		}
	})

	if len(s.cfg.Brokers) > 0 {
		for _, one := range s.cfg.Brokers {
			if broker := strings.TrimSpace(one); broker != "" {
				opts.AddBroker(broker)
			}
		}
	} else {
		opts.AddBroker(s.cfg.BrokerURL)
	}
	if strings.TrimSpace(s.cfg.Username) != "" {
		opts.SetUsername(s.cfg.Username)
		opts.SetPassword(s.cfg.Password)
	}

	protectedDialer := mqttProtectedDialer()
	opts.SetCustomOpenConnectionFn(func(uri *url.URL, options mqtt.ClientOptions) (net.Conn, error) {
		rawConn, err := protectedDialer.DialContext(context.Background(), "tcp", uri.Host)
		if err != nil {
			return nil, err
		}
		if err := physicalnet.ValidateConn(rawConn); err != nil {
			return nil, err
		}
		infof("mqtt physical bypass active local=%s remote=%s", rawConn.LocalAddr(), rawConn.RemoteAddr())
		switch strings.ToLower(strings.TrimSpace(uri.Scheme)) {
		case "ssl", "tls", "tcps":
			tlsCfg := options.TLSConfig
			if tlsCfg == nil {
				tlsCfg = &tls.Config{}
			} else {
				tlsCfg = tlsCfg.Clone()
			}
			if tlsCfg.ServerName == "" {
				tlsCfg.ServerName = uri.Hostname()
			}
			tlsConn := tls.Client(rawConn, tlsCfg)
			if err := tlsConn.HandshakeContext(context.Background()); err != nil {
				_ = rawConn.Close()
				return nil, err
			}
			return tlsConn, nil
		default:
			return rawConn, nil
		}
	})

	factory := s.clientFactory
	if factory == nil {
		factory = mqtt.NewClient
	}
	return factory(opts)
}

func (s *Service) currentMQTTClient() mqtt.Client {
	s.mqttMu.RLock()
	defer s.mqttMu.RUnlock()
	return s.mqtt
}

func (s *Service) currentMQTTClientID() string {
	s.mqttMu.RLock()
	defer s.mqttMu.RUnlock()
	return s.mqttClientID
}

func (s *Service) detachMQTTClientLocked() mqtt.Client {
	s.mqttMu.Lock()
	client := s.mqtt
	s.mqtt = nil
	s.mqttClientID = ""
	s.mqttMu.Unlock()
	return client
}

func (s *Service) isMQTTClientCurrent(client mqtt.Client, generation uint64) bool {
	if client == nil || s.currentMQTTClient() != client {
		return false
	}
	return s.sessionGeneration() == generation
}

func disconnectMQTTClient(client mqtt.Client) {
	if client != nil {
		client.Disconnect(1000)
	}
}

func (s *Service) clearSessionBoundRuntimeState() {
	s.routeMu.Lock()
	s.routeTopic, s.routeType, s.exitTopic = normalizeAccelerationRoute(s.cfg.Topic, s.cfg.TopicType, s.cfg.ExitTopic)
	s.serverSlot = calcServerSlot(s.routeTopic)
	s.subscribed = nil
	s.extraDeviceSubs = make(map[string]deviceSubscription)
	s.routeMu.Unlock()

	s.mu.Lock()
	s.devices = make(map[string][]string)
	s.confirmedDevices = make(map[string][]string)
	s.version = 0
	s.remoteExitVersion = 0
	s.updated = time.Time{}
	s.lastFullSyncAt = time.Time{}
	s.lastRespErr = ""
	s.mu.Unlock()

	s.queryMu.Lock()
	s.queryInProgress = false
	s.queryMu.Unlock()

	s.pendingNELMu.Lock()
	s.pendingNELs = nil
	s.pendingNELMu.Unlock()

	s.returnPathMu.Lock()
	s.returnPaths = make(map[string]ReturnPathState)
	s.returnPathMu.Unlock()

	s.eventMu.Lock()
	s.pendingEvents = make(map[string]PendingEvent)
	s.eventMu.Unlock()
}
