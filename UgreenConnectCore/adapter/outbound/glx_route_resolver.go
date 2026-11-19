package outbound

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	glxRouteResolverDefaultTimeout  = 3 * time.Second
	glxRouteResolverDefaultIPSNTTL  = 60 * time.Second
	glxRouteResolverDefaultSNNELTTL = 300 * time.Second
)

type glxLocalRouteResolver struct {
	runtimeDir string
	homeDir    string

	mqttSNNELQueryURL      string
	mqttSNNELAuthToken     string
	snNELCtrlFallbackURL   string
	snNELCtrlFallbackToken string

	ipSNCacheTTL  time.Duration
	snNELCacheTTL time.Duration
	httpClient    *http.Client

	ipSNMu    sync.RWMutex
	ipSNCache []glxIPSNCacheEntry

	accMu     sync.RWMutex
	accConfig glxEdgeAccConfig

	snNELMu    sync.RWMutex
	snNELCache map[string]glxSNNELCacheEntry
}

type glxIPSNCacheEntry struct {
	Prefix    netip.Prefix
	SN        string
	ExpiresAt time.Time
}

type glxSNNELCacheEntry struct {
	NELs      []string
	ExpiresAt time.Time
}

type glxEdgeAccGroup struct {
	Name       string   `json:"name"`
	Code       string   `json:"code"`
	ExportList []string `json:"exportList"`
	Default    bool     `json:"default"`
	WhiteIP    string   `json:"whiteIp,omitempty"`
}

type glxEdgeVNetIPExport struct {
	Serial   string   `json:"serial"`
	VNetIP   string   `json:"vnetIp"`
	ExportIP []string `json:"exportIp"`
}

type glxEdgeVNetIPUpdate struct {
	VNetIP     string                `json:"vnetip"`
	ExportEdge []glxEdgeVNetIPExport `json:"exportEdge"`
}

type glxEdgeAccConfig struct {
	Mode      int                  `json:"mode"`
	Direction int                  `json:"direction"`
	Groups    []glxEdgeAccGroup    `json:"groups"`
	VnetIP    *glxEdgeVNetIPUpdate `json:"vnetIp,omitempty"`
}

type glxVNetIPMapping struct {
	SN       string
	Prefixes []netip.Prefix
}

func newGLXLocalRouteResolver(option *GLXOption) *glxLocalRouteResolver {
	runtimeDir := strings.TrimSpace(option.RouteResolverRuntimeDir)
	if runtimeDir == "" {
		return nil
	}
	resolver := &glxLocalRouteResolver{
		runtimeDir:             runtimeDir,
		homeDir:                strings.TrimSpace(option.RouteResolverHomeDir),
		mqttSNNELQueryURL:      strings.TrimSpace(option.MQTTSNNELQueryURL),
		mqttSNNELAuthToken:     strings.TrimSpace(option.MQTTSNNELAuthToken),
		snNELCtrlFallbackURL:   strings.TrimSpace(option.SNNELCtrlFallbackURL),
		snNELCtrlFallbackToken: strings.TrimSpace(option.SNNELCtrlFallbackToken),
		ipSNCacheTTL:           durationFromMS(option.RouteResolverIPSNTTLMS, glxRouteResolverDefaultIPSNTTL),
		snNELCacheTTL:          durationFromMS(option.RouteResolverSNNELTTLMS, glxRouteResolverDefaultSNNELTTL),
		httpClient: &http.Client{
			Timeout: durationFromMS(option.RouteResolverTimeoutMS, glxRouteResolverDefaultTimeout),
		},
		snNELCache: make(map[string]glxSNNELCacheEntry),
	}
	_ = resolver.loadEdgeAccConfigFromDisk()
	_ = resolver.loadVNetIPMappingsFromDisk()
	return resolver
}

func durationFromMS(raw int, fallback time.Duration) time.Duration {
	if raw <= 0 {
		return fallback
	}
	return time.Duration(raw) * time.Millisecond
}

func (r *glxLocalRouteResolver) Resolve(ctx context.Context, dst netip.Addr) (routeExt uint8, routeLabel uint32, source, sn, nel string, err error) {
	sn, source, err = r.resolveSNByDstIP(ctx, dst)
	if err != nil {
		return 0, 0, "", "", "", err
	}
	nels, nelSource, err := r.resolveNELBySN(ctx, sn)
	if err != nil {
		return 0, 0, "", sn, "", err
	}
	if len(nels) == 0 {
		return 0, 0, "", sn, "", errors.New("empty nels for sn")
	}
	nel = strings.TrimSpace(nels[0])
	route40, ok := glxNELAddrToRouteLabel(nel)
	if !ok || route40 == 0 {
		return 0, 0, "", sn, nel, fmt.Errorf("invalid nel for route label: %q", nel)
	}
	if nelSource != "" {
		source = nelSource
	}
	return uint8((route40 >> 32) & 0xff), uint32(route40 & 0xffffffff), source, sn, nel, nil
}

func (r *glxLocalRouteResolver) resolveSNByDstIP(_ context.Context, dst netip.Addr) (sn string, source string, err error) {
	if hitSN, ok := r.lookupSNSafely(dst); ok {
		return hitSN, "ip-prefix-map", nil
	}
	sn, _, err = r.lookupSNByACC()
	if err != nil {
		return "", "", err
	}
	return sn, "acc-exportList-only", nil
}

func (r *glxLocalRouteResolver) lookupSNSafely(dst netip.Addr) (string, bool) {
	now := time.Now()
	bestBits := -1
	bestSN := ""
	r.ipSNMu.RLock()
	entries := r.ipSNCache
	for _, item := range entries {
		if !item.ExpiresAt.IsZero() && now.After(item.ExpiresAt) {
			continue
		}
		if !item.Prefix.Contains(dst) {
			continue
		}
		if item.Prefix.Bits() > bestBits {
			bestBits = item.Prefix.Bits()
			bestSN = item.SN
		}
	}
	r.ipSNMu.RUnlock()
	return bestSN, bestBits >= 0
}

func (r *glxLocalRouteResolver) lookupSNByACC() (string, string, error) {
	r.accMu.RLock()
	cfg := r.accConfig
	r.accMu.RUnlock()
	if len(cfg.Groups) == 0 {
		return "", "", errors.New("NO_EXPORT_SN_FROM_ACC: empty groups")
	}
	for _, g := range cfg.Groups {
		if !g.Default {
			continue
		}
		if sn, ok := glxFirstExportSN(g.ExportList); ok {
			return sn, glxGroupNameOrCode(g), nil
		}
	}
	for _, g := range cfg.Groups {
		if sn, ok := glxFirstExportSN(g.ExportList); ok {
			return sn, glxGroupNameOrCode(g), nil
		}
	}
	return "", "", errors.New("NO_EXPORT_SN_FROM_ACC: groups have no valid exportList")
}

func (r *glxLocalRouteResolver) resolveNELBySN(ctx context.Context, sn string) ([]string, string, error) {
	sn = strings.TrimSpace(sn)
	if sn == "" {
		return nil, "", errors.New("empty sn")
	}
	if nels, ok := r.lookupNELBySN(sn); ok {
		return nels, "mqtt-cache", nil
	}
	nels, err := r.fetchNELBySN(ctx, sn)
	if err != nil {
		return nil, "", err
	}
	r.snNELMu.Lock()
	r.snNELCache[sn] = glxSNNELCacheEntry{
		NELs:      append([]string(nil), nels...),
		ExpiresAt: time.Now().Add(r.snNELCacheTTL),
	}
	r.snNELMu.Unlock()
	return nels, "mqtt-target-nel", nil
}

func (r *glxLocalRouteResolver) lookupNELBySN(sn string) ([]string, bool) {
	now := time.Now()
	r.snNELMu.RLock()
	item, ok := r.snNELCache[sn]
	r.snNELMu.RUnlock()
	if !ok || now.After(item.ExpiresAt) || len(item.NELs) == 0 {
		return nil, false
	}
	return append([]string(nil), item.NELs...), true
}

func (r *glxLocalRouteResolver) fetchNELBySN(ctx context.Context, sn string) ([]string, error) {
	queryURL := strings.TrimSpace(r.mqttSNNELQueryURL)
	if queryURL == "" {
		return nil, errors.New("mqtt sn->nel query url is empty")
	}
	_ = r.subscribeMQTTDeviceTopicBySN(ctx, sn)
	queryBySN := func() ([]string, error) {
		targetURL := queryURL
		if strings.Contains(targetURL, "{sn}") {
			targetURL = strings.ReplaceAll(targetURL, "{sn}", sn)
		} else {
			targetURL = strings.TrimRight(targetURL, "/") + "/" + sn
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return nil, err
		}
		if r.mqttSNNELAuthToken != "" {
			req.Header.Set("Authorization", "Bearer "+r.mqttSNNELAuthToken)
		}
		resp, err := r.httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode >= 300 {
			return nil, fmt.Errorf("mqtt sn->nel status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		nels, err := parseGLXMQTTSNToNELBody(body)
		if err != nil {
			return nil, err
		}
		if len(nels) == 0 {
			return nil, errors.New("mqtt sn->nel empty nels")
		}
		return nels, nil
	}

	nels, err := queryBySN()
	if err == nil && len(nels) > 0 {
		return nels, nil
	}
	_ = r.triggerMQTTQueryDevices(ctx)
	time.Sleep(350 * time.Millisecond)
	nels, retryErr := queryBySN()
	if retryErr == nil && len(nels) > 0 {
		return nels, nil
	}
	if retryErr != nil {
		return nil, retryErr
	}

	fallbackURL := strings.TrimSpace(r.snNELCtrlFallbackURL)
	if fallbackURL == "" {
		return nil, errors.New("mqtt sn->nel empty nels after retry")
	}
	targetURL := fallbackURL
	if strings.Contains(targetURL, "{sn}") {
		targetURL = strings.ReplaceAll(targetURL, "{sn}", sn)
	} else {
		targetURL = strings.TrimRight(targetURL, "/") + "/" + sn
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	if r.snNELCtrlFallbackToken != "" {
		req.Header.Set("Authorization", "Bearer "+r.snNELCtrlFallbackToken)
	}
	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("ctrl fallback status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	nels, err = parseGLXMQTTSNToNELBody(body)
	if err != nil {
		return nil, err
	}
	if len(nels) == 0 {
		return nil, errors.New("ctrl fallback empty nels")
	}
	return nels, nil
}

func (r *glxLocalRouteResolver) subscribeMQTTDeviceTopicBySN(ctx context.Context, sn string) error {
	queryURL := strings.TrimSpace(r.mqttSNNELQueryURL)
	if queryURL == "" {
		return errors.New("mqtt sn->nel query url is empty")
	}
	base := queryURL
	if idx := strings.Index(base, "/v1/nel"); idx >= 0 {
		base = base[:idx] + "/v1/subscribeDevice"
	} else {
		base = strings.TrimRight(base, "/") + "/v1/subscribeDevice"
	}
	raw, _ := json.Marshal(map[string]any{"sn": strings.TrimSpace(sn), "device_id": strings.TrimSpace(sn)})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if r.mqttSNNELAuthToken != "" {
		req.Header.Set("Authorization", "Bearer "+r.mqttSNNELAuthToken)
	}
	resp, err := r.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("mqtt subscribeDevice status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func (r *glxLocalRouteResolver) triggerMQTTQueryDevices(ctx context.Context) error {
	queryURL := strings.TrimSpace(r.mqttSNNELQueryURL)
	if queryURL == "" {
		return errors.New("mqtt sn->nel query url is empty")
	}
	base := queryURL
	if idx := strings.Index(base, "/v1/nel"); idx >= 0 {
		base = base[:idx] + "/v1/queryDevices"
	} else {
		base = strings.TrimRight(base, "/") + "/v1/queryDevices"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base, nil)
	if err != nil {
		return err
	}
	if r.mqttSNNELAuthToken != "" {
		req.Header.Set("Authorization", "Bearer "+r.mqttSNNELAuthToken)
	}
	resp, err := r.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("mqtt queryDevices status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func parseGLXMQTTSNToNELBody(body []byte) ([]string, error) {
	type payload struct {
		SN   string   `json:"sn"`
		NELs []string `json:"nels"`
	}
	parse := func(raw json.RawMessage) ([]string, error) {
		var p payload
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return normalizeGLXNELs(p.NELs), nil
	}
	var direct payload
	if err := json.Unmarshal(body, &direct); err == nil && len(direct.NELs) > 0 {
		return normalizeGLXNELs(direct.NELs), nil
	}
	var env struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err == nil && len(env.Data) > 0 && string(env.Data) != "null" {
		nels, parseErr := parse(env.Data)
		if parseErr == nil && len(nels) > 0 {
			return nels, nil
		}
	}
	return nil, fmt.Errorf("decode mqtt sn->nel failed: %s", strings.TrimSpace(string(body)))
}

func normalizeGLXNELs(in []string) []string {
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

func glxNELAddrToRouteLabel(addr string) (uint64, bool) {
	parts := strings.Split(strings.TrimSpace(addr), ".")
	if len(parts) != 3 {
		return 0, false
	}
	n, err1 := strconv.ParseUint(parts[0], 10, 64)
	e, err2 := strconv.ParseUint(parts[1], 10, 64)
	l, err3 := strconv.ParseUint(parts[2], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, false
	}
	label := ((n << 20) & 0xfffff00000) | ((e & 0xffff) << 4) | (l & 0xf)
	label &= 0xffffffffff
	return label, true
}

func glxFirstExportSN(exportList []string) (string, bool) {
	for _, one := range exportList {
		v := strings.TrimSpace(one)
		if v != "" {
			return v, true
		}
	}
	return "", false
}

func glxGroupNameOrCode(g glxEdgeAccGroup) string {
	if v := strings.TrimSpace(g.Name); v != "" {
		return v
	}
	if v := strings.TrimSpace(g.Code); v != "" {
		return v
	}
	return "unknown"
}

func (r *glxLocalRouteResolver) rebuildIPSNCache(vnetOverride glxEdgeVNetIPUpdate, accOverride glxEdgeAccConfig) {
	items := make([]glxIPSNCacheEntry, 0, 64)
	now := time.Now()

	vnet := vnetOverride
	if len(vnet.ExportEdge) == 0 {
		if loaded, err := r.readVNetIPUpdateFromDisk(); err == nil {
			vnet = loaded
		}
	}
	if mappings, err := buildGLXVNetMappings(vnet.ExportEdge); err == nil {
		for _, m := range mappings {
			for _, pfx := range m.Prefixes {
				items = append(items, glxIPSNCacheEntry{
					Prefix:    pfx,
					SN:        m.SN,
					ExpiresAt: now.Add(r.ipSNCacheTTL),
				})
			}
		}
	}

	acc := accOverride
	if len(acc.Groups) == 0 {
		r.accMu.RLock()
		acc = r.accConfig
		r.accMu.RUnlock()
		if len(acc.Groups) == 0 {
			if loaded, err := r.readEdgeAccFromDisk(); err == nil {
				acc = loaded
			}
		}
	}
	items = append(items, r.buildEntriesFromACCWhiteIP(acc, now)...)
	sort.SliceStable(items, func(i, j int) bool { return items[i].Prefix.Bits() > items[j].Prefix.Bits() })
	r.ipSNMu.Lock()
	r.ipSNCache = items
	r.ipSNMu.Unlock()
}

func (r *glxLocalRouteResolver) buildEntriesFromACCWhiteIP(acc glxEdgeAccConfig, now time.Time) []glxIPSNCacheEntry {
	out := make([]glxIPSNCacheEntry, 0, 64)
	for _, g := range acc.Groups {
		sn, ok := glxFirstExportSN(g.ExportList)
		if !ok {
			continue
		}
		whiteIPFile := strings.TrimSpace(g.WhiteIP)
		if whiteIPFile == "" {
			continue
		}
		prefixes := r.readPrefixesFromACCFile(whiteIPFile)
		for _, pfx := range prefixes {
			out = append(out, glxIPSNCacheEntry{
				Prefix:    pfx,
				SN:        sn,
				ExpiresAt: now.Add(r.ipSNCacheTTL),
			})
		}
	}
	return out
}

func (r *glxLocalRouteResolver) readPrefixesFromACCFile(name string) []netip.Prefix {
	path := r.resolveACCDataFile(name)
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	lines := strings.Split(string(raw), "\n")
	out := make([]netip.Prefix, 0, len(lines))
	for _, line := range lines {
		v := strings.TrimSpace(line)
		if v == "" || strings.HasPrefix(v, "#") {
			continue
		}
		v = strings.Fields(v)[0]
		if strings.Contains(v, "/") {
			if p, err := netip.ParsePrefix(v); err == nil {
				out = append(out, p)
			}
			continue
		}
		if addr, err := netip.ParseAddr(v); err == nil {
			bits := 32
			if addr.Is6() {
				bits = 128
			}
			out = append(out, netip.PrefixFrom(addr, bits))
		}
	}
	return out
}

func (r *glxLocalRouteResolver) resolveACCDataFile(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	if filepath.IsAbs(name) {
		if _, err := os.Stat(name); err == nil {
			return name
		}
		return ""
	}
	candidates := []string{
		filepath.Join(r.runtimeDir, "conf.d", name),
		filepath.Join(r.homeDir, "conf.d", name),
		filepath.Join(r.homeDir, "obc", "turbo", "conf.d", name),
		filepath.Join(r.homeDir, "app", "runtime", "conf.d", name),
	}
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return ""
}

func buildGLXVNetMappings(exports []glxEdgeVNetIPExport) ([]glxVNetIPMapping, error) {
	out := make([]glxVNetIPMapping, 0, len(exports))
	for _, ex := range exports {
		sn := strings.TrimSpace(ex.Serial)
		if sn == "" {
			continue
		}
		prefixes := make([]netip.Prefix, 0, len(ex.ExportIP))
		for _, one := range ex.ExportIP {
			if pfx, ok := parseGLXVNetIPPrefix(one); ok {
				prefixes = append(prefixes, pfx)
			}
		}
		if len(prefixes) == 0 {
			continue
		}
		out = append(out, glxVNetIPMapping{SN: sn, Prefixes: prefixes})
	}
	if len(out) == 0 {
		return nil, errors.New("vnetip mapping empty")
	}
	return out, nil
}

func parseGLXVNetIPPrefix(raw string) (netip.Prefix, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return netip.Prefix{}, false
	}
	if strings.Contains(raw, "/") {
		pfx, err := netip.ParsePrefix(raw)
		if err != nil {
			return netip.Prefix{}, false
		}
		return pfx, true
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return netip.Prefix{}, false
	}
	bits := 32
	if addr.Is6() {
		bits = 128
	}
	return netip.PrefixFrom(addr, bits), true
}

func (r *glxLocalRouteResolver) mappingFilePath() string {
	return filepath.Join(r.runtimeDir, "vnetip-mapping.json")
}

func (r *glxLocalRouteResolver) accConfigFilePath() string {
	return filepath.Join(r.runtimeDir, "edge-acc-config.json")
}

func (r *glxLocalRouteResolver) readVNetIPUpdateFromDisk() (glxEdgeVNetIPUpdate, error) {
	raw, err := os.ReadFile(r.mappingFilePath())
	if err != nil {
		return glxEdgeVNetIPUpdate{}, err
	}
	var req glxEdgeVNetIPUpdate
	if err := json.Unmarshal(raw, &req); err != nil {
		return glxEdgeVNetIPUpdate{}, err
	}
	return req, nil
}

func (r *glxLocalRouteResolver) loadVNetIPMappingsFromDisk() error {
	req, err := r.readVNetIPUpdateFromDisk()
	if err != nil {
		return err
	}
	r.rebuildIPSNCache(req, glxEdgeAccConfig{})
	return nil
}

func (r *glxLocalRouteResolver) readEdgeAccFromDisk() (glxEdgeAccConfig, error) {
	raw, err := os.ReadFile(r.accConfigFilePath())
	if err != nil {
		return glxEdgeAccConfig{}, err
	}
	var req glxEdgeAccConfig
	if err := json.Unmarshal(raw, &req); err != nil {
		return glxEdgeAccConfig{}, err
	}
	return req, nil
}

func (r *glxLocalRouteResolver) loadEdgeAccConfigFromDisk() error {
	req, err := r.readEdgeAccFromDisk()
	if err != nil {
		return err
	}
	r.accMu.Lock()
	r.accConfig = req
	r.accMu.Unlock()
	r.rebuildIPSNCache(glxEdgeVNetIPUpdate{}, req)
	return nil
}
