package main

import (
	"encoding/base64"
	"encoding/json"
	"flag"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	listen := flag.String("listen", "0.0.0.0:8080", "listen address")
	dataFile := flag.String("data", "account.json", "account data file")
	adminUser := flag.String("admin-user", "admin", "first user name, used only when the data file has no users")
	nodeName := flag.String("node-name", "exit-1", "name returned by ugreen-connect register")
	nodeSerial := flag.String("node-serial", "", "serial returned by ugreen-connect register; generated once when empty")
	flag.Parse()

	accounts, err := openStore(*dataFile, *adminUser, os.Getenv("ACCOUNT_ADMIN_PASSWORD"), *nodeName, *nodeSerial)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("listening on %s", *listen)
	log.Fatal(http.ListenAndServe(*listen, newServer(accounts)))
}

func newServer(accounts *store) http.Handler {
	mux := http.NewServeMux()
	api := &apiServer{accounts: accounts}
	mux.HandleFunc("/health", api.health)
	mux.HandleFunc("/api/login", api.login)
	mux.HandleFunc("/api/logout", api.logout)
	mux.HandleFunc("/api/token/refresh", api.refresh)
	mux.HandleFunc("/api/heartbeat", api.heartbeat)
	mux.HandleFunc("/api/account", api.account)
	mux.HandleFunc("/api/password", api.password)
	mux.HandleFunc("/api/terminal", api.terminal)
	mux.HandleFunc("/api/version/", api.version)
	mux.HandleFunc("/api/ugreen-connect/register", api.register)
	return mux
}

type apiServer struct {
	accounts *store
}

func (a *apiServer) health(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	writeBiz(w, 0, "ok", map[string]any{})
}

func (a *apiServer) login(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &body); err != nil {
		writeBiz(w, 1, "请求格式不对", nil)
		return
	}
	if strings.TrimSpace(body.Username) == "" || body.Password == "" {
		writeBiz(w, 1, "用户名和密码不能为空", nil)
		return
	}
	if looksEncrypted(body.Password) {
		writeBiz(w, 1, "密码被加密了。Host 启动时不要打开 business-password-rsa-fallback", nil)
		return
	}
	tokens, user, err := a.accounts.login(body.Username, body.Password)
	if err != nil {
		writeBiz(w, 1, "用户名或密码错误", nil)
		return
	}
	log.Printf("login user=%s id=%d", user.Username, user.ID)
	writeBiz(w, 0, "ok", map[string]any{
		"accessToken":  tokens.AccessToken,
		"refreshToken": tokens.RefreshToken,
		"expireIn":     tokens.ExpireIn,
	})
}

func (a *apiServer) refresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var body struct {
		RefreshToken string `json:"refreshToken"`
	}
	if err := readJSON(r, &body); err != nil || strings.TrimSpace(body.RefreshToken) == "" {
		writeBiz(w, 1, "refreshToken 不能为空", nil)
		return
	}
	tokens, err := a.accounts.refresh(body.RefreshToken)
	if err != nil {
		writeUnauthorized(w)
		return
	}
	writeBiz(w, 0, "ok", map[string]any{
		"accessToken":  tokens.AccessToken,
		"refreshToken": tokens.RefreshToken,
		"expireIn":     tokens.ExpireIn,
	})
}

func (a *apiServer) logout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	user, token, ok := a.bearerUser(r)
	if !ok {
		writeUnauthorized(w)
		return
	}
	a.accounts.logout(token)
	log.Printf("logout user=%s", user.Username)
	writeBiz(w, 0, "ok", map[string]any{})
}

func (a *apiServer) heartbeat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodHead && r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	if _, _, ok := a.bearerUser(r); !ok {
		w.Header().Set("code", "401")
		w.Header().Set("message", "unauthorized")
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.Header().Set("code", "0")
	w.Header().Set("message", "OK")
	w.WriteHeader(http.StatusOK)
}

func (a *apiServer) account(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	user, _, ok := a.bearerUser(r)
	if !ok {
		writeUnauthorized(w)
		return
	}
	writeBiz(w, 0, "ok", map[string]any{
		"accountId":   user.ID,
		"accountName": user.AccountName,
		"accountType": 3,
		"clientId":    user.ID,
		"loginTime":   time.Now().UnixMilli(),
	})
}

func (a *apiServer) password(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	user, _, ok := a.bearerUser(r)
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
	if looksEncrypted(body.OldPassword) || looksEncrypted(body.NewPassword) || looksEncrypted(body.ConfirmPassword) {
		writeBiz(w, 1, "密码被加密了。Host 启动时不要打开 business-password-rsa-fallback", nil)
		return
	}
	if body.NewPassword != body.ConfirmPassword {
		writeBiz(w, 1, "两次新密码不一致", nil)
		return
	}
	if err := a.accounts.changePassword(user.ID, body.OldPassword, body.NewPassword); err != nil {
		writeBiz(w, 1, "原密码错误", nil)
		return
	}
	writeBiz(w, 0, "ok", map[string]any{})
}

func (a *apiServer) terminal(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	code, err := a.accounts.terminal(r.URL.Query().Get("deviceCode"))
	if err != nil {
		writeBiz(w, 1, err.Error(), nil)
		return
	}
	writeBiz(w, 0, "ok", code)
}

func (a *apiServer) version(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	writeBiz(w, 0, "ok", map[string]any{
		"name":       "UGREEN CONNECT",
		"version":    "1.0.0",
		"minVersion": "1.0.0",
		"url":        "",
		"createTime": int64(0),
	})
}

func (a *apiServer) register(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if _, _, ok := a.bearerUser(r); !ok {
		writeUnauthorized(w)
		return
	}
	name, serial := a.accounts.node()
	writeBiz(w, 0, "ok", map[string]any{
		"id":          1,
		"name":        name,
		"serial":      serial,
		"deviceType":  "EDGE",
		"mirrorType":  "",
		"displayType": "",
	})
}

func (a *apiServer) bearerUser(r *http.Request) (userRecord, string, bool) {
	header := r.Header.Get("Authorization")
	token := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	if token == "" || token == header {
		return userRecord{}, "", false
	}
	user, ok := a.accounts.userByAccess(token)
	return user, token, ok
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
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":    code,
		"message": message,
		"data":    data,
	})
}

func writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":    401,
		"message": "未登录",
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

func looksEncrypted(password string) bool {
	if len(password) < 80 {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(password)
	if err != nil {
		return false
	}
	return len(raw) == 128 || len(raw) == 256
}
