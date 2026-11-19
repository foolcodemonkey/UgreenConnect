//go:build !linux && !android

package log

import "io"

func newBestEffortPlatformSink(identity RuntimeIdentity) (io.Writer, io.Closer) {
	return nil, nil
}

