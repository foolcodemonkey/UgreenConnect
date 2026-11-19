package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	accessTTL  = 2 * time.Hour
	refreshTTL = 14 * 24 * time.Hour
)

type userRecord struct {
	ID           int    `json:"id"`
	Username     string `json:"username"`
	PasswordHash string `json:"passwordHash"`
	AccountName  string `json:"accountName"`
	CreatedUnix  int64  `json:"createdUnix"`
}

type sessionRecord struct {
	TokenHash   string `json:"tokenHash"`
	UserID      int    `json:"userId"`
	Kind        string `json:"kind"`
	ExpiresUnix int64  `json:"expiresUnix"`
}

type fileData struct {
	Users      []userRecord      `json:"users"`
	Sessions   []sessionRecord   `json:"sessions"`
	Terminals  map[string]string `json:"terminals"`
	NodeSerial string            `json:"nodeSerial"`
	NodeName   string            `json:"nodeName"`
	NextUserID int               `json:"nextUserId"`
}

type issuedTokens struct {
	AccessToken  string
	RefreshToken string
	ExpireIn     int
}

type store struct {
	mu   sync.Mutex
	path string
	data fileData
}

func openStore(path, adminUser, adminPassword, nodeName, nodeSerial string) (*store, error) {
	s := &store{path: path}
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &s.data); err != nil {
			return nil, err
		}
	}
	if s.data.Terminals == nil {
		s.data.Terminals = map[string]string{}
	}
	if s.data.NextUserID < 1 {
		s.data.NextUserID = 1
	}
	if strings.TrimSpace(s.data.NodeName) == "" {
		s.data.NodeName = firstNonEmpty(nodeName, "exit-1")
	}
	if strings.TrimSpace(s.data.NodeSerial) == "" {
		serial := strings.TrimSpace(nodeSerial)
		if serial == "" {
			serial, err = randomHex(8)
			if err != nil {
				return nil, err
			}
		}
		s.data.NodeSerial = serial
	}
	if len(s.data.Users) == 0 {
		if strings.TrimSpace(adminPassword) == "" {
			return nil, errors.New("empty account file: set ACCOUNT_ADMIN_PASSWORD before the first start")
		}
		if err := s.addUserLocked(firstNonEmpty(adminUser, "admin"), adminPassword); err != nil {
			return nil, err
		}
	}
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *store) addUserLocked(username, password string) error {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return errors.New("username and password are required")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	s.data.Users = append(s.data.Users, userRecord{
		ID:           s.data.NextUserID,
		Username:     username,
		PasswordHash: string(hash),
		AccountName:  username,
		CreatedUnix:  time.Now().Unix(),
	})
	s.data.NextUserID++
	return nil
}

func (s *store) login(username, password string) (issuedTokens, userRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	user, ok := s.findUser(username)
	if !ok || bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)) != nil {
		return issuedTokens{}, userRecord{}, errBadLogin
	}
	tokens, err := s.issueLocked(user.ID)
	if err != nil {
		return issuedTokens{}, userRecord{}, err
	}
	if err := s.saveLocked(); err != nil {
		return issuedTokens{}, userRecord{}, err
	}
	return tokens, user, nil
}

func (s *store) refresh(refreshToken string) (issuedTokens, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.findSession(hashToken(refreshToken), "refresh")
	if !ok {
		return issuedTokens{}, errUnauthorized
	}
	s.deleteSessions(session.UserID)
	tokens, err := s.issueLocked(session.UserID)
	if err != nil {
		return issuedTokens{}, err
	}
	if err := s.saveLocked(); err != nil {
		return issuedTokens{}, err
	}
	return tokens, nil
}

func (s *store) userByAccess(token string) (userRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.findSession(hashToken(token), "access")
	if !ok {
		return userRecord{}, false
	}
	for _, user := range s.data.Users {
		if user.ID == session.UserID {
			return user, true
		}
	}
	return userRecord{}, false
}

func (s *store) logout(accessToken string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.findSession(hashToken(accessToken), "access")
	if ok {
		s.deleteSessions(session.UserID)
		_ = s.saveLocked()
	}
}

func (s *store) changePassword(userID int, oldPassword, newPassword string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.data.Users {
		if s.data.Users[i].ID != userID {
			continue
		}
		if bcrypt.CompareHashAndPassword([]byte(s.data.Users[i].PasswordHash), []byte(oldPassword)) != nil {
			return errBadLogin
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		s.data.Users[i].PasswordHash = string(hash)
		s.deleteSessions(userID)
		return s.saveLocked()
	}
	return errUnauthorized
}

func (s *store) terminal(deviceCode string) (string, error) {
	deviceCode = strings.TrimSpace(deviceCode)
	if deviceCode == "" {
		return "", errors.New("deviceCode is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if code := s.data.Terminals[deviceCode]; code != "" {
		return code, nil
	}
	code, err := randomHex(8)
	if err != nil {
		return "", err
	}
	s.data.Terminals[deviceCode] = code
	if err := s.saveLocked(); err != nil {
		return "", err
	}
	return code, nil
}

func (s *store) node() (name, serial string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.NodeName, s.data.NodeSerial
}

func (s *store) issueLocked(userID int) (issuedTokens, error) {
	access, err := randomHex(32)
	if err != nil {
		return issuedTokens{}, err
	}
	refresh, err := randomHex(32)
	if err != nil {
		return issuedTokens{}, err
	}
	now := time.Now()
	s.data.Sessions = append(s.data.Sessions,
		sessionRecord{TokenHash: hashToken(access), UserID: userID, Kind: "access", ExpiresUnix: now.Add(accessTTL).Unix()},
		sessionRecord{TokenHash: hashToken(refresh), UserID: userID, Kind: "refresh", ExpiresUnix: now.Add(refreshTTL).Unix()},
	)
	return issuedTokens{AccessToken: access, RefreshToken: refresh, ExpireIn: int(accessTTL.Seconds())}, nil
}

func (s *store) findUser(username string) (userRecord, bool) {
	username = strings.TrimSpace(username)
	for _, user := range s.data.Users {
		if user.Username == username {
			return user, true
		}
	}
	return userRecord{}, false
}

func (s *store) findSession(tokenHash, kind string) (sessionRecord, bool) {
	now := time.Now().Unix()
	kept := make([]sessionRecord, 0, len(s.data.Sessions))
	var found sessionRecord
	ok := false
	for _, session := range s.data.Sessions {
		if session.ExpiresUnix <= now {
			continue
		}
		kept = append(kept, session)
		if session.TokenHash == tokenHash && session.Kind == kind {
			found = session
			ok = true
		}
	}
	s.data.Sessions = kept
	return found, ok
}

func (s *store) deleteSessions(userID int) {
	kept := make([]sessionRecord, 0, len(s.data.Sessions))
	for _, session := range s.data.Sessions {
		if session.UserID != userID {
			kept = append(kept, session)
		}
	}
	s.data.Sessions = kept
}

func (s *store) saveLocked() error {
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(s.path)
		return os.Rename(tmp, s.path)
	}
	return nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

var (
	errBadLogin     = errors.New("bad login")
	errUnauthorized = errors.New("unauthorized")
)
