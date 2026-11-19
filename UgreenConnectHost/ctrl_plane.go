package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"go4.org/netipx"
)

const defaultCtrlSignSalt = "1dKjNmesChKJESxURFMTwP57eiGV1ki5KhFa1hwzbY4xNwNbwb3vwsaEcBrQ8GnK"

type ctrlSignMode string

const (
	ctrlSignModeNoSecret   ctrlSignMode = "no-secret"
	ctrlSignModeSecretTail ctrlSignMode = "secret-tail"
	ctrlSignModeSecretMid  ctrlSignMode = "secret-mid"
)

type ctrlAuthMode string

const (
	ctrlAuthAuto       ctrlAuthMode = "auto"
	ctrlAuthBearer     ctrlAuthMode = "bearer"
	ctrlAuthDeviceSign ctrlAuthMode = "device-sign"
)

type saseConnectPayload struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type edgeNodeConnectionPayload struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type ugreenConnectRegisterData struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Serial      string `json:"serial"`
	DeviceType  string `json:"deviceType"`
	MirrorType  string `json:"mirrorType"`
	DisplayType string `json:"displayType"`
}

type rawIPRouteEntry struct {
	CIDR       string
	PrefixBits int
	RouteExt   uint8
	RouteLabel uint32
}

type ncLink struct {
	Name       string
	RemoteIP   string
	RemotePort int
	IsTCP      bool
	TunnelID   int
	LinkID     int
	RouteExt   uint8
	RouteLabel uint32
}

func (s *supervisor) fetchUgreenConnectRegister() (ugreenConnectRegisterData, error) {
	var out ugreenConnectRegisterData
	respBody, status, err := s.callBusiness(http.MethodPost, "/api/ugreen-connect/register", map[string]any{}, true)
	if err != nil {
		return out, err
	}
	if status >= 300 {
		return out, fmt.Errorf("ugreen-connect register status %d: %s", status, string(respBody))
	}
	var envelope struct {
		Code    int                      `json:"code"`
		Message string                   `json:"message"`
		Data    ugreenConnectRegisterData `json:"data"`
	}
	if err := json.Unmarshal(respBody, &envelope); err != nil {
		return out, fmt.Errorf("decode ugreen-connect register: %w", err)
	}
	if envelope.Code != 0 {
		return out, fmt.Errorf("ugreen-connect register biz code=%d message=%s", envelope.Code, envelope.Message)
	}
	return envelope.Data, nil
}

func normalizeCtrlDevice(device string) string {
	d := strings.ToLower(strings.TrimSpace(device))
	switch d {
	case "", "node", "edge_node", "edgenode":
		return "edge"
	default:
		return d
	}
}

func mapRegisterDeviceTypeToCtrlDevice(deviceType string) string {
	d := strings.ToUpper(strings.TrimSpace(deviceType))
	switch d {
	case "EDGE", "EDGE_NODE", "NODE":
		return "edge"
	case "":
		return ""
	default:
		return normalizeCtrlDevice(d)
	}
}

func (s *supervisor) assertCtrlIdentityReady() error {
	device := normalizeCtrlDevice(s.cfg.ctrlDevice)
	serial := strings.TrimSpace(s.cfg.ctrlSerial)
	if device != "edge" {
		return fmt.Errorf("ctrl identity invalid: device must be edge, got %q", device)
	}
	if serial == "" {
		return errors.New("ctrl identity invalid: serial is empty")
	}
	s.mu.Lock()
	regDevice := strings.TrimSpace(s.registeredDevice)
	regSerial := strings.TrimSpace(s.registeredSerial)
	s.mu.Unlock()
	if regDevice != "" && device != regDevice {
		return fmt.Errorf("ctrl identity mismatch: active device=%q registered device=%q", device, regDevice)
	}
	if regSerial != "" && serial != regSerial {
		return fmt.Errorf("ctrl identity mismatch: active serial=%q registered serial=%q", serial, regSerial)
	}
	return nil
}

func (s *supervisor) fetchSaseConnectPayload() (map[string]any, error) {
	body := map[string]any{
		"accountType": 0,
		"accountId":   0,
		"device":      normalizeCtrlDevice(s.cfg.ctrlDevice),
		"platform":    "WINDOWS",
		"terminalCode": func() string {
			if s.cfg.ctrlSerial != "" {
				return s.cfg.ctrlSerial
			}
			return "UNKNOWN"
		}(),
	}
	respBody, status, err := s.callCtrl(http.MethodPost, "/ctrl/v1/sase/connect", body)
	if err != nil {
		return nil, err
	}
	if status >= 300 {
		return nil, fmt.Errorf("sase connect status %d: %s", status, string(respBody))
	}
	var envelope saseConnectPayload
	if err := json.Unmarshal(respBody, &envelope); err != nil {
		return nil, fmt.Errorf("decode sase connect: %w", err)
	}
	if envelope.Code != 0 {
		return nil, fmt.Errorf("sase connect biz code=%d message=%s", envelope.Code, envelope.Message)
	}
	var payload map[string]any
	if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return map[string]any{}, nil
	}
	if err := json.Unmarshal(envelope.Data, &payload); err != nil {
		return nil, fmt.Errorf("decode sase connect data: %w", err)
	}
	return payload, nil
}

func (s *supervisor) fetchEdgeNodeConnectionPayload() (map[string]any, error) {
	respBody, status, err := s.callCtrl(http.MethodGet, "/ctrl/v1/edgeNode/acceleration", nil)
	if err != nil {
		return nil, err
	}
	if status >= 300 {
		return nil, fmt.Errorf("edge node acceleration status %d: %s", status, string(respBody))
	}
	var envelope edgeNodeConnectionPayload
	if err := json.Unmarshal(respBody, &envelope); err != nil {
		return nil, fmt.Errorf("decode edge node acceleration: %w", err)
	}
	if envelope.Code != 0 {
		return nil, fmt.Errorf("edge node acceleration biz code=%d message=%s", envelope.Code, envelope.Message)
	}
	var payload map[string]any
	if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return map[string]any{}, nil
	}
	if err := json.Unmarshal(envelope.Data, &payload); err != nil {
		return nil, fmt.Errorf("decode edge node acceleration data: %w", err)
	}
	return payload, nil
}

func previewJSON(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	s := strings.TrimSpace(string(raw))
	if len(s) <= 1024 {
		return s
	}
	return s[:1024]
}

func (s *supervisor) callCtrl(method, path string, body any) ([]byte, int, error) {
	if s.cfg.ctrlAPIBaseURL == "" {
		return nil, 0, errors.New("ctrl-api-base-url is empty")
	}
	if err := s.assertCtrlIdentityReady(); err != nil {
		return nil, 0, err
	}
	base := strings.TrimRight(s.cfg.ctrlAPIBaseURL, "/")
	url := base + path
	var payloadBytes []byte
	if body != nil {
		var err error
		payloadBytes, err = json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
	}

	tokenHint := ""
	if s.authGateway != nil {
		tokenHint = s.authGateway.tokenHint()
	}
	exePath, _ := os.Executable()
	s.writeJSONSnapshot("ctrl-request-identity.json", map[string]any{
		"at":            time.Now().Format(time.RFC3339Nano),
		"method":        method,
		"path":          path,
		"authMode":      string(s.cfg.ctrlAuthMode),
		"device":        normalizeCtrlDevice(s.cfg.ctrlDevice),
		"serial":        strings.TrimSpace(s.cfg.ctrlSerial),
		"hasCtrlSecret": strings.TrimSpace(s.cfg.ctrlSecret) != "",
		"pid":           os.Getpid(),
		"process":       exePath,
		"tokenHint":     tokenHint,
	})

	// auto: try bearer first then fallback to device-sign
	mode := s.cfg.ctrlAuthMode
	if mode == ctrlAuthAuto {
		b, code, err := s.doCtrlRequest(method, url, payloadBytes, ctrlAuthBearer)
		bizCode, hasBizCode := parseBizCode(b)
		if err == nil && code < 500 && code != http.StatusUnauthorized && code != http.StatusForbidden && (!hasBizCode || bizCode == 0) {
			return b, code, nil
		}
		return s.doCtrlRequest(method, url, payloadBytes, ctrlAuthDeviceSign)
	}
	return s.doCtrlRequest(method, url, payloadBytes, mode)
}

func (s *supervisor) callBusiness(method, path string, body any, withAuth bool) ([]byte, int, error) {
	if s.cfg.businessAPIBaseURL == "" {
		return nil, 0, errors.New("business-api-base-url is empty")
	}
	base := strings.TrimRight(s.cfg.businessAPIBaseURL, "/")
	targetURL := base + path
	var payloadBytes []byte
	if body != nil {
		var err error
		payloadBytes, err = json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.businessAPITimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, targetURL, bytes.NewReader(payloadBytes))
	if err != nil {
		return nil, 0, err
	}
	if len(payloadBytes) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if withAuth && s.authGateway != nil {
		token, tokenErr := s.authGateway.getAccessToken(true)
		if tokenErr != nil {
			return nil, 0, tokenErr
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := s.outboundHTTPClient().Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	return respBody, resp.StatusCode, nil
}

func parseBizCode(body []byte) (int, bool) {
	var envelope struct {
		Code *int `json:"code"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil || envelope.Code == nil {
		return 0, false
	}
	return *envelope.Code, true
}

func (s *supervisor) doCtrlRequest(method, url string, payload []byte, mode ctrlAuthMode) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.businessAPITimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(payload))
	if err != nil {
		return nil, 0, err
	}
	if len(payload) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	switch mode {
	case ctrlAuthBearer:
		if s.authGateway != nil {
			if token, tokenErr := s.authGateway.getAccessToken(true); tokenErr == nil && token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
		}
	case ctrlAuthDeviceSign:
		if s.cfg.ctrlSecret == "" {
			_ = s.ensureCtrlSecret()
		}
		s.fillCtrlSignHeaders(req, true)
	}

	resp, err := s.outboundHTTPClient().Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	return respBody, resp.StatusCode, nil
}

func (s *supervisor) ensureCtrlSecret() error {
	secret, err := s.ensureCtrlSecretForDevice("edge")
	if err != nil {
		return err
	}
	s.cfg.ctrlSecret = secret
	return nil
}

func (s *supervisor) ensureCtrlSecretForDevice(device string) (string, error) {
	if err := s.assertCtrlIdentityReady(); err != nil {
		return "", err
	}
	device = strings.ToLower(strings.TrimSpace(device))
	if device == "" {
		device = "edge"
	}
	if device == "edge" && s.cfg.ctrlSecret != "" {
		return s.cfg.ctrlSecret, nil
	}

	modes := []ctrlSignMode{ctrlSignModeNoSecret}
	if device == "node" && strings.TrimSpace(s.cfg.ctrlSecret) != "" {
		modes = append(modes, ctrlSignModeSecretTail)
	}

	var lastErr error
	for i, mode := range modes {
		secret, err := s.fetchCtrlSecretByMode(device, mode)
		if err == nil {
			if device == "edge" {
				s.cfg.ctrlSecret = secret
			}
			return secret, nil
		}
		lastErr = err
		_ = i
		_ = mode
	}
	if lastErr == nil {
		lastErr = errors.New("secret key fetch failed")
	}
	return "", lastErr
}

func (s *supervisor) fetchCtrlSecretByMode(device string, mode ctrlSignMode) (string, error) {
	base := strings.TrimRight(s.cfg.ctrlAPIBaseURL, "/")
	u := base + "/ctrl/v1/secret/key"
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	s.fillCtrlSignHeadersForDeviceByMode(req, device, strings.TrimSpace(s.cfg.ctrlSecret), mode)
	resp, err := s.outboundHTTPClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("secret key status %d: %s", resp.StatusCode, string(body))
	}
	var envelope struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    string `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return "", err
	}
	if envelope.Code != 0 || strings.TrimSpace(envelope.Data) == "" {
		return "", fmt.Errorf("secret key code=%d message=%s", envelope.Code, envelope.Message)
	}
	return envelope.Data, nil
}

func (s *supervisor) fillCtrlSignHeaders(req *http.Request, includeSecret bool) {
	s.fillCtrlSignHeadersForDevice(req, includeSecret, "edge")
}

func (s *supervisor) fillCtrlSignHeadersForDevice(req *http.Request, includeSecret bool, device string) {
	mode := ctrlSignModeNoSecret
	if includeSecret {
		mode = ctrlSignModeSecretTail
	}
	s.fillCtrlSignHeadersForDeviceByMode(req, device, strings.TrimSpace(s.cfg.ctrlSecret), mode)
}

func (s *supervisor) fillCtrlSignHeadersForDeviceWithSecret(req *http.Request, device, secret string) {
	s.fillCtrlSignHeadersForDeviceByMode(req, device, secret, ctrlSignModeSecretTail)
}

func (s *supervisor) fillCtrlSignHeadersForDeviceByMode(req *http.Request, device, secret string, mode ctrlSignMode) {
	device = strings.ToLower(strings.TrimSpace(device))
	if device == "" {
		device = "edge"
	}
	serial := strings.TrimSpace(s.cfg.ctrlSerial)
	ts := fmt.Sprintf("%d", time.Now().UnixMilli())
	secret = strings.TrimSpace(secret)

	signSource := device + serial + ts
	switch mode {
	case ctrlSignModeSecretTail:
		signSource = device + serial + ts + secret
	case ctrlSignModeSecretMid:
		signSource = device + serial + secret + ts
	}
	signSource += s.cfg.ctrlSignSalt
	sum := md5.Sum([]byte(signSource))

	req.Header.Set("device", device)
	req.Header.Set("serial", serial)
	req.Header.Set("timestamp", ts)
	req.Header.Set("sign", hex.EncodeToString(sum[:]))
	req.Header.Set("lang", "zh_CN")
}

func (s *supervisor) apiCtrlProxy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost && r.Method != http.MethodHead {
		writeAPIErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api")
	if !strings.HasPrefix(path, "/ctrl/") && !strings.HasPrefix(path, "/msg/") {
		writeAPIErr(w, http.StatusBadRequest, "invalid ctrl path")
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeAPIErr(w, http.StatusBadGateway, err.Error())
		return
	}
	_ = r.Body.Close()
	base := strings.TrimRight(s.cfg.ctrlAPIBaseURL, "/")
	target, err := url.Parse(base + path)
	if err != nil {
		writeAPIErr(w, http.StatusBadGateway, err.Error())
		return
	}
	target.RawQuery = r.URL.RawQuery

	mode := s.cfg.ctrlAuthMode
	if mode == ctrlAuthAuto {
		mode = ctrlAuthDeviceSign
	}

	req, err := http.NewRequestWithContext(r.Context(), r.Method, target.String(), bytes.NewReader(body))
	if err != nil {
		writeAPIErr(w, http.StatusBadGateway, err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if mode == ctrlAuthBearer {
		if s.authGateway != nil {
			if token, tokenErr := s.authGateway.getAccessToken(true); tokenErr == nil && token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
		}
	} else {
		if s.cfg.ctrlSecret == "" {
			_ = s.ensureCtrlSecret()
		}
		s.fillCtrlSignHeaders(req, true)
	}

	resp, err := s.outboundHTTPClient().Do(req)
	if err != nil {
		writeAPIErr(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	writeRawJSON(w, resp.StatusCode, respBody)
}

func (s *supervisor) writeJSONSnapshot(name string, payload any) {
	if !s.shouldPersistSnapshot(name) {
		return
	}
	p := filepath.Join(s.cfg.runtimeDir, name)
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(p, b, 0o644)
}

// writeJSONSnapshotAtomic is reserved for state files that can seed a runtime
// decision. Ordinary diagnostic snapshots keep the cheaper direct-write path.
func (s *supervisor) writeJSONSnapshotAtomic(name string, payload any) {
	if !s.shouldPersistSnapshot(name) {
		return
	}
	p := filepath.Join(s.cfg.runtimeDir, name)
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return
	}
	// The white-domain pool is read during restart and must never be observed
	// half serialized. Close the temp file before publishing it.
	tmp, err := os.CreateTemp(filepath.Dir(p), "."+filepath.Base(p)+".tmp-*")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	closed := false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		_ = os.Remove(tmpName)
	}()
	if _, err := tmp.Write(b); err != nil {
		return
	}
	if err := tmp.Chmod(0o644); err != nil {
		return
	}
	if err := tmp.Close(); err != nil {
		closed = true
		return
	}
	closed = true
	if err := os.Rename(tmpName, p); err == nil {
		return
	}
	// Windows does not replace an existing destination with Rename. Removing
	// only this known snapshot path is safe; the next rename still publishes a
	// complete file.
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return
	}
	_ = os.Rename(tmpName, p)
}

type coreRenderOptions struct {
	androidInheritedTunFD int
}

const (
	accModeFullTunnel = 0
	accModeFull       = 1
	accModeTargeted   = 2

	accDirectionOutbound = 0
	accDirectionInbound  = 1

	defaultProxyGroupName = "PROXY_DEFAULT"
	compatProxyGroupName  = "PROXY"

	accelerationFakeIPRange     = "198.18.0.1/16"
	accelerationFakeIPRouteCIDR = "198.18.0.0/16"
	controlPlaneBypassTTL       = 5 * time.Minute
	controlPlaneResolveTimeout  = 2 * time.Second
)

type accRoutingGroup struct {
	Group     edgeAccGroup
	ProxyName string
	IsDefault bool
}

type accRoutingContext struct {
	Mode                    int
	Direction               int
	GeoIPReady              bool
	DefaultExit             string
	Groups                  []accRoutingGroup
	CNCIDRs                 []string
	DynamicWhiteDomainCIDRs []string
	DynamicWhiteDomainRules []accResolvedWhiteDomainRule
	ExitTargets             []accExitTarget
	RequiredExitCodes       []string
	ExitGeneration          uint64
	ExitTargetError         string
}

type controlPlaneBypassTargets struct {
	Domains []string
	CIDRs   []string
}

func (s *supervisor) renderCoreConfigYAMLFromPayload(sase, edge map[string]any, nelRaw string) ([]byte, error) {
	return s.renderCoreConfigYAMLFromPayloadOpts(sase, edge, nelRaw, coreRenderOptions{})
}

func (s *supervisor) renderCoreConfigYAMLFromPayloadOpts(sase, edge map[string]any, nelRaw string, opts coreRenderOptions) ([]byte, error) {
	hostDebugf("[RENDER] Step 1: starting renderCoreConfigYAMLFromPayload...")
	spec := s.currentDataplaneSpecForPayload(sase)
	dnsPrimary, dnsFallback := dataplanePrimaryAndFallbackDNS(spec)
	forwardType := int64(0)
	var cidrs []string

	if cfg, ok := sase["config"].(map[string]any); ok {
		if v, ok := cfg["forwardType"].(float64); ok {
			forwardType = int64(v)
		}
		if lst, ok := cfg["networkList"].([]any); ok {
			for _, item := range lst {
				if c, ok := item.(string); ok && c != "" {
					cidrs = append(cidrs, c)
				}
			}
		}
		if lst, ok := cfg["connectionNetworks"].([]any); ok {
			for _, item := range lst {
				if c, ok := item.(string); ok && c != "" {
					cidrs = append(cidrs, c)
				}
			}
		}
	}

	links := make([]ncLink, 0)
	for _, item := range parseNCLinks(sase) {
		links = append(links, ncLink{
			Name:       strings.TrimSpace(item.Name),
			RemoteIP:   strings.TrimSpace(item.RemoteIP),
			RemotePort: item.RemotePort,
			IsTCP:      item.IsTCP,
			TunnelID:   int(item.TunnelID),
			LinkID:     int(item.LinkID),
			RouteExt:   item.RouteExt,
			RouteLabel: item.RouteLabel,
		})
	}
	if len(links) == 0 {
		return nil, errors.New("no valid NC links in push payload")
	}
	hostDebugf("[RENDER] Step 2: parsed %d links, calling resolvePrimaryACCRemoteRoute...", len(links))

	resolveAccCtx, resolveAccCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer resolveAccCancel()

	type accResult struct {
		target *accTargetRoute
		state  routeReadyState
		err    error
	}

	accCh := make(chan accResult, 1)
	go func() {
		target, state, err := s.resolvePrimaryACCRemoteRoute()
		accCh <- accResult{target: target, state: state, err: err}
	}()

	var accTarget *accTargetRoute
	select {
	case <-resolveAccCtx.Done():
		return nil, &routePendingError{Reason: "primary acc remote route timeout"}
	case result := <-accCh:
		if result.err != nil {
			if result.state == routeReadyPending {
				hostWarnf("[RENDER] Step 2: resolvePrimaryACCRemoteRoute pending: %v", result.err)
			} else {
				hostWarnf("[RENDER] Step 2: resolvePrimaryACCRemoteRoute failed: %v", result.err)
			}
			return nil, result.err
		} else {
			hostDebugf("[RENDER] Step 2: resolvePrimaryACCRemoteRoute OK, Route40=%d", result.target.Route40)
			accTarget = result.target
		}
	}
	hostDebugf("[RENDER] Step 3: calling buildRawIPRoutesByTunnelPolicy...")
	var route40 uint64
	if accTarget != nil {
		route40 = accTarget.Route40
	}
	routesByTunnel, linkLabelByTunnel, _, _, _, err := s.buildRawIPRoutesByTunnelPolicy(sase, links, route40)
	if err != nil {
		if isRouteTablePreflightLikeError(err) {
			routesByTunnel, linkLabelByTunnel = buildFallbackRawIPRoutesByLinks(links, route40)
			hostWarnf("[RENDER] Step 3: route table preflight failed, fallback err=%v", err)
		} else {
			hostErrorf("[RENDER] Step 3: buildRawIPRoutesByTunnelPolicy FAILED: %v", err)
			return nil, err
		}
	} else {
		hostDebugf("[RENDER] Step 3: buildRawIPRoutesByTunnelPolicy OK")
	}
	hostDebugf("[RENDER] Step 4: processing link routes...")
	for i := range links {
		tid := links[i].TunnelID
		route40, ok := linkLabelByTunnel[tid]
		if !ok {
			if accTarget != nil {
				route40 = accTarget.Route40
			} else {
				route40 = 0
			}
		}
		route40 &= 0xffffffffff
		links[i].RouteExt = uint8((route40 >> 32) & 0xff)
		links[i].RouteLabel = uint32(route40 & 0xffffffff)
	}
	sort.SliceStable(links, func(i, j int) bool {
		if links[i].TunnelID == links[j].TunnelID {
			return links[i].LinkID < links[j].LinkID
		}
		return links[i].TunnelID < links[j].TunnelID
	})
	ncEndpointCIDRs := make([]string, 0, len(links))
	ncEndpointSeen := map[string]struct{}{}
	for _, l := range links {
		ip := strings.TrimSpace(l.RemoteIP)
		if ip == "" {
			continue
		}
		cidr := ip + "/32"
		if _, ok := ncEndpointSeen[cidr]; ok {
			continue
		}
		ncEndpointSeen[cidr] = struct{}{}
		ncEndpointCIDRs = append(ncEndpointCIDRs, cidr)
	}
	if len(ncEndpointCIDRs) == 0 {
		return nil, errors.New("no valid NC endpoint cidrs resolved")
	}
	routeAppliedCount := 0
	accRoutePending := accTarget != nil && accTarget.Route40 == 0
	for _, l := range links {
		routeExt := l.RouteExt
		routeLabel := l.RouteLabel
		if routeExt == 0xff && routeLabel == 0xffffffff {
			return nil, fmt.Errorf("route label invalid for link tunnel=%d link=%d (nel=%q)", l.TunnelID, l.LinkID, strings.TrimSpace(nelRaw))
		}
		if routeExt == 0 && routeLabel == 0 && !accRoutePending {
			return nil, fmt.Errorf("route label empty for link tunnel=%d link=%d (nel=%q)", l.TunnelID, l.LinkID, strings.TrimSpace(nelRaw))
		}
		if routeExt != 0 || routeLabel != 0 {
			routeAppliedCount++
		}
	}

	sb := &strings.Builder{}
	geoipReady := s.accelerationGeoIPReady()
	accRouting := s.currentAccRoutingContext(geoipReady)
	if len(accRouting.Groups) > 0 && accRouting.ExitTargetError != "" {
		return nil, fmt.Errorf("acc exit targets unavailable: %s", accRouting.ExitTargetError)
	}
	payloadMode, err := normalizeGLXDataPayloadMode(s.cfg.glxDataPayloadMode)
	if err != nil {
		return nil, err
	}
	if err := validateFlowL3TransportLinks(payloadMode, links); err != nil {
		return nil, err
	}
	runtimeRules := s.currentRuntimePolicyRules()
	controlBypass := s.currentControlPlaneBypassTargets()
	flowL3LocalAddress := ""
	var flowExitTargets []accExitTarget
	if payloadMode == "flow_over_l3" {
		if s.routeResolver == nil {
			return nil, errors.New("flow_over_l3 route resolver unavailable")
		}
		requiredCodes := requiredACCExitCodes(accRouting, runtimeRules, s.resolveACCDataFile, controlBypass)
		accRouting.RequiredExitCodes = requiredCodes
		requiredTargets, selectErr := selectACCExitTargets(accRouting.ExitTargets, requiredCodes)
		if selectErr != nil {
			return nil, selectErr
		}
		prewarmCtx, prewarmCancel := context.WithTimeout(context.Background(), 15*time.Second)
		prewarmErr := s.ensureFlowL3ExitRoutes(prewarmCtx, requiredTargets)
		prewarmCancel()
		if prewarmErr != nil {
			return nil, prewarmErr
		}
		boundTargets, bindErr := bindFlowL3ExitRoutes(requiredTargets, s.routeResolver.lookupACCDeviceRouteState)
		if bindErr != nil {
			return nil, bindErr
		}
		accRouting.ExitTargets = mergeBoundACCExitTargets(accRouting.ExitTargets, boundTargets)
		flowExitTargets = boundTargets
		if opts.androidInheritedTunFD > 0 {
			flowL3LocalAddress = fmt.Sprintf("%s/%d", dataplaneTunIPv4Address(spec), dataplaneTunIPv4Prefix(spec))
		} else {
			tunValue, tunAddr, ok := s.localVNetTUNAddress()
			if !ok || !tunAddr.Is4() {
				return nil, errors.New("flow_over_l3 requires a Windows VNet IPv4 address")
			}
			flowL3LocalAddress = tunValue
			if !strings.Contains(flowL3LocalAddress, "/") {
				flowL3LocalAddress += "/32"
			}
		}
	}
	if s.usesLegacyWhiteDomainIPPool() {
		accRouting = s.withACCWhiteDomainIPRules(accRouting, runtimeRules, controlBypass)
	} else {
		accRouting.DynamicWhiteDomainRules = nil
		accRouting.DynamicWhiteDomainCIDRs = nil
	}
	compiledBusinessPolicy := compileAccelerationPolicyRules(accRouting, runtimeRules, s.resolveACCDataFile)
	s.writeBlackWhitePolicyStatus(accRouting, compiledBusinessPolicy)
	if compiledBusinessPolicy.Err != nil {
		return nil, compiledBusinessPolicy.Err
	}
	policyProviders, err := persistCompiledPolicyRuleProviders(s.cfg.runtimeDir, compiledBusinessPolicy)
	if err != nil {
		return nil, fmt.Errorf("persist compiled policy rule providers: %w", err)
	}
	if len(policyProviders.Providers) > 0 {
		hostInfof("compiled business policy providers ready: providers=%d", len(policyProviders.Providers))
	}
	dnsHijackPlan := buildWindowsBusinessDNSPlan(opts.androidInheritedTunFD <= 0, s.windowsBusinessDNSHijackServers(spec))
	coreDNSRouteExcludes := buildCoreDNSRouteExcludeAddresses(dnsHijackPlan, dnsPrimary, dnsFallback, accRouting, runtimeRules, s.resolveACCDataFile, controlBypass)
	var routeAddresses []string
	var emitRouteAddresses bool
	var windowsRoutePlan accWindowsRoutePlan
	var windowsRouteManifest accWindowsRoutePlanManifest
	if opts.androidInheritedTunFD > 0 {
		routeAddresses, emitRouteAddresses = buildAccelerationRouteAddresses(accRouting, runtimeRules, s.resolveACCDataFile, controlBypass)
		if dnsHijackPlan.Enabled && emitRouteAddresses {
			routeAddresses = uniqueStrings(append(routeAddresses, dnsHijackPlan.HijackCIDRs...))
		}
	} else {
		windowsRoutePlan = buildAccelerationWindowsRoutePlan(accRouting, runtimeRules, s.resolveACCDataFile)
		if payloadMode == "flow_over_l3" {
			windowsRoutePlan.disableLegacyWhiteDNSGroups()
		}
		windowsRoutePlan.ProtectiveExcludes = canonicalRoutePrefixes(append(append([]string(nil), ncEndpointCIDRs...), controlBypass.CIDRs...))
		windowsRoutePlan.ProtectiveExcludes = canonicalRoutePrefixes(append(windowsRoutePlan.ProtectiveExcludes, coreDNSRouteExcludes...))
		windowsRoutePlan.ProtectiveExcludes = canonicalRoutePrefixes(append(windowsRoutePlan.ProtectiveExcludes, "127.0.0.0/8", "::1/128"))
		if dnsHijackPlan.Enabled {
			windowsRoutePlan.DNSIngress = canonicalRoutePrefixes(dnsHijackPlan.HijackCIDRs)
		}
		windowsRoutePlan.refreshVersion()
		var persistErr error
		windowsRouteManifest, persistErr = persistWindowsRoutePlanGroups(s.cfg.runtimeDir, windowsRoutePlan)
		if persistErr != nil {
			return nil, fmt.Errorf("persist windows route plan groups: %w", persistErr)
		}
	}
	tunAutoRoute := accelerationTunAutoRoute(emitRouteAddresses, routeAddresses)
	if opts.androidInheritedTunFD <= 0 {
		tunAutoRoute = windowsRoutePlan.CaptureAll || len(windowsRoutePlan.TunIncludes) > 0 || len(windowsRoutePlan.DNSIngress) > 0
	}
	tunStrictRoute := accelerationTunStrictRoute(false)
	sb.WriteString("mixed-port: 0\n")
	sb.WriteString("allow-lan: false\n")
	if opts.androidInheritedTunFD > 0 {
		sb.WriteString("ipv6: false\n")
	}
	sb.WriteString("mode: rule\n")
	sb.WriteString(fmt.Sprintf("log-level: %s\n", runtimeCoreLogLevelText()))
	if payloadMode == "flow_over_l3" {
		if err := appendUgreenConnectDataplaneYAMLWithRequired(sb, accRouting.ExitGeneration, flowL3LocalAddress, uint32(dataplaneTunMTU(spec)), links[0], flowExitTargets, accRouting.RequiredExitCodes); err != nil {
			return nil, err
		}
	}
	appendAccelerationSniffer(sb)
	appendACCResolvedWhiteDomainHosts(sb, accRouting.DynamicWhiteDomainRules)
	sb.WriteString("tun:\n")
	sb.WriteString("  enable: true\n")
	effectiveTunStack := strings.ToLower(strings.TrimSpace(s.cfg.tunStack))
	if opts.androidInheritedTunFD > 0 {
		effectiveTunStack = strings.ToLower(strings.TrimSpace(dataplaneTunStack(spec)))
	} else if effectiveTunStack == "" {
		effectiveTunStack = "mixed"
	}
	sb.WriteString(fmt.Sprintf("  stack: %s\n", effectiveTunStack))
	sb.WriteString(fmt.Sprintf("  mtu: %d\n", dataplaneTunMTU(spec)))
	if opts.androidInheritedTunFD > 0 {
		hijackDNS := dataplaneTunHijackDNS(spec)
		sb.WriteString(fmt.Sprintf("  file-descriptor: %d\n", opts.androidInheritedTunFD))
		sb.WriteString("  auto-route: false\n")
		sb.WriteString("  strict-route: false\n")
		sb.WriteString("  auto-detect-interface: false\n")
		sb.WriteString("  inet4-address:\n")
		sb.WriteString(fmt.Sprintf("    - %s/%d\n", dataplaneTunIPv4Address(spec), dataplaneTunIPv4Prefix(spec)))
		sb.WriteString("  inet6-address: []\n")
		sb.WriteString("  dns-hijack:\n")
		for _, one := range hijackDNS {
			value := strings.TrimSpace(one)
			if value == "" {
				continue
			}
			sb.WriteString(fmt.Sprintf("    - %s\n", formatYAMLPlainOrQuotedScalar(value)))
		}
	} else {
		tunValue, tunAddr, ok := s.localVNetTUNAddress()
		if !ok {
			return nil, errors.New("windows TUN address unavailable for GLX dataplane")
		}
		if tunAddr.Is4() {
			sb.WriteString("  inet4-address:\n")
			sb.WriteString(fmt.Sprintf("    - %s\n", tunValue))
		} else if tunAddr.Is6() {
			sb.WriteString("  inet6-address:\n")
			sb.WriteString(fmt.Sprintf("    - %s\n", tunValue))
		}
		sb.WriteString(fmt.Sprintf("  auto-route: %t\n", tunAutoRoute))
		sb.WriteString(fmt.Sprintf("  strict-route: %t\n", tunStrictRoute))
		sb.WriteString("  auto-detect-interface: true\n")
		appendWindowsRoutePlanYAML(sb, windowsRoutePlan, windowsRouteManifest)
		sb.WriteString("  route-exclude-address:\n")
		for _, cidr := range ncEndpointCIDRs {
			sb.WriteString(fmt.Sprintf("    - %s\n", cidr))
		}
		for _, cidr := range controlBypass.CIDRs {
			sb.WriteString(fmt.Sprintf("    - %s\n", cidr))
		}
		for _, cidr := range coreDNSRouteExcludes {
			sb.WriteString(fmt.Sprintf("    - %s\n", cidr))
		}
		sb.WriteString("    - 127.0.0.1/8\n")
		sb.WriteString("    - ::1/128\n")
		appendWindowsTUNDNSHijack(sb, dnsHijackPlan)
	}
	sb.WriteString(fmt.Sprintf("  disable-icmp-forwarding: %t\n", s.cfg.tunDisableICMPForwarding))
	tunICMPMode := strings.ToLower(strings.TrimSpace(s.cfg.tunICMPMode))
	switch tunICMPMode {
	case "", "direct", "auto", "glx":
		tunICMPMode = "proxy"
	}
	sb.WriteString(fmt.Sprintf("  icmp-mode: %s\n", tunICMPMode))
	sb.WriteString("dns:\n")
	sb.WriteString("  enable: true\n")
	sb.WriteString("  ipv6: false\n")
	sb.WriteString("  listen: 0.0.0.0:1053\n")
	appendAccelerationDNSOptionsForPayloadMode(sb, payloadMode, accRouting, runtimeRules, s.resolveACCDataFile, controlBypass)
	nameserver, fallback := selectCoreDNSUpstreams(accRouting, dnsHijackPlan, dnsPrimary, dnsFallback)
	sb.WriteString(fmt.Sprintf("  nameserver:\n    - %s\n", nameserver))
	appendACCWhiteDNSNameserverPolicy(sb, accRouting, runtimeRules, s.resolveACCDataFile, controlBypass)
	if geoipReady {
		sb.WriteString(fmt.Sprintf("  fallback:\n    - %s\n", fallback))
	} else {
		sb.WriteString("  fallback: []\n")
	}
	sb.WriteString("  fallback-filter:\n")
	sb.WriteString("    geoip: false\n")
	sb.WriteString("proxies:\n")
	logicalTargets := append([]accExitTarget(nil), accRouting.ExitTargets...)
	if payloadMode == "flow_over_l3" {
		logicalTargets = append([]accExitTarget(nil), flowExitTargets...)
	}
	if len(logicalTargets) == 0 && payloadMode != "flow_over_l3" {
		logicalTargets = []accExitTarget{{}}
	}
	proxyNames := make([]string, 0, len(links)*len(logicalTargets))
	proxyNamesByGroup := make(map[string][]string, len(logicalTargets))
	defaultProxyNames := make([]string, 0, len(links))
	transportMode := s.cfg.glxTransport
	if transportMode == "" {
		transportMode = glxTransportUDP
	}
	_ = transportMode == glxTransportTCP
	_ = transportMode == glxTransportUDP
	for _, l := range links {
		for _, target := range logicalTargets {
			pname := fmt.Sprintf("NC_%d_%d_%s", l.TunnelID, l.LinkID, sanitizeProxyName(l.Name))
			if target.Code != "" {
				pname += "__" + sanitizeProxyGroupToken(target.Code)
			}
			proxyNames = append(proxyNames, pname)
			if target.ProxyName != "" {
				proxyNamesByGroup[target.ProxyName] = append(proxyNamesByGroup[target.ProxyName], pname)
			}
			if target.IsDefault || (len(accRouting.ExitTargets) == 0 && payloadMode != "flow_over_l3") {
				defaultProxyNames = append(defaultProxyNames, pname)
			}
			effectiveIsTCP := l.IsTCP
			switch transportMode {
			case glxTransportTCP:
				effectiveIsTCP = true
			case glxTransportUDP:
				effectiveIsTCP = false
			}
			udpEnabled := !effectiveIsTCP
			sb.WriteString(fmt.Sprintf("  - name: %q\n", pname))
			sb.WriteString("    type: glx\n")
			sb.WriteString(fmt.Sprintf("    server: %q\n", l.RemoteIP))
			sb.WriteString(fmt.Sprintf("    port: %d\n", l.RemotePort))
			sb.WriteString(fmt.Sprintf("    udp: %t\n", udpEnabled))
			sb.WriteString(fmt.Sprintf("    tunnel-id: %d\n", l.TunnelID))
			sb.WriteString(fmt.Sprintf("    link-id: %d\n", l.LinkID))
			sb.WriteString(fmt.Sprintf("    is-tcp: %t\n", effectiveIsTCP))
			if err := appendGLXFlowL3ProxyOptions(sb, payloadMode, flowL3LocalAddress, uint32(dataplaneTunMTU(spec)), target); err != nil {
				return nil, err
			}
			routeExt := l.RouteExt
			routeLabel := l.RouteLabel
			if routeExt == 0xff && routeLabel == 0xffffffff {
				return nil, fmt.Errorf("route label invalid for proxy tunnel=%d link=%d", l.TunnelID, l.LinkID)
			}
			sb.WriteString(fmt.Sprintf("    route-ext: %d\n", routeExt))
			sb.WriteString(fmt.Sprintf("    route-label: %d\n", routeLabel))
			if localRL, ok := nelAddrToRouteLabel(strings.TrimSpace(nelRaw)); ok && localRL != 0 && localRL != 0xffffffffff {
				localRExt := uint8((localRL >> 32) & 0xff)
				localRLabel := uint32(localRL & 0xffffffff)
				if localRExt == 0xff && localRLabel == 0xffffffff {
					localRL = 0
				}
				if localRL != 0 {
					sb.WriteString(fmt.Sprintf("    local-route-ext: %d\n", localRExt))
					sb.WriteString(fmt.Sprintf("    local-route-label: %d\n", localRLabel))
				}
			}
			strictTarget := s.cfg.strictTargetRouteLabel
			if opts.androidInheritedTunFD > 0 {
				strictTarget = false
			}
			sb.WriteString(fmt.Sprintf("    strict-target-routelabel: %t\n", strictTarget))
			sb.WriteString(fmt.Sprintf("    route-resolver-runtime-dir: %q\n", s.cfg.runtimeDir))
			sb.WriteString(fmt.Sprintf("    route-resolver-home-dir: %q\n", s.cfg.homeDir))
			sb.WriteString(fmt.Sprintf("    route-resolver-ip-sn-ttl-ms: %d\n", s.cfg.ipSNCacheTTL.Milliseconds()))
			sb.WriteString(fmt.Sprintf("    route-resolver-sn-nel-ttl-ms: %d\n", s.cfg.snNELCacheTTL.Milliseconds()))
			sb.WriteString(fmt.Sprintf("    route-resolver-timeout-ms: %d\n", s.cfg.routeResolverTimeout.Milliseconds()))
			if v := hostRouteResolverURL(s.cfg.hostAPI); v != "" {
				sb.WriteString(fmt.Sprintf("    host-route-resolver-url: %q\n", v))
			}
			if payloadMode != "flow_over_l3" && target.Code != "" {
				sb.WriteString(fmt.Sprintf("    target-exit-code: %q\n", target.Code))
				sb.WriteString(fmt.Sprintf("    target-exit-sn: %q\n", target.SN))
				sb.WriteString(fmt.Sprintf("    target-generation: %d\n", target.Generation))
			}
			if v := strings.TrimSpace(s.cfg.hostAPISecret); v != "" {
				sb.WriteString(fmt.Sprintf("    host-route-resolver-secret: %q\n", v))
			}
			if v := strings.TrimSpace(s.cfg.mqttSNNELQueryURL); v != "" {
				sb.WriteString(fmt.Sprintf("    mqtt-sn-nel-query-url: %q\n", v))
			}
			if v := strings.TrimSpace(s.cfg.mqttSNNELAuthToken); v != "" {
				sb.WriteString(fmt.Sprintf("    mqtt-sn-nel-auth-token: %q\n", v))
			}
			if v := strings.TrimSpace(s.cfg.snNELCtrlFallbackURL); v != "" {
				sb.WriteString(fmt.Sprintf("    sn-nel-ctrl-fallback-url: %q\n", v))
			}
			if v := strings.TrimSpace(s.cfg.snNELCtrlFallbackToken); v != "" {
				sb.WriteString(fmt.Sprintf("    sn-nel-ctrl-fallback-token: %q\n", v))
			}
			rawRoutes := append([]rawIPRouteEntry(nil), routesByTunnel[l.TunnelID]...)
			if payloadMode == "flow_over_l3" {
				targetRoute40 := uint64(target.RouteExt)<<32 | uint64(target.RouteLabel)
				hasTargetRoute := false
				for _, route := range rawRoutes {
					if uint64(route.RouteExt)<<32|uint64(route.RouteLabel) == targetRoute40 {
						hasTargetRoute = true
						break
					}
				}
				if !hasTargetRoute {
					rawRoutes = append(rawRoutes, rawIPRouteEntry{CIDR: "0.0.0.0/0", RouteExt: target.RouteExt, RouteLabel: target.RouteLabel})
				}
			}
			if len(rawRoutes) == 0 {
				return nil, fmt.Errorf("raw_ip_routes empty for tunnel=%d link=%d", l.TunnelID, l.LinkID)
			}
			sb.WriteString("    raw-ip-routes:\n")
			for _, rr := range rawRoutes {
				sb.WriteString(fmt.Sprintf("      - cidr: %q\n", rr.CIDR))
				sb.WriteString(fmt.Sprintf("        route-ext: %d\n", rr.RouteExt))
				sb.WriteString(fmt.Sprintf("        route-label: %d\n", rr.RouteLabel))
			}
			if localRL, ok := nelAddrToRouteLabel(strings.TrimSpace(nelRaw)); ok && localRL != 0 && localRL != 0xffffffffff {
				localRExt := uint8((localRL >> 32) & 0xff)
				localRLabel := uint32(localRL & 0xffffffff)
				if localRExt == 0xff && localRLabel == 0xffffffff {
					localRL = 0
				}
				if localRL != 0 {
					hasLocalEntry := false
					for _, rr := range rawRoutes {
						if uint64(rr.RouteExt)<<32|uint64(rr.RouteLabel) == localRL {
							hasLocalEntry = true
							break
						}
					}
					if !hasLocalEntry {
						sb.WriteString("      # local-nel route-label for receiving return packets\n")
						sb.WriteString(fmt.Sprintf("      - cidr: \"0.0.0.0/0\"\n"))
						sb.WriteString(fmt.Sprintf("        route-ext: %d\n", localRExt))
						sb.WriteString(fmt.Sprintf("        route-label: %d\n", localRLabel))
						hostDebugf("auto-added local-nel route-label to GLX proxy tunnel=%d link=%d localNEL=%s localRouteLabel=%d:%d",
							l.TunnelID, l.LinkID, strings.TrimSpace(nelRaw), localRExt, localRLabel)
					}
				}
			}
		}
	}
	if len(proxyNames) == 0 && payloadMode != "flow_over_l3" {
		return nil, errors.New("no NC links available for strict GLX-only proxy profile")
	}
	if len(defaultProxyNames) == 0 && payloadMode != "flow_over_l3" {
		return nil, errors.New("default ACC logical exit has no NC proxies")
	}
	appendCompiledPolicyRuleProviderYAML(sb, policyProviders)
	sb.WriteString("proxy-groups:\n")
	if len(defaultProxyNames) > 0 {
		appendSelectProxyGroup(sb, compatProxyGroupName, defaultProxyNames)
		appendSelectProxyGroup(sb, defaultProxyGroupName, defaultProxyNames)
	}
	seenGroups := map[string]struct{}{
		compatProxyGroupName:  {},
		defaultProxyGroupName: {},
	}
	for _, group := range accRouting.Groups {
		name := strings.TrimSpace(group.ProxyName)
		if name == "" {
			continue
		}
		if _, ok := seenGroups[name]; ok {
			continue
		}
		seenGroups[name] = struct{}{}
		groupProxyNames := proxyNamesByGroup[name]
		if len(groupProxyNames) == 0 {
			if payloadMode == "flow_over_l3" {
				if _, required := exitCodeSet(accRouting.RequiredExitCodes)[normalizeExitCode(group.Group.Code)]; !required {
					continue
				}
			}
			return nil, fmt.Errorf("ACC group %s has no logical GLX proxies", name)
		}
		appendSelectProxyGroup(sb, name, groupProxyNames)
	}
	sb.WriteString("rules:\n")
	for _, c := range ncEndpointCIDRs {
		sb.WriteString(fmt.Sprintf("  - IP-CIDR,%s,DIRECT,no-resolve\n", c))
	}
	sb.WriteString("  - IP-CIDR,127.0.0.0/8,DIRECT,no-resolve\n")
	sb.WriteString("  - IP-CIDR6,::1/128,DIRECT,no-resolve\n")
	appendControlPlaneDirectRules(sb, controlBypass)
	appendCompiledPolicyRuleSetRules(sb, policyProviders)
	if s.cfg.tunRejectUDP443 {
		sb.WriteString("  - AND,((NETWORK,UDP),(DST-PORT,443)),REJECT\n")
	}
	appendAccelerationTailRules(sb, accRouting)

	_ = forwardType
	hostDebugf("[RENDER] Step FINAL: renderCoreConfigYAMLFromPayload COMPLETE (len=%d)", sb.Len())
	return []byte(sb.String()), nil
}

func appendSelectProxyGroup(sb *strings.Builder, name string, proxyNames []string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	sb.WriteString(fmt.Sprintf("  - name: %s\n", name))
	sb.WriteString("    type: select\n")
	sb.WriteString("    proxies:\n")
	for _, n := range proxyNames {
		sb.WriteString(fmt.Sprintf("      - %q\n", n))
	}
}

func appendWindowsTUNDNSHijack(sb *strings.Builder, plan windowsDomainFakeIPDNSPlan) {
	if !plan.Enabled || len(plan.HijackRules) == 0 {
		return
	}
	sb.WriteString("  dns-hijack:\n")
	for _, rule := range plan.HijackRules {
		sb.WriteString(fmt.Sprintf("    - %s\n", formatYAMLPlainOrQuotedScalar(rule)))
	}
}

func formatYAMLPlainOrQuotedScalar(value string) string {
	if needsYAMLDoubleQuotedScalar(value) {
		return strconv.Quote(value)
	}
	return value
}

func needsYAMLDoubleQuotedScalar(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return true
	}
	return strings.HasPrefix(value, "[")
}

func appendAccelerationPolicyRules(sb *strings.Builder, ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string) {
	if ctx.Mode == accModeFullTunnel {
		return
	}
	appendCompiledAccelerationPolicyRules(sb, compileAccelerationPolicyRules(ctx, runtimeRules, resolveFile))
}

func appendAccelerationDNSOptions(sb *strings.Builder, ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string, bypasses ...controlPlaneBypassTargets) {
	appendAccelerationDNSOptionsForPayloadMode(sb, "raw_ip", ctx, runtimeRules, resolveFile, bypasses...)
}

func appendAccelerationDNSOptionsForPayloadMode(sb *strings.Builder, payloadMode string, ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string, bypasses ...controlPlaneBypassTargets) {
	filterRules, useFakeIP := buildAccelerationDNSFilterRules(ctx, runtimeRules, resolveFile, bypasses...)
	if payloadMode == "flow_over_l3" {
		filterRules = buildAccelerationDNSFilterRulesUnconditionally(ctx, runtimeRules, resolveFile, bypasses...)
		useFakeIP = true
	}
	if !useFakeIP {
		// Full acceleration can send unmatched destinations to GLX. Those packets
		// must carry real public IPs because GLX only implements RawIPWriter.
		sb.WriteString("  enhanced-mode: redir-host\n")
		return
	}
	sb.WriteString("  enhanced-mode: fake-ip\n")
	sb.WriteString(fmt.Sprintf("  fake-ip-range: %s\n", accelerationFakeIPRange))
	sb.WriteString("  fake-ip-filter-mode: rule\n")
	sb.WriteString("  fake-ip-filter:\n")
	for _, rule := range filterRules {
		sb.WriteString(fmt.Sprintf("    - %s\n", rule))
	}
}

func appendAccelerationSniffer(sb *strings.Builder) {
	sb.WriteString("sniffer:\n")
	sb.WriteString("  enable: true\n")
	sb.WriteString("  force-dns-mapping: true\n")
	sb.WriteString("  parse-pure-ip: true\n")
	sb.WriteString("  override-destination: false\n")
	sb.WriteString("  sniff:\n")
	sb.WriteString("    TLS:\n")
	sb.WriteString("      ports: [443, 8443]\n")
	sb.WriteString("    HTTP:\n")
	sb.WriteString("      ports: [80, 8080-8880]\n")
	sb.WriteString("    QUIC:\n")
	sb.WriteString("      ports: [443, 8443]\n")
}

type accWhiteDNSNameserverPolicy struct {
	Domain  string
	Servers []string
	Proxy   string
}

func appendACCWhiteDNSNameserverPolicy(sb *strings.Builder, ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string, bypasses ...controlPlaneBypassTargets) {
	policies := buildACCWhiteDNSNameserverPolicies(ctx, runtimeRules, resolveFile, bypasses...)
	if len(policies) == 0 {
		return
	}
	sb.WriteString("  nameserver-policy:\n")
	for _, policy := range policies {
		servers := make([]string, 0, len(policy.Servers))
		for _, server := range policy.Servers {
			if protected := dnsServerWithProxy(server, policy.Proxy); protected != "" {
				servers = append(servers, protected)
			}
		}
		servers = uniqueStrings(servers)
		if len(servers) == 0 {
			continue
		}
		sb.WriteString(fmt.Sprintf("    %s:\n", strconv.Quote(policy.Domain)))
		for _, server := range servers {
			sb.WriteString(fmt.Sprintf("      - %s\n", server))
		}
	}
}

func buildACCWhiteDNSRouteExcludeAddresses(ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string, bypasses ...controlPlaneBypassTargets) []string {
	// White-list DNS servers are business-plane dependencies. They must be
	// reached through the matching ACC proxy so geo-sensitive answers come from
	// the intended exit, not from the local physical adapter.
	return nil
}

func buildCoreDNSRouteExcludeAddresses(plan windowsDomainFakeIPDNSPlan, dnsPrimary, dnsFallback string, ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string, bypasses ...controlPlaneBypassTargets) []string {
	if ctx.Mode == accModeFullTunnel {
		return buildControlPlaneDNSRouteExcludeAddresses()
	}
	if plan.Enabled {
		out := append([]string{}, plan.UpstreamExcludeCIDRs...)
		out = append(out, buildACCWhiteDNSRouteExcludeAddresses(ctx, runtimeRules, resolveFile, bypasses...)...)
		return excludeRouteCIDRs(uniqueStrings(out), plan.HijackCIDRs)
	}
	out := buildDNSRouteExcludeAddresses(dnsPrimary, dnsFallback)
	out = append(out, buildControlPlaneDNSRouteExcludeAddresses()...)
	out = append(out, buildSystemDNSRouteExcludeAddresses(dnsPrimary, dnsFallback)...)
	return uniqueStrings(out)
}

func selectCoreDNSUpstreams(ctx accRoutingContext, plan windowsDomainFakeIPDNSPlan, dnsPrimary, dnsFallback string) (string, string) {
	if ctx.Mode == accModeFullTunnel {
		upstreams := fullTunnelRuleDNSUpstreams()
		if len(upstreams) > 0 {
			fallback := upstreams[0]
			if len(upstreams) > 1 {
				fallback = upstreams[1]
			}
			return upstreams[0], fallback
		}
	}
	nameserver := dnsServerForInfrastructure(dnsPrimary)
	fallback := dnsServerForInfrastructure(dnsFallback)
	if plan.Enabled {
		nameserver = plan.UpstreamServers[0]
		fallback = nameserver
		if len(plan.UpstreamServers) > 1 {
			fallback = plan.UpstreamServers[1]
		}
	}
	return nameserver, fallback
}

func fullTunnelRuleDNSUpstreams() []string {
	return fullTunnelRuleDNSUpstreamsExcluding(controlPlaneDNSServersWithTimeout())
}

func fullTunnelRuleDNSUpstreamsExcluding(excluded []string) []string {
	blocked := make(map[string]struct{}, len(excluded))
	for _, server := range excluded {
		addr, ok := parseSystemDNSAddr(server)
		if !ok {
			continue
		}
		blocked[addr.String()] = struct{}{}
	}
	out := make([]string, 0, 2)
	for _, candidate := range fullTunnelCleanDNSCandidates {
		addr, ok := parseSystemDNSAddr(candidate)
		if !ok {
			continue
		}
		if _, ok := blocked[addr.String()]; ok {
			continue
		}
		out = append(out, dnsServerWithRules("udp://"+net.JoinHostPort(addr.String(), "53")))
		if len(out) >= 2 {
			return out
		}
	}
	for _, candidate := range fullTunnelCleanDNSCandidates {
		addr, ok := parseSystemDNSAddr(candidate)
		if !ok {
			continue
		}
		out = append(out, dnsServerWithRules("udp://"+net.JoinHostPort(addr.String(), "53")))
		if len(out) >= 2 {
			break
		}
	}
	return out
}

func buildACCWhiteDNSNameserverPolicies(ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string, bypasses ...controlPlaneBypassTargets) []accWhiteDNSNameserverPolicy {
	if ctx.Mode != accModeTargeted && ctx.Mode != accModeFull {
		return nil
	}
	blocked := dnsNameserverPolicyBlockedKeys(runtimeRules, bypasses...)
	out := make([]accWhiteDNSNameserverPolicy, 0, len(ctx.Groups))
	seen := make(map[string]struct{})
	for _, group := range ctx.Groups {
		servers := readACCGroupWhiteDNSServers(group.Group, resolveFile)
		if len(servers) == 0 {
			continue
		}
		groupRules := decodeACCGroupPolicyRules(group.Group, resolveFile)
		for _, domain := range dnsNameserverPolicyDomains(groupRules) {
			if _, ok := blocked[domain]; ok {
				continue
			}
			if _, ok := seen[domain]; ok {
				continue
			}
			seen[domain] = struct{}{}
			out = append(out, accWhiteDNSNameserverPolicy{Domain: domain, Servers: servers, Proxy: group.ProxyName})
		}
	}
	return out
}

func readACCGroupWhiteDNSServers(group edgeAccGroup, resolveFile func(string) string) []string {
	ref := strings.TrimSpace(group.WhiteDNS)
	if ref == "" {
		return nil
	}
	var tokens []string
	if resolveFile != nil {
		path := resolveFile(ref)
		if fileTokens, ok := readPolicyFileTextTokens(path); ok {
			tokens = fileTokens
		} else if looksLikePolicyFileReference(ref) {
			hostWarnf("acc group white DNS file unavailable: ref=%s path=%s", ref, path)
		}
	}
	if len(tokens) == 0 {
		tokens = extractTextPolicyTokens([]byte(ref))
	}
	out := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if server, ok := normalizeACCWhiteDNSServer(token); ok {
			out = append(out, server)
		}
	}
	return uniqueStrings(out)
}

func normalizeACCWhiteDNSServer(raw string) (string, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", false
	}
	if addr, ok := parseSystemDNSAddr(value); ok {
		return addr.String(), true
	}
	if strings.Contains(value, "://") {
		return dnsServerForInfrastructure(value), true
	}
	return "", false
}

func dnsNameserverPolicyDomains(rules runtimePolicyRules) []string {
	rules = rules.normalized()
	out := make([]string, 0, len(rules.ProxyDomains)+len(rules.ProxyDomainSuffixes))
	for _, domain := range rules.ProxyDomains {
		if domain != "" {
			out = append(out, domain)
		}
	}
	for _, suffix := range rules.ProxyDomainSuffixes {
		if suffix != "" {
			out = append(out, "+."+suffix)
		}
	}
	return uniqueStrings(out)
}

func dnsNameserverPolicyBlockedKeys(runtimeRules runtimePolicyRules, bypasses ...controlPlaneBypassTargets) map[string]struct{} {
	runtimeRules = runtimeRules.normalized()
	out := make(map[string]struct{}, len(runtimeRules.DirectDomains)+len(runtimeRules.DirectDomainSuffixes))
	for _, domain := range runtimeRules.DirectDomains {
		if domain != "" {
			out[domain] = struct{}{}
		}
	}
	for _, suffix := range runtimeRules.DirectDomainSuffixes {
		if suffix != "" {
			out["+."+suffix] = struct{}{}
		}
	}
	if len(bypasses) > 0 {
		for _, domain := range normalizeStringList(bypasses[0].Domains) {
			if domain != "" {
				out[domain] = struct{}{}
			}
		}
	}
	return out
}

func buildAccelerationDNSFilterRules(ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string, bypasses ...controlPlaneBypassTargets) ([]string, bool) {
	if ctx.Mode != accModeTargeted || hasAccelerationProxyPortRules(ctx, runtimeRules, resolveFile) {
		return nil, false
	}
	return buildAccelerationDNSFilterRulesUnconditionally(ctx, runtimeRules, resolveFile, bypasses...), true
}

func buildAccelerationDNSFilterRulesUnconditionally(ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string, bypasses ...controlPlaneBypassTargets) []string {
	var bypass controlPlaneBypassTargets
	if len(bypasses) > 0 {
		bypass = bypasses[0]
	}

	out := buildControlPlaneDNSRules(bypass, "real-ip")
	// Explicit DIRECT domains are also returned as real IP. This keeps local
	// services and blacklist behavior independent from fake-IP pool lifetime.
	out = appendDNSDomainPolicyRules(out, runtimeRules, "real-ip", true)
	for _, group := range ctx.Groups {
		groupRules := decodeACCGroupPolicyRules(group.Group, resolveFile)
		out = appendDNSDomainPolicyRules(out, groupRules, "real-ip", false)
	}
	out = appendDNSDomainPolicyRules(out, runtimeRules, "real-ip", false)
	out = appendDNSRulesUnique(nil, out...)
	out = appendDNSRulesUnique(out, "MATCH,fake-ip")
	return out
}

func hasAccelerationProxyPortRules(ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string) bool {
	if len(runtimeRules.normalized().ProxyPorts) > 0 {
		return true
	}
	for _, group := range ctx.Groups {
		if len(decodeACCGroupPolicyRules(group.Group, resolveFile).ProxyPorts) > 0 {
			return true
		}
	}
	return false
}

func buildControlPlaneDNSRules(bypass controlPlaneBypassTargets, action string) []string {
	action = strings.TrimSpace(action)
	if action == "" {
		return nil
	}
	out := make([]string, 0, len(bypass.Domains))
	for _, domain := range normalizeStringList(bypass.Domains) {
		if domain == "" {
			continue
		}
		out = append(out, fmt.Sprintf("DOMAIN,%s,%s", domain, action))
	}
	return uniqueStrings(out)
}

func dnsPolicyRuleKeySet(rules []string) map[string]struct{} {
	out := make(map[string]struct{}, len(rules))
	for _, rule := range rules {
		if key := dnsPolicyRuleKey(rule); key != "" {
			out[key] = struct{}{}
		}
	}
	return out
}

func filterDNSRulesByExactPolicyKey(rules []string, blocked map[string]struct{}) []string {
	if len(rules) == 0 || len(blocked) == 0 {
		return rules
	}
	out := make([]string, 0, len(rules))
	for _, rule := range rules {
		key := dnsPolicyRuleKey(rule)
		if key == "" {
			out = append(out, rule)
			continue
		}
		if _, ok := blocked[key]; ok {
			continue
		}
		out = append(out, rule)
	}
	return out
}

func dnsPolicyRuleKey(rule string) string {
	parts := strings.Split(rule, ",")
	if len(parts) < 3 {
		return ""
	}
	tp := strings.TrimSpace(parts[0])
	payload := strings.TrimSpace(parts[1])
	if tp == "" || payload == "" {
		return ""
	}
	return tp + "," + payload
}

func appendDNSDomainPolicyRules(out []string, rules runtimePolicyRules, action string, direct bool) []string {
	rules = rules.normalized()
	action = strings.TrimSpace(action)
	if action == "" {
		return out
	}
	if direct {
		for _, v := range rules.DirectDomains {
			out = append(out, fmt.Sprintf("DOMAIN,%s,%s", v, action))
		}
		for _, v := range rules.DirectDomainSuffixes {
			out = append(out, fmt.Sprintf("DOMAIN-SUFFIX,%s,%s", v, action))
		}
		for _, v := range rules.DirectDomainKeywords {
			out = append(out, fmt.Sprintf("DOMAIN-KEYWORD,%s,%s", v, action))
		}
		return out
	}
	for _, v := range rules.ProxyDomains {
		out = append(out, fmt.Sprintf("DOMAIN,%s,%s", v, action))
	}
	for _, v := range rules.ProxyDomainSuffixes {
		out = append(out, fmt.Sprintf("DOMAIN-SUFFIX,%s,%s", v, action))
	}
	for _, v := range rules.ProxyDomainKeywords {
		out = append(out, fmt.Sprintf("DOMAIN-KEYWORD,%s,%s", v, action))
	}
	return out
}

func appendDNSRulesUnique(out []string, rules ...string) []string {
	seen := make(map[string]struct{}, len(out)+len(rules))
	for _, rule := range out {
		rule = strings.TrimSpace(rule)
		if rule != "" {
			seen[rule] = struct{}{}
		}
	}
	for _, rule := range rules {
		rule = strings.TrimSpace(rule)
		if rule == "" {
			continue
		}
		if _, ok := seen[rule]; ok {
			continue
		}
		seen[rule] = struct{}{}
		out = append(out, rule)
	}
	return out
}

func accelerationFakeIPDNSRules(ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string) []string {
	var out []string
	for _, group := range ctx.Groups {
		groupRules := decodeACCGroupPolicyRules(group.Group, resolveFile)
		out = appendDNSDomainPolicyRules(out, groupRules, "fake-ip", false)
	}
	out = appendDNSDomainPolicyRules(out, runtimeRules, "fake-ip", false)
	return uniqueStrings(out)
}

func hasAccelerationFakeIPDomains(ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string, bypasses ...controlPlaneBypassTargets) bool {
	_, ok := buildAccelerationDNSFilterRules(ctx, runtimeRules, resolveFile, bypasses...)
	return ok
}

func hasProxyDomainPolicyRules(rules runtimePolicyRules) bool {
	rules = rules.normalized()
	return len(rules.ProxyDomains) > 0 || len(rules.ProxyDomainSuffixes) > 0 || len(rules.ProxyDomainKeywords) > 0
}

func buildAccelerationRouteAddresses(ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string, bypasses ...controlPlaneBypassTargets) ([]string, bool) {
	switch ctx.Mode {
	case accModeFull:
		// Windows uses buildAccelerationWindowsRoutePlan instead of this
		// compatibility projection. Platform-owned TUN paths keep their existing
		// all-route contract and must not use Core business DIRECT as a fallback.
		return nil, false
	case accModeTargeted:
		return accelerationWhiteCIDRs(ctx, runtimeRules, resolveFile), true
	default:
		return nil, false
	}
}

func ensureAccelerationFakeIPRouteCIDR(cidrs []string) []string {
	return withAccelerationFakeIPRouteCIDR(cidrs, true)
}

func withAccelerationFakeIPRouteCIDR(cidrs []string, enabled bool) []string {
	if enabled {
		cidrs = append(cidrs, accelerationFakeIPRouteCIDR)
	}
	return uniqueStrings(cidrs)
}

func buildAccelerationRouteExcludeAddresses(ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string) []string {
	switch ctx.Mode {
	case accModeTargeted:
		return uniqueStrings(runtimeRules.DirectCIDRs)
	case accModeFull:
		return uniqueStrings(runtimeRules.DirectCIDRs)
	default:
		return nil
	}
}

func accelerationWhiteCIDRs(ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string) []string {
	out := make([]string, 0, len(runtimeRules.ProxyCIDRs)+len(ctx.DynamicWhiteDomainCIDRs))
	for _, group := range ctx.Groups {
		groupRules := decodeACCGroupPolicyRules(group.Group, resolveFile)
		out = append(out, groupRules.ProxyCIDRs...)
	}
	out = append(out, runtimeRules.ProxyCIDRs...)
	out = append(out, ctx.DynamicWhiteDomainCIDRs...)
	return uniqueStrings(out)
}

func subtractCIDRs(base []string, remove []string) []string {
	base = uniqueStrings(base)
	remove = uniqueStrings(remove)
	if len(base) == 0 || len(remove) == 0 {
		return base
	}
	var builder netipx.IPSetBuilder
	for _, raw := range base {
		prefix, ok := parsePolicyPrefix(raw)
		if !ok {
			continue
		}
		builder.AddPrefix(prefix)
	}
	for _, raw := range remove {
		prefix, ok := parsePolicyPrefix(raw)
		if !ok {
			continue
		}
		builder.RemovePrefix(prefix)
	}
	set, err := builder.IPSet()
	if err != nil {
		hostWarnf("cidr subtract failed: base=%s remove=%s err=%v", strings.Join(base, ","), strings.Join(remove, ","), err)
		return appendCIDRsExcept(nil, base, cidrSet(remove))
	}
	prefixes := set.Prefixes()
	out := make([]string, 0, len(prefixes))
	for _, prefix := range prefixes {
		out = append(out, prefix.Masked().String())
	}
	return uniqueStrings(out)
}

func parsePolicyPrefix(raw string) (netip.Prefix, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return netip.Prefix{}, false
	}
	if single, ok := normalizeSingleIPCIDR(raw); ok {
		raw = single
	}
	prefix, err := netip.ParsePrefix(raw)
	if err != nil {
		return netip.Prefix{}, false
	}
	return prefix.Masked(), true
}

func accelerationTunAutoRoute(routeAddressScoped bool, routeAddresses []string) bool {
	if routeAddressScoped && len(routeAddresses) == 0 {
		return false
	}
	return true
}

func accelerationTunStrictRoute(hasFakeIPDomains bool) bool {
	_ = hasFakeIPDomains
	return false
}

func appendCIDRsExcept(out []string, cidrs []string, exclude map[string]struct{}) []string {
	for _, cidr := range cidrs {
		cidr = strings.TrimSpace(cidr)
		if cidr == "" {
			continue
		}
		if _, ok := exclude[cidr]; ok {
			continue
		}
		out = append(out, cidr)
	}
	return out
}

func cidrSet(cidrs []string) map[string]struct{} {
	out := make(map[string]struct{}, len(cidrs))
	for _, cidr := range cidrs {
		cidr = strings.TrimSpace(cidr)
		if cidr == "" {
			continue
		}
		out[cidr] = struct{}{}
	}
	return out
}

func uniqueStrings(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

func (s *supervisor) currentAccRoutingContext(geoipReady bool) accRoutingContext {
	ctx := accRoutingContext{
		Mode:        accModeFullTunnel,
		Direction:   accDirectionOutbound,
		GeoIPReady:  geoipReady,
		DefaultExit: defaultProxyGroupName,
	}
	if s == nil || s.routeResolver == nil {
		hostWarnf("acc routing config unavailable: routeResolver nil; fallback mode=%d defaultExit=%s", ctx.Mode, ctx.DefaultExit)
		return ctx
	}
	s.routeResolver.accMu.RLock()
	accCfg := s.routeResolver.accConfig
	s.routeResolver.accMu.RUnlock()
	s.routeResolver.vnetMu.RLock()
	vnetCfg := s.routeResolver.vnetConfig
	s.routeResolver.vnetMu.RUnlock()
	ctx.Mode = normalizeAccMode(accCfg.Mode)
	ctx.Direction = normalizeAccDirection(accCfg.Direction)
	ctx.Groups = buildAccRoutingGroups(accCfg.Groups)
	targets, generation, err := buildACCExitTargets(accCfg, vnetCfg)
	if err != nil {
		ctx.ExitTargetError = err.Error()
		hostWarnf("acc exit target mapping unavailable: %v", err)
	} else {
		ctx.ExitTargets = targets
		ctx.ExitGeneration = generation
	}
	return ctx
}

func (s *supervisor) accelerationCNCIDRs() []string {
	if s == nil {
		return nil
	}

	// Primary: load CN CIDRs directly from the installed geoip.metadb.
	// No server push is required for this data.
	for _, path := range s.accelerationGeoIPMetaDBPaths() {
		if ok, _, _ := geoIPMetaDBHealth(path); !ok {
			continue
		}
		cidrs, err := loadCachedCNCIDRsFromGeoIPMetaDB(path)
		if err != nil {
			hostWarnf("acc CN CIDR: geoip metadb load failed path=%s err=%v", path, err)
			continue
		}
		if len(cidrs) > 0 {
			hostInfof("loaded acc CN CIDR set from geoip.metadb path=%s cidrs=%d", path, len(cidrs))
			return cidrs
		}
	}

	// Fallback: legacy plain-text files (for custom/offline deployments).
	txtCandidates := []string{
		filepath.Join(s.cfg.runtimeDir, "conf.d", "cn-cidrs.txt"),
		filepath.Join(s.cfg.runtimeDir, "cn-cidrs.txt"),
		filepath.Join(s.cfg.homeDir, "runtime", "conf.d", "cn-cidrs.txt"),
		filepath.Join(s.cfg.homeDir, "runtime", "cn-cidrs.txt"),
		filepath.Join(s.cfg.homeDir, "cn-cidrs.txt"),
	}
	var out []string
	for _, path := range txtCandidates {
		tokens, ok := readPolicyFileTextTokens(path)
		if !ok {
			continue
		}
		for _, token := range tokens {
			if prefix, ok := parsePolicyPrefix(token); ok {
				out = append(out, prefix.String())
			}
		}
		if len(out) > 0 {
			hostInfof("loaded acc CN CIDR set path=%s cidrs=%d", path, len(out))
			return uniqueStrings(out)
		}
	}
	return nil
}

func (s *supervisor) accelerationGeoIPReady() bool {
	for _, path := range s.accelerationGeoIPMetaDBPaths() {
		ok, _, err := geoIPMetaDBHealth(path)
		if err != nil {
			hostWarnf("acc geoip health check failed path=%s err=%v", path, err)
			continue
		}
		if ok {
			return true
		}
	}
	return false
}

func (s *supervisor) accelerationGeoIPMetaDBPaths() []string {
	if s == nil {
		return nil
	}

	var candidates []string
	if homeDir := strings.TrimSpace(s.cfg.homeDir); homeDir != "" {
		candidates = append(candidates,
			filepath.Join(homeDir, "config", "geoip.metadb"),
			filepath.Join(homeDir, "geoip.metadb"),
		)
	}
	if runtimeDir := strings.TrimSpace(s.cfg.runtimeDir); runtimeDir != "" {
		candidates = append(candidates, filepath.Join(runtimeDir, "geoip.metadb"))
	}
	return uniqueStrings(candidates)
}

func normalizeAccMode(mode int) int {
	switch mode {
	case accModeFullTunnel, accModeTargeted, accModeFull:
		return mode
	default:
		hostWarnf("unknown acc mode=%d; fallback to full tunnel", mode)
		return accModeFullTunnel
	}
}

func normalizeAccDirection(direction int) int {
	switch direction {
	case accDirectionOutbound, accDirectionInbound:
		return direction
	default:
		hostWarnf("unknown acc direction=%d; fallback to outbound", direction)
		return accDirectionOutbound
	}
}

func buildAccRoutingGroups(groups []edgeAccGroup) []accRoutingGroup {
	out := make([]accRoutingGroup, 0, len(groups))
	defaultIndex := -1
	for i, group := range groups {
		proxyName := accProxyGroupName(group, i)
		item := accRoutingGroup{
			Group:     group,
			ProxyName: proxyName,
			IsDefault: group.Default,
		}
		if item.IsDefault && defaultIndex < 0 {
			defaultIndex = len(out)
		}
		out = append(out, item)
	}
	if defaultIndex < 0 && len(out) > 0 {
		out[0].IsDefault = true
	}
	return out
}

func accProxyGroupName(group edgeAccGroup, index int) string {
	raw := strings.TrimSpace(group.Code)
	if raw == "" {
		raw = groupNameOrCode(group)
	}
	token := sanitizeProxyGroupToken(raw)
	if token == "" || token == "UNKNOWN" {
		token = fmt.Sprintf("GROUP_%d", index+1)
	}
	return "PROXY_" + token
}

func sanitizeProxyGroupToken(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	prevUnderscore := false
	for _, ch := range raw {
		var out rune
		switch {
		case ch >= 'a' && ch <= 'z':
			out = ch - ('a' - 'A')
		case ch >= 'A' && ch <= 'Z':
			out = ch
		case ch >= '0' && ch <= '9':
			out = ch
		default:
			out = '_'
		}
		if out == '_' {
			if prevUnderscore {
				continue
			}
			prevUnderscore = true
		} else {
			prevUnderscore = false
		}
		b.WriteRune(out)
	}
	return strings.Trim(b.String(), "_")
}

func appendAccelerationTailRules(sb *strings.Builder, ctx accRoutingContext) {
	defaultExit := strings.TrimSpace(ctx.DefaultExit)
	if defaultExit == "" {
		defaultExit = defaultProxyGroupName
	}
	switch ctx.Mode {
	case accModeFullTunnel:
		sb.WriteString(fmt.Sprintf("  - MATCH,%s\n", defaultExit))
	case accModeTargeted:
		sb.WriteString("  - MATCH,DIRECT\n")
	case accModeFull:
		if !ctx.GeoIPReady {
			if ctx.Direction == accDirectionInbound {
				hostWarnf("geoip not ready in inbound acceleration; unmatched traffic falls back to DIRECT")
				sb.WriteString("  - MATCH,DIRECT\n")
				return
			}
			hostWarnf("geoip not ready in outbound acceleration; unmatched traffic falls back to %s", defaultExit)
			sb.WriteString(fmt.Sprintf("  - MATCH,%s\n", defaultExit))
			return
		}
		if ctx.Direction == accDirectionInbound {
			sb.WriteString(fmt.Sprintf("  - GEOIP,CN,%s\n", defaultExit))
			sb.WriteString("  - MATCH,DIRECT\n")
			return
		}
		sb.WriteString("  - GEOIP,CN,DIRECT\n")
		sb.WriteString(fmt.Sprintf("  - MATCH,%s\n", defaultExit))
	default:
		sb.WriteString(fmt.Sprintf("  - MATCH,%s\n", defaultExit))
	}
}

func (s *supervisor) resolveACCDataFile(name string) string {
	if s == nil || s.routeResolver == nil {
		return ""
	}
	return s.routeResolver.resolveACCDataFile(name)
}

func (s *supervisor) localVNetTUNAddress() (string, netip.Addr, bool) {
	if s.routeResolver == nil {
		return "", netip.Addr{}, false
	}
	s.routeResolver.accMu.RLock()
	accCfg := s.routeResolver.accConfig
	s.routeResolver.accMu.RUnlock()
	if accCfg.VnetIP != nil {
		if raw, addr, ok := parseVNetIPLiteral(accCfg.VnetIP.VNetIP); ok {
			return raw, addr, true
		}
	}
	accCfg, err := s.routeResolver.readEdgeAccFromDisk()
	if err == nil && accCfg.VnetIP != nil {
		if raw, addr, ok := parseVNetIPLiteral(accCfg.VnetIP.VNetIP); ok {
			return raw, addr, true
		}
	}
	return "", netip.Addr{}, false
}

func (s *supervisor) windowsBusinessDNSHijackServers(spec dataplaneSpec) []string {
	servers := append([]string{}, dataplaneAdvertisedDNSServers(spec)...)
	if _, addr, ok := s.localVNetTUNAddress(); ok {
		servers = append(servers, localVNetTUNDNSServers(addr)...)
	}
	return uniqueStrings(servers)
}

func (s *supervisor) buildRawIPRoutesByTunnelPolicy(payload map[string]any, links []ncLink, derivedLabel uint64) (map[int][]rawIPRouteEntry, map[int]uint64, string, int, int, error) {
	routesByTunnel := make(map[int][]rawIPRouteEntry, len(links))
	linkLabelByTunnel := make(map[int]uint64, len(links))
	tunnelSet := make(map[int]struct{}, len(links))
	hasLinkRouteLabel := false
	for _, l := range links {
		tunnelSet[l.TunnelID] = struct{}{}
		route40 := ((uint64(l.RouteExt) << 32) | uint64(l.RouteLabel)) & 0xffffffffff
		if route40 != 0 && route40 != 0xffffffffff {
			linkLabelByTunnel[l.TunnelID] = route40
			hasLinkRouteLabel = true
		} else {
			linkLabelByTunnel[l.TunnelID] = derivedLabel
		}
	}

	edgeItems := extractConfigObjectsByKeys(payload, "EdgeRoute", "edgeRoute", "EdgeRoutes", "edgeRoutes")
	fwdItems := extractConfigObjectsByKeys(payload, "EdgeRouteLabelFwdEntry", "edgeRouteLabelFwdEntry", "EdgeRouteLabelFwdEntrys", "edgeRouteLabelFwdEntrys")
	source := "payload"
	if len(edgeItems) == 0 || len(fwdItems) == 0 {
		localEdges, localFwds, err := fetchRoutePolicyFromLocalConfig()
		if err == nil && len(localEdges) > 0 && len(localFwds) > 0 {
			edgeItems = localEdges
			fwdItems = localFwds
			source = "local-config"
		}
	}

	if len(edgeItems) == 0 {
		for tid := range tunnelSet {
			lbl := linkLabelByTunnel[tid]
			if lbl == 0 || lbl == 0xffffffffff {
				lbl = derivedLabel
			}
			routesByTunnel[tid] = []rawIPRouteEntry{{
				CIDR:       "0.0.0.0/0",
				PrefixBits: 0,
				RouteExt:   uint8((lbl >> 32) & 0xff),
				RouteLabel: uint32(lbl & 0xffffffff),
			}}
		}
		if hasLinkRouteLabel {
			return routesByTunnel, linkLabelByTunnel, "acceleration-link-routelabel", 0, len(fwdItems), nil
		}
		return routesByTunnel, linkLabelByTunnel, "acc-remote-fallback", 0, len(fwdItems), nil
	}

	labelToTunnels, defaultTunnels := buildLabelTunnelPolicy(fwdItems)
	for tid := range tunnelSet {
		if _, ok := defaultTunnels[tid]; ok {
			// Keep default tunnel label stable when available.
			if lbl, ok2 := findDefaultLabelForTunnel(fwdItems, tid); ok2 {
				linkLabelByTunnel[tid] = lbl
			}
		}
	}

	seenByTunnel := make(map[int]map[string]struct{}, len(links))
	for tid := range tunnelSet {
		seenByTunnel[tid] = make(map[string]struct{})
	}
	for _, item := range edgeItems {
		cidr, route40, ok := parseEdgeRouteItem(item, derivedLabel)
		if !ok {
			continue
		}
		pfx, err := netip.ParsePrefix(cidr)
		if err != nil {
			return nil, nil, "", 0, 0, fmt.Errorf("invalid edge route cidr %q: %w", cidr, err)
		}

		for tid := range tunnelSet {
			allowed := false
			if tunnels, ok := labelToTunnels[route40]; ok {
				_, allowed = tunnels[tid]
			}
			if !allowed && len(labelToTunnels) > 0 && !defaultTunnels[tid] {
				continue
			}
			if _, dup := seenByTunnel[tid][pfx.String()]; dup {
				continue
			}
			seenByTunnel[tid][pfx.String()] = struct{}{}
			routesByTunnel[tid] = append(routesByTunnel[tid], rawIPRouteEntry{
				CIDR:       pfx.String(),
				PrefixBits: pfx.Bits(),
				RouteExt:   uint8((route40 >> 32) & 0xff),
				RouteLabel: uint32(route40 & 0xffffffff),
			})
			// Prefer first real route label for this tunnel when present.
			if linkLabelByTunnel[tid] == derivedLabel && route40 != 0 {
				linkLabelByTunnel[tid] = route40
			}
		}
	}

	for tid := range tunnelSet {
		if len(routesByTunnel[tid]) == 0 {
			lbl := linkLabelByTunnel[tid]
			routesByTunnel[tid] = []rawIPRouteEntry{{
				CIDR:       "0.0.0.0/0",
				PrefixBits: 0,
				RouteExt:   uint8((lbl >> 32) & 0xff),
				RouteLabel: uint32(lbl & 0xffffffff),
			}}
		}
		sort.SliceStable(routesByTunnel[tid], func(i, j int) bool {
			if routesByTunnel[tid][i].PrefixBits == routesByTunnel[tid][j].PrefixBits {
				return routesByTunnel[tid][i].CIDR < routesByTunnel[tid][j].CIDR
			}
			return routesByTunnel[tid][i].PrefixBits > routesByTunnel[tid][j].PrefixBits
		})
	}

	return routesByTunnel, linkLabelByTunnel, source, len(edgeItems), len(fwdItems), nil
}

func parseEdgeRouteItem(item map[string]any, fallbackLabel uint64) (string, uint64, bool) {
	cidr := strings.TrimSpace(fmt.Sprintf("%v", item["DestPrefix"]))
	if cidr == "" || cidr == "<nil>" {
		cidr = strings.TrimSpace(fmt.Sprintf("%v", item["destPrefix"]))
	}
	if cidr == "" || cidr == "<nil>" {
		cidr = strings.TrimSpace(fmt.Sprintf("%v", item["Cidr"]))
	}
	if cidr == "" || cidr == "<nil>" {
		cidr = strings.TrimSpace(fmt.Sprintf("%v", item["cidr"]))
	}
	if cidr == "" || cidr == "<nil>" {
		return "", 0, false
	}

	route40, ok := parseRouteLabelAny(item["RouteLabel"])
	if !ok {
		route40, ok = parseRouteLabelAny(item["routeLabel"])
	}
	if !ok {
		route40 = fallbackLabel
	}
	route40 &= 0xffffffffff
	return cidr, route40, true
}

func parseRouteLabelAny(v any) (uint64, bool) {
	switch x := v.(type) {
	case uint64:
		return x & 0xffffffffff, true
	case uint32:
		return uint64(x) & 0xffffffffff, true
	case int64:
		if x < 0 {
			return 0, false
		}
		return uint64(x) & 0xffffffffff, true
	case int:
		if x < 0 {
			return 0, false
		}
		return uint64(x) & 0xffffffffff, true
	case float64:
		if x < 0 {
			return 0, false
		}
		return uint64(x) & 0xffffffffff, true
	case json.Number:
		i, err := x.Int64()
		if err != nil || i < 0 {
			return 0, false
		}
		return uint64(i) & 0xffffffffff, true
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0, false
		}
		if strings.Count(s, ".") == 2 {
			if rl, ok := nelAddrToRouteLabel(s); ok {
				return rl & 0xffffffffff, true
			}
		}
		if strings.HasPrefix(strings.ToLower(s), "0x") {
			u, err := strconv.ParseUint(s[2:], 16, 64)
			return u & 0xffffffffff, err == nil
		}
		u, err := strconv.ParseUint(s, 10, 64)
		return u & 0xffffffffff, err == nil
	default:
		return 0, false
	}
}

func buildLabelTunnelPolicy(fwdItems []map[string]any) (map[uint64]map[int]struct{}, map[int]bool) {
	labelToTunnels := make(map[uint64]map[int]struct{})
	defaultTunnels := make(map[int]bool)
	for _, item := range fwdItems {
		route40, ok := parseRouteLabelAny(item["RouteLabel"])
		if !ok {
			route40, ok = parseRouteLabelAny(item["routeLabel"])
		}
		if !ok {
			continue
		}
		nh := item["NexthopTunnels"]
		if nh == nil {
			nh = item["nexthopTunnels"]
		}
		arr, ok := nh.([]any)
		if !ok {
			continue
		}
		if _, ok := labelToTunnels[route40]; !ok {
			labelToTunnels[route40] = make(map[int]struct{})
		}
		isDefault := toBool(item["IsDefault"]) || toBool(item["isDefault"])
		for _, one := range arr {
			m, ok := one.(map[string]any)
			if !ok {
				continue
			}
			tid := toInt(m["TunnelId"])
			if tid == 0 {
				tid = toInt(m["tunnelId"])
			}
			if tid == 0 {
				continue
			}
			labelToTunnels[route40][tid] = struct{}{}
			if isDefault {
				defaultTunnels[tid] = true
			}
		}
	}
	return labelToTunnels, defaultTunnels
}

func findDefaultLabelForTunnel(fwdItems []map[string]any, tunnelID int) (uint64, bool) {
	for _, item := range fwdItems {
		if !(toBool(item["IsDefault"]) || toBool(item["isDefault"])) {
			continue
		}
		route40, ok := parseRouteLabelAny(item["RouteLabel"])
		if !ok {
			route40, ok = parseRouteLabelAny(item["routeLabel"])
		}
		if !ok {
			continue
		}
		nh := item["NexthopTunnels"]
		if nh == nil {
			nh = item["nexthopTunnels"]
		}
		arr, ok := nh.([]any)
		if !ok {
			continue
		}
		for _, one := range arr {
			m, ok := one.(map[string]any)
			if !ok {
				continue
			}
			tid := toInt(m["TunnelId"])
			if tid == 0 {
				tid = toInt(m["tunnelId"])
			}
			if tid == tunnelID {
				return route40 & 0xffffffffff, true
			}
		}
	}
	return 0, false
}

func extractConfigObjectsByKeys(payload map[string]any, keys ...string) []map[string]any {
	for _, key := range keys {
		raw, ok := payload[key]
		if !ok {
			continue
		}
		items := normalizeConfigObjects(raw)
		if len(items) > 0 {
			return items
		}
	}
	return nil
}

func normalizeConfigObjects(raw any) []map[string]any {
	switch v := raw.(type) {
	case []any:
		out := make([]map[string]any, 0, len(v))
		for _, one := range v {
			m, ok := one.(map[string]any)
			if !ok {
				continue
			}
			if obj, ok := m["Object"].(map[string]any); ok {
				out = append(out, obj)
				continue
			}
			out = append(out, m)
		}
		return out
	case map[string]any:
		if arr, ok := v["Objects"].([]any); ok {
			return normalizeConfigObjects(arr)
		}
		if obj, ok := v["Object"].(map[string]any); ok {
			return []map[string]any{obj}
		}
		return []map[string]any{v}
	default:
		return nil
	}
}

func fetchRoutePolicyFromLocalConfig() ([]map[string]any, []map[string]any, error) {
	edgeItems, err := fetchLocalConfigObjects("http://127.0.0.1:8080/public/v1/config/EdgeRoutes")
	if err != nil {
		return nil, nil, err
	}
	fwdItems, err := fetchLocalConfigObjects("http://127.0.0.1:8080/public/v1/config/EdgeRouteLabelFwdEntrys")
	if err != nil {
		return nil, nil, err
	}
	return edgeItems, fwdItems, nil
}

func fetchLocalConfigObjects(url string) ([]map[string]any, error) {
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, err
	}
	return normalizeConfigObjects(root), nil
}

func (s *supervisor) currentControlPlaneBypassTargets() controlPlaneBypassTargets {
	baseURLs := []string{
		s.cfg.businessAPIBaseURL,
		s.cfg.ctrlAPIBaseURL,
		s.cfg.mqttGatewayBaseURL,
		s.cfg.mqttSNNELQueryURL,
		s.cfg.snNELCtrlFallbackURL,
	}
	baseURLs = append(baseURLs, s.controlPlaneExtraURLs...)
	domainsOnly := buildControlPlaneBypassTargets(baseURLs, nil)
	resolvedCIDRs := s.resolveControlPlaneBypassCIDRs(domainsOnly.Domains)
	return buildControlPlaneBypassTargets(baseURLs, resolvedCIDRs)
}

func (s *supervisor) resolveControlPlaneBypassCIDRs(domains []string) []string {
	now := time.Now()
	s.mu.Lock()
	if len(s.controlPlaneBypassCIDRs) > 0 && now.Sub(s.controlPlaneBypassAt) < controlPlaneBypassTTL {
		cached := append([]string{}, s.controlPlaneBypassCIDRs...)
		s.mu.Unlock()
		return cached
	}
	lastGood := append([]string{}, s.controlPlaneBypassCIDRs...)
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), controlPlaneResolveTimeout)
	defer cancel()

	var out []string
	for _, domain := range normalizeStringList(domains) {
		if ctx.Err() != nil {
			break
		}
		if ip, err := netip.ParseAddr(domain); err == nil {
			out = append(out, cidrForIPAddr(ip))
			continue
		}
		ips, err := lookupControlPlaneIPAddr(ctx, domain)
		if err != nil {
			continue
		}
		for _, one := range ips {
			if one.IP == nil {
				continue
			}
			if addr, ok := netip.AddrFromSlice(one.IP); ok {
				out = append(out, cidrForIPAddr(addr.Unmap()))
			}
		}
	}
	out = uniqueStrings(out)
	if len(out) == 0 {
		return lastGood
	}

	s.mu.Lock()
	s.controlPlaneBypassCIDRs = append([]string{}, out...)
	s.controlPlaneBypassAt = now
	s.mu.Unlock()
	return out
}

func cidrForIPAddr(ip netip.Addr) string {
	if ip.Is4() {
		return ip.String() + "/32"
	}
	return ip.String() + "/128"
}

func buildControlPlaneBypassTargets(baseURLs []string, resolvedCIDRs []string) controlPlaneBypassTargets {
	seenDomains := make(map[string]struct{})
	seenCIDRs := make(map[string]struct{})
	domains := make([]string, 0, len(baseURLs)+8)
	cidrs := make([]string, 0, len(resolvedCIDRs))

	addDomain := func(v string) {
		v = strings.TrimSpace(strings.ToLower(v))
		if v == "" {
			return
		}
		if _, ok := seenDomains[v]; ok {
			return
		}
		seenDomains[v] = struct{}{}
		domains = append(domains, v)
	}

	addCIDR := func(v string) {
		v = strings.TrimSpace(strings.ToLower(v))
		if v == "" {
			return
		}
		if v == "1.1.1.1/32" {
			return
		}
		if isAccelerationFakeIPBypassCIDR(v) {
			return
		}
		if _, err := netip.ParsePrefix(v); err != nil {
			return
		}
		if _, ok := seenCIDRs[v]; ok {
			return
		}
		seenCIDRs[v] = struct{}{}
		cidrs = append(cidrs, v)
	}

	for _, raw := range baseURLs {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || u == nil {
			continue
		}
		host := strings.TrimSpace(strings.ToLower(u.Hostname()))
		if ip, err := netip.ParseAddr(host); err == nil {
			if ip.Is4() {
				addCIDR(ip.String() + "/32")
			} else {
				addCIDR(ip.String() + "/128")
			}
			continue
		}
		addDomain(host)
	}
	// Keep control-plane reachability stable when TUN is enabled.
	addDomain("app.v4.oceanbluecloud.com")
	addDomain("ctrl.v4.oceanbluecloud.com")
	addDomain("bss.v4.oceanbluecloud.com")
	for _, cidr := range resolvedCIDRs {
		addCIDR(cidr)
	}

	sort.Strings(domains)
	sort.Strings(cidrs)
	return controlPlaneBypassTargets{Domains: domains, CIDRs: cidrs}
}

func isAccelerationFakeIPBypassCIDR(raw string) bool {
	prefix, err := netip.ParsePrefix(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	fakePrefix, err := netip.ParsePrefix(accelerationFakeIPRouteCIDR)
	if err != nil {
		return false
	}
	addr := prefix.Addr()
	if addr.IsValid() && fakePrefix.Contains(addr) {
		return true
	}
	return prefix.Contains(fakePrefix.Addr())
}

func appendControlPlaneDirectRules(sb *strings.Builder, bypass controlPlaneBypassTargets) {
	for _, domain := range normalizeStringList(bypass.Domains) {
		if domain == "" {
			continue
		}
		sb.WriteString(fmt.Sprintf("  - DOMAIN,%s,DIRECT\n", domain))
	}
	for _, cidr := range normalizeStringList(bypass.CIDRs) {
		if cidr == "" {
			continue
		}
		ruleType := "IP-CIDR"
		if strings.Contains(cidr, ":") {
			ruleType = "IP-CIDR6"
		}
		sb.WriteString(fmt.Sprintf("  - %s,%s,DIRECT,no-resolve\n", ruleType, cidr))
	}
}

func mapKeys(v map[string]any) []string {
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	return keys
}

func (s *supervisor) resolvePrimaryACCRemoteRoute() (*accTargetRoute, routeReadyState, error) {
	if s.routeResolver == nil {
		return nil, routeReadyFailed, errors.New("route resolver not initialized")
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.routeResolverTimeout)
	defer cancel()
	return s.routeResolver.TryResolvePrimaryACCRemoteRoute(ctx)
}

func toInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int32:
		return int(x)
	case int64:
		return int(x)
	case float64:
		return int(x)
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	default:
		return 0
	}
}

func fallbackRouteLabelFromLinks(links []ncLink) (uint64, string, bool) {
	for _, l := range links {
		route40 := (uint64(l.RouteExt) << 32) | uint64(l.RouteLabel)
		route40 &= 0xffffffffff
		if route40 != 0 {
			return route40, "link-route-fallback", true
		}
	}
	return 0, "", false
}

func deriveRouteLabelFromNELRaw(nelRaw string) (uint64, bool) {
	s := strings.TrimSpace(nelRaw)
	if s == "" {
		return 0, false
	}
	type nelReply struct {
		Addr string `json:"Addr"`
	}
	var reply nelReply
	if err := json.Unmarshal([]byte(s), &reply); err == nil {
		if rl, ok := nelAddrToRouteLabel(strings.TrimSpace(reply.Addr)); ok {
			return rl, true
		}
	}
	return nelAddrToRouteLabel(s)
}

func nelAddrToRouteLabel(addr string) (uint64, bool) {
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
	// Same formula as obcSdwan3 Nel2label:
	// label = (N<<20)&0xfffff00000 | (E<<4) | L
	label := ((n << 20) & 0xfffff00000) | ((e & 0xffff) << 4) | (l & 0xf)
	label &= 0xffffffffff
	return label, true
}

func toBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		s := strings.TrimSpace(strings.ToLower(x))
		return s == "true" || s == "1" || s == "yes"
	default:
		return false
	}
}

func isRouteTablePreflightLikeError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	return strings.Contains(msg, "raw_ip route table preflight failed") ||
		strings.Contains(msg, "local config api fetch failed") ||
		strings.Contains(msg, "edgeroutes")
}

func buildFallbackRawIPRoutesByLinks(links []ncLink, derivedLabel uint64) (map[int][]rawIPRouteEntry, map[int]uint64) {
	routesByTunnel := make(map[int][]rawIPRouteEntry, len(links))
	linkLabelByTunnel := make(map[int]uint64, len(links))
	for _, l := range links {
		tid := l.TunnelID
		if tid == 0 {
			continue
		}
		route40 := ((uint64(l.RouteExt) << 32) | uint64(l.RouteLabel)) & 0xffffffffff
		if route40 == 0 || route40 == 0xffffffffff {
			route40 = derivedLabel & 0xffffffffff
		}
		if route40 == 0 {
			continue
		}
		if _, ok := routesByTunnel[tid]; ok {
			continue
		}
		linkLabelByTunnel[tid] = route40
		routesByTunnel[tid] = []rawIPRouteEntry{{
			CIDR:       "0.0.0.0/0",
			PrefixBits: 0,
			RouteExt:   uint8((route40 >> 32) & 0xff),
			RouteLabel: uint32(route40 & 0xffffffff),
		}}
	}
	return routesByTunnel, linkLabelByTunnel
}

func dnsServerPlain(server string) string {
	server = strings.TrimSpace(server)
	if server == "" {
		return server
	}
	if strings.EqualFold(server, "system") || strings.EqualFold(server, "system://") {
		return "system://"
	}
	if !strings.Contains(strings.ToLower(server), "://") {
		server = "udp://" + server
	}
	return server
}

func dnsServerWithRules(server string) string {
	server = dnsServerPlain(server)
	if server == "" || strings.Contains(server, "#") {
		return server
	}
	return server + "#RULES"
}

func dnsServerWithProxy(server, proxy string) string {
	server = dnsServerPlain(server)
	proxy = strings.TrimSpace(proxy)
	if server == "" || proxy == "" || strings.Contains(server, "#") {
		return server
	}
	parsed, err := url.Parse(server)
	if err == nil {
		switch parsed.Scheme {
		case "udp", "tcp":
			if parsed.Hostname() != "" && parsed.Port() == "" {
				parsed.Host = net.JoinHostPort(parsed.Hostname(), "53")
				server = parsed.String()
			}
		}
	}
	return server + "#" + proxy
}

func dnsServerForInfrastructure(server string) string {
	server = dnsServerPlain(server)
	if server == "" {
		return server
	}
	if strings.EqualFold(server, "system://") {
		return "system://"
	}
	parsed, err := url.Parse(server)
	if err != nil {
		return server
	}
	parsed.Fragment = ""
	parsed.RawFragment = ""
	return parsed.String()
}

func buildDNSRouteExcludeAddresses(servers ...string) []string {
	out := make([]string, 0, len(servers))
	for _, server := range servers {
		cidr := dnsServerRouteExcludeCIDR(server)
		if cidr == "" {
			continue
		}
		out = append(out, cidr)
	}
	return uniqueStrings(out)
}

func dnsServerRouteExcludeCIDR(server string) string {
	server = dnsServerForInfrastructure(server)
	if server == "" {
		return ""
	}
	if addr, err := netip.ParseAddr(strings.TrimSpace(server)); err == nil && addr.IsValid() {
		if addr.Is4() {
			return addr.String() + "/32"
		}
		return addr.String() + "/128"
	}
	parsed, err := url.Parse(server)
	if err != nil {
		return ""
	}
	host := strings.TrimSpace(parsed.Hostname())
	if host == "" {
		return ""
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return ""
	}
	if addr.Is4() {
		return addr.String() + "/32"
	}
	return addr.String() + "/128"
}

func hostRouteResolverURL(listenAddr string) string {
	listenAddr = strings.TrimSpace(listenAddr)
	if listenAddr == "" {
		return ""
	}
	raw := listenAddr
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := strings.TrimSpace(parsed.Hostname())
	switch host {
	case "", "0.0.0.0", "::":
		host = "127.0.0.1"
	}
	port := strings.TrimSpace(parsed.Port())
	if port == "" {
		if strings.EqualFold(parsed.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}
	parsed.Scheme = "http"
	parsed.Host = net.JoinHostPort(host, port)
	parsed.Path = "/api/host/route/resolve-v2"
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

func intrinsicDirectCIDRs() []string {
	return []string{
		"10.0.0.0/8",
		"100.64.0.0/10",
		"127.0.0.0/8",
		"169.254.0.0/16",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"224.0.0.0/4",
		"240.0.0.0/4",
		"255.255.255.255/32",
	}
}

func cloneMapAny(in map[string]any) map[string]any {
	raw, err := json.Marshal(in)
	if err != nil {
		out := make(map[string]any, len(in))
		for k, v := range in {
			out[k] = v
		}
		return out
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		out = make(map[string]any, len(in))
		for k, v := range in {
			out[k] = v
		}
	}
	return out
}

func normalizeConnectionPayloadForTransport(payload map[string]any, mode glxTransportMode) map[string]any {
	if len(payload) == 0 {
		return payload
	}
	if mode != glxTransportTCP && mode != glxTransportUDP {
		return payload
	}
	// Copy payload first so snapshots/config don't mutate original inputs.
	raw, err := json.Marshal(payload)
	if err != nil {
		return payload
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return payload
	}
	rawLinks, ok := out["Links"]
	if !ok {
		rawLinks = out["links"]
	}
	links, ok := rawLinks.([]any)
	if !ok {
		return out
	}
	for _, item := range links {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		switch mode {
		case glxTransportTCP:
			m["IsTcp"] = true
		case glxTransportUDP:
			m["IsTcp"] = false
		}
	}
	return out
}

func sanitizeProxyName(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "link"
	}
	replacer := strings.NewReplacer(
		" ", "_",
		"/", "_",
		"\\", "_",
		":", "_",
		",", "_",
		".", "_",
		"\"", "_",
		"'", "_",
		"[", "_",
		"]", "_",
		"{", "_",
		"}", "_",
		"(", "_",
		")", "_",
	)
	return replacer.Replace(v)
}
