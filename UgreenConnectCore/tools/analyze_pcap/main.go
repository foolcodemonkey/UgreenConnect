package main

import (
	"fmt"
	"os"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/google/gopacket/pcapgo"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("Usage: go run analyze_pcap.go <pcapng_file>")
		os.Exit(1)
	}

	file, err := os.Open(os.Args[1])
	if err != nil {
		fmt.Printf("Error opening file: %v\n", err)
		os.Exit(1)
	}
	defer file.Close()

	reader, err := pcapgo.NewNgReader(file, pcapgo.NgReaderOptions{})
	if err != nil {
		fmt.Printf("Error creating reader: %v\n", err)
		os.Exit(1)
	}

	packetSource := gopacket.NewPacketSource(reader, reader.LinkType())
	packetSource.NoCopy = true

	count := 0
	glxCount := 0
	dataFrameCount := 0
	ctrlFrameCount := 0

	fmt.Println("=" + string(make([]byte, 79)))
	fmt.Println("GLX Protocol Analysis Report")
	fmt.Println("=" + string(make([]byte, 79)))
	fmt.Printf("\nFile: %s\n", os.Args[1])
	fmt.Println("-" + string(make([]byte, 79)))

	for packet := range packetSource.Packets() {
		count++

		ipLayer := packet.Layer(layers.LayerTypeIPv4)
		if ipLayer == nil {
			continue
		}
		ip, _ := ipLayer.(*layers.IPv4)

		udpLayer := packet.Layer(layers.LayerTypeUDP)
		if udpLayer == nil {
			continue
		}
		udp, _ := udpLayer.(*layers.UDP)

		if udp.DstPort != 2288 && udp.SrcPort != 2288 {
			continue
		}

		glxCount++
		payload := udp.Payload

		if len(payload) < 32 {
			fmt.Printf("\n[%d] SHORT FRAME (%d bytes)\n", glxCount, len(payload))
			continue
		}

		magic := uint16(payload[0])<<8 | uint16(payload[1])
		verFlags := payload[2]
		flagsRsvCt := payload[3]
		dstLinkID := uint32(payload[4])<<24 | uint32(payload[5])<<16 | uint32(payload[6])<<8 | uint32(payload[7])
		flowID := uint32(payload[8])<<24 | uint32(payload[9])<<16 | uint32(payload[10])<<8 | uint32(payload[11])

		dBit := (verFlags & 0x10) != 0
		cBit := (verFlags & 0x08) != 0
		version := (verFlags >> 5) & 0x07

		routeExt := payload[27]
		routeLow := uint32(payload[28])<<24 | uint32(payload[29])<<16 | uint32(payload[30])<<8 | uint32(payload[31])
		routeLabel40 := (uint64(routeExt) << 32) | uint64(routeLow)

		direction := "TX (→远端)"
		if udp.SrcPort == 2288 {
			direction = "RX (←远端)"
		}

		frameType := "UNKNOWN"
		if dBit && !cBit {
			frameType = "DATA帧 (D-bit)"
			dataFrameCount++
		} else if cBit && !dBit {
			frameType = fmt.Sprintf("CTRL帧(C-bit) CT=%d", flagsRsvCt)
			ctrlFrameCount++
		} else if cBit && dBit {
			frameType = "DATA+CTRL混合?"
		}

		fmt.Printf("\n[%d] Frame#%d %s  %s → %s\n", glxCount, count, direction, ip.SrcIP, ip.DstIP)
		fmt.Printf("    Type: %s\n", frameType)
		fmt.Printf("    Magic: 0x%04X (expected: 0x8587) %s\n", magic, checkMagic(magic))
		fmt.Printf("    VerFlags: 0x%02X (Ver=%d D=%v C=%v)\n", verFlags, version, dBit, cBit)
		fmt.Printf("    FlagsRsvCt: 0x%02X (%d)\n", flagsRsvCt, flagsRsvCt)
		fmt.Printf("    DstLinkID: %d\n", dstLinkID)
		fmt.Printf("    FlowID: 0x%08X\n", flowID)
		fmt.Printf("    RouteLabel: 0x%010X (Ext=0x%02X Low=0x%08X)\n", routeLabel40, routeExt, routeLow)
		fmt.Printf("    PayloadLen: %d bytes\n", len(payload)-32)
		fmt.Printf("    HexDump (first 64 bytes):\n")
		printHexDump(payload, 64)

		if glxCount >= 30 && dataFrameCount >= 5 {
			break
		}
	}

	fmt.Println("\n" + string(make([]byte, 79)) + "=")
	fmt.Println("SUMMARY STATISTICS")
	fmt.Println("=" + string(make([]byte, 79)))
	fmt.Printf("Total packets analyzed:     %d\n", count)
	fmt.Printf("GLX packets found:          %d\n", glxCount)
	fmt.Printf("  - DATA frames (D-bit):    %d\n", dataFrameCount)
	fmt.Printf("  - CTRL frames (C-bit):    %d\n", ctrlFrameCount)
	fmt.Println(string(make([]byte, 79)))
}

func checkMagic(magic uint16) string {
	if magic == 0x8587 {
		return "✓ OK"
	}
	return "✗ MISMATCH!"
}

func printHexDump(data []byte, maxLen int) {
	displayLen := len(data)
	if displayLen > maxLen {
		displayLen = maxLen
	}

	for i := 0; i < displayLen; i += 16 {
		end := i + 16
		if end > displayLen {
			end = displayLen
		}

		hexStr := ""
		asciiStr := ""
		for j := i; j < end; j++ {
			hexStr += fmt.Sprintf("%02x ", data[j])
			if data[j] >= 32 && data[j] <= 126 {
				asciiStr += string([]byte{data[j]})
			} else {
				asciiStr += "."
			}
		}
		fmt.Printf("      %04x: %-48s %s\n", i, hexStr, asciiStr)
	}

	if len(data) > maxLen {
		fmt.Printf("      ... (%d more bytes)\n", len(data)-maxLen)
	}
}
