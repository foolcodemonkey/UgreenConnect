package mqttgateway

import (
	"fmt"
	"strings"
	"time"
)

const (
	topicMsgType           = 0
	clientsInfoReqType     = 5
	clientsInfoRespType    = 6
	clientInfoUpdateReqTyp = 7
	returnPathUpdateReqTyp = 8
)

func (s *Service) pushDeviceUpdates(entries map[string][]string) {
	if s.isQueryInProgress() {
		return
	}
	selfID := s.currentDeviceID()
	for sn, nels := range entries {
		if strings.EqualFold(sn, selfID) {
			continue
		}
		eventID := newEventID()
		payload := map[string]any{
			"action":    "DeviceUpdate",
			"event_id":  eventID,
			"device_id": sn,
			"nels":      nels,
		}
		s.eventMu.Lock()
		s.pendingEvents[eventID] = PendingEvent{
			Action:   "DeviceUpdate",
			Payload:  payload,
			LastSent: time.Now(),
			Attempts: 1,
		}
		s.eventMu.Unlock()
	}
}

func (s *Service) pushAllDevicesUpdate(entries map[string][]string) {
	if s.isQueryInProgress() {
		return
	}
	devices := make([]map[string]any, 0, len(entries))
	for sn, nels := range entries {
		devices = append(devices, map[string]any{
			"device_id": sn,
			"nels":      nels,
		})
	}
	eventID := newEventID()
	payload := map[string]any{
		"action":   "AllDevicesUpdate",
		"event_id": eventID,
		"devices":  devices,
	}
	s.eventMu.Lock()
	s.pendingEvents[eventID] = PendingEvent{
		Action:   "AllDevicesUpdate",
		Payload:  payload,
		LastSent: time.Now(),
		Attempts: 1,
	}
	s.eventMu.Unlock()
}

func (s *Service) ackEvent(eventID string) {
	s.eventMu.Lock()
	defer s.eventMu.Unlock()
	delete(s.pendingEvents, eventID)
}

func (s *Service) eventRetryLoop() {
	tk := time.NewTicker(5 * time.Second)
	defer tk.Stop()
	for range tk.C {
		s.retryPendingEvents()
	}
}

func (s *Service) retryPendingEvents() {
	s.eventMu.Lock()
	defer s.eventMu.Unlock()
	now := time.Now()
	for eventID, event := range s.pendingEvents {
		if event.Attempts >= 3 {
			delete(s.pendingEvents, eventID)
			continue
		}
		if now.Sub(event.LastSent) < 5*time.Second {
			continue
		}
		event.Attempts++
		event.LastSent = now
		s.pendingEvents[eventID] = event
	}
}

func newEventID() string {
	return fmt.Sprintf("evt_%d", time.Now().UnixNano())
}

type wireMessage struct {
	Type    int    `json:"type"`
	Payload string `json:"payload"`
}

type clientsInfoResp struct {
	Err     string `json:"err"`
	Version int64  `json:"ver"`
	Clients []struct {
		ID   string   `json:"id"`
		NELs []string `json:"nels"`
	} `json:"clients"`
}

type topicDataEntry struct {
	ID   string   `json:"id"`
	NELs []string `json:"nels"`
}

type topicEnvelope struct {
	From string `json:"From"`
	Ver  int64  `json:"Ver"`
	Msgs []struct {
		Type int    `json:"Type"`
		Data string `json:"Data"`
	} `json:"Msgs"`
}

type deviceMap struct {
	UpdatedAt time.Time           `json:"updatedAt"`
	Version   int64               `json:"version"`
	Devices   map[string][]string `json:"devices"`
}
