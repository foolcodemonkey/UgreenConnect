package mqttgateway

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

var (
	cbcKey = []byte{
		0x48, 0x65, 0x6c, 0x6c, 0x6f, 0x57, 0x6f, 0x72,
		0x6c, 0x64, 0x4d, 0x51, 0x54, 0x54, 0x43, 0x6f,
		0x6e, 0x66, 0x69, 0x67, 0x45, 0x6e, 0x63, 0x72,
		0x79, 0x70, 0x74, 0x69, 0x6f, 0x6e, 0x4b, 0x65,
	}
	cbcIV = []byte{
		0x4d, 0x51, 0x54, 0x54, 0x43, 0x6c, 0x69, 0x65,
		0x6e, 0x74, 0x43, 0x6f, 0x6e, 0x66, 0x69, 0x67,
	}
)

func LoadConfig(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	return LoadConfigBytes(raw)
}

func LoadConfigBytes(raw []byte) (Config, error) {
	var w ConfigWire
	if err := json.Unmarshal(raw, &w); err != nil {
		return Config{}, err
	}
	c := Config{
		ListenAddr:    w.ListenAddr,
		TCPListenAddr: w.TCPListenAddr,
		BrokerURL:     w.BrokerURL,
		Brokers:       w.Brokers,
		Username:      w.Username,
		Password:      w.Password,
		Topic:         w.Topic,
		TopicType:     w.TopicType,
		ExitTopic:     w.ExitTopic,
		RateLimit:     w.RateLimit,
	}
	c.TLSInsecureSkipVerify = true
	if w.TLSInsecureSkipVerify != nil {
		c.TLSInsecureSkipVerify = *w.TLSInsecureSkipVerify
	}
	var err error
	if c.RequestTimeout, err = parseFlexibleDuration(w.RequestTimeout, 3*time.Second); err != nil {
		return Config{}, fmt.Errorf("requestTimeout: %w", err)
	}
	if c.AutoRefresh, err = parseFlexibleDuration(w.AutoRefresh, 20*time.Second); err != nil {
		return Config{}, fmt.Errorf("autoRefresh: %w", err)
	}
	if c.MQTTKeepAlive, err = parseFlexibleDuration(w.MQTTKeepAlive, 30*time.Second); err != nil {
		return Config{}, fmt.Errorf("mqttKeepAlive: %w", err)
	}
	if c.MQTTPingTimeout, err = parseFlexibleDuration(w.MQTTPingTimeout, 10*time.Second); err != nil {
		return Config{}, fmt.Errorf("mqttPingTimeout: %w", err)
	}
	if dec, ok := tryDecryptCBCFromHex(c.Username); ok {
		c.Username = dec
	}
	if dec, ok := tryDecryptCBCFromHex(c.Password); ok {
		c.Password = dec
	}
	if strings.TrimSpace(c.ListenAddr) == "" {
		c.ListenAddr = "127.0.0.1:18092"
	}
	if strings.TrimSpace(c.TCPListenAddr) == "" {
		c.TCPListenAddr = "127.0.0.1:9999"
	}
	if c.RequestTimeout <= 0 {
		c.RequestTimeout = 3 * time.Second
	}
	if c.AutoRefresh <= 0 {
		c.AutoRefresh = 20 * time.Second
	}
	if c.MQTTKeepAlive <= 0 {
		c.MQTTKeepAlive = 30 * time.Second
	}
	if c.MQTTPingTimeout <= 0 {
		c.MQTTPingTimeout = 10 * time.Second
	}
	if c.RateLimit.MaxRequests <= 0 {
		c.RateLimit.MaxRequests = 4
	}
	if c.RateLimit.TimeWindow <= 0 {
		c.RateLimit.TimeWindow = 20
	}
	if strings.TrimSpace(c.BrokerURL) == "" && len(c.Brokers) == 0 {
		return Config{}, errors.New("brokerUrl or brokers required")
	}
	c.Topic, c.TopicType, c.ExitTopic = normalizeAccelerationRoute(c.Topic, c.TopicType, c.ExitTopic)
	return c, nil
}

func parseFlexibleDuration(raw json.RawMessage, fallback time.Duration) (time.Duration, error) {
	if len(raw) == 0 {
		return fallback, nil
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return fallback, nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return 0, err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return fallback, nil
		}
		d, err := time.ParseDuration(s)
		if err != nil {
			return 0, err
		}
		return d, nil
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err == nil {
		if n <= 0 {
			return fallback, nil
		}
		return time.Duration(n), nil
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil {
		if f <= 0 {
			return fallback, nil
		}
		return time.Duration(f), nil
	}
	return 0, fmt.Errorf("unsupported duration value: %s", trimmed)
}

func tryDecryptCBCFromHex(in string) (string, bool) {
	s := strings.TrimSpace(in)
	if s == "" {
		return "", false
	}
	if len(s)%32 != 0 {
		return "", false
	}
	for _, ch := range s {
		if !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'f' || ch >= 'A' && ch <= 'F') {
			return "", false
		}
	}
	cipherBytes, err := hex.DecodeString(s)
	if err != nil || len(cipherBytes) == 0 || len(cipherBytes)%aes.BlockSize != 0 {
		return "", false
	}
	block, err := aes.NewCipher(cbcKey)
	if err != nil {
		return "", false
	}
	plain := make([]byte, len(cipherBytes))
	cipher.NewCBCDecrypter(block, cbcIV).CryptBlocks(plain, cipherBytes)
	plain, err = pkcs7Unpad(plain, aes.BlockSize)
	if err != nil {
		return "", false
	}
	out := strings.TrimSpace(string(plain))
	if out == "" {
		return "", false
	}
	return out, true
}

func pkcs7Unpad(in []byte, blockSize int) ([]byte, error) {
	if len(in) == 0 || len(in)%blockSize != 0 {
		return nil, fmt.Errorf("invalid block length")
	}
	pad := int(in[len(in)-1])
	if pad <= 0 || pad > blockSize || pad > len(in) {
		return nil, fmt.Errorf("invalid padding")
	}
	for i := len(in) - pad; i < len(in); i++ {
		if int(in[i]) != pad {
			return nil, fmt.Errorf("invalid padding bytes")
		}
	}
	return in[:len(in)-pad], nil
}
