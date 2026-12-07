package store

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	AccessTTL  = 2 * time.Hour
	RefreshTTL = 14 * 24 * time.Hour
)

var (
	ErrBadLogin     = errors.New("invalid username or password")
	ErrUnauthorized = errors.New("unauthorized")
	ErrForbidden    = errors.New("forbidden")
	ErrNotFound     = errors.New("not found")
	ErrConflict     = errors.New("already exists")
	ErrInvalidInput = errors.New("invalid input")
)

type Store struct {
	db *sql.DB
}

func Open(dbPath string) (*Store, error) {
	if strings.TrimSpace(dbPath) == "" {
		dbPath = "control-plane.db"
	}
	dsn := dbPath
	if dbPath != ":memory:" && !strings.Contains(dbPath, "?") {
		dsn = dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA foreign_keys = ON;`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("enable foreign_keys: %w", err)
	}
	if dbPath != ":memory:" {
		_, _ = db.Exec(`PRAGMA journal_mode = WAL;`)
	}

	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate schema: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS teams (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	company_name TEXT NOT NULL DEFAULT '',
	credit_code TEXT NOT NULL DEFAULT '',
	kyc_status TEXT NOT NULL DEFAULT 'pending',
	agreement_signed_at INTEGER NOT NULL DEFAULT 0,
	plan TEXT NOT NULL DEFAULT 'free',
	allowed_platforms TEXT NOT NULL DEFAULT 'windows',
	max_seats INTEGER NOT NULL DEFAULT 2,
	max_exits INTEGER NOT NULL DEFAULT 2,
	routing_mode TEXT NOT NULL DEFAULT 'whitelist_only',
	business_packs TEXT NOT NULL DEFAULT 'ecommerce,ai',
	block_webrtc_stun INTEGER NOT NULL DEFAULT 1,
	sso_provider TEXT NOT NULL DEFAULT '',
	sso_corp_id TEXT NOT NULL DEFAULT '',
	sso_config_enc TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	team_id INTEGER NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
	username TEXT NOT NULL UNIQUE,
	display_name TEXT NOT NULL,
	role TEXT NOT NULL DEFAULT 'member',
	status TEXT NOT NULL DEFAULT 'active',
	department TEXT NOT NULL DEFAULT '',
	bandwidth_limit_mbps INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS user_identities (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	provider TEXT NOT NULL,
	provider_uid TEXT NOT NULL,
	union_id TEXT NOT NULL DEFAULT '',
	open_id TEXT NOT NULL DEFAULT '',
	secret_hash TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	UNIQUE(provider, provider_uid)
);

CREATE TABLE IF NOT EXISTS sessions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	token_hash TEXT NOT NULL UNIQUE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	kind TEXT NOT NULL,
	platform TEXT NOT NULL DEFAULT 'windows',
	expires_at INTEGER NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_user_id ON sessions(user_id);

CREATE TABLE IF NOT EXISTS nodes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	team_id INTEGER NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	role TEXT NOT NULL,
	endpoint TEXT NOT NULL DEFAULT '',
	wg_public_key TEXT NOT NULL DEFAULT '',
	wg_listen_port INTEGER NOT NULL DEFAULT 51820,
	enroll_token_hash TEXT NOT NULL DEFAULT '',
	node_token_hash TEXT NOT NULL DEFAULT '',
	config_version INTEGER NOT NULL DEFAULT 1,
	reported_config_version INTEGER NOT NULL DEFAULT 0,
	expected_exit_ip TEXT NOT NULL DEFAULT '',
	reported_exit_ip TEXT NOT NULL DEFAULT '',
	ip_drifted INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'pending',
	last_heartbeat_at INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS exits (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	team_id INTEGER NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	exit_type TEXT NOT NULL DEFAULT 'kernel_wg',
	isp_upstream_addr TEXT NOT NULL DEFAULT '',
	nc_node_id INTEGER NOT NULL REFERENCES nodes(id),
	exit_node_id INTEGER NOT NULL REFERENCES nodes(id),
	subnet_cidr TEXT NOT NULL,
	guaranteed_mbps INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'active',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS user_exits (
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	exit_id INTEGER NOT NULL REFERENCES exits(id) ON DELETE CASCADE,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (user_id, exit_id)
);

CREATE TABLE IF NOT EXISTS leases (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	team_id INTEGER NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	exit_id INTEGER NOT NULL REFERENCES exits(id) ON DELETE CASCADE,
	nc_node_id INTEGER NOT NULL REFERENCES nodes(id),
	platform TEXT NOT NULL DEFAULT 'windows',
	client_public_key TEXT NOT NULL,
	client_private_key TEXT NOT NULL,
	client_address TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'active',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_leases_user_exit ON leases(user_id, exit_id, status);
CREATE INDEX IF NOT EXISTS idx_leases_nc_status ON leases(nc_node_id, status);

CREATE TABLE IF NOT EXISTS policies (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	team_id INTEGER NOT NULL UNIQUE REFERENCES teams(id) ON DELETE CASCADE,
	version INTEGER NOT NULL DEFAULT 1,
	direct_domains_json TEXT NOT NULL DEFAULT '[]',
	proxy_domains_json TEXT NOT NULL DEFAULT '[]',
	block_domains_json TEXT NOT NULL DEFAULT '[]',
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS audit_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	team_id INTEGER NOT NULL,
	user_id INTEGER NOT NULL DEFAULT 0,
	exit_id INTEGER NOT NULL DEFAULT 0,
	platform TEXT NOT NULL DEFAULT '',
	client_ip TEXT NOT NULL DEFAULT '',
	action TEXT NOT NULL,
	detail TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_logs_team ON audit_logs(team_id, created_at DESC);
`
	_, err := s.db.Exec(schema)
	return err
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

func nowUnix() int64 {
	return time.Now().Unix()
}
