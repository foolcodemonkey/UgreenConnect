package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"ugreen-connect/control-plane/internal/store"
)

func (s *Server) exits(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	user, _, _, ok := s.bearerUser(r)
	if !ok {
		writeUnauthorized(w)
		return
	}
	list, err := s.store.ListAuthorizedExits(user.TeamID, user.ID, user.Role)
	if err != nil {
		writeServerError(w, err)
		return
	}
	writeBiz(w, 0, "ok", list)
}

func (s *Server) connectLease(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	user, _, sessionPlatform, ok := s.bearerUser(r)
	if !ok {
		writeUnauthorized(w)
		return
	}
	var body struct {
		ExitID   int64  `json:"exitId"`
		Platform string `json:"platform"`
	}
	if err := readJSON(r, &body); err != nil || body.ExitID <= 0 {
		writeBiz(w, 1, "exitId 不能为空", nil)
		return
	}
	platform := strings.TrimSpace(body.Platform)
	if platform == "" {
		platform = sessionPlatform
	}
	contract, err := s.store.IssueConnectLease(user.TeamID, user.ID, user.Role, platform, requestClientIP(r), body.ExitID)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrKYCRequired):
			w.WriteHeader(http.StatusForbidden)
			writeJSONRaw(w, 4033, "企业实名认证（KYC）与安全承诺书尚未通过审核，暂不可签发连接租约", nil)
		case errors.Is(err, store.ErrPlatformNotAllowed):
			w.WriteHeader(http.StatusForbidden)
			writeJSONRaw(w, 4031, "当前套餐不支持该客户端平台，请升级专业版", nil)
		case errors.Is(err, store.ErrQuotaExceeded):
			w.WriteHeader(http.StatusForbidden)
			writeJSONRaw(w, 4032, "已超出当前套餐席位或出口配额，请升级专业版", nil)
		case errors.Is(err, store.ErrForbidden):
			writeForbidden(w)
		case errors.Is(err, store.ErrNotFound):
			writeNotFound(w)
		case errors.Is(err, store.ErrIPDrifted):
			w.WriteHeader(http.StatusConflict)
			writeJSONRaw(w, 4091, "出口公网 IP 已发生漂移，已熔断连接以保护店铺防关联", nil)
		case errors.Is(err, store.ErrNodeNotReady):
			w.WriteHeader(http.StatusServiceUnavailable)
			writeJSONRaw(w, 5031, "国内入口网关尚未注册上线", nil)
		default:
			writeServerError(w, err)
		}
		return
	}
	writeBiz(w, 0, "ok", contract)
}

func (s *Server) connectDisconnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	user, _, platform, ok := s.bearerUser(r)
	if !ok {
		writeUnauthorized(w)
		return
	}
	var body struct {
		ExitID int64  `json:"exitId"`
		Reason string `json:"reason"`
	}
	_ = readJSON(r, &body)
	_ = s.store.RecordAuditWithIP(user.TeamID, user.ID, body.ExitID, platform, requestClientIP(r), "disconnect", body.Reason)
	writeBiz(w, 0, "ok", map[string]any{})
}

func (s *Server) adminTeamKYC(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var body struct {
		CompanyName     string `json:"companyName"`
		CreditCode      string `json:"creditCode"`
		KYCStatus       string `json:"kycStatus"`
		RoutingMode     string `json:"routingMode"`
		BusinessPacks   string `json:"businessPacks"`
		BlockWebRTCStun *bool  `json:"blockWebrtcStun"`
	}
	if err := readJSON(r, &body); err != nil {
		writeBiz(w, 1, "请求格式不对", nil)
		return
	}
	team, err := s.store.UpdateTeamCompliance(admin.TeamID, body.CompanyName, body.CreditCode, body.KYCStatus, body.RoutingMode, body.BusinessPacks, body.BlockWebRTCStun)
	if err != nil {
		writeServerError(w, err)
		return
	}
	_ = s.store.RecordAuditWithIP(admin.TeamID, admin.ID, 0, "", requestClientIP(r), "update_team_kyc", "kyc="+team.KYCStatus+" mode="+team.RoutingMode)
	writeBiz(w, 0, "ok", team)
}

func requestClientIP(r *http.Request) string {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		return xri
	}
	host := r.RemoteAddr
	if idx := strings.LastIndex(host, ":"); idx > 0 {
		host = host[:idx]
	}
	return strings.Trim(host, "[]")
}

func (s *Server) policy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	user, _, _, ok := s.bearerUser(r)
	if !ok {
		writeUnauthorized(w)
		return
	}
	clientVer, _ := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
	resp, err := s.store.GetPolicy(user.TeamID, clientVer)
	if err != nil {
		writeServerError(w, err)
		return
	}
	writeBiz(w, 0, "ok", resp)
}

func (s *Server) adminPolicy(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		resp, err := s.store.GetPolicy(admin.TeamID, 0)
		if err != nil {
			writeServerError(w, err)
			return
		}
		writeBiz(w, 0, "ok", resp)
	case http.MethodPost:
		var body struct {
			DirectDomains []string `json:"directDomains"`
			ProxyDomains  []string `json:"proxyDomains"`
			BlockDomains  []string `json:"blockDomains"`
		}
		if err := readJSON(r, &body); err != nil {
			writeBiz(w, 1, "请求格式不对", nil)
			return
		}
		resp, err := s.store.UpdatePolicy(admin.TeamID, body.DirectDomains, body.ProxyDomains, body.BlockDomains)
		if err != nil {
			writeServerError(w, err)
			return
		}
		writeBiz(w, 0, "ok", resp)
	default:
		methodNotAllowed(w)
	}
}

func (s *Server) agentEnroll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var body struct {
		EnrollToken    string `json:"enrollToken"`
		WGPublicKey    string `json:"wgPublicKey"`
		Endpoint       string `json:"endpoint"`
		ReportedExitIP string `json:"reportedExitIp"`
	}
	if err := readJSON(r, &body); err != nil {
		writeBiz(w, 1, "请求格式不对", nil)
		return
	}
	res, err := s.store.EnrollAgent(body.EnrollToken, body.WGPublicKey, body.Endpoint, body.ReportedExitIP)
	if err != nil {
		if errors.Is(err, store.ErrUnauthorized) {
			writeUnauthorized(w)
			return
		}
		if errors.Is(err, store.ErrInvalidInput) {
			writeBiz(w, 1, "enrollToken 和 wgPublicKey 必填", nil)
			return
		}
		writeServerError(w, err)
		return
	}
	writeBiz(w, 0, "ok", res)
}

func (s *Server) agentHeartbeat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	token := bearerToken(r)
	if token == "" {
		writeUnauthorized(w)
		return
	}
	var body struct {
		ConfigVersion  int64  `json:"configVersion"`
		ReportedExitIP string `json:"reportedExitIp"`
	}
	_ = readJSON(r, &body)
	res, err := s.store.AgentHeartbeat(token, body.ConfigVersion, body.ReportedExitIP)
	if err != nil {
		if errors.Is(err, store.ErrUnauthorized) {
			writeUnauthorized(w)
			return
		}
		writeServerError(w, err)
		return
	}
	writeBiz(w, 0, "ok", res)
}

func (s *Server) agentConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	token := bearerToken(r)
	if token == "" {
		writeUnauthorized(w)
		return
	}
	cfg, err := s.store.GetAgentConfig(token)
	if err != nil {
		if errors.Is(err, store.ErrUnauthorized) {
			writeUnauthorized(w)
			return
		}
		writeServerError(w, err)
		return
	}
	writeBiz(w, 0, "ok", cfg)
}

func bearerToken(r *http.Request) string {
	header := r.Header.Get("Authorization")
	token := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	if token == "" || token == header {
		return ""
	}
	return token
}

func writeJSONRaw(w http.ResponseWriter, code int, message string, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = writeEncoded(w, map[string]any{
		"code":    code,
		"message": message,
		"data":    data,
	})
}

func writeEncoded(w http.ResponseWriter, v any) error {
	return jsonEncode(w, v)
}
