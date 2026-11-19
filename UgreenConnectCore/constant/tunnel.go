package constant

import "net"

type Tunnel interface {
	// HandleTCPConn will handle a tcp connection blocking
	HandleTCPConn(conn net.Conn, metadata *Metadata)
	// HandleUDPPacket will handle a udp packet nonblocking
	HandleUDPPacket(packet UDPPacket, metadata *Metadata)
	// HandleIPPacket handles a raw L3 packet (full IP packet).
	HandleIPPacket(packet []byte, metadata *Metadata)
	// NatTable return nat table
	NatTable() NatTable
}
