package logging

import (
	"bytes"
	"strings"
	"sync"
)

type bufferedPlatformSink struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	emit    func(string) error
	closeFn func() error
}

func newBufferedPlatformSink(emit func(string) error, closeFn func() error) *bufferedPlatformSink {
	return &bufferedPlatformSink{
		emit:    emit,
		closeFn: closeFn,
	}
}

func (s *bufferedPlatformSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(p) == 0 {
		return 0, nil
	}
	_, _ = s.buf.Write(p)
	for {
		line, err := s.buf.ReadString('\n')
		if err != nil {
			if len(line) > 0 {
				_, _ = s.buf.WriteString(line)
			}
			break
		}
		s.emitLineLocked(line)
	}
	return len(p), nil
}

func (s *bufferedPlatformSink) Close() error {
	s.mu.Lock()
	if s.buf.Len() > 0 {
		s.emitLineLocked(s.buf.String())
		s.buf.Reset()
	}
	closeFn := s.closeFn
	s.mu.Unlock()

	if closeFn != nil {
		return closeFn()
	}
	return nil
}

func (s *bufferedPlatformSink) emitLineLocked(line string) {
	if s.emit == nil {
		return
	}
	line = strings.TrimRight(line, "\r\n")
	if line == "" {
		return
	}
	_ = s.emit(line)
}

func platformSinkTag(role string) string {
	tag := "mihomo-" + sanitizePart(role)
	tag = strings.Trim(tag, "-")
	if tag == "" {
		tag = "mihomo"
	}
	if len(tag) > 31 {
		tag = tag[:31]
	}
	return tag
}

