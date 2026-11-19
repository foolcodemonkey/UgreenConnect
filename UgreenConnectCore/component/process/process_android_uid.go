//go:build android

package process

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/metacubex/mihomo/log"
)

const envVPNOwnerUIDSocket = "UGREENCONNECT_VPN_OWNER_UID_SOCKET"

type ownerUIDQueryRequest struct {
	Network    string `json:"network"`
	LocalIP    string `json:"localIp"`
	LocalPort  int    `json:"localPort"`
	RemoteIP   string `json:"remoteIp"`
	RemotePort int    `json:"remotePort"`
}

type ownerUIDQueryResponse struct {
	UID   int    `json:"uid"`
	Error string `json:"error,omitempty"`
}

func findProcessNameWithDestOverride(network string, srcIP netip.Addr, srcPort int, dstIP netip.Addr, dstPort int) (uint32, string, error) {
	uid, err := querySocketUID(network, srcIP, srcPort, dstIP, dstPort)
	if err != nil {
		return 0, "", err
	}
	processName, processErr := resolveProcessNameByUID(uid)
	if processErr != nil {
		log.Debugln("[Process][Android] owner uid resolved but process lookup by uid failed: uid=%d err=%v", uid, processErr)
		return uid, "", nil
	}
	log.Debugln(
		"[Process][Android] owner uid bridge matched network=%s src=%s:%d dst=%s:%d uid=%d process=%s",
		network, srcIP, srcPort, dstIP, dstPort, uid, processName,
	)
	return uid, processName, nil
}

func querySocketUID(network string, srcIP netip.Addr, srcPort int, dstIP netip.Addr, dstPort int) (uint32, error) {
	socketName := strings.TrimSpace(os.Getenv(envVPNOwnerUIDSocket))
	if socketName == "" {
		return 0, ErrPlatformNotSupport
	}
	if srcPort <= 0 || !srcIP.IsValid() || dstPort <= 0 || !dstIP.IsValid() {
		return 0, fmt.Errorf("owner uid query requires full 5-tuple, src=%s:%d dst=%s:%d", srcIP, srcPort, dstIP, dstPort)
	}

	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: "@" + socketName, Net: "unix"})
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

	request := ownerUIDQueryRequest{
		Network:    network,
		LocalIP:    srcIP.String(),
		LocalPort:  srcPort,
		RemoteIP:   dstIP.String(),
		RemotePort: dstPort,
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return 0, err
	}
	if _, err = conn.Write(append(payload, '\n')); err != nil {
		return 0, err
	}

	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return 0, err
	}
	var response ownerUIDQueryResponse
	if err = json.Unmarshal(line, &response); err != nil {
		return 0, err
	}
	if response.Error != "" {
		return 0, errors.New(response.Error)
	}
	if response.UID < 0 {
		return 0, ErrNotFound
	}
	return uint32(response.UID), nil
}
