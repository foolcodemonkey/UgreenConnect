package main

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const runtimeLinksCacheFreshWindow = 10 * time.Minute

type runtimeCachedLinks struct {
	RegisteredSerial string         `json:"registeredSerial,omitempty"`
	Payload          map[string]any `json:"payload,omitempty"`
	Source           string         `json:"source,omitempty"`
	UpdatedAt        time.Time      `json:"updatedAt,omitempty"`
	Fingerprint      string         `json:"fingerprint,omitempty"`
}

type runtimeCachedLocalNEL struct {
	RegisteredSerial string    `json:"registeredSerial,omitempty"`
	Value            string    `json:"value,omitempty"`
	Source           string    `json:"source,omitempty"`
	UpdatedAt        time.Time `json:"updatedAt,omitempty"`
}

type runtimeCacheFile struct {
	RegisteredSerial     string                            `json:"registeredSerial,omitempty"`
	UpdatedAt            time.Time                         `json:"updatedAt,omitempty"`
	AccConfig            *edgeAccConfigUpdate              `json:"accConfig,omitempty"`
	ActiveAccGeneration  uint64                            `json:"activeAccGeneration,omitempty"`
	PendingAccConfig     *edgeAccConfigUpdate              `json:"pendingAccConfig,omitempty"`
	PendingAccGeneration uint64                            `json:"pendingAccGeneration,omitempty"`
	VNetIP               *edgeVNetIPUpdate                 `json:"vnetip,omitempty"`
	SelectedAcc          *selectedACCDeviceState           `json:"selectedAcc,omitempty"`
	Routes               map[string]persistedACCRouteState `json:"routes,omitempty"`
	Links                *runtimeCachedLinks               `json:"links,omitempty"`
	LocalNEL             *runtimeCachedLocalNEL            `json:"localNEL,omitempty"`
}

type runtimeCacheStore struct {
	path string
	mu   sync.RWMutex
	data runtimeCacheFile
}

func newRuntimeCacheStore(path string) *runtimeCacheStore {
	return &runtimeCacheStore{path: path}
}

func (c *runtimeCacheStore) Path() string {
	if c == nil {
		return ""
	}
	return c.path
}

func (c *runtimeCacheStore) Load() error {
	if c == nil {
		return nil
	}
	raw, err := os.ReadFile(c.path)
	if err != nil {
		if os.IsNotExist(err) {
			c.mu.Lock()
			c.data = runtimeCacheFile{}
			c.mu.Unlock()
			return nil
		}
		return err
	}
	var data runtimeCacheFile
	if err := json.Unmarshal(raw, &data); err != nil {
		return err
	}
	c.mu.Lock()
	c.data = cloneRuntimeCacheFile(data)
	c.mu.Unlock()
	return nil
}

func (c *runtimeCacheStore) Ensure() error {
	if c == nil {
		return nil
	}
	if _, err := os.Stat(c.path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.writeLocked(c.data)
}

func (c *runtimeCacheStore) Snapshot() runtimeCacheFile {
	if c == nil {
		return runtimeCacheFile{}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return cloneRuntimeCacheFile(c.data)
}

func (c *runtimeCacheStore) Update(fn func(*runtimeCacheFile)) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	next := cloneRuntimeCacheFile(c.data)
	if fn != nil {
		fn(&next)
	}
	next.UpdatedAt = time.Now()
	if err := c.writeLocked(next); err != nil {
		return err
	}
	c.data = cloneRuntimeCacheFile(next)
	return nil
}

func (c *runtimeCacheStore) Clear() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.data = runtimeCacheFile{}
	if err := os.Remove(c.path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (c *runtimeCacheStore) ClearRoutesForSN(sn string) error {
	sn = strings.TrimSpace(sn)
	if sn == "" {
		return nil
	}
	return c.Update(func(data *runtimeCacheFile) {
		if data.Routes == nil {
			return
		}
		delete(data.Routes, sn)
		if len(data.Routes) == 0 {
			data.Routes = nil
		}
	})
}

func (c *runtimeCacheStore) writeLocked(data runtimeCacheFile) error {
	if err := os.MkdirAll(filepath.Dir(c.path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	var renameErr error
	for attempt := 0; attempt < 5; attempt++ {
		renameErr = os.Rename(tmp, c.path)
		if renameErr == nil {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = os.Remove(tmp)
	return renameErr
}

func cloneRuntimeCacheFile(in runtimeCacheFile) runtimeCacheFile {
	out := runtimeCacheFile{
		RegisteredSerial:     strings.TrimSpace(in.RegisteredSerial),
		UpdatedAt:            in.UpdatedAt,
		ActiveAccGeneration:  in.ActiveAccGeneration,
		PendingAccGeneration: in.PendingAccGeneration,
	}
	if in.AccConfig != nil {
		acc := cloneEdgeAccConfigUpdate(*in.AccConfig)
		out.AccConfig = &acc
	}
	if in.PendingAccConfig != nil {
		pending := cloneEdgeAccConfigUpdate(*in.PendingAccConfig)
		out.PendingAccConfig = &pending
	}
	if in.VNetIP != nil {
		vnet := cloneEdgeVNetIPUpdate(*in.VNetIP)
		out.VNetIP = &vnet
	}
	if in.SelectedAcc != nil {
		selected := *in.SelectedAcc
		out.SelectedAcc = &selected
	}
	if len(in.Routes) > 0 {
		out.Routes = make(map[string]persistedACCRouteState, len(in.Routes))
		for sn, state := range in.Routes {
			out.Routes[sn] = state
		}
	}
	if in.Links != nil {
		links := *in.Links
		links.Payload = cloneMapAny(in.Links.Payload)
		out.Links = &links
	}
	if in.LocalNEL != nil {
		localNEL := *in.LocalNEL
		out.LocalNEL = &localNEL
	}
	return out
}

func cloneEdgeAccGroup(in edgeAccGroup) edgeAccGroup {
	out := in
	out.ExportList = append([]string(nil), in.ExportList...)
	if in.Selection == nil {
		return out
	}
	selection := *in.Selection
	selection.WhiteDomainTags = append([]string(nil), in.Selection.WhiteDomainTags...)
	selection.BlackDomainTags = append([]string(nil), in.Selection.BlackDomainTags...)
	selection.WhiteIPTags = append([]string(nil), in.Selection.WhiteIPTags...)
	selection.BlackIPTags = append([]string(nil), in.Selection.BlackIPTags...)
	selection.WhitePortTags = append([]string(nil), in.Selection.WhitePortTags...)
	selection.BlackPortTags = append([]string(nil), in.Selection.BlackPortTags...)
	selection.ManualWhiteDomain = append([]string(nil), in.Selection.ManualWhiteDomain...)
	selection.ManualBlackDomain = append([]string(nil), in.Selection.ManualBlackDomain...)
	selection.ManualWhiteIP = append([]string(nil), in.Selection.ManualWhiteIP...)
	selection.ManualBlackIP = append([]string(nil), in.Selection.ManualBlackIP...)
	selection.ManualWhitePort = append([]string(nil), in.Selection.ManualWhitePort...)
	selection.ManualBlackPort = append([]string(nil), in.Selection.ManualBlackPort...)
	out.Selection = &selection
	return out
}

func computeLinksPayloadFingerprint(payload map[string]any) string {
	if payload == nil {
		return ""
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := md5.Sum(raw)
	return hex.EncodeToString(sum[:])
}

func (s *supervisor) runtimeCacheFilePath() string {
	return filepath.Join(s.cfg.runtimeDir, "runtime-cache.json")
}

func (s *supervisor) ensureRuntimeCacheStore() *runtimeCacheStore {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.runtimeCache != nil {
		store := s.runtimeCache
		s.mu.Unlock()
		return store
	}
	path := strings.TrimSpace(s.runtimeCacheFilePath())
	if path == "" {
		s.mu.Unlock()
		return nil
	}
	store := newRuntimeCacheStore(path)
	s.runtimeCache = store
	s.mu.Unlock()
	if err := store.Load(); err != nil {
		hostWarnf("runtime cache lazy init load failed: path=%s err=%v", path, err)
	}
	return store
}

func (s *supervisor) hydrateRuntimeCacheAfterLogin() {
	store := s.ensureRuntimeCacheStore()
	if store == nil {
		return
	}
	if err := s.sanitizeRuntimeCacheForSessionRestore("login"); err != nil {
		hostWarnf("runtime cache sanitize after login failed: path=%s err=%v", store.Path(), err)
		return
	}
	hostInfof("runtime cache initialized after login: path=%s", store.Path())
}

func (s *supervisor) ensureRuntimeCacheForStartupSession(sessionPath string) {
	store := s.ensureRuntimeCacheStore()
	if s == nil || s.authGateway == nil || store == nil {
		return
	}
	hasSession := s.authGateway.hasValidSession()
	hostInfof("startup auth session restored: hasSession=%t path=%s", hasSession, strings.TrimSpace(sessionPath))
	if !hasSession {
		return
	}
	if err := s.sanitizeRuntimeCacheForSessionRestore("startup-session-restore"); err != nil {
		hostWarnf("startup runtime cache sanitize failed: path=%s err=%v", store.Path(), err)
		return
	}
	if _, err := os.Stat(store.Path()); err == nil {
		hostInfof("startup runtime cache already present: path=%s", store.Path())
		return
	} else if err != nil && !os.IsNotExist(err) {
		hostWarnf("startup runtime cache stat failed: path=%s err=%v", store.Path(), err)
		return
	}
	hostInfof("startup runtime cache missing for restored session, hydrating: path=%s", store.Path())
	s.hydrateRuntimeCacheAfterLogin()
}

func (s *supervisor) sanitizeRuntimeCacheForSessionRestore(reason string) error {
	if s == nil {
		return nil
	}
	// Only warmup-oriented cache is allowed to survive session restore.
	// Route-bound restore fields must be scrubbed here so startup/login cannot
	// replay previous-account ACC/route/selection state from runtime cache or
	// compatibility sidecars. Future restoreable cache additions must be
	// reviewed against this allowlist explicitly.
	store := s.ensureRuntimeCacheStore()
	if store == nil {
		return nil
	}
	if err := store.Update(func(data *runtimeCacheFile) {
		data.AccConfig = nil
		data.VNetIP = nil
		data.SelectedAcc = nil
		data.Routes = nil
	}); err != nil {
		return err
	}
	for _, path := range legacyRouteResolverSessionFilePaths(s.cfg.runtimeDir) {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			hostWarnf("runtime cache session-restore sanitize legacy clear failed: reason=%s path=%s err=%v", strings.TrimSpace(reason), path, err)
		}
	}
	hostInfof("runtime cache session-restore sanitized: reason=%s path=%s", strings.TrimSpace(reason), store.Path())
	return nil
}

func (s *supervisor) clearConnectionRuntimeCachesOnLogout() {
	s.clearConnectionRuntimeCaches(false)
}

func (s *supervisor) clearConnectionRuntimeCachesForSessionReplacement() {
	s.clearConnectionRuntimeCaches(true)
}

func (s *supervisor) clearConnectionRuntimeCaches(preserveAuthSession bool) {
	if s == nil {
		return
	}
	s.clearScheduledConnectionInputsWarmup()
	s.resetDataPlaneRuntimeState()
	s.resetControlPlaneHotStateOnLogout()
	s.resetCoreConfigToIdleOnLogout()
	if s.mqttGateway != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if err := s.mqttGateway.ResetSessionState(ctx); err != nil {
			hostWarnf("mqtt gateway session-state reset on logout failed: %v", err)
		}
		cancel()
	}
	if s.routeResolver != nil {
		s.routeResolver.clearRuntimeState()
		s.routeResolver.clearPersistedSessionFiles()
	}
	if s.runtimeCache != nil {
		if err := s.runtimeCache.Clear(); err != nil {
			hostWarnf("runtime cache clear on logout failed: path=%s err=%v", s.runtimeCache.Path(), err)
		} else {
			hostInfof("runtime cache cleared on logout: path=%s", s.runtimeCache.Path())
		}
	}
	s.clearAccountScopedRuntimeArtifacts(preserveAuthSession)
}

func (s *supervisor) resetCoreConfigToIdleOnLogout() {
	if s == nil {
		return
	}
	path := strings.TrimSpace(s.cfg.configPath)
	if path == "" {
		return
	}
	if err := writeIdleCoreConfig(path); err != nil {
		hostWarnf("logout core config reset to idle failed: path=%s err=%v", path, err)
		return
	}
	hostInfof("logout core config reset to idle: path=%s", path)
}

func (s *supervisor) accountScopedRuntimeArtifactPaths() []string {
	if s == nil {
		return nil
	}
	runtimeDir := strings.TrimSpace(s.cfg.runtimeDir)
	if runtimeDir == "" {
		return nil
	}
	paths := []string{
		filepath.Join(runtimeDir, "auth-session.json"),
		filepath.Join(runtimeDir, "runtime-cache.json"),
		filepath.Join(runtimeDir, "host-runtime.json"),
		filepath.Join(runtimeDir, "host-connect-status.json"),
		filepath.Join(runtimeDir, "core-config.generated.yaml"),
		filepath.Join(runtimeDir, "core-config.last-good.yaml"),
		filepath.Join(runtimeDir, "core-runtime-config.json"),
		filepath.Join(runtimeDir, "acc-message-pull-postprocess.json"),
		filepath.Join(runtimeDir, "ugreen-connect-register.json"),
		filepath.Join(runtimeDir, "ctrl-identity-active.json"),
		filepath.Join(runtimeDir, "mqtt-gateway-identity-sync.json"),
		filepath.Join(runtimeDir, "acc-mode-connected.json"),
		filepath.Join(runtimeDir, "route-table-deferred.json"),
		filepath.Join(runtimeDir, "ec-addr.json"),
		filepath.Join(runtimeDir, "local-nel-resolve.json"),
		filepath.Join(runtimeDir, "return-path-sync.json"),
		filepath.Join(runtimeDir, "nel-register-local-gateway.json"),
		filepath.Join(runtimeDir, "mqtt-query-after-register.json"),
		filepath.Join(runtimeDir, "legacy-nel-sync.json"),
		filepath.Join(runtimeDir, "ctrl-request-identity.json"),
		dataplaneSpecPath(runtimeDir),
		filepath.Join(runtimeDir, "core-tun-bridge.json"),
	}
	if s.routeResolver != nil {
		paths = append(paths, s.routeResolver.legacySessionFilePaths()...)
	}
	return paths
}

func (s *supervisor) accountScopedRuntimeArtifactPatterns() []string {
	if s == nil {
		return nil
	}
	runtimeDir := strings.TrimSpace(s.cfg.runtimeDir)
	if runtimeDir == "" {
		return nil
	}
	return []string{
		filepath.Join(runtimeDir, "*.snapshot.json"),
		filepath.Join(runtimeDir, "message-pull-*.json"),
		filepath.Join(runtimeDir, "connect-*.json"),
		filepath.Join(runtimeDir, "fetch-links-*.json"),
		filepath.Join(runtimeDir, "conf.d", "*-white-*.txt"),
		filepath.Join(runtimeDir, "conf.d", "*-black-*.txt"),
		filepath.Join(runtimeDir, "policy-groups", "*"),
		filepath.Join(runtimeDir, "rule-providers", "*"),
	}
}

func (s *supervisor) clearAccountScopedRuntimeArtifacts(preserveAuthSession bool) {
	if s == nil {
		return
	}
	sessionFile := filepath.Join(strings.TrimSpace(s.cfg.runtimeDir), "auth-session.json")
	seen := make(map[string]struct{})
	for _, path := range s.accountScopedRuntimeArtifactPaths() {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		if preserveAuthSession && strings.EqualFold(path, sessionFile) {
			continue
		}
		if _, exists := seen[path]; exists {
			continue
		}
		seen[path] = struct{}{}
		s.removeAccountScopedRuntimeArtifact(path)
	}
	for _, pattern := range s.accountScopedRuntimeArtifactPatterns() {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			hostWarnf("account-scoped runtime artifact glob failed: pattern=%s err=%v", pattern, err)
			continue
		}
		for _, path := range matches {
			path = strings.TrimSpace(path)
			if path == "" {
				continue
			}
			if preserveAuthSession && strings.EqualFold(path, sessionFile) {
				continue
			}
			if _, exists := seen[path]; exists {
				continue
			}
			seen[path] = struct{}{}
			s.removeAccountScopedRuntimeArtifact(path)
		}
	}
}

func (s *supervisor) removeAccountScopedRuntimeArtifact(path string) {
	if err := os.Remove(path); err != nil {
		if !os.IsNotExist(err) {
			hostWarnf("account-scoped runtime artifact clear failed: path=%s err=%v", path, err)
		}
		return
	}
	hostInfof("account-scoped runtime artifact cleared: path=%s", path)
}

func (s *supervisor) saveLinksPayloadToRuntimeCache(serial string, payload map[string]any, source string) {
	if s == nil || s.runtimeCache == nil || payload == nil || !hasSaseLinks(payload) {
		return
	}
	serial = strings.TrimSpace(serial)
	if serial == "" {
		s.mu.Lock()
		serial = strings.TrimSpace(s.registeredSerial)
		if serial == "" {
			serial = strings.TrimSpace(s.cfg.ctrlSerial)
		}
		s.mu.Unlock()
	}
	if serial == "" {
		hostDebugf("runtime cache links skip: reason=empty-serial source=%s", strings.TrimSpace(source))
		return
	}
	fingerprint := computeLinksPayloadFingerprint(payload)
	err := s.runtimeCache.Update(func(data *runtimeCacheFile) {
		data.RegisteredSerial = serial
		data.Links = &runtimeCachedLinks{
			RegisteredSerial: serial,
			Payload:          cloneMapAny(payload),
			Source:           strings.TrimSpace(source),
			UpdatedAt:        time.Now(),
			Fingerprint:      fingerprint,
		}
	})
	if err != nil {
		hostWarnf("runtime cache links update failed: serial=%s source=%s err=%v", serial, source, err)
		return
	}
	hostInfof("runtime cache updated from links source=%s serial=%s fingerprint=%s", strings.TrimSpace(source), serial, fingerprint)
}

func (s *supervisor) loadConnectionInputsFromLocal(serial string) (map[string]any, string, bool) {
	if s == nil || s.runtimeCache == nil {
		return nil, "runtime cache not initialized", false
	}
	serial = strings.TrimSpace(serial)
	cache := s.runtimeCache.Snapshot()
	if cache.Links == nil {
		return nil, "runtime cache links missing", false
	}
	if strings.TrimSpace(cache.Links.RegisteredSerial) == "" || strings.TrimSpace(cache.Links.RegisteredSerial) != serial {
		return nil, fmt.Sprintf("runtime cache serial mismatch cache=%s request=%s", strings.TrimSpace(cache.Links.RegisteredSerial), serial), false
	}
	if cache.Links.Payload == nil || !hasSaseLinks(cache.Links.Payload) {
		return nil, "runtime cache links invalid", false
	}
	if time.Since(cache.Links.UpdatedAt) > runtimeLinksCacheFreshWindow {
		return nil, fmt.Sprintf("runtime cache links stale age=%s", time.Since(cache.Links.UpdatedAt).Round(time.Millisecond)), false
	}
	return cloneMapAny(cache.Links.Payload), fmt.Sprintf("runtime-cache source=%s age=%s", strings.TrimSpace(cache.Links.Source), time.Since(cache.Links.UpdatedAt).Round(time.Millisecond)), true
}

func (s *supervisor) saveLocalNELToRuntimeCache(serial, nel, source string) {
	if s == nil {
		return
	}
	store := s.ensureRuntimeCacheStore()
	if store == nil {
		return
	}
	serial = strings.TrimSpace(serial)
	nel = strings.TrimSpace(nel)
	if serial == "" || nel == "" {
		return
	}
	err := store.Update(func(data *runtimeCacheFile) {
		data.RegisteredSerial = serial
		data.LocalNEL = &runtimeCachedLocalNEL{
			RegisteredSerial: serial,
			Value:            nel,
			Source:           strings.TrimSpace(source),
			UpdatedAt:        time.Now(),
		}
	})
	if err != nil {
		hostWarnf("runtime cache local NEL update failed: serial=%s source=%s err=%v", serial, source, err)
		return
	}
	s.setLastLocalNEL(serial, nel)
	hostInfof("runtime cache updated from local NEL source=%s serial=%s", strings.TrimSpace(source), serial)
}

func (s *supervisor) loadLocalNELFromRuntimeCache(serial string) (string, string, bool) {
	if s == nil {
		return "", "runtime cache not initialized", false
	}
	store := s.ensureRuntimeCacheStore()
	if store == nil {
		return "", "runtime cache not initialized", false
	}
	serial = strings.TrimSpace(serial)
	cache := store.Snapshot()
	if cache.LocalNEL == nil {
		return "", "runtime cache local NEL missing", false
	}
	if strings.TrimSpace(cache.LocalNEL.RegisteredSerial) == "" || strings.TrimSpace(cache.LocalNEL.RegisteredSerial) != serial {
		return "", fmt.Sprintf("runtime cache local NEL serial mismatch cache=%s request=%s", strings.TrimSpace(cache.LocalNEL.RegisteredSerial), serial), false
	}
	if strings.TrimSpace(cache.LocalNEL.Value) == "" {
		return "", "runtime cache local NEL empty", false
	}
	if time.Since(cache.LocalNEL.UpdatedAt) > runtimeLinksCacheFreshWindow {
		return "", fmt.Sprintf("runtime cache local NEL stale age=%s", time.Since(cache.LocalNEL.UpdatedAt).Round(time.Millisecond)), false
	}
	return strings.TrimSpace(cache.LocalNEL.Value), fmt.Sprintf("runtime-cache source=%s age=%s", strings.TrimSpace(cache.LocalNEL.Source), time.Since(cache.LocalNEL.UpdatedAt).Round(time.Millisecond)), true
}
