package api

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ugreen-connect/control-plane/internal/store"
)

type Server struct {
	store *store.Store
}

func NewServer(s *store.Store) http.Handler {
	api := &Server{store: s}
	mux := http.NewServeMux()

	// Core health & auth endpoints
	mux.HandleFunc("/health", api.health)
	mux.HandleFunc("/api/login", api.login)
	mux.HandleFunc("/api/token/refresh", api.refresh)
	mux.HandleFunc("/api/logout", api.logout)
	mux.HandleFunc("/api/heartbeat", api.heartbeat)
	mux.HandleFunc("/api/account", api.account)
	mux.HandleFunc("/api/password", api.password)

	// Client data-plane & policy endpoints
	mux.HandleFunc("/api/exits", api.exits)
	mux.HandleFunc("/api/connect/lease", api.connectLease)
	mux.HandleFunc("/api/connect/disconnect", api.connectDisconnect)
	mux.HandleFunc("/api/policy", api.policy)

	// Gateway agent sync endpoints
	mux.HandleFunc("/api/agent/enroll", api.agentEnroll)
	mux.HandleFunc("/api/agent/heartbeat", api.agentHeartbeat)
	mux.HandleFunc("/api/agent/config", api.agentConfig)

	// Admin endpoints (requires role == "admin")
	mux.HandleFunc("/api/admin/users", api.adminUsers)
	mux.HandleFunc("/api/admin/users/", api.adminUserAction)
	mux.HandleFunc("/api/admin/nodes", api.adminNodes)
	mux.HandleFunc("/api/admin/exits", api.adminExits)
	mux.HandleFunc("/api/admin/policy", api.adminPolicy)
	mux.HandleFunc("/api/admin/team/kyc", api.adminTeamKYC)
	mux.HandleFunc("/api/admin/audit-logs", api.adminAuditLogs)

	return withCORS(mux)
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, HEAD, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		w.Header().Set("Access-Control-Expose-Headers", "code, message")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	writeBiz(w, 0, "ok", map[string]any{"status": "ok"})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Platform string `json:"platform"`
	}
	if err := readJSON(r, &body); err != nil {
		writeBiz(w, 1, "请求格式不对", nil)
		return
	}
	if strings.TrimSpace(body.Username) == "" || body.Password == "" {
		writeBiz(w, 1, "用户名和密码不能为空", nil)
		return
	}
	tokens, user, err := s.store.Login(body.Username, body.Password, body.Platform)
	if err != nil {
		if errors.Is(err, store.ErrUnauthorized) {
			writeBiz(w, 403, "账号已被禁用", nil)
			return
		}
		log.Printf("login failed user=%s err=%v", body.Username, err)
		writeBiz(w, 1, "用户名或密码错误", nil)
		return
	}
	log.Printf("login ok user=%s id=%d role=%s", user.Username, user.ID, user.Role)
	writeBiz(w, 0, "ok", tokens)
}

func (s *Server) refresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var body struct {
		RefreshToken string `json:"refreshToken"`
		Platform     string `json:"platform"`
	}
	if err := readJSON(r, &body); err != nil || strings.TrimSpace(body.RefreshToken) == "" {
		writeBiz(w, 1, "refreshToken 不能为空", nil)
		return
	}
	tokens, err := s.store.Refresh(body.RefreshToken, body.Platform)
	if err != nil {
		writeUnauthorized(w)
		return
	}
	writeBiz(w, 0, "ok", tokens)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	user, token, _, ok := s.bearerUser(r)
	if !ok {
		writeUnauthorized(w)
		return
	}
	_ = s.store.Logout(token)
	log.Printf("logout ok user=%s id=%d", user.Username, user.ID)
	writeBiz(w, 0, "ok", map[string]any{})
}

func (s *Server) heartbeat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodHead && r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	if _, _, _, ok := s.bearerUser(r); !ok {
		w.Header().Set("code", "401")
		w.Header().Set("message", "unauthorized")
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.Header().Set("code", "0")
	w.Header().Set("message", "OK")
	w.WriteHeader(http.StatusOK)
}

func (s *Server) account(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	user, _, platform, ok := s.bearerUser(r)
	if !ok {
		writeUnauthorized(w)
		return
	}
	writeBiz(w, 0, "ok", map[string]any{
		"accountId":          user.ID,
		"teamId":             user.TeamID,
		"username":           user.Username,
		"accountName":        user.DisplayName,
		"role":               user.Role,
		"department":         user.Department,
		"bandwidthLimitMbps": user.BandwidthLimitMbps,
		"platform":           platform,
		"loginTime":          time.Now().UnixMilli(),
	})
}

func (s *Server) password(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	user, _, _, ok := s.bearerUser(r)
	if !ok {
		writeUnauthorized(w)
		return
	}
	var body struct {
		OldPassword     string `json:"oldPassword"`
		NewPassword     string `json:"newPassword"`
		ConfirmPassword string `json:"confirmPassword"`
	}
	if err := readJSON(r, &body); err != nil {
		writeBiz(w, 1, "请求格式不对", nil)
		return
	}
	if body.OldPassword == "" || body.NewPassword == "" || body.ConfirmPassword == "" {
		writeBiz(w, 1, "请把三个密码都填上", nil)
		return
	}
	if body.NewPassword != body.ConfirmPassword {
		writeBiz(w, 1, "两次新密码不一致", nil)
		return
	}
	if err := s.store.ChangePassword(user.ID, body.OldPassword, body.NewPassword); err != nil {
		if errors.Is(err, store.ErrBadLogin) {
			writeBiz(w, 1, "原密码错误", nil)
			return
		}
		writeUnauthorized(w)
		return
	}
	writeBiz(w, 0, "ok", map[string]any{})
}

func (s *Server) adminUsers(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		users, err := s.store.ListUsers(admin.TeamID)
		if err != nil {
			writeServerError(w, err)
			return
		}
		writeBiz(w, 0, "ok", users)
	case http.MethodPost:
		var body struct {
			Username           string `json:"username"`
			Password           string `json:"password"`
			DisplayName        string `json:"displayName"`
			Role               string `json:"role"`
			Department         string `json:"department"`
			BandwidthLimitMbps int    `json:"bandwidthLimitMbps"`
		}
		if err := readJSON(r, &body); err != nil {
			writeBiz(w, 1, "请求格式不对", nil)
			return
		}
		user, err := s.store.CreateUser(admin.TeamID, body.Username, body.Password, body.DisplayName, body.Role, body.Department, body.BandwidthLimitMbps)
		if err != nil {
			if errors.Is(err, store.ErrConflict) {
				writeBiz(w, 1, "用户名已存在", nil)
				return
			}
			if errors.Is(err, store.ErrInvalidInput) {
				writeBiz(w, 1, "用户名和密码不能为空", nil)
				return
			}
			writeServerError(w, err)
			return
		}
		writeBiz(w, 0, "ok", user)
	default:
		methodNotAllowed(w)
	}
}

func (s *Server) adminUserAction(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	// Supported paths:
	// - /api/admin/users/{id}/kick
	// - /api/admin/users/{id}/exits
	rest := strings.TrimPrefix(r.URL.Path, "/api/admin/users/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	targetID, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || targetID <= 0 {
		writeBiz(w, 1, "无效的用户 ID", nil)
		return
	}
	switch parts[1] {
	case "kick":
		var body struct {
			Reason string `json:"reason"`
		}
		_ = readJSON(r, &body)
		affected, err := s.store.KickUser(admin.TeamID, targetID, admin.ID, body.Reason)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeNotFound(w)
				return
			}
			writeServerError(w, err)
			return
		}
		writeBiz(w, 0, "ok", map[string]any{
			"userId":           targetID,
			"revokedLeases":    affected,
			"status":           "disabled",
		})
	case "exits":
		var body struct {
			ExitID int64 `json:"exitId"`
		}
		if err := readJSON(r, &body); err != nil || body.ExitID <= 0 {
			writeBiz(w, 1, "exitId 不能为空", nil)
			return
		}
		if err := s.store.GrantUserExit(admin.TeamID, targetID, body.ExitID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeNotFound(w)
				return
			}
			writeServerError(w, err)
			return
		}
		writeBiz(w, 0, "ok", map[string]any{
			"userId": targetID,
			"exitId": body.ExitID,
		})
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) adminNodes(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		nodes, err := s.store.ListNodes(admin.TeamID)
		if err != nil {
			writeServerError(w, err)
			return
		}
		writeBiz(w, 0, "ok", nodes)
	case http.MethodPost:
		var body struct {
			Name           string `json:"name"`
			Role           string `json:"role"`
			Endpoint       string `json:"endpoint"`
			ExpectedExitIP string `json:"expectedExitIp"`
			WGListenPort   int    `json:"wgListenPort"`
		}
		if err := readJSON(r, &body); err != nil {
			writeBiz(w, 1, "请求格式不对", nil)
			return
		}
		created, err := s.store.CreateNode(admin.TeamID, body.Name, body.Role, body.Endpoint, body.ExpectedExitIP, body.WGListenPort)
		if err != nil {
			if errors.Is(err, store.ErrInvalidInput) {
				writeBiz(w, 1, "节点名称和角色(nc/exit)必填", nil)
				return
			}
			writeServerError(w, err)
			return
		}
		writeBiz(w, 0, "ok", created)
	default:
		methodNotAllowed(w)
	}
}

func (s *Server) adminExits(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		exits, err := s.store.ListAllExits(admin.TeamID)
		if err != nil {
			writeServerError(w, err)
			return
		}
		writeBiz(w, 0, "ok", exits)
	case http.MethodPost:
		var body struct {
			Name            string `json:"name"`
			ExitType        string `json:"exitType"`
			ISPUpstreamAddr string `json:"ispUpstreamAddr"`
			NCNodeID        int64  `json:"ncNodeId"`
			ExitNodeID      int64  `json:"exitNodeId"`
			SubnetCIDR      string `json:"subnetCidr"`
			GuaranteedMbps  int    `json:"guaranteedMbps"`
		}
		if err := readJSON(r, &body); err != nil {
			writeBiz(w, 1, "请求格式不对", nil)
			return
		}
		exit, err := s.store.CreateExit(admin.TeamID, body.Name, body.ExitType, body.ISPUpstreamAddr, body.NCNodeID, body.ExitNodeID, body.SubnetCIDR, body.GuaranteedMbps)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeNotFound(w)
				return
			}
			if errors.Is(err, store.ErrInvalidInput) {
				writeBiz(w, 1, "出口名称、NC节点和出口节点必填且角色必须匹配", nil)
				return
			}
			writeServerError(w, err)
			return
		}
		writeBiz(w, 0, "ok", exit)
	default:
		methodNotAllowed(w)
	}
}

func (s *Server) adminAuditLogs(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	logs, err := s.store.ListAuditLogs(admin.TeamID, limit)
	if err != nil {
		writeServerError(w, err)
		return
	}
	writeBiz(w, 0, "ok", logs)
}

func (s *Server) bearerUser(r *http.Request) (store.User, string, string, bool) {
	header := r.Header.Get("Authorization")
	token := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	if token == "" || token == header {
		return store.User{}, "", "", false
	}
	user, platform, ok := s.store.UserByAccessToken(token)
	return user, token, platform, ok
}

func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) (store.User, bool) {
	user, _, _, ok := s.bearerUser(r)
	if !ok {
		writeUnauthorized(w)
		return store.User{}, false
	}
	if user.Role != "admin" {
		writeForbidden(w)
		return store.User{}, false
	}
	return user, true
}

func readJSON(r *http.Request, dest any) error {
	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return io.EOF
	}
	return json.Unmarshal(body, dest)
}

func writeBiz(w http.ResponseWriter, code int, message string, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = jsonEncode(w, map[string]any{
		"code":    code,
		"message": message,
		"data":    data,
	})
}

func jsonEncode(w http.ResponseWriter, v any) error {
	return json.NewEncoder(w).Encode(v)
}

func writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":    401,
		"message": "未登录或会话已失效",
		"data":    nil,
	})
}

func writeForbidden(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":    403,
		"message": "无管理员权限",
		"data":    nil,
	})
}

func writeNotFound(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":    404,
		"message": "资源不存在",
		"data":    nil,
	})
}

func writeServerError(w http.ResponseWriter, err error) {
	log.Printf("internal error: %v", err)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusInternalServerError)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":    500,
		"message": "服务内部错误",
		"data":    nil,
	})
}

func methodNotAllowed(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusMethodNotAllowed)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":    405,
		"message": "method not allowed",
		"data":    nil,
	})
}
