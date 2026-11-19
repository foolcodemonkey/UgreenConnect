package mqttgateway

import (
	"strconv"
	"strings"
	"sync"
	"time"
)

func (s *Service) waitDevice(sn string, timeout time.Duration) ([]string, bool) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		nels, ok := s.getDeviceNELs(sn)
		if ok {
			return nels, true
		}
		select {
		case <-deadline.C:
			return nil, false
		case <-s.notifyCh:
		}
	}
}

func (s *Service) notify() {
	select {
	case s.notifyCh <- struct{}{}:
	default:
	}
}

func (s *Service) getDeviceNELs(sn string) ([]string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	nels, ok := s.devices[strings.TrimSpace(sn)]
	if !ok || len(nels) == 0 {
		return nil, false
	}
	out := make([]string, len(nels))
	copy(out, nels)
	return out, true
}

func (s *Service) getConfirmedDeviceNELs(sn string) ([]string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	nels, ok := s.confirmedDevices[strings.TrimSpace(sn)]
	if !ok || len(nels) == 0 {
		return nil, false
	}
	out := make([]string, len(nels))
	copy(out, nels)
	return out, true
}

func (s *Service) currentVersion() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.version
}

func (s *Service) currentRemoteExitVersion() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.remoteExitVersion
}

func (s *Service) versionAndUpdated() (int64, time.Time) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.version, s.updated
}

func (s *Service) snapshotLocked() DeviceSnapshot {
	cp := make(map[string][]string, len(s.devices))
	for k, v := range s.devices {
		tmp := make([]string, len(v))
		copy(tmp, v)
		cp[k] = tmp
	}
	return DeviceSnapshot{
		UpdatedAt: s.updated,
		Version:   s.version,
		Devices:   cp,
	}
}

func (s *Service) waitForFreshSnapshot(prevVer int64, prevUpdated time.Time, timeout time.Duration) (bool, int64) {
	start := time.Now()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		curVer, curUpdated := s.versionAndUpdated()
		if curVer != prevVer || curUpdated.After(prevUpdated) {
			return true, time.Since(start).Milliseconds()
		}
		select {
		case <-timer.C:
			return false, time.Since(start).Milliseconds()
		case <-s.notifyCh:
		}
	}
}

func normalizeNELs(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, one := range in {
		v := strings.TrimSpace(one)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func looksLikeCloudSN(id string) bool {
	v := strings.TrimSpace(id)
	if len(v) != 32 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func inferCloudDeviceID(currentID string, devices map[string][]string) string {
	cur := strings.TrimSpace(currentID)
	if looksLikeCloudSN(cur) {
		return cur
	}
	best := ""
	for id, nels := range devices {
		candidate := strings.TrimSpace(id)
		if candidate == "" || len(nels) == 0 || !looksLikeCloudSN(candidate) {
			continue
		}
		if best == "" || strings.Compare(candidate, best) < 0 {
			best = candidate
		}
	}
	return best
}

func copyMap(m map[string][]string) map[string][]string {
	if m == nil {
		return nil
	}
	cp := make(map[string][]string, len(m))
	for k, v := range m {
		cp[k] = append([]string(nil), v...)
	}
	return cp
}

func itoa(v int) string {
	return strconv.Itoa(v)
}

type queryRateLimiter struct {
	mu      sync.Mutex
	max     int
	window  time.Duration
	records []time.Time
}

func (rl *queryRateLimiter) allow() bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := time.Now()
	valid := rl.records[:0]
	for _, t := range rl.records {
		if now.Sub(t) < rl.window {
			valid = append(valid, t)
		}
	}
	rl.records = valid
	if len(rl.records) >= rl.max {
		return false
	}
	rl.records = append(rl.records, now)
	return true
}

func calcServerSlot(topic string) int {
	topic = strings.TrimSpace(topic)
	if topic == "" {
		return 0
	}
	return accelerationServerSlot
}
