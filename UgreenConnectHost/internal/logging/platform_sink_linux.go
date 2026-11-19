//go:build linux && !android

package logging

import (
	"bytes"
	"io"
	"net"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

const journaldSocketPath = "/run/systemd/journal/socket"

func newBestEffortPlatformSink(identity Identity) (io.Writer, io.Closer) {
	sink, err := newLinuxJournaldSink(identity)
	if err != nil {
		return nil, nil
	}
	return sink, sink
}

func newLinuxJournaldSink(identity Identity) (*bufferedPlatformSink, error) {
	if _, err := os.Stat(journaldSocketPath); err != nil {
		return nil, err
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: journaldSocketPath, Net: "unixgram"})
	if err != nil {
		return nil, err
	}
	rawConn, err := conn.SyscallConn()
	if err == nil {
		_ = rawConn.Control(func(fd uintptr) {
			_ = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_SNDBUF, 1<<20)
		})
	}
	writer := &linuxJournaldWriter{
		conn: conn,
		tag:  platformSinkTag(identity.Role),
		baseFields: map[string]string{
			"MIHOMO_PLATFORM":    identity.Platform,
			"MIHOMO_ROLE":        identity.Role,
			"MIHOMO_INSTANCE_ID": identity.InstanceID,
			"MIHOMO_BOOT_TIME":   identity.StartedAt.Format("2006-01-02T15:04:05.000000000Z07:00"),
			"SYSLOG_PID":         strconv.Itoa(identity.PID),
		},
	}
	return newBufferedPlatformSink(writer.emitLine, conn.Close), nil
}

type linuxJournaldWriter struct {
	conn       *net.UnixConn
	tag        string
	baseFields map[string]string
}

func (w *linuxJournaldWriter) emitLine(line string) error {
	var payload bytes.Buffer
	appendJournalField(&payload, "MESSAGE", line)
	appendJournalField(&payload, "PRIORITY", strconv.Itoa(journalPriorityFromLine(line)))
	appendJournalField(&payload, "SYSLOG_IDENTIFIER", w.tag)
	for key, value := range w.baseFields {
		if value == "" {
			continue
		}
		appendJournalField(&payload, key, value)
	}
	_, err := w.conn.Write(payload.Bytes())
	return err
}

func appendJournalField(buf *bytes.Buffer, key, value string) {
	if key == "" || value == "" {
		return
	}
	buf.WriteString(key)
	buf.WriteByte('=')
	buf.WriteString(value)
	buf.WriteByte('\n')
}

func journalPriorityFromLine(line string) int {
	switch inferLevel(line) {
	case "error":
		return 3
	case "warning":
		return 4
	case "debug":
		return 7
	default:
		return 6
	}
}
