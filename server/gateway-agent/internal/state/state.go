package state

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/crypto/curve25519"
)

type AgentPeer struct {
	UserID             int64  `json:"userId"`
	ExitID             int64  `json:"exitId"`
	ClientPublicKey    string `json:"clientPublicKey"`
	ClientAddress      string `json:"clientAddress"`
	BandwidthLimitMbps int    `json:"bandwidthLimitMbps"`
}

type AgentNCExit struct {
	ExitID         int64  `json:"exitId"`
	Name           string `json:"name"`
	SubnetCIDR     string `json:"subnetCidr"`
	GuaranteedMbps int    `json:"guaranteedMbps"`
	ExitNodeID     int64  `json:"exitNodeId"`
	ExitEndpoint   string `json:"exitEndpoint"`
	ExitPublicKey  string `json:"exitPublicKey"`
	TunnelLocalIP  string `json:"tunnelLocalIp"`
	TunnelPeerIP   string `json:"tunnelPeerIp"`
}

type AgentExitNCPeer struct {
	NCNodeID       int64    `json:"ncNodeId"`
	NCEndpoint     string   `json:"ncEndpoint"`
	NCPublicKey    string   `json:"ncPublicKey"`
	AllowedSubnets []string `json:"allowedSubnets"`
	TunnelLocalIP  string   `json:"tunnelLocalIp"`
	TunnelPeerIP   string   `json:"tunnelPeerIp"`
}

type AgentConfig struct {
	NodeID         int64             `json:"nodeId"`
	Role           string            `json:"role"`
	ConfigVersion  int64             `json:"configVersion"`
	WGListenPort   int               `json:"wgListenPort"`
	ExpectedExitIP string            `json:"expectedExitIp,omitempty"`
	Peers          []AgentPeer       `json:"peers"`
	Exits          []AgentNCExit     `json:"exits"`
	NCPeers        []AgentExitNCPeer `json:"ncPeers"`
}

type LocalState struct {
	NodeID       int64        `json:"nodeId"`
	Role         string       `json:"role"`
	ControlURL   string       `json:"controlUrl"`
	NodeToken    string       `json:"nodeToken"`
	WGPrivateKey string       `json:"wgPrivateKey"`
	WGPublicKey  string       `json:"wgPublicKey"`
	LastConfig   *AgentConfig `json:"lastConfig,omitempty"`
}

func Load(path string) (*LocalState, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &LocalState{}, nil
	}
	if err != nil {
		return nil, err
	}
	var st LocalState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("parse state %s: %w", path, err)
	}
	return &st, nil
}

func Save(path string, st *LocalState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(path)
		return os.Rename(tmp, path)
	}
	return nil
}

func (st *LocalState) EnsureWGKeyPair() error {
	if st.WGPrivateKey != "" && st.WGPublicKey != "" {
		return nil
	}
	var priv [32]byte
	if _, err := rand.Read(priv[:]); err != nil {
		return err
	}
	priv[0] &= 248
	priv[31] &= 127
	priv[31] |= 64
	pub, err := curve25519.X25519(priv[:], curve25519.Basepoint)
	if err != nil {
		return err
	}
	st.WGPrivateKey = base64.StdEncoding.EncodeToString(priv[:])
	st.WGPublicKey = base64.StdEncoding.EncodeToString(pub)
	return nil
}
