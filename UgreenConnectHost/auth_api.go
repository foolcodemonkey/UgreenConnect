package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type authSession struct {
	AccessToken  string    `json:"accessToken"`
	RefreshToken string    `json:"refreshToken"`
	ExpireAt     time.Time `json:"expireAt"`
}

type authGateway struct {
	baseURL           string
	client            *http.Client
	path              string
	passwordEncryptor *rsaEncryptor

	mu               sync.Mutex
	session          authSession
	onSessionChanged func(change authSessionChange)
}

type authSessionChange struct {
	PrevHasSession  bool
	HasSession      bool
	PrevFingerprint string
	NextFingerprint string
	SessionReplaced bool
}

type authServiceResponse struct {
	Body   []byte
	Status int
	Header http.Header
}

type LoginRequest struct {
	Body []byte
}

type LoginResponse = authServiceResponse
type RefreshResponse = authServiceResponse
type AccountResponse = authServiceResponse

func newAuthGateway(cfg config, sessionFile string) *authGateway {
	transport := newBusinessHTTPTransport(minDuration(10*time.Second, cfg.businessAPITimeout))
	g := &authGateway{
		baseURL: strings.TrimRight(cfg.businessAPIBaseURL, "/"),
		client: &http.Client{
			Timeout:   cfg.businessAPITimeout,
			Transport: transport,
		},
		path: sessionFile,
	}
	if cfg.businessPasswordRSAFallback {
		g.passwordEncryptor = newRSAEncryptor(cfg.businessRSAPublicKey, cfg.businessRSAPublicKeyFile)
	}
	_ = g.loadSession()
	return g
}

func computeAuthSessionFingerprint(session authSession) string {
	access := strings.TrimSpace(session.AccessToken)
	refresh := strings.TrimSpace(session.RefreshToken)
	if access == "" && refresh == "" {
		return ""
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(access))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(refresh))
	return fmt.Sprintf("%016x", h.Sum64())
}

func (g *authGateway) setSessionChangeCallback(cb func(change authSessionChange)) {
	g.mu.Lock()
	g.onSessionChanged = cb
	hasSession := g.session.AccessToken != ""
	fingerprint := computeAuthSessionFingerprint(g.session)
	g.mu.Unlock()
	if cb != nil {
		cb(authSessionChange{
			PrevHasSession:  false,
			HasSession:      hasSession,
			PrevFingerprint: "",
			NextFingerprint: fingerprint,
			SessionReplaced: false,
		})
	}
}

func (g *authGateway) hasValidSession() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.session.AccessToken != ""
}

func (g *authGateway) tokenHint() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	t := strings.TrimSpace(g.session.AccessToken)
	if t == "" {
		return ""
	}
	if len(t) > 24 {
		return t[:24]
	}
	return t
}

func (g *authGateway) RegisterRoutes(mux *http.ServeMux) {
	if g.baseURL == "" {
		return
	}
	mux.HandleFunc("/api/terminal", g.forwardPublic)
	mux.HandleFunc("/api/version/", g.forwardPublic)
	mux.HandleFunc("/api/login", g.handleLogin)
	mux.HandleFunc("/api/logout", g.handleLogout)
	mux.HandleFunc("/api/token/refresh", g.handleRefresh)
	mux.HandleFunc("/api/heartbeat", g.handleHeartbeat)
	mux.HandleFunc("/api/account", g.forwardWithAuth)
	mux.HandleFunc("/api/password", g.forwardWithAuth)
	mux.HandleFunc("/api/sase/edge", g.forwardWithAuth)
	mux.HandleFunc("/api/sase/packages", g.forwardWithAuth)
	mux.HandleFunc("/api/ugreen-connect/register", g.forwardWithAuth)
}

func (g *authGateway) Login(ctx context.Context, req LoginRequest) (LoginResponse, error) {
	body, err := g.maybeEncryptLoginBody(req.Body)
	if err != nil {
		return LoginResponse{}, err
	}
	resp, err := g.forwardService(ctx, http.MethodPost, "/api/login", "", body)
	if err != nil {
		return LoginResponse{}, err
	}
	if resp.Status < 300 {
		_ = g.captureTokens(resp.Body)
	}
	return resp, nil
}

func (g *authGateway) Logout(ctx context.Context) error {
	resp, err := g.logout(ctx)
	if err != nil {
		return err
	}
	if resp.Status >= 300 {
		return fmt.Errorf("logout status %d", resp.Status)
	}
	return nil
}

func (g *authGateway) logout(ctx context.Context) (authServiceResponse, error) {
	token, err := g.getAccessToken(true)
	if err != nil {
		return authServiceResponse{}, err
	}
	resp, err := g.forwardService(ctx, http.MethodPost, "/api/logout", token, nil)
	if err != nil {
		return authServiceResponse{}, err
	}
	if resp.Status < 300 {
		g.clearSession()
	}
	return resp, nil
}

func (g *authGateway) Refresh(ctx context.Context) (RefreshResponse, error) {
	g.mu.Lock()
	refreshToken := strings.TrimSpace(g.session.RefreshToken)
	g.mu.Unlock()
	if refreshToken == "" {
		return RefreshResponse{}, errors.New("refresh token unavailable")
	}
	resp, err := g.refreshByStoredTokenRaw(ctx, refreshToken)
	if err != nil {
		return RefreshResponse{}, err
	}
	if resp.Status < 300 {
		_ = g.captureTokens(resp.Body)
	}
	return resp, nil
}

func (g *authGateway) RefreshWithBody(ctx context.Context, body []byte) (RefreshResponse, error) {
	resp, err := g.forwardService(ctx, http.MethodPost, "/api/token/refresh", "", body)
	if err != nil {
		return RefreshResponse{}, err
	}
	if resp.Status < 300 {
		_ = g.captureTokens(resp.Body)
	}
	return resp, nil
}

func (g *authGateway) Account(ctx context.Context) (AccountResponse, error) {
	token, err := g.getAccessToken(true)
	if err != nil {
		return AccountResponse{}, err
	}
	return g.forwardService(ctx, http.MethodGet, "/api/account", token, nil)
}

func (g *authGateway) Heartbeat(ctx context.Context) error {
	resp, err := g.heartbeatRaw(ctx)
	if err != nil {
		hostWarnf("auth heartbeat upstream error: %v", err)
		return err
	}
	logHeartbeatResponse(resp)
	if heartbeatInvalidatesSession(resp) {
		g.clearSession()
	}
	if code := firstHeaderInt(resp.Header, "code"); code != nil && *code != 0 {
		return fmt.Errorf("heartbeat business code %d", *code)
	}
	if resp.Status >= 300 {
		return fmt.Errorf("heartbeat status %d", resp.Status)
	}
	return nil
}

func (g *authGateway) heartbeatRaw(ctx context.Context) (authServiceResponse, error) {
	if g.shouldRefreshSession(time.Now(), time.Minute) {
		if _, err := g.Refresh(ctx); err != nil && g.sessionExpired(time.Now()) {
			return authServiceResponse{}, err
		}
	}
	token, err := g.getAccessToken(false)
	if err != nil {
		return authServiceResponse{}, err
	}
	return g.forwardService(ctx, http.MethodHead, "/api/heartbeat", token, nil)
}

func (g *authGateway) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeAPIErr(w, http.StatusBadGateway, err.Error())
		return
	}
	_ = r.Body.Close()

	resp, err := g.Login(r.Context(), LoginRequest{Body: body})
	if err != nil {
		writeAPIForwardErr(w, err)
		return
	}
	writeRawJSON(w, resp.Status, resp.Body)
}

func (g *authGateway) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeAPIErr(w, http.StatusBadGateway, err.Error())
		return
	}
	_ = r.Body.Close()
	resp, err := g.RefreshWithBody(r.Context(), body)
	if err != nil {
		writeAPIForwardErr(w, err)
		return
	}
	writeRawJSON(w, resp.Status, resp.Body)
}

func (g *authGateway) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodHead {
		writeAPIErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	resp, err := g.heartbeatRaw(r.Context())
	if err != nil {
		hostWarnf("auth heartbeat upstream error: %v", err)
		if strings.Contains(strings.ToLower(err.Error()), "not logged in") {
			writeAPIErr(w, http.StatusUnauthorized, err.Error())
			return
		}
		writeAPIForwardErr(w, err)
		return
	}
	invalidatesSession := heartbeatInvalidatesSession(resp)
	logHeartbeatResponse(resp)
	if invalidatesSession {
		g.clearSession()
	}
	writeHeartbeatResponse(w, resp)
}

func (g *authGateway) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	resp, err := g.logout(r.Context())
	if err != nil {
		writeAPIForwardErr(w, err)
		return
	}
	writeRawJSON(w, resp.Status, resp.Body)
}

func (g *authGateway) forwardPublic(w http.ResponseWriter, r *http.Request) {
	var (
		respBody []byte
		status   int
		err      error
	)

	if r.URL.Path == "/api/terminal" {
		respBody, status, err = g.forwardToPath(r, "", nil, "/api/terminal")
	} else {
		respBody, status, err = g.forward(r, "", nil)
	}

	if err != nil {
		if r.URL.Path == "/api/terminal" {
			hostWarnf("auth terminal forward error: app=%s platform=%s deviceCode=%s err=%v",
				r.URL.Query().Get("app"),
				r.URL.Query().Get("platform"),
				r.URL.Query().Get("deviceCode"),
				err,
			)
		}
		writeAPIErr(w, http.StatusBadGateway, err.Error())
		return
	}

	if r.URL.Path == "/api/terminal" {
		code, message := parseBizMeta(respBody)
		hostInfof("auth terminal response: http=%d code=%d message=%q app=%s platform=%s deviceCode=%s",
			status,
			code,
			message,
			r.URL.Query().Get("app"),
			r.URL.Query().Get("platform"),
			r.URL.Query().Get("deviceCode"),
		)
	}

	writeRawJSON(w, status, respBody)
}

func (g *authGateway) forwardWithAuth(w http.ResponseWriter, r *http.Request) {
	token, err := g.getAccessToken(true)
	if err != nil {
		writeAPIErr(w, http.StatusUnauthorized, err.Error())
		return
	}
	var bodyOverride []byte
	if r.Method == http.MethodPost && r.URL.Path == "/api/password" {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			writeAPIErr(w, http.StatusBadGateway, err.Error())
			return
		}
		_ = r.Body.Close()

		body, err = g.maybeEncryptPasswordBody(body)
		if err != nil {
			writeAPIErr(w, http.StatusBadGateway, err.Error())
			return
		}
		bodyOverride = body
	}

	respBody, status, err := g.forward(r, token, bodyOverride)
	if err != nil {
		writeAPIForwardErr(w, err)
		return
	}
	writeRawJSON(w, status, respBody)
}

func (g *authGateway) forward(r *http.Request, accessToken string, bodyOverride []byte) ([]byte, int, error) {
	return g.forwardToPath(r, accessToken, bodyOverride, r.URL.Path)
}

func (g *authGateway) forwardService(ctx context.Context, method, targetPath, accessToken string, body []byte) (authServiceResponse, error) {
	start := time.Now()
	u, err := url.Parse(g.baseURL + targetPath)
	if err != nil {
		hostWarnf("auth service build-url error: method=%s outPath=%s err=%v", method, targetPath, err)
		return authServiceResponse{}, err
	}
	if body == nil {
		body = []byte{}
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		hostWarnf("auth service new-request error: method=%s outPath=%s err=%v", method, targetPath, err)
		return authServiceResponse{}, err
	}
	req.Header.Set("Accept", "application/json")
	if method != http.MethodHead {
		req.Header.Set("Content-Type", "application/json")
	}
	if accessToken != "" {
		req.Header.Set("Authorization", "Bearer "+accessToken)
	}
	resp, err := g.doRequestWithRetry(req, method, targetPath, targetPath, start)
	if err != nil {
		return authServiceResponse{}, err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		hostWarnf("auth service read-response error: method=%s outPath=%s status=%d costMs=%d err=%v", method, targetPath, resp.StatusCode, time.Since(start).Milliseconds(), err)
		return authServiceResponse{}, err
	}
	respBody = maybeDecodeGzipBody(resp.Header.Get("Content-Encoding"), respBody)
	return authServiceResponse{
		Body:   respBody,
		Status: resp.StatusCode,
		Header: resp.Header.Clone(),
	}, nil
}

func (g *authGateway) forwardToPath(r *http.Request, accessToken string, bodyOverride []byte, targetPath string) ([]byte, int, error) {
	start := time.Now()
	u, err := url.Parse(g.baseURL + targetPath)
	if err != nil {
		hostWarnf("auth forward build-url error: method=%s inPath=%s outPath=%s err=%v", r.Method, r.URL.Path, targetPath, err)
		return nil, 0, err
	}
	u.RawQuery = r.URL.RawQuery

	body := bodyOverride
	if body == nil {
		body, err = io.ReadAll(r.Body)
		if err != nil {
			hostWarnf("auth forward read-body error: method=%s inPath=%s outPath=%s err=%v", r.Method, r.URL.Path, targetPath, err)
			return nil, 0, err
		}
		_ = r.Body.Close()
	}

	hostDebugf("auth forward request: method=%s inPath=%s outPath=%s query=%q bodyBytes=%d", r.Method, r.URL.Path, targetPath, r.URL.RawQuery, len(body))

	req, err := http.NewRequest(r.Method, u.String(), bytes.NewReader(body))
	if err != nil {
		hostWarnf("auth forward new-request error: method=%s inPath=%s outPath=%s err=%v", r.Method, r.URL.Path, targetPath, err)
		return nil, 0, err
	}
	req.Header = r.Header.Clone()
	req.Header.Del("Host")
	req.Header.Del("Content-Length")
	// Let Go transport negotiate and auto-decompress upstream responses.
	// If we forward the caller's Accept-Encoding directly, upstream may return
	// gzipped bytes and break local JSON parsing/session capture.
	req.Header.Del("Accept-Encoding")
	if accessToken != "" {
		req.Header.Set("Authorization", "Bearer "+accessToken)
	}

	resp, err := g.doRequestWithRetry(req, r.Method, r.URL.Path, targetPath, start)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		hostWarnf("auth forward read-response error: method=%s inPath=%s outPath=%s status=%d costMs=%d err=%v", r.Method, r.URL.Path, targetPath, resp.StatusCode, time.Since(start).Milliseconds(), err)
		return nil, 0, err
	}
	respBody = maybeDecodeGzipBody(resp.Header.Get("Content-Encoding"), respBody)

	hostDebugf("auth forward response: method=%s inPath=%s outPath=%s status=%d costMs=%d bodyBytes=%d", r.Method, r.URL.Path, targetPath, resp.StatusCode, time.Since(start).Milliseconds(), len(respBody))
	return respBody, resp.StatusCode, nil
}

func (g *authGateway) doRequestWithRetry(req *http.Request, method, inPath, outPath string, start time.Time) (*http.Response, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		clone := req.Clone(req.Context())
		if req.Body != nil {
			if req.GetBody == nil {
				return nil, errors.New("request body is not replayable")
			}
			body, err := req.GetBody()
			if err != nil {
				return nil, err
			}
			clone.Body = body
		}

		resp, err := g.client.Do(clone)
		if err == nil {
			if attempt > 0 {
				hostInfof("auth forward retry success: method=%s inPath=%s outPath=%s attempt=%d costMs=%d", method, inPath, outPath, attempt+1, time.Since(start).Milliseconds())
			}
			return resp, nil
		}

		lastErr = classifyForwardErr(err)
		hostWarnf("auth forward do error: method=%s inPath=%s outPath=%s attempt=%d costMs=%d kind=%s retryable=%t err=%v",
			method,
			inPath,
			outPath,
			attempt+1,
			time.Since(start).Milliseconds(),
			forwardErrKind(lastErr),
			isRetryableForwardErr(lastErr),
			lastErr,
		)
		if attempt == 0 && isRetryableForwardErr(lastErr) {
			time.Sleep(350 * time.Millisecond)
			continue
		}
		return nil, lastErr
	}
	return nil, lastErr
}

type forwardError struct {
	kind      string
	message   string
	detail    string
	retryable bool
}

func (e *forwardError) Error() string {
	if e == nil {
		return "business api request failed"
	}
	if e.detail == "" {
		return e.message
	}
	return e.message + ": " + e.detail
}

func forwardErrKind(err error) string {
	var fe *forwardError
	if errors.As(err, &fe) {
		return fe.kind
	}
	return "upstream_request_failed"
}

func classifyForwardErr(err error) error {
	if err == nil {
		return nil
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return &forwardError{kind: "timeout", message: "登录服务请求超时", detail: err.Error(), retryable: true}
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		if dnsErr, ok := opErr.Err.(*net.DNSError); ok {
			return &forwardError{kind: "dns_error", message: "登录服务域名解析失败", detail: dnsErr.Error(), retryable: true}
		}
		msg := strings.ToLower(opErr.Err.Error())
		switch {
		case strings.Contains(msg, "refused"):
			return &forwardError{kind: "connect_refused", message: "登录服务拒绝连接", detail: opErr.Err.Error(), retryable: true}
		case strings.Contains(msg, "reset"):
			return &forwardError{kind: "connection_reset", message: "登录服务连接被重置", detail: opErr.Err.Error(), retryable: true}
		}
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "no such host"):
		return &forwardError{kind: "dns_error", message: "登录服务域名解析失败", detail: err.Error(), retryable: true}
	case strings.Contains(msg, "connection refused") || strings.Contains(msg, "actively refused"):
		return &forwardError{kind: "connect_refused", message: "登录服务拒绝连接", detail: err.Error(), retryable: true}
	case strings.Contains(msg, "connection reset"):
		return &forwardError{kind: "connection_reset", message: "登录服务连接被重置", detail: err.Error(), retryable: true}
	case strings.Contains(msg, "eof"):
		return &forwardError{kind: "unexpected_eof", message: "登录服务连接意外中断", detail: err.Error(), retryable: true}
	default:
		return &forwardError{kind: "upstream_request_failed", message: "登录服务请求失败", detail: err.Error(), retryable: false}
	}
}

func isRetryableForwardErr(err error) bool {
	var fe *forwardError
	return errors.As(err, &fe) && fe.retryable
}

func maybeDecodeGzipBody(contentEncoding string, body []byte) []byte {
	if len(body) < 2 {
		return body
	}
	isGzipMagic := body[0] == 0x1f && body[1] == 0x8b
	isGzipHeader := strings.Contains(strings.ToLower(contentEncoding), "gzip")
	if !isGzipMagic && !isGzipHeader {
		return body
	}
	zr, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return body
	}
	defer zr.Close()
	decoded, err := io.ReadAll(zr)
	if err != nil || len(decoded) == 0 {
		return body
	}
	return decoded
}

func (g *authGateway) maybeEncryptLoginBody(body []byte) ([]byte, error) {
	if g.passwordEncryptor == nil || len(body) == 0 {
		return body, nil
	}

	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return body, nil
	}

	password, _ := payload["password"].(string)
	encrypted, changed, err := g.passwordEncryptor.encryptMaybe(password)
	if err != nil {
		return nil, err
	}
	if !changed {
		return body, nil
	}
	payload["password"] = encrypted
	return json.Marshal(payload)
}

func (g *authGateway) maybeEncryptPasswordBody(body []byte) ([]byte, error) {
	if g.passwordEncryptor == nil || len(body) == 0 {
		return body, nil
	}

	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return body, nil
	}

	changed := false
	for _, field := range []string{"oldPassword", "newPassword", "confirmPassword"} {
		value, _ := payload[field].(string)
		encrypted, c, err := g.passwordEncryptor.encryptMaybe(value)
		if err != nil {
			return nil, err
		}
		if c {
			payload[field] = encrypted
			changed = true
		}
	}

	if !changed {
		return body, nil
	}
	return json.Marshal(payload)
}

type rsaEncryptor struct {
	publicKey *rsa.PublicKey
}

func newRSAEncryptor(rawKey, filePath string) *rsaEncryptor {
	key := strings.TrimSpace(rawKey)
	if key == "" && strings.TrimSpace(filePath) != "" {
		b, err := os.ReadFile(filePath)
		if err == nil {
			key = string(b)
		}
	}
	if key == "" {
		return nil
	}
	key = strings.ReplaceAll(key, `\n`, "\n")

	block, _ := pem.Decode([]byte(key))
	if block == nil {
		return nil
	}

	if pub, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
		if rsaPub, ok := pub.(*rsa.PublicKey); ok {
			return &rsaEncryptor{publicKey: rsaPub}
		}
	}
	if rsaPub, err := x509.ParsePKCS1PublicKey(block.Bytes); err == nil {
		return &rsaEncryptor{publicKey: rsaPub}
	}
	return nil
}

func (e *rsaEncryptor) encryptMaybe(value string) (string, bool, error) {
	value = strings.TrimSpace(value)
	if value == "" || e == nil || e.publicKey == nil {
		return value, false, nil
	}
	if isLikelyEncrypted(value) {
		return value, false, nil
	}

	cipher, err := rsa.EncryptPKCS1v15(rand.Reader, e.publicKey, []byte(value))
	if err != nil {
		return "", false, err
	}
	return base64.StdEncoding.EncodeToString(cipher), true, nil
}

func isLikelyEncrypted(value string) bool {
	if len(value) < 80 {
		return false
	}
	decoded, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return false
	}
	return len(decoded) >= 64
}

func (g *authGateway) getAccessToken(refreshIfExpired bool) (string, error) {
	g.mu.Lock()
	token := g.session.AccessToken
	refresh := g.session.RefreshToken
	expired := !g.session.ExpireAt.IsZero() && time.Now().After(g.session.ExpireAt)
	g.mu.Unlock()

	if token == "" {
		return "", errors.New("not logged in")
	}
	if !refreshIfExpired || !expired {
		return token, nil
	}
	if refresh == "" {
		return token, nil
	}
	if err := g.refreshByStoredToken(refresh); err != nil {
		return token, nil
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session.AccessToken == "" {
		return "", errors.New("token refresh failed")
	}
	return g.session.AccessToken, nil
}

func (g *authGateway) refreshByStoredToken(refreshToken string) error {
	resp, err := g.refreshByStoredTokenRaw(context.Background(), refreshToken)
	if err != nil {
		return err
	}
	if resp.Status >= 300 {
		return fmt.Errorf("refresh token status %d", resp.Status)
	}
	return g.captureTokens(resp.Body)
}

func (g *authGateway) refreshByStoredTokenRaw(ctx context.Context, refreshToken string) (authServiceResponse, error) {
	payload := map[string]string{"refreshToken": refreshToken}
	b, err := json.Marshal(payload)
	if err != nil {
		return authServiceResponse{}, err
	}
	return g.forwardService(ctx, http.MethodPost, "/api/token/refresh", "", b)
}

func (g *authGateway) shouldRefreshSession(now time.Time, window time.Duration) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return strings.TrimSpace(g.session.RefreshToken) != "" &&
		!g.session.ExpireAt.IsZero() &&
		!g.session.ExpireAt.After(now.Add(window))
}

func (g *authGateway) sessionExpired(now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.session.ExpireAt.IsZero() && !g.session.ExpireAt.After(now)
}

func (g *authGateway) captureTokens(body []byte) error {
	var envelope struct {
		Code int `json:"code"`
		Data struct {
			AccessToken  string `json:"accessToken"`
			RefreshToken string `json:"refreshToken"`
			ExpireIn     int    `json:"expireIn"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return err
	}
	if envelope.Code != 0 {
		return nil
	}
	if envelope.Data.AccessToken == "" && envelope.Data.RefreshToken == "" {
		return nil
	}

	g.mu.Lock()
	prevHasSession := g.session.AccessToken != ""
	prevFingerprint := computeAuthSessionFingerprint(g.session)
	if envelope.Data.AccessToken != "" {
		g.session.AccessToken = envelope.Data.AccessToken
	}
	if envelope.Data.RefreshToken != "" {
		g.session.RefreshToken = envelope.Data.RefreshToken
	}
	if envelope.Data.ExpireIn > 0 {
		g.session.ExpireAt = time.Now().Add(time.Duration(envelope.Data.ExpireIn) * time.Second)
	}
	cb := g.onSessionChanged
	hasSession := g.session.AccessToken != ""
	nextFingerprint := computeAuthSessionFingerprint(g.session)
	sessionReplaced := prevHasSession && hasSession && prevFingerprint != "" && nextFingerprint != "" && prevFingerprint != nextFingerprint
	err := g.saveSessionLocked()
	g.mu.Unlock()
	if cb != nil {
		cb(authSessionChange{
			PrevHasSession:  prevHasSession,
			HasSession:      hasSession,
			PrevFingerprint: prevFingerprint,
			NextFingerprint: nextFingerprint,
			SessionReplaced: sessionReplaced,
		})
	}
	return err
}

func (g *authGateway) importSessionBytes(body []byte) error {
	var session authSession
	if err := json.Unmarshal(body, &session); err != nil {
		return err
	}
	if strings.TrimSpace(session.AccessToken) == "" {
		return errors.New("accessToken is required")
	}

	g.mu.Lock()
	prevHasSession := g.session.AccessToken != ""
	prevFingerprint := computeAuthSessionFingerprint(g.session)
	g.session = session
	cb := g.onSessionChanged
	hasSession := g.session.AccessToken != ""
	nextFingerprint := computeAuthSessionFingerprint(g.session)
	sessionReplaced := prevHasSession && hasSession && prevFingerprint != "" && nextFingerprint != "" && prevFingerprint != nextFingerprint
	err := g.saveSessionLocked()
	g.mu.Unlock()
	if cb != nil {
		cb(authSessionChange{
			PrevHasSession:  prevHasSession,
			HasSession:      hasSession,
			PrevFingerprint: prevFingerprint,
			NextFingerprint: nextFingerprint,
			SessionReplaced: sessionReplaced,
		})
	}
	return err
}

func (g *authGateway) clearSession() {
	g.mu.Lock()
	prevHasSession := g.session.AccessToken != ""
	prevFingerprint := computeAuthSessionFingerprint(g.session)
	g.session = authSession{}
	cb := g.onSessionChanged
	g.mu.Unlock()
	_ = os.Remove(g.path)
	if cb != nil {
		cb(authSessionChange{
			PrevHasSession:  prevHasSession,
			HasSession:      false,
			PrevFingerprint: prevFingerprint,
			NextFingerprint: "",
			SessionReplaced: false,
		})
	}
}

func (g *authGateway) loadSession() error {
	b, err := os.ReadFile(g.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var s authSession
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}

	g.mu.Lock()
	g.session = s
	g.mu.Unlock()
	return nil
}

func (g *authGateway) saveSessionLocked() error {
	b, err := json.MarshalIndent(g.session, "", "  ")
	if err != nil {
		return err
	}
	if dir := strings.TrimSpace(filepath.Dir(g.path)); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	return os.WriteFile(g.path, b, 0o600)
}

func parseBizMeta(body []byte) (int, string) {
	var envelope struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return -1, "invalid-json"
	}
	return envelope.Code, envelope.Message
}

func firstHeaderInt(headers http.Header, name string) *int {
	value := strings.TrimSpace(strings.Split(headers.Get(name), ";")[0])
	if value == "" {
		return nil
	}
	var parsed int
	if _, err := fmt.Sscanf(value, "%d", &parsed); err != nil {
		return nil
	}
	return &parsed
}

func heartbeatInvalidatesSession(resp authServiceResponse) bool {
	if resp.Status == http.StatusUnauthorized || resp.Status == http.StatusForbidden {
		return true
	}
	code := firstHeaderInt(resp.Header, "code")
	return code != nil && *code != 0
}

func logHeartbeatResponse(resp authServiceResponse) {
	code := strings.TrimSpace(resp.Header.Get("code"))
	if code == "" {
		code = "-"
	}
	message := strings.TrimSpace(resp.Header.Get("message"))
	if message == "" {
		message = "-"
	}
	hostInfof(
		"auth heartbeat upstream response: http=%d code=%s message=%q invalidate=%v headers=%q",
		resp.Status,
		code,
		message,
		heartbeatInvalidatesSession(resp),
		sanitizedHeadersForLog(resp.Header),
	)
}

func sanitizedHeadersForLog(headers http.Header) string {
	if len(headers) == 0 {
		return "-"
	}
	names := make([]string, 0, len(headers))
	for name := range headers {
		if sensitiveHeaderForLog(name) {
			continue
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return "-"
	}
	sort.Strings(names)

	parts := make([]string, 0, len(names))
	for _, name := range names {
		value := strings.TrimSpace(strings.Join(headers.Values(name), ","))
		if value == "" {
			value = "-"
		}
		if len(value) > 256 {
			value = value[:256] + "...(truncated)"
		}
		parts = append(parts, name+"="+value)
	}
	return strings.Join(parts, "; ")
}

func sensitiveHeaderForLog(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return lower == "authorization" ||
		lower == "proxy-authorization" ||
		lower == "cookie" ||
		lower == "set-cookie" ||
		strings.Contains(lower, "token") ||
		strings.Contains(lower, "secret") ||
		strings.Contains(lower, "key")
}

func writeHeartbeatResponse(w http.ResponseWriter, resp authServiceResponse) {
	w.Header().Set("Content-Type", "application/json")
	for _, name := range []string{"code", "message"} {
		if value := strings.TrimSpace(resp.Header.Get(name)); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(resp.Status)
}

func writeRawJSON(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if len(body) == 0 {
		_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":null}`))
		return
	}
	_, _ = w.Write(body)
}

func writeAPIErr(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":    -1,
		"message": msg,
		"data":    nil,
	})
}

func writeAPIForwardErr(w http.ResponseWriter, err error) {
	var fe *forwardError
	if errors.As(err, &fe) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":    -1,
			"message": fe.message,
			"detail":  fe.detail,
			"error":   fe.kind,
			"data":    nil,
		})
		return
	}
	writeAPIErr(w, http.StatusBadGateway, err.Error())
}

func minDuration(a, b time.Duration) time.Duration {
	if a <= 0 {
		return b
	}
	if b <= 0 || a < b {
		return a
	}
	return b
}
