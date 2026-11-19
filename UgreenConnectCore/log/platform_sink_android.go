//go:build android

package log

import (
	"encoding/binary"
	"io"
	"net"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

const androidLogdSocketPath = "/dev/socket/logdw"

func newBestEffortPlatformSink(identity RuntimeIdentity) (io.Writer, io.Closer) {
	sink, err := newAndroidLogcatSink(identity)
	if err != nil {
		return nil, nil
	}
	return sink, sink
}

func newAndroidLogcatSink(identity RuntimeIdentity) (*bufferedPlatformSink, error) {
	if _, err := os.Stat(androidLogdSocketPath); err != nil {
		return nil, err
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: androidLogdSocketPath, Net: "unixgram"})
	if err != nil {
		return nil, err
	}
	writer := &androidLogcatWriter{
		conn: conn,
		tag:  platformSinkTag(identity.Role),
	}
	return newBufferedPlatformSink(writer.emitLine, conn.Close), nil
}

type androidLogcatWriter struct {
	conn *net.UnixConn
	tag  string
}

func (w *androidLogcatWriter) emitLine(line string) error {
	now := time.Now()
	tid := unix.Gettid()
	tag := w.tag
	if len(tag) > 31 {
		tag = tag[:31]
	}
	message := truncateAndroidMessage(line, 4068-(1+2+4+4+1+len(tag)+2))
	if message == "" {
		return nil
	}
	packet := make([]byte, 0, 64+len(tag)+len(message))
	packet = append(packet, 0)
	packet = binary.LittleEndian.AppendUint16(packet, uint16(tid))
	packet = binary.LittleEndian.AppendUint32(packet, uint32(now.Unix()))
	packet = binary.LittleEndian.AppendUint32(packet, uint32(now.Nanosecond()))
	packet = append(packet, androidPriorityFromLine(line))
	packet = append(packet, tag...)
	packet = append(packet, 0)
	packet = append(packet, message...)
	packet = append(packet, 0)
	_, err := w.conn.Write(packet)
	return err
}

func truncateAndroidMessage(message string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	if len(message) <= maxLen {
		return message
	}
	if maxLen <= 3 {
		return message[:maxLen]
	}
	return message[:maxLen-3] + "..."
}

func androidPriorityFromLine(line string) byte {
	switch runtimeLevelName(line) {
	case "error":
		return 6
	case "warning":
		return 5
	case "debug":
		return 3
	default:
		return 4
	}
}

