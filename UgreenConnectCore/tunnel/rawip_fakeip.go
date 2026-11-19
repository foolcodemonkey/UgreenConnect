package tunnel

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"

	"github.com/metacubex/mihomo/component/resolver"
	C "github.com/metacubex/mihomo/constant"
)

type rawIPv4PacketInfo struct {
	srcIP    netip.Addr
	dstIP    netip.Addr
	proto    uint8
	srcPort  uint16
	dstPort  uint16
	ihl      int
	totalLen int
}

func prepareRawIPPacketForWrite(metadata *C.Metadata, packet []byte) (*C.Metadata, []byte, error) {
	if metadata == nil {
		return nil, packet, errors.New("nil metadata")
	}
	dialMetadata := metadata.Pure()
	dst, err := rawIPDestination(packet)
	if err != nil {
		return nil, packet, err
	}
	if !resolver.IsFakeIP(dst) {
		return dialMetadata, packet, nil
	}
	host := metadata.Host
	if host == "" {
		host = "<unknown>"
	}
	return nil, packet, fmt.Errorf("fake-ip packet rejected from raw-ip dataplane dst=%s host=%s", dst, host)
}

func rawIPDestination(packet []byte) (netip.Addr, error) {
	if len(packet) < 1 {
		return netip.Addr{}, fmt.Errorf("invalid ip packet: length=%d", len(packet))
	}
	switch packet[0] >> 4 {
	case 4:
		info, err := parseRawIPv4Packet(packet)
		if err != nil {
			return netip.Addr{}, err
		}
		return info.dstIP, nil
	case 6:
		if len(packet) < 40 {
			return netip.Addr{}, fmt.Errorf("invalid ipv6 packet: length=%d", len(packet))
		}
		dstIP, ok := netip.AddrFromSlice(packet[24:40])
		if !ok {
			return netip.Addr{}, errors.New("invalid ipv6 dst")
		}
		return dstIP.Unmap(), nil
	default:
		return netip.Addr{}, fmt.Errorf("unsupported raw-ip packet version: %d", packet[0]>>4)
	}
}

func parseRawIPv4Packet(packet []byte) (rawIPv4PacketInfo, error) {
	if len(packet) < 20 {
		return rawIPv4PacketInfo{}, fmt.Errorf("invalid ipv4 packet: length=%d", len(packet))
	}
	if packet[0]>>4 != 4 {
		return rawIPv4PacketInfo{}, fmt.Errorf("unsupported raw-ip packet version: %d", packet[0]>>4)
	}
	ihl := int(packet[0]&0x0f) * 4
	if ihl < 20 || len(packet) < ihl {
		return rawIPv4PacketInfo{}, fmt.Errorf("invalid ipv4 header length: ihl=%d length=%d", ihl, len(packet))
	}
	totalLen := int(binary.BigEndian.Uint16(packet[2:4]))
	if totalLen < ihl || totalLen > len(packet) {
		return rawIPv4PacketInfo{}, fmt.Errorf("invalid ipv4 total length: total=%d length=%d", totalLen, len(packet))
	}
	frag := binary.BigEndian.Uint16(packet[6:8])
	if frag&0x3fff != 0 {
		return rawIPv4PacketInfo{}, errors.New("fragmented raw-ip fake-ip packet is not supported")
	}
	srcIP, ok := netip.AddrFromSlice(packet[12:16])
	if !ok {
		return rawIPv4PacketInfo{}, errors.New("invalid ipv4 src")
	}
	dstIP, ok := netip.AddrFromSlice(packet[16:20])
	if !ok {
		return rawIPv4PacketInfo{}, errors.New("invalid ipv4 dst")
	}
	info := rawIPv4PacketInfo{
		srcIP:    srcIP.Unmap(),
		dstIP:    dstIP.Unmap(),
		proto:    packet[9],
		ihl:      ihl,
		totalLen: totalLen,
	}
	switch info.proto {
	case 6:
		if totalLen < ihl+20 {
			return rawIPv4PacketInfo{}, fmt.Errorf("invalid tcp packet length: total=%d ihl=%d", totalLen, ihl)
		}
		info.srcPort = binary.BigEndian.Uint16(packet[ihl : ihl+2])
		info.dstPort = binary.BigEndian.Uint16(packet[ihl+2 : ihl+4])
	case 17:
		if totalLen < ihl+8 {
			return rawIPv4PacketInfo{}, fmt.Errorf("invalid udp packet length: total=%d ihl=%d", totalLen, ihl)
		}
		info.srcPort = binary.BigEndian.Uint16(packet[ihl : ihl+2])
		info.dstPort = binary.BigEndian.Uint16(packet[ihl+2 : ihl+4])
	}
	return info, nil
}

func rewriteRawIPv4Checksums(packet []byte, info rawIPv4PacketInfo) {
	switch info.proto {
	case 6:
		binary.BigEndian.PutUint16(packet[info.ihl+16:info.ihl+18], 0)
		binary.BigEndian.PutUint16(packet[info.ihl+16:info.ihl+18], rawIPIPv4TransportChecksum(packet, info.ihl, info.proto))
	case 17:
		if binary.BigEndian.Uint16(packet[info.ihl+6:info.ihl+8]) != 0 {
			binary.BigEndian.PutUint16(packet[info.ihl+6:info.ihl+8], 0)
			csum := rawIPIPv4TransportChecksum(packet, info.ihl, info.proto)
			if csum == 0 {
				csum = 0xffff
			}
			binary.BigEndian.PutUint16(packet[info.ihl+6:info.ihl+8], csum)
		}
	}
	binary.BigEndian.PutUint16(packet[10:12], 0)
	binary.BigEndian.PutUint16(packet[10:12], rawIPChecksum(packet[:info.ihl]))
}

func rawIPIPv4TransportChecksum(packet []byte, ihl int, proto uint8) uint16 {
	totalLen := int(binary.BigEndian.Uint16(packet[2:4]))
	segmentLen := totalLen - ihl
	var sum uint32
	sum += uint32(binary.BigEndian.Uint16(packet[12:14]))
	sum += uint32(binary.BigEndian.Uint16(packet[14:16]))
	sum += uint32(binary.BigEndian.Uint16(packet[16:18]))
	sum += uint32(binary.BigEndian.Uint16(packet[18:20]))
	sum += uint32(proto)
	sum += uint32(segmentLen)
	return rawIPFoldChecksum(rawIPAddChecksumBytes(packet[ihl:totalLen], sum))
}

func rawIPChecksum(data []byte) uint16 {
	return rawIPFoldChecksum(rawIPAddChecksumBytes(data, 0))
}

func rawIPAddChecksumBytes(data []byte, sum uint32) uint32 {
	for i := 0; i+1 < len(data); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(data[i : i+2]))
	}
	if len(data)%2 == 1 {
		sum += uint32(data[len(data)-1]) << 8
	}
	return sum
}

func rawIPFoldChecksum(sum uint32) uint16 {
	for sum > 0xffff {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}
