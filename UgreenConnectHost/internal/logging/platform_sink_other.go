//go:build !linux && !android

package logging

import (
	"io"
)

func newBestEffortPlatformSink(identity Identity) (io.Writer, io.Closer) {
	return nil, nil
}

