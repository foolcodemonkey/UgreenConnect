package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oceanbluecloud/UgreenConnect/mihomo-host/internal/physicalnet"
)

type glxDataPlane struct {
	listener net.Listener
	addr     string

	mu         sync.RWMutex
	activeLink *ncLinkCandidate
	updatedAt  time.Time

	totalConn int64
	bytesIn   int64
	bytesOut  int64
}

type glxDataHeader struct {
	VerCosNp  uint8
	FlagsRsv  uint8
	Rsv2SegID uint8
	RouteExt  uint8
	RouteLow  uint32
}

func (h glxDataHeader) encode(dst []byte) error {
	if len(dst) < 8 {
		return fmt.Errorf("glx data header encode: short buffer")
	}
	dst[0] = h.VerCosNp
	dst[1] = h.FlagsRsv
	dst[2] = h.Rsv2SegID
	dst[3] = h.RouteExt
	binary.BigEndian.PutUint32(dst[4:8], h.RouteLow)
	return nil
}

func (h glxDataHeader) size() int { return 8 }

func (h *glxDataHeader) decode(src []byte) error {
	if len(src) < 8 {
		return fmt.Errorf("glx data header decode: short buffer")
	}
	h.VerCosNp = src[0]
	h.FlagsRsv = src[1]
	h.Rsv2SegID = src[2]
	h.RouteExt = src[3]
	h.RouteLow = binary.BigEndian.Uint32(src[4:8])
	return nil
}

func routeLabel40(routeExt uint8, routeLow uint32) uint64 {
	return (uint64(routeExt) << 32) | uint64(routeLow)
}

func newGLXDataPlane() (*glxDataPlane, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("start local data plane: %w", err)
	}
	dp := &glxDataPlane{
		listener:  ln,
		addr:      ln.Addr().String(),
		updatedAt: time.Now(),
	}
	go dp.serve()
	return dp, nil
}

func (d *glxDataPlane) Close() error {
	if d.listener != nil {
		return d.listener.Close()
	}
	return nil
}

func (d *glxDataPlane) Addr() string { return d.addr }

func (d *glxDataPlane) Port() int {
	_, p, err := net.SplitHostPort(d.addr)
	if err != nil {
		return 0
	}
	v, _ := strconv.Atoi(p)
	return v
}

func (d *glxDataPlane) SetActiveLink(link *ncLinkCandidate) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if link == nil {
		d.activeLink = nil
		d.updatedAt = time.Now()
		return
	}
	cp := *link
	d.activeLink = &cp
	d.updatedAt = time.Now()
}

func (d *glxDataPlane) snapshot() map[string]any {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := map[string]any{
		"enabled":       true,
		"listenAddr":    d.addr,
		"totalConn":     atomic.LoadInt64(&d.totalConn),
		"bytesIn":       atomic.LoadInt64(&d.bytesIn),
		"bytesOut":      atomic.LoadInt64(&d.bytesOut),
		"updatedAt":     d.updatedAt.Format(time.RFC3339),
		"activeLinkSet": d.activeLink != nil,
	}
	if d.activeLink != nil {
		out["activeLink"] = map[string]any{
			"name":       d.activeLink.Name,
			"remoteIp":   d.activeLink.RemoteIP,
			"remotePort": d.activeLink.RemotePort,
			"tunnelId":   d.activeLink.TunnelID,
			"linkId":     d.activeLink.LinkID,
			"isTcp":      d.activeLink.IsTCP,
		}
	}
	return out
}

func (d *glxDataPlane) StatusJSON() []byte {
	payload := map[string]any{"status": "ok", "data": d.snapshot()}
	b, _ := json.Marshal(payload)
	return b
}

func (d *glxDataPlane) Probe() ([]byte, int) {
	d.mu.RLock()
	link := d.activeLink
	d.mu.RUnlock()
	if link == nil {
		b, _ := json.Marshal(map[string]any{
			"status":  "error",
			"message": "no active glx link",
			"data":    d.snapshot(),
		})
		return b, http.StatusBadRequest
	}
	conn, err := physicalnet.DialContext(context.Background(), "udp", net.JoinHostPort(link.RemoteIP, strconv.Itoa(link.RemotePort)), 2*time.Second, 30*time.Second)
	if err != nil {
		b, _ := json.Marshal(map[string]any{
			"status":  "error",
			"message": "udp probe dial failed: " + err.Error(),
			"data":    d.snapshot(),
		})
		return b, http.StatusBadGateway
	}
	glxSent := false
	if uc, ok := conn.(*net.UDPConn); ok {
		logPhysicalBypassConn("glx-probe", uc)
		pkt := make([]byte, 24+8)
		// GLX Header(24B): magic/ver/d-bit + data msg type(0) + link id
		binary.BigEndian.PutUint16(pkt[0:2], 0x8587)
		pkt[2] = 0x10 // d-bit set for data frame
		pkt[3] = 0x00 // data
		binary.BigEndian.PutUint32(pkt[4:8], link.LinkID)
		_ = (glxDataHeader{
			VerCosNp:  0,
			FlagsRsv:  0,
			Rsv2SegID: 0,
			RouteExt:  0x00,
			RouteLow:  0x00000000,
		}).encode(pkt[24:32])
		if _, werr := uc.Write(pkt); werr == nil {
			glxSent = true
		}
	}
	_ = conn.Close()

	b, _ := json.Marshal(map[string]any{
		"status": "ok",
		"data": map[string]any{
			"probe":        "udp-dial-ok",
			"glxFrameSent": glxSent,
			"businessFlow": atomic.LoadInt64(&d.totalConn) > 0 || (atomic.LoadInt64(&d.bytesIn)+atomic.LoadInt64(&d.bytesOut) > 0),
			"snapshot":     d.snapshot(),
		},
	})
	return b, http.StatusOK
}

func (d *glxDataPlane) serve() {
	for {
		c, err := d.listener.Accept()
		if err != nil {
			return
		}
		atomic.AddInt64(&d.totalConn, 1)
		go d.handleSOCKS5(c)
	}
}

func (d *glxDataPlane) handleSOCKS5(client net.Conn) {
	defer client.Close()
	// handshake
	buf := make([]byte, 512)
	if _, err := io.ReadFull(client, buf[:2]); err != nil {
		return
	}
	if buf[0] != 0x05 {
		return
	}
	nMethods := int(buf[1])
	if nMethods <= 0 || nMethods > 255 {
		return
	}
	if _, err := io.ReadFull(client, buf[:nMethods]); err != nil {
		return
	}
	if _, err := client.Write([]byte{0x05, 0x00}); err != nil {
		return
	}
	// request
	if _, err := io.ReadFull(client, buf[:4]); err != nil {
		return
	}
	if buf[0] != 0x05 {
		return
	}
	cmd := buf[1]
	atyp := buf[3]
	dst := ""
	switch atyp {
	case 0x01:
		if _, err := io.ReadFull(client, buf[:6]); err != nil {
			return
		}
		dst = fmt.Sprintf("%d.%d.%d.%d:%d", buf[0], buf[1], buf[2], buf[3], int(buf[4])<<8|int(buf[5]))
	case 0x03:
		if _, err := io.ReadFull(client, buf[:1]); err != nil {
			return
		}
		l := int(buf[0])
		if _, err := io.ReadFull(client, buf[:l+2]); err != nil {
			return
		}
		dst = fmt.Sprintf("%s:%d", string(buf[:l]), int(buf[l])<<8|int(buf[l+1]))
	case 0x04:
		if _, err := io.ReadFull(client, buf[:18]); err != nil {
			return
		}
		ip := net.IP(buf[:16]).String()
		dst = fmt.Sprintf("%s:%d", ip, int(buf[16])<<8|int(buf[17]))
	default:
		return
	}

	// only CONNECT in P2
	if cmd != 0x01 {
		_, _ = client.Write([]byte{0x05, 0x07, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	remote, err := physicalnet.DialContext(context.Background(), "tcp", dst, 6*time.Second, 30*time.Second)
	if err != nil {
		_, _ = client.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	logPhysicalBypassConn("legacy-dataplane", remote)
	defer remote.Close()
	_, _ = client.Write([]byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0, 0})

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(&countingWriter{w: remote, c: &d.bytesOut}, client)
		_ = remote.(*net.TCPConn).CloseWrite()
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(&countingWriter{w: client, c: &d.bytesIn}, remote)
		_ = client.(*net.TCPConn).CloseWrite()
	}()
	wg.Wait()
}

type countingWriter struct {
	w io.Writer
	c *int64
}

func (cw *countingWriter) Write(p []byte) (int, error) {
	n, err := cw.w.Write(p)
	if n > 0 {
		atomic.AddInt64(cw.c, int64(n))
	}
	return n, err
}
